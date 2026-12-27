package ocr

// PaddleOCR 模型下载与资产清单。
// 与 ocr-tool 插件同源：ModelScope 直链（HuggingFace 国内 502），.part + 原子 rename，
// 30 分钟总墙钟 + 2 分钟静默无进展即中止；下载完成后引擎 reset 重新加载。
import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"quickdock/internal/fsutil"
)

const modelRepoBase = "https://www.modelscope.cn/models/getcharzp/go-ocr/resolve/master/"

var (
	downloadTransportMu sync.RWMutex
	downloadTransport   http.RoundTripper
)

// SetDownloadTransport 注入宿主的系统代理感知 RoundTripper。
// 未注入时 client 用 Go 默认 transport（只读环境变量代理），在 Windows 上
// 会漏掉 Clash/v2rayN「系统代理」模式写入的 WinINET 注册表，导致下载不跟随系统。
func SetDownloadTransport(rt http.RoundTripper) {
	downloadTransportMu.Lock()
	downloadTransport = rt
	downloadTransportMu.Unlock()
}

func currentDownloadTransport() http.RoundTripper {
	downloadTransportMu.RLock()
	defer downloadTransportMu.RUnlock()
	return downloadTransport
}

type assetFile struct {
	repoRel string
	size    int64
}

// libRel 当前平台所需的 onnxruntime 动态库相对路径。
func libRel() string {
	switch runtime.GOOS {
	case "windows":
		return "lib/onnxruntime.dll"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "lib/onnxruntime_arm64.dylib"
		}
		return "lib/onnxruntime_amd64.dylib"
	case "linux":
		if runtime.GOARCH == "arm64" {
			return "lib/onnxruntime_arm64.so"
		}
		return "lib/onnxruntime_amd64.so"
	}
	return "lib/onnxruntime_amd64.so"
}

func requiredAssets() []assetFile {
	return []assetFile{
		{"paddle_weights/det.onnx", 0},
		{"paddle_weights/rec.onnx", 0},
		{"paddle_weights/dict.txt", 0},
		{libRel(), 0},
	}
}

func allAssetsPresent(dir string) bool {
	for _, a := range requiredAssets() {
		fi, err := os.Stat(filepath.Join(dir, a.repoRel))
		if err != nil || fi.Size() == 0 {
			return false
		}
	}
	return true
}

// downloadAll 顺序补齐缺失资产，已存在的直接跳过；每个文件完成后回调当前进度。
// 刻意不重下已落盘的文件：onnxruntime.dll 一旦被 purego 载入就无法替换（Windows 会
// 以 Access is denied 拒绝 rename），重复下载只会把整个流程卡在最后一步。
func downloadAll(dir string, onProgress func(int, AssetProgress)) error {
	assets := requiredAssets()
	for i, a := range assets {
		if p, ok := existingAsset(dir, a); ok {
			if onProgress != nil {
				onProgress(i, p)
			}
			continue
		}
		p, err := downloadAsset(dir, a, func(p AssetProgress) {
			if onProgress != nil {
				onProgress(i, p)
			}
		})
		if err != nil {
			return fmt.Errorf("下载 %s 失败: %w", a.repoRel, err)
		}
		if onProgress != nil {
			onProgress(i, p)
		}
	}
	return nil
}

// existingAsset 已落盘且非空即视为完整——.part → rename 只在下载全成功后发生，
// 所以留在最终路径上的文件不会是半截。上游换了权重时用「删除模型」强制重下。
func existingAsset(dir string, a assetFile) (AssetProgress, bool) {
	fi, err := os.Stat(filepath.Join(dir, a.repoRel))
	if err != nil || fi.Size() == 0 {
		return AssetProgress{}, false
	}
	return AssetProgress{Name: filepath.Base(a.repoRel), Size: fi.Size(), Done: fi.Size(), OK: true}, true
}

// copyTree 递归复制目录，供迁移兜底使用（目标目录不存在时创建）。
func copyTree(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyTree(s, d); err != nil {
				return err
			}
			continue
		}
		if _, err := fsutil.CopyFile(s, d); err != nil {
			return err
		}
	}
	return nil
}

// downloadAsset 先下到 .part，完成后原子 rename；30 分钟总墙钟 + 2 分钟静默 stall。
func downloadAsset(dir string, a assetFile, onProgress func(AssetProgress)) (AssetProgress, error) {
	p := AssetProgress{Name: filepath.Base(a.repoRel)}
	url := modelRepoBase + a.repoRel
	dest := filepath.Join(dir, a.repoRel)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return p, err
	}
	part := dest + ".part"

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	stallThreshold := 2 * time.Minute
	stallTimer := time.AfterFunc(stallThreshold, func() {
		defer func() { _ = recover() }()
		cancel()
	})
	defer stallTimer.Stop()

	f, err := os.Create(part)
	if err != nil {
		return p, err
	}

	client := &http.Client{Timeout: 30 * time.Minute, Transport: currentDownloadTransport()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		f.Close()
		os.Remove(part)
		return p, err
	}
	req.Header.Set("User-Agent", "QuickDock-OCR/1.0")
	resp, err := client.Do(req)
	if err != nil {
		f.Close()
		os.Remove(part)
		return p, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		f.Close()
		os.Remove(part)
		return p, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	p.Size = resp.ContentLength

	stallTimer.Stop()
	stallTimer = time.AfterFunc(stallThreshold, func() {
		defer func() { _ = recover() }()
		cancel()
	})
	defer stallTimer.Stop()

	buf := make([]byte, 64*1024)
	var done int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			stallTimer.Reset(stallThreshold)
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(part)
				return p, werr
			}
			done += int64(n)
			p.Done = done
			if onProgress != nil {
				onProgress(p)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(part)
			return p, rerr
		}
		if ctx.Err() != nil {
			f.Close()
			os.Remove(part)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return p, fmt.Errorf("下载停滞超过 %s，已中止", stallThreshold)
			}
			return p, ctx.Err()
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(part)
		return p, err
	}
	if err := replaceFile(part, dest); err != nil {
		os.Remove(part)
		return p, err
	}
	p.Done = done
	p.OK = true
	return p, nil
}

// replaceFile 用 rename 覆盖目标。目标被占用时（典型是已被进程载入的
// onnxruntime.dll）Windows 会直接拒绝，此时先删再改名；仍失败则把原因说清楚，
// 不让用户对着一句 Access is denied 猜。
func replaceFile(part, dest string) error {
	err := os.Rename(part, dest)
	if err == nil {
		return nil
	}
	// 目标已存在且被占用时会走到这里：先删再改名。
	if rmErr := os.Remove(dest); rmErr == nil {
		if err = os.Rename(part, dest); err == nil {
			return nil
		}
	}
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("%w：目标是正在被使用的动态库，请重启 QuickDock 后再点「准备模型」", err)
	}
	return err
}
