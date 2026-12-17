package ocr

// PaddleOCR ONNX 引擎：移植自 ocr-tool 插件，改为内建包。
// 依赖 go-ocr + onnxruntime_purego（纯 Go，无 cgo），模型首次下载后完全离线。
import (
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/getcharzp/go-ocr"
	"github.com/getcharzp/go-ocr/paddle"
	"github.com/up-zero/gotool/imageutil"
)

// paddleEngine 懒加载单例，全部字段受 mu 保护：
//   - 下载完成后的 reset() 不与识别并发踩；
//   - 初始化失败可重试（sync.Once 会永久卡死在错误上）；
//   - recognize 整体持锁——PaddleOCR 引擎非并发安全。
type paddleEngine struct {
	mu      sync.Mutex
	engine  *paddle.Engine
	initErr error
	loaded  bool
}

func newPaddleEngine() *paddleEngine { return &paddleEngine{} }

func (e *paddleEngine) loadLocked() error {
	if e.loaded && e.engine != nil {
		return nil
	}
	if e.initErr != nil && !e.loaded {
		return e.initErr
	}
	dir := ModelDir()
	cfg := paddle.Config{
		OnnxRuntimeLibPath: filepath.Join(dir, libRel()),
		DetModelPath:       filepath.Join(dir, "paddle_weights", "det.onnx"),
		RecModelPath:       filepath.Join(dir, "paddle_weights", "rec.onnx"),
		DictPath:           filepath.Join(dir, "paddle_weights", "dict.txt"),
		ThreadCount:        max(1, runtime.NumCPU()),
	}
	e.engine, e.initErr = paddle.NewEngine(cfg)
	if e.initErr != nil {
		e.engine = nil
		e.loaded = false
		return e.initErr
	}
	e.loaded = true
	e.initErr = nil
	return nil
}

// prepare 允许环境管理页在下载完模型后预热引擎，避免第一次识别等太久。
func (e *paddleEngine) prepare() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.loadLocked()
}

func (e *paddleEngine) isLoaded() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.loaded && e.engine != nil
}

func (e *paddleEngine) reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.engine != nil {
		e.engine.Destroy()
	}
	e.engine = nil
	e.initErr = nil
	e.loaded = false
}

func (e *paddleEngine) recognize(imgPath string) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.loadLocked(); err != nil {
		return Result{}, err
	}
	img, err := imageutil.Open(imgPath)
	if err != nil {
		return Result{}, err
	}
	res, err := e.engine.RunOCR(img)
	if err != nil {
		return Result{}, err
	}
	return toPaddleResult(res, img), nil
}

func toPaddleResult(res []ocr.RecResult, img image.Image) Result {
	lines := make([]Line, 0, len(res))
	var b strings.Builder
	for i, r := range res {
		lines = append(lines, Line{Text: r.Text, Box: r.Box, Score: r.Score})
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(r.Text)
	}
	bb := img.Bounds()
	return Result{
		Text:      b.String(),
		Lines:     lines,
		Width:     bb.Dx(),
		Height:    bb.Dy(),
		LineCount: len(lines),
	}
}
