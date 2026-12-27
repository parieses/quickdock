package asr

// 逐字流式预览模型的资产准备（sherpa-onnx streaming Zipformer-CTC zh int8）。
// 与 SenseVoice 模型分开存放：优先走魔搭国内镜像的平铺文件直链，
// 失败自动回退 GitHub 官方 tar.bz2；下载复用系统代理 transport + .part 原子落盘。

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dsnet/compress/bzip2"
)

const (
	streamArchive    = "sherpa-onnx-streaming-zipformer-ctc-zh-int8-2025-06-30.tar.bz2"
	streamMirrorBase = "https://www.modelscope.cn/models/manyeyes/k2transducer-zipformer-ctc-large-zh-onnx-online-yuekai-20250630/resolve/master/"
	streamModelSize  = 162290887
	streamTokensSize = 18610
)

// 魔搭镜像与官方 int8 模型同源（README 明确指向同一 release），
// 提供平铺的 model.int8.onnx 与 tokens.txt，国内直连无需绕路。
// 代理仍由宿主注入的 transport 跟随系统设置。
func streamMirrorAssets() []downloadAsset {
	return []downloadAsset{
		{
			rel:       "models/stream/" + modelFile,
			urls:      []string{streamMirrorBase + modelFile},
			knownSize: streamModelSize,
		},
		{
			rel:       "models/stream/" + tokensFile,
			urls:      []string{streamMirrorBase + tokensFile},
			knownSize: streamTokensSize,
		},
	}
}

// 官方 release 作为回退源，下载压缩包后本地解压。
func streamAsset() downloadAsset {
	return downloadAsset{
		rel:       "models/stream/" + streamArchive,
		urls:      []string{"https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/" + streamArchive},
		knownSize: 127965713,
	}
}

// PrepareStream 异步补齐流式中文模型；已落盘直接跳过。
// 返回 false 表示已有准备任务在跑。失败只影响流式预览，不影响现有 SenseVoice 识别。
func (e *Engine) PrepareStream() bool {
	e.mu.Lock()
	if e.busy || e.streamBusy {
		e.mu.Unlock()
		return false
	}
	e.streamBusy = true
	dl := Progress{Active: true, Stage: "download", Message: "正在准备流式语音模型"}
	e.dl = dl
	e.mu.Unlock()
	e.emit(dl)

	go func() {
		defer func() {
			e.mu.Lock()
			e.streamBusy = false
			e.mu.Unlock()
		}()
		err := e.prepareStreamSync()
		if err != nil {
			e.emit(Progress{Active: false, Stage: "error", ErrMsg: err.Error(), Message: err.Error()})
			return
		}
		e.emit(Progress{Active: false, Stage: "done", Message: "流式语音模型已就绪"})
	}()
	return true
}

func (e *Engine) prepareStreamSync() error {
	if !Supported() {
		return ErrUnsupportedPlatform
	}
	if !e.RuntimeReady() {
		return fmt.Errorf("请先准备 sherpa-onnx 运行时")
	}
	if e.StreamModelReady() {
		return nil
	}
	// 优先国内镜像直链（无需解压，已落盘文件自动跳过）；失败回退 GitHub 官方压缩包。
	if err := e.prepareStreamFromMirror(); err == nil {
		return nil
	}
	return e.prepareStreamFromArchive()
}

func (e *Engine) prepareStreamFromMirror() error {
	assets := streamMirrorAssets()
	total := int64(0)
	for _, a := range assets {
		total += a.knownSize
	}
	var done int64
	for _, a := range assets {
		dest := filepath.Join(e.baseDir, filepath.FromSlash(a.rel))
		if isFileNonEmpty(dest) {
			done += a.knownSize
			continue
		}
		if err := e.downloadFile(dest, a.urls, done, total); err != nil {
			return err
		}
		done += a.knownSize
	}
	if !e.StreamModelReady() {
		return fmt.Errorf("镜像文件不完整: %s", e.StreamModelPath())
	}
	return nil
}

func (e *Engine) prepareStreamFromArchive() error {
	a := streamAsset()
	dest := filepath.Join(e.baseDir, filepath.FromSlash(a.rel))
	if !isFileNonEmpty(dest) {
		if err := e.downloadFile(dest, a.urls, 0, a.knownSize); err != nil {
			return err
		}
	}
	dir := e.StreamModelDir()
	e.emit(Progress{Active: true, Stage: "extract", Message: "正在解压流式语音模型"})
	if err := e.extractStreamModel(dest, dir); err != nil {
		return err
	}
	if !e.StreamModelReady() {
		return fmt.Errorf("解压后未找到流式模型文件: %s", e.StreamModelPath())
	}
	// 模型已落盘，删掉压缩包省 122MB；下次靠模型文件判就绪。
	if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// extractStreamModel 从 tar.bz2 中只取模型与词表文件，平铺到 dest。
// 带路径穿越防护与单文件/总量上限，写入走 .part 原子 rename。
func (e *Engine) extractStreamModel(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	bz, err := bzip2.NewReader(f, nil)
	if err != nil {
		return err
	}
	tr := tar.NewReader(bz)
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	want := map[string]bool{modelFile: true, tokensFile: true, "bbpe.model": true}
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.ReplaceAll(hdr.Name, "\\", "/")
		base := filepath.Base(name)
		if base == "." || base == ".." || !want[base] {
			continue
		}
		if hdr.Size > maxExtractFile || total+hdr.Size > maxExtractTotal {
			return errors.New("解压内容超出大小限制")
		}
		target := filepath.Join(dest, base)
		part := target + ".part"
		out, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		n, err := copyLimit(out, tr, hdr.Size)
		cerr := out.Close()
		if err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(part)
			return err
		}
		if err := os.Rename(part, target); err != nil {
			_ = os.Remove(part)
			return err
		}
		total += n
	}
	return nil
}
