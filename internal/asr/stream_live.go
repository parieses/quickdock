package asr

// 真·流式语音转写：常驻 sherpa-onnx-online-websocket-server + 流式中文模型。
//
// 与 realtime.go（SenseVoice 分段准实时）并列：服务端每 10ms 跑一次解码循环，
// 客户端持续送 float32 PCM，服务端回 partial/final JSON，说话过程中逐字刷新预览。
// 全程 127.0.0.1，音频不出本机；不在线时由调用方降级到分段/整段识别。
import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	streamStartTimeout     = 30 * time.Second
	streamFinishTimeout    = 10 * time.Second
	streamFrameBytes       = captureSampleRate * captureBlockAlign * 10 / 1000 // 0.1s = 3200B
	streamFrameInterval    = 100 * time.Millisecond                            // 每帧对应的真实音频时长
	streamMaxPendingFrames = 4                                                 // 积压超过 0.4s 时加速追赶
	streamChannelCapacity  = 128
)

// streamResult 对应 sherpa-onnx OnlineRecognizerResult::AsJsonString() 的关键字段。
type streamResult struct {
	Text    string `json:"text"`
	Segment int    `json:"segment"`
	IsFinal bool   `json:"is_final"`
	IsEOF   bool   `json:"is_eof"`
}

// streamTextState 把服务端的 partial/final 结果拼成「已定稿段落 + 当前临时文本」。
//
// 关键口径：同一 segment 内 is_final=false 的 text 是从头重算的整段，
// 必须替换而非追加；is_final=true 表示该段落落定，追加到 committed 并清空 current。
type streamTextState struct {
	committed []string
	current   string
	nextSeg   int
}

func (s *streamTextState) apply(r streamResult) string {
	if r.Segment >= s.nextSeg {
		if r.IsFinal || r.IsEOF {
			if txt := strings.TrimSpace(r.Text); txt != "" {
				s.committed = append(s.committed, txt)
			}
			s.current = ""
			s.nextSeg = r.Segment + 1
		} else {
			s.current = r.Text
		}
	}
	return s.text()
}

func (s *streamTextState) text() string {
	parts := append([]string(nil), s.committed...)
	if c := strings.TrimSpace(s.current); c != "" {
		parts = append(parts, c)
	}
	return strings.Join(parts, "")
}

// StreamSession 一次录音内的真流式转写会话，独占 DefaultRecorder 的 PCM 回调。
type StreamSession struct {
	conn   *websocket.Conn
	onText func(string)

	frames      chan []byte
	stopCh      chan struct{}
	writeDone   chan struct{}
	readDone    chan struct{}
	stopOnce    sync.Once
	cleanupOnce sync.Once
	mu          sync.Mutex
	state       streamTextState
	err         error
}

// StartStreamLive 从常驻流式服务取一条新连接并接管 PCM 分片。
// 进程与模型只在首次（或空闲回收后）加载，之后每次录音毫秒级建连；
// 失败由调用方降级，不影响按钮可用性。
func StartStreamLive(ctx context.Context, engine *Engine, onText func(string)) (*StreamSession, error) {
	if !Supported() || !engine.RuntimeReady() || !engine.StreamModelReady() {
		return nil, ErrNotReady
	}
	conn, err := streamResident.dial(engine, ctx)
	if err != nil {
		return nil, err
	}
	s := &StreamSession{
		conn:      conn,
		onText:    onText,
		frames:    make(chan []byte, streamChannelCapacity),
		stopCh:    make(chan struct{}),
		writeDone: make(chan struct{}),
		readDone:  make(chan struct{}),
	}
	go s.writeLoop()
	go s.readLoop()
	return s, nil
}

// FeedPCM 把 16bit PCM 转成 float32 并按 0.1 秒一帧送入发送队列；
// 队列满时丢最旧帧，绝不阻塞 winmm 采集线程。
func (s *StreamSession) FeedPCM(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	for off := 0; off < len(chunk); off += streamFrameBytes {
		end := off + streamFrameBytes
		if end > len(chunk) {
			end = len(chunk)
		}
		frame := pcmToFloat32LE(chunk[off:end])
		select {
		case <-s.stopCh:
			return
		case s.frames <- frame:
		default:
			select {
			case <-s.frames:
			default:
			}
			select {
			case <-s.stopCh:
				return
			case s.frames <- frame:
			default:
			}
		}
	}
}

