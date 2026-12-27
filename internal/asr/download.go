package asr

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dsnet/compress/bzip2"
)

const (
	modelscopeBase = "https://www.modelscope.cn/models/poloniumrock/SenseVoiceSmallOnnx/resolve/master/"
	githubRelease  = "https://github.com/k2-fsa/sherpa-onnx/releases/download/v" + RuntimeVersion + "/"

	downloadTimeout = 30 * time.Minute
	stallThreshold  = 2 * time.Minute
	maxExtractFile  = 1 << 30 // 1GB 单文件上限
	maxExtractTotal = 4 << 30 // 4GB 总解压上限
	progressStep    = 256 << 10
)

type downloadAsset struct {
	rel       string
	urls      []string
	knownSize int64
}

func (e *Engine) assets() []downloadAsset {
	return []downloadAsset{
		{
			// 只列官方地址：代理由宿主注入的 transport 跟随系统设置，
			// 不在程序里硬编码第三方镜像，也不代替用户改写下载源。
			rel:       "runtime/" + runtimeArchive,
			urls:      []string{githubRelease + runtimeArchive},
			knownSize: 27 << 20,
		},
		{
			rel:       "models/" + modelFile,
			urls:      []string{modelscopeBase + modelFile},
			knownSize: 239233841,
		},
		{
			rel:       "models/" + tokensFile,
			urls:      []string{modelscopeBase + tokensFile},
			knownSize: 315894,
		},
	}
}

func totalAssetBytes(assets []downloadAsset) int64 {
	var n int64
	for _, a := range assets {
		n += a.knownSize
	}
	return n
}

func (e *Engine) prepareRuntime() error {
	a := e.assets()[0]
	dest := filepath.Join(e.baseDir, filepath.FromSlash(a.rel))
	bin := filepath.Join(e.RuntimeDir(), "bin")

	// 运行时已就绪时压缩包已按设计删除，不能再无条件解压；
	// 若压缩包仍残留（上次解压中途退出），重解一次补齐 DLL 后删包。
	if e.RuntimeReady() {
		if isFileNonEmpty(dest) {
			if err := e.extractRuntimeBin(dest, bin); err != nil {
				return err
			}
			if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	if !isFileNonEmpty(dest) {
		if err := e.downloadFile(dest, a.urls, 0, totalAssetBytes(e.assets())); err != nil {
			return err
		}
	}
	e.emit(Progress{Active: true, Stage: "extract", Message: "正在解压 sherpa-onnx 运行时"})
	if err := e.extractRuntimeBin(dest, bin); err != nil {
		return err
	}
	if !e.RuntimeReady() {
		return fmt.Errorf("解压后未找到 %s", e.ExePath())
	}
	// 解压出的 exe 与 DLL 已齐，删掉压缩包省 26MB；下次启动靠 exe 判就绪。
	if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (e *Engine) prepareModel() error {
	assets := e.assets()[1:]
	total := totalAssetBytes(e.assets())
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
	return nil
}

// downloadFile 依次尝试候选地址，先写 .part，全成功后原子 rename。
// 复用 ocr/model.go 的「已落盘直接跳过 + 2 分钟静默中止」语义。
func (e *Engine) downloadFile(dest string, urls []string, baseDone, total int64) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	part := dest + ".part"
	var lastErr error
	for _, u := range urls {
		if err := e.downloadOne(part, u, baseDone, total); err == nil {
			if err := os.Rename(part, dest); err != nil {
				return fmt.Errorf("落盘 %s 失败: %w", filepath.Base(dest), err)
			}
			return nil
		} else {
			lastErr = err
			var fe *httpFatalError
			if errors.As(err, &fe) {
				continue // 4xx 确定性失败，直接换下一个候选源
			}
		}
	}
	_ = os.Remove(part)
	if lastErr == nil {
		lastErr = errors.New("无可用下载地址")
	}
	return fmt.Errorf("下载 %s 失败: %w", filepath.Base(dest), lastErr)
}

type httpFatalError struct {
	Code int
	URL  string
}

func (x *httpFatalError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", x.Code, x.URL)
}

func fatalStatus(code int) bool {
	return code >= 400 && code < 500 && code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
}

func (e *Engine) downloadOne(part, url string, baseDone, total int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), downloadTimeout)
	defer cancel()

	stall := time.AfterFunc(stallThreshold, func() {
		defer func() { _ = recover() }()
		cancel()
	})
	defer stall.Stop()

	e.mu.Lock()
	client := *e.client
	e.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "QuickDock-ASR/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if fatalStatus(resp.StatusCode) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return &httpFatalError{Code: resp.StatusCode, URL: url}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, url)
	}

	stall.Stop()
	stall = time.AfterFunc(stallThreshold, func() {
		defer func() { _ = recover() }()
		cancel()
	})
	defer stall.Stop()

	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer f.Close()

	buf := make([]byte, 64<<10)
	var done int64
	var lastReport int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			stall.Reset(stallThreshold)
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = os.Remove(part)
				return werr
			}
			done += int64(n)
			if done-lastReport >= progressStep {
				lastReport = done
				e.emit(Progress{Active: true, Stage: "download", Written: baseDone + done, Total: total})
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = os.Remove(part)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("下载停滞超过 %s，已中止", stallThreshold)
			}
			return rerr
		}
		if ctx.Err() != nil {
			_ = os.Remove(part)
			return ctx.Err()
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(part)
		return err
	}
	e.emit(Progress{Active: true, Stage: "download", Written: baseDone + done, Total: total})
	return nil
}

// extractRuntimeBin 从 sherpa-onnx 便携 tar.bz2 中取 bin/ 与 lib/ 下的文件，
// 平铺到 dest（exe 与 DLL 同目录，避免 Windows 共享库找不到）。
// 带路径穿越防护、单文件/总量上限与取消检查。
func (e *Engine) extractRuntimeBin(archive, dest string) error {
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
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.ReplaceAll(hdr.Name, "\\", "/")
		// 归档形如 sherpa-onnx-v2.0.3-win-x64-shared-MD-Release/bin/sherpa-onnx-offline.exe
		// 或 .../lib/onnxruntime.dll，只挑这两类目录里的普通文件。
		segs := strings.Split(name, "/")
		if len(segs) < 3 || hdr.Typeflag != tar.TypeReg {
			continue
		}
		dir := segs[len(segs)-2]
		if dir != "bin" && dir != "lib" {
			continue
		}
		base := filepath.Base(segs[len(segs)-1])
		if base == "." || base == ".." || base == "" {
			continue
		}
		if hdr.Size > maxExtractFile || total+hdr.Size > maxExtractTotal {
			return errors.New("解压内容超出大小限制")
		}
		target := filepath.Join(dest, base)
		part := target + ".part"
		out, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0755)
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

func copyLimit(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if err != nil {
		return n, err
	}
	if n > limit {
		return n, fmt.Errorf("解压内容超出大小限制")
	}
	return n, nil
}
