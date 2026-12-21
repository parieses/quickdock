package ocr

// PaddleOCR ONNX 引擎：移植自 ocr-tool 插件，改为内建包。
// 依赖 go-ocr + onnxruntime_purego（纯 Go，无 cgo），模型首次下载后完全离线。
import (
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/getcharzp/go-ocr"
	"github.com/getcharzp/go-ocr/paddle"
	"github.com/up-zero/gotool/imageutil"
)

// idleRelease 多久没识别就销毁 ONNX 会话、把内存还给系统。
// 首次识别要重新加载模型（约 1~3 秒），所以别设太短；10 分钟够覆盖连续截图/知识库导入。
const idleRelease = 10 * time.Minute

// paddleEngine 懒加载单例，全部字段受 mu 保护：
//   - 下载完成后的 reset() 不与识别并发踩；
//   - 初始化失败可重试（sync.Once 会永久卡死在错误上）；
//   - recognize 整体持锁——PaddleOCR 引擎非并发安全；
//   - 闲置超时后自动销毁会话，避免常驻的几百 MB 白占内存。
type paddleEngine struct {
	mu      sync.Mutex
	engine  *paddle.Engine
	initErr error
	loaded  bool
	// idle 闲置释放定时器；idleSeq 作为代号，防止旧定时器在已恢复使用后误杀新会话
	idle    *time.Timer
	idleSeq uint64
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
		// ThreadCount 是识别 session 池大小、不是线程数：go-ocr 会创建 N 份独立的
		// rec.onnx session，每份各自加载一套 80MB 权重和线程池。我们整体持锁串行识别，
		// 池开成 NumCPU 只会白占 ~1GB 内存和几十条线程——固定 1 份。
		ThreadCount: 1,
		// 单个 ONNX session 的 intra-op 线程数，默认按 CPU 核数开线程池；
		// 截图识别这量级 4 线程足够，也少占一批线程栈。
		NumThreads: min(4, max(1, runtime.NumCPU())),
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

// armIdleLocked 按给定延迟重新开始闲置倒计时：每次识别/预热后都会往后推。
// 定时器触发时用代号校验，若期间又发生过识别（代号已变）就什么都不做。
func (e *paddleEngine) armIdleLocked(d time.Duration) {
	if e.engine == nil {
		return
	}
	if e.idle != nil {
		e.idle.Stop()
	}
	e.idleSeq++
	seq := e.idleSeq
	e.idle = time.AfterFunc(d, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.idleSeq != seq || e.engine == nil {
			return
		}
		e.destroyLocked()
	})
}

// idleReleaseSoon 把闲置倒计时缩短到 d。供剪贴板后台 OCR 在队列排空后调用：
// 这一批识别做完就尽快还内存，而不是等通用的 idleRelease。
// 若 d 期间又有识别发生，recognize 会按正常 idleRelease 重新计时，不会误杀。
func (e *paddleEngine) idleReleaseSoon(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.engine == nil {
		return
	}
	e.armIdleLocked(d)
}

// destroyLocked 释放 ONNX 会话并停掉闲置定时器。调用方需持锁。
func (e *paddleEngine) destroyLocked() {
	e.idleSeq++
	if e.idle != nil {
		e.idle.Stop()
		e.idle = nil
	}
	if e.engine != nil {
		e.engine.Destroy()
	}
	e.engine = nil
	e.initErr = nil
	e.loaded = false
}

// prepare 允许环境管理页在下载完模型后预热引擎，避免第一次识别等太久。
func (e *paddleEngine) prepare() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.loadLocked(); err != nil {
		return err
	}
	e.armIdleLocked(idleRelease)
	return nil
}

func (e *paddleEngine) isLoaded() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.loaded && e.engine != nil
}

func (e *paddleEngine) reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.destroyLocked()
}

func (e *paddleEngine) recognize(imgPath string) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 无论这次识别成败，只要引擎还在就重新计闲置时间
	defer func() { e.armIdleLocked(idleRelease) }()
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