func pcmToFloat32LE(pcm []byte) []byte {
	samples := len(pcm) / 2
	out := make([]byte, samples*4)
	for i := 0; i < samples; i++ {
		v := float32(int16(binary.LittleEndian.Uint16(pcm[i*2:i*2+2]))) / 32768.0
		binary.LittleEndian.PutUint32(out[i*4:i*4+4], math.Float32bits(v))
	}
	return out
}

// writeLoop 按音频真实速率串行发送二进制帧；收到停止信号后送 "Done" 让服务端收尾。
// 稳态每 0.1 秒送一帧，服务端才能跟着说话节奏持续吐 partial；
// 一次性灌入半秒或开头补送的积压会让服务端批量解码，体感就是「一顿一顿」。
func (s *StreamSession) writeLoop() {
	defer close(s.writeDone)
	ctx := context.Background()
	finish := func() {
		s.drainFrames(ctx)
		writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = s.conn.Write(writeCtx, websocket.MessageText, []byte("Done"))
		cancel()
	}
	lastSend := time.Now()
	for {
		select {
		case <-s.stopCh:
			finish()
			return
		case frame := <-s.frames:
			if wait := streamSendWait(lastSend, len(s.frames), time.Now()); wait > 0 {
				select {
				case <-s.stopCh:
					finish()
					return
				case <-time.After(wait):
				}
			}
			if err := s.conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
				s.setErr(fmt.Errorf("发送流式音频失败: %w", err))
				s.stopOnce.Do(func() { close(s.stopCh) })
				return
			}
			lastSend = time.Now()
		}
	}
}

// streamSendWait 返回本帧还需等待多久才能按真实时间送出；积压过多时立即发送以追赶实时。
func streamSendWait(lastSend time.Time, pending int, now time.Time) time.Duration {
	if pending > streamMaxPendingFrames {
		return 0
	}
	if wait := lastSend.Add(streamFrameInterval).Sub(now); wait > 0 {
		return wait
	}
	return 0
}

func (s *StreamSession) drainFrames(ctx context.Context) {
	for {
		select {
		case frame := <-s.frames:
			_ = s.conn.Write(ctx, websocket.MessageBinary, frame)
		default:
			return
		}
	}
}

// readLoop 持续解析 partial/final/eof 结果并逐字回调。
func (s *StreamSession) readLoop() {
	defer close(s.readDone)
	lastText := ""
	for {
		_, raw, err := s.conn.Read(context.Background())
		if err != nil {
			s.setErr(fmt.Errorf("读取流式识别结果失败: %w", err))
			s.stopOnce.Do(func() { close(s.stopCh) })
			return
		}
		msg := string(raw)
		if msg == "Done!" {
			return
		}
		var r streamResult
		if err := json.Unmarshal(raw, &r); err != nil {
			continue
		}
		s.mu.Lock()
		text := s.state.apply(r)
		cb := s.onText
		s.mu.Unlock()
		// 服务端每 10ms 推一次结果，文字没变时不重复推事件。
		if cb != nil && text != lastText {
			lastText = text
			cb(text)
		}
		if r.IsEOF {
			return
		}
	}
}

func (s *StreamSession) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// Finish 停止接收 PCM、送完已排队的音频并等待服务端收尾，返回流式累积文本。
func (s *StreamSession) Finish() (string, error) {
	DefaultRecorder.SetPCMHook(nil)
	s.stopOnce.Do(func() { close(s.stopCh) })
	select {
	case <-s.writeDone:
	case <-time.After(5 * time.Second):
	}
	select {
	case <-s.readDone:
	case <-time.After(streamFinishTimeout):
	}
	s.cleanup()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.text(), s.err
}

// Cancel 立即丢弃会话与未送出的音频，不等待识别。
func (s *StreamSession) Cancel() {
	DefaultRecorder.SetPCMHook(nil)
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.cleanup()
}

func (s *StreamSession) cleanup() {
	s.cleanupOnce.Do(func() {
		// 进程由常驻池管理，这里只关本次录音的 WebSocket 连接。
		_ = s.conn.Close(websocket.StatusNormalClosure, "")
	})
}
