package asr

// 分段准实时转写：常驻 sherpa-onnx-offline-websocket-server + 按静音/时长切段。
//
// SenseVoice-Small-int8 是非流式模型，不能逐字 partial 输出；但它通过本机
// WebSocket 服务复用同一份已加载模型，客户端每收集到一句话就送一次识别，
// 模型只加载一次，从而实现「边说边出字」。全程 127.0.0.1，音频不出本机。
import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	liveStartTimeout      = 30 * time.Second
	liveFinishTimeout     = 20 * time.Second
	liveFrameBytes        = captureSampleRate * captureBlockAlign * 20 / 1000 // 20ms = 640B
	liveSilenceRMS        = 320                                               // 16bit PCM 静音阈值
	liveSilenceFrames     = 15                                                // 连续静音 300ms 断句
	liveMinSpeechFrames   = 25                                                // 至少 500ms 语音才送识别
	liveMaxUtteranceBytes = captureSampleRate * captureBlockAlign * 4         // 最长 4 秒强制切段
	liveTailFrames        = 4                                                 // 断句时保留 80ms 尾音
	liveChannelCapacity   = 128
	liveMaxPayload        = 1 << 20
)

// LiveSession 一次录音内的准实时转写会话，独占 DefaultRecorder 的 PCM 回调。
type LiveSession struct {
	engine  *Engine
	cmd     *exec.Cmd
	logPath string
	conn    *websocket.Conn
	onText  func(string)

	msgs     chan []byte
	stopCh   chan struct{}
	runDone  chan struct{}
	stopOnce sync.Once
	mu       sync.Mutex
	text     string
	err      error
}

// StartLive 启动常驻离线识别服务并接管 PCM 分片。
// 失败时由调用方降级到「说完再转写」，不影响按钮可用性。
func StartLive(ctx context.Context, engine *Engine, onText func(string)) (*LiveSession, error) {
	if !Supported() || !engine.Ready() {
		return nil, ErrNotReady
	}
	port, err := freeLoopbackPort()
	if err != nil {
		return nil, err
	}
	binDir := filepath.Join(engine.RuntimeDir(), "bin")
	exe := filepath.Join(binDir, "sherpa-onnx-offline-websocket-server.exe")
	if !isFileNonEmpty(exe) {
		return nil, fmt.Errorf("缺少离线识别服务: %s", exe)
	}
	logFile, err := os.CreateTemp("", "qd-asr-live-*.log")
	if err != nil {
		return nil, err
	}
	logPath := logFile.Name()
	_ = logFile.Close()

	cmd := exec.Command(exe,
		"--host=127.0.0.1",
		fmt.Sprintf("--port=%d", port),
		"--tokens="+engine.TokensPath(),
		"--sense-voice-model="+engine.ModelPath(),
		"--sense-voice-use-itn=1",
		"--num-threads=4",
		"--log-file="+logPath,
	)
	cmd.Dir = binDir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	hideProcessWindow(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(logPath)
		return nil, fmt.Errorf("启动离线识别服务失败: %w", err)
	}
	_ = logFile.Close()

	startCtx, cancel := context.WithTimeout(ctx, liveStartTimeout)
	defer cancel()
	url := fmt.Sprintf("ws://127.0.0.1:%d", port)
	conn, dialErr := dialLiveServer(startCtx, url, cmd)
	if dialErr != nil {
		killProcess(cmd)
		_ = os.Remove(logPath)
		return nil, dialErr
	}
	conn.SetReadLimit(liveMaxPayload)

	s := &LiveSession{
		engine:  engine,
		cmd:     cmd,
		logPath: logPath,
		conn:    conn,
		onText:  onText,
		msgs:    make(chan []byte, liveChannelCapacity),
		stopCh:  make(chan struct{}),
		runDone: make(chan struct{}),
	}
	go s.run()
	return s, nil
}

func freeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func dialLiveServer(ctx context.Context, url string, cmd *exec.Cmd) (*websocket.Conn, error) {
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
			return nil, fmt.Errorf("离线识别服务提前退出: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("离线识别服务启动超时: %w", lastErr)
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// FeedPCM 接收调用方（或 PCMRelay）转来的录音 PCM 分片；非阻塞。
func (s *LiveSession) FeedPCM(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	msg := append([]byte(nil), chunk...)
	select {
	case <-s.stopCh:
		return
	case s.msgs <- msg:
	default:
		// 队列满（识别跟不上录音）时丢弃最旧一块，绝不阻塞 winmm 采集线程。
		select {
		case <-s.msgs:
		default:
		}
		select {
		case <-s.stopCh:
		case s.msgs <- msg:
		default:
		}
	}
}

// run 串行发送分段并读取结果，保证同一连接上的请求/响应一一对应。
func (s *LiveSession) run() {
	defer close(s.runDone)
	var pending []byte
	ctx := context.Background()
	for {
		select {
		case <-s.stopCh:
			s.flushTail(ctx, pending)
			return
		case msg := <-s.msgs:
			pending = append(pending, msg...)
			for {
				seg, rest := cutUtterance(pending)
				if len(seg) == 0 {
					pending = rest
					break
				}
				pending = rest
				if err := s.recognize(ctx, seg); err != nil {
					s.setErr(err)
					return
				}
			}
		case <-time.After(200 * time.Millisecond):
			// 兜底：静音期间也可能攒到强制切段条件。
			seg, rest := cutUtterance(pending)
			if len(seg) > 0 {
				pending = rest
				if err := s.recognize(ctx, seg); err != nil {
					s.setErr(err)
					return
				}
			}
		}
	}
}

// cutUtterance 按 20ms 帧的 RMS 能量在静音处断句，超过 4 秒强制切段。
// 返回待识别片段与剩余缓冲；片段不包含 WAV 头。
func cutUtterance(pcm []byte) ([]byte, []byte) {
	frames := len(pcm) / liveFrameBytes
	if frames < liveMinSpeechFrames && len(pcm) < liveMaxUtteranceBytes {
		return nil, pcm
	}
	speechFrames, silenceFrames := 0, 0
	voiced := false
	splitFrame := -1
	for i := 0; i < frames; i++ {
		frame := pcm[i*liveFrameBytes : (i+1)*liveFrameBytes]
		if frameRMS(frame) >= liveSilenceRMS {
			speechFrames++
			silenceFrames = 0
			if speechFrames >= liveMinSpeechFrames {
				voiced = true
			}
			continue
		}
		silenceFrames++
		speechFrames = 0
		if voiced && silenceFrames >= liveSilenceFrames {
			keep := i - silenceFrames + liveTailFrames
			if keep > 0 {
				splitFrame = keep
			}
			break
		}
	}
	if splitFrame > 0 {
		end := splitFrame * liveFrameBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		return pcm[:end], pcm[end:]
	}
	if len(pcm) >= liveMaxUtteranceBytes {
		return pcm[:liveMaxUtteranceBytes], pcm[liveMaxUtteranceBytes:]
	}
	return nil, pcm
}

func frameRMS(frame []byte) int {
	samples := len(frame) / 2
	if samples == 0 {
		return 0
	}
	var sum int64
	for i := 0; i < samples; i++ {
		v := int64(int16(binary.LittleEndian.Uint16(frame[i*2 : i*2+2])))
		sum += v * v
	}
	return int(sqrtInt64(sum / int64(samples)))
}

func sqrtInt64(v int64) int64 {
	if v <= 0 {
		return 0
	}
	x := v
	for {
		next := (x + v/x) / 2
		if next >= x {
			return x
		}
		x = next
	}
}

func (s *LiveSession) flushTail(ctx context.Context, pending []byte) {
	// 去掉尾部静音，不足 400ms 的残余片段直接丢弃，避免尾音幻觉。
	frames := len(pending) / liveFrameBytes
	voiced := 0
	for i := frames - 1; i >= 0; i-- {
		if frameRMS(pending[i*liveFrameBytes:(i+1)*liveFrameBytes]) >= liveSilenceRMS {
			voiced++
		} else if voiced > 0 {
			break
		}
	}
	if voiced < liveMinSpeechFrames/2 {
		return
	}
	end := frames * liveFrameBytes
	if end > len(pending) {
		end = len(pending)
	}
	if err := s.recognize(ctx, pending[:end]); err != nil {
		s.setErr(err)
	}
}

func (s *LiveSession) recognize(ctx context.Context, pcm []byte) error {
	if len(pcm) < captureSampleRate*captureBlockAlign/3 {
		return nil
	}
	payload := make([]byte, 8+len(pcm)/2*4)
	binary.LittleEndian.PutUint32(payload[0:4], captureSampleRate)
	binary.LittleEndian.PutUint32(payload[4:8], uint32(len(pcm)/2*4))
	for i := 0; i < len(pcm)/2; i++ {
		v := float32(int16(binary.LittleEndian.Uint16(pcm[i*2:i*2+2]))) / 32768.0
		binary.LittleEndian.PutUint32(payload[8+i*4:12+i*4], math.Float32bits(v))
	}
	writeCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	const chunk = 16384
	for off := 0; off < len(payload); off += chunk {
		end := off + chunk
		if end > len(payload) {
			end = len(payload)
		}
		if err := s.conn.Write(writeCtx, websocket.MessageBinary, payload[off:end]); err != nil {
			return fmt.Errorf("发送实时音频失败: %w", err)
		}
	}
	_, raw, err := s.conn.Read(writeCtx)
	if err != nil {
		return fmt.Errorf("读取实时识别结果失败: %w", err)
	}
	text, err := parseCLIText(string(raw))
	if err != nil || text == "" {
		return nil // 静音段/无文本不打断累积
	}
	s.mu.Lock()
	s.text += text
	accum := s.text
	cb := s.onText
	s.mu.Unlock()
	if cb != nil {
		cb(accum)
	}
	return nil
}

func (s *LiveSession) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// Finish 停止接收 PCM、送完最后一段并返回累积文本；随后关闭本地服务。
func (s *LiveSession) Finish() (string, error) {
	s.stopOnce.Do(func() {
		DefaultRecorder.SetPCMHook(nil)
		close(s.stopCh)
		select {
		case <-s.runDone:
		case <-time.After(liveFinishTimeout):
		}
		writeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.conn.Write(writeCtx, websocket.MessageText, []byte("Done"))
		cancel()
		_ = s.conn.Close(websocket.StatusNormalClosure, "")
		killProcess(s.cmd)
		_ = os.Remove(s.logPath)
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.text), s.err
}

// Cancel 立即丢弃会话与未送出的音频，不等待识别。
func (s *LiveSession) Cancel() {
	s.stopOnce.Do(func() {
		DefaultRecorder.SetPCMHook(nil)
		close(s.stopCh)
		_ = s.conn.Close(websocket.StatusNormalClosure, "cancel")
		killProcess(s.cmd)
		_ = os.Remove(s.logPath)
		select {
		case <-s.runDone:
		case <-time.After(time.Second):
		}
	})
}

func killProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

// ErrLiveUnavailable 准实时链路不可用时用于日志标记（业务上降级到离线整段识别）。
var ErrLiveUnavailable = errors.New("实时识别服务不可用")
