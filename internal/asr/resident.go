package asr

// 常驻本地识别服务池：流式预览与 SenseVoice 定稿各自保持一个进程，
// 模型只加载一次（实测每次冷启动约 6.5~8.7 秒，是「说完还没出字」的主因）。
// 空闲 3 分钟自动退出释放内存；删除资产时由环境管理主动 StopResident。
import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	residentIdleTimeout  = 3 * time.Minute
	residentStartTimeout = 40 * time.Second
	streamServerName     = "sherpa-onnx-online-websocket-server.exe"
	offlineServerName    = "sherpa-onnx-offline-websocket-server.exe"
)

type residentKind int

const (
	kindStream residentKind = iota + 1
	kindOffline
)

type residentProc struct {
	kind    residentKind
	mu      sync.Mutex
	cmd     *exec.Cmd
	port    int
	logPath string
	idle    *time.Timer
}

var (
	streamResident  = &residentProc{kind: kindStream}
	offlineResident = &residentProc{kind: kindOffline}
)

// Warmup 异步预热流式与定稿两个本地服务；资产未就绪的自动跳过。
func (e *Engine) Warmup() {
	if !Supported() {
		return
	}
	if e.Ready() {
		go func() { _, _ = offlineResident.dial(e, context.Background()) }()
	}
	if e.RuntimeReady() && e.StreamModelReady() {
		go func() { _, _ = streamResident.dial(e, context.Background()) }()
	}
}

// StopResident 立即停止常驻服务并删除临时日志，供删除资产或退出时调用。
func (e *Engine) StopResident() {
	streamResident.stop()
	offlineResident.stop()
}

// dial 返回常驻服务的一条新 WebSocket 连接；进程若不在则启动并等待模型加载完成。
func (p *residentProc) dial(e *Engine, ctx context.Context) (*websocket.Conn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd != nil && processAlive(p.cmd) {
		p.touchLocked()
		return dialURL(ctx, fmt.Sprintf("ws://127.0.0.1:%d", p.port))
	}
	p.stopLocked()

	var args []string
	exe, _, err := p.buildCmd(e, 0, "")
	if err != nil {
		return nil, err
	}
	port, err := freeLoopbackPort()
	if err != nil {
		return nil, err
	}
	prefix := "qd-asr-offline-*.log"
	if p.kind == kindStream {
		prefix = "qd-asr-stream-*.log"
	}
	logFile, err := os.CreateTemp("", prefix)
	if err != nil {
		return nil, err
	}
	logPath := logFile.Name()
	_, args, err = p.buildCmd(e, port, logPath)
	if err != nil {
		_ = logFile.Close()
		_ = os.Remove(logPath)
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	hideProcessWindow(cmd)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		_ = os.Remove(logPath)
		return nil, fmt.Errorf("启动本地识别服务失败: %w", err)
	}
	_ = logFile.Close()

	conn, err := dialUntilReady(ctx, fmt.Sprintf("ws://127.0.0.1:%d", port), cmd)
	if err != nil {
		killProcess(cmd)
		_ = os.Remove(logPath)
		return nil, err
	}
	conn.SetReadLimit(liveMaxPayload)
	p.cmd = cmd
	p.port = port
	p.logPath = logPath
	p.touchLocked()
	return conn, nil
}

func (p *residentProc) buildCmd(e *Engine, port int, logPath string) (string, []string, error) {
	bin := filepath.Join(e.RuntimeDir(), "bin")
	base := []string{
		fmt.Sprintf("--port=%d", port),
		"--log-file=" + logPath,
		"--print-args=false",
	}
	if p.kind == kindStream {
		if !e.RuntimeReady() || !e.StreamModelReady() {
			return "", nil, ErrNotReady
		}
		return filepath.Join(bin, streamServerName), append(base,
			"--zipformer2-ctc-model="+e.StreamModelPath(),
			"--tokens="+e.StreamTokensPath(),
			"--input-sample-rate=16000",
			"--num-threads=2",
			"--loop-interval-ms=10",
			"--rule2-min-trailing-silence=0.6",
		), nil
	}
	if !e.Ready() {
		return "", nil, ErrNotReady
	}
	return filepath.Join(bin, offlineServerName), append(base,
		"--sense-voice-model="+e.ModelPath(),
		"--tokens="+e.TokensPath(),
		"--num-threads=4",
		"--sense-voice-use-itn=1",
		"--max-batch-size=1",
	), nil
}

func (p *residentProc) touchLocked() {
	if p.idle != nil {
		p.idle.Stop()
	}
	p.idle = time.AfterFunc(residentIdleTimeout, func() { p.stop() })
}

func (p *residentProc) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopLocked()
}

func (p *residentProc) stopLocked() {
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	if p.cmd != nil {
		killProcess(p.cmd)
		p.cmd = nil
	}
	if p.logPath != "" {
		_ = os.Remove(p.logPath)
		p.logPath = ""
	}
}

func dialURL(ctx context.Context, url string) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient: &http.Client{Timeout: 3 * time.Second},
	})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(liveMaxPayload)
	return conn, nil
}

func dialUntilReady(ctx context.Context, url string, cmd *exec.Cmd) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, residentStartTimeout)
	defer cancel()
	var lastErr error
	for {
		conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{
			HTTPClient: &http.Client{Timeout: 2 * time.Second},
		})
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if !processAlive(cmd) {
			return nil, fmt.Errorf("本地识别服务提前退出: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("本地识别服务启动超时: %w", lastErr)
		case <-time.After(100 * time.Millisecond):
		}
	}
}
