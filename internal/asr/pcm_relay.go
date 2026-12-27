package asr

import "sync"

// pcmRelayMaxBytes 约 64 秒 16kHz/16bit 单声道 PCM，覆盖 60 秒录音上限；
// 超限只丢最旧块，保证服务迟迟起不来时内存有界。
const pcmRelayMaxBytes = 2 << 20

// PCMRelay 在识别服务启动期间暂存麦克风 PCM，服务就绪后按序补送并切换为实时回调。
// Feed 与 Attach 共用一把锁，保证补送的开头音频严格排在实时音频之前。
type PCMRelay struct {
	mu       sync.Mutex
	target   func([]byte)
	buffered [][]byte
	size     int
}

// NewPCMRelay 创建一个空白转发器，注册为 DefaultRecorder.SetPCMHook(relay.Feed) 使用。
func NewPCMRelay() *PCMRelay { return &PCMRelay{} }

// Feed 接收录音采集分片；服务未就绪时暂存，就绪后直接转发。
func (r *PCMRelay) Feed(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.target != nil {
		r.target(chunk)
		return
	}
	cp := append([]byte(nil), chunk...)
	r.buffered = append(r.buffered, cp)
	r.size += len(cp)
	for r.size > pcmRelayMaxBytes && len(r.buffered) > 0 {
		r.size -= len(r.buffered[0])
		r.buffered = r.buffered[1:]
	}
}

// Attach 切换为实时回调并补送启动期间暂存的音频；fn 必须非阻塞。
func (r *PCMRelay) Attach(fn func([]byte)) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.target = fn
	for _, c := range r.buffered {
		fn(c)
	}
	r.buffered = nil
	r.size = 0
}

// Clear 丢弃暂存并断开转发，供取消或会话启动失败时调用。
func (r *PCMRelay) Clear() {
	r.mu.Lock()
	r.target = nil
	r.buffered = nil
	r.size = 0
	r.mu.Unlock()
}
