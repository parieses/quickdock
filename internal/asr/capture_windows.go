//go:build windows

package asr

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 waveIn 录音：16kHz / 16bit / 单声道 PCM，内存中封装 WAV，不落盘。
// 用 CALLBACK_NULL + 轮询 WHDR_DONE，避免 Go 回调跨入 winmm 线程，
// 也无需隐藏窗口与消息循环；纯 syscall，零 cgo、零新增依赖。
const (
	captureSampleRate = 16000
	captureChannels   = 1
	captureBits       = 16
	captureBlockAlign = captureChannels * captureBits / 8
	captureBufCount   = 12
	captureBufFrames  = 1600 // 每块 0.1 秒，与流式发送帧等长，避免半秒音频一次灌入
	captureMaxSeconds = 60
	capturePoll       = 40 * time.Millisecond
)

var (
	waveInOpen            = syscall.NewLazyDLL("winmm.dll").NewProc("waveInOpen")
	waveInClose           = syscall.NewLazyDLL("winmm.dll").NewProc("waveInClose")
	waveInStart           = syscall.NewLazyDLL("winmm.dll").NewProc("waveInStart")
	waveInStop            = syscall.NewLazyDLL("winmm.dll").NewProc("waveInStop")
	waveInReset           = syscall.NewLazyDLL("winmm.dll").NewProc("waveInReset")
	waveInPrepareHeader   = syscall.NewLazyDLL("winmm.dll").NewProc("waveInPrepareHeader")
	waveInUnprepareHeader = syscall.NewLazyDLL("winmm.dll").NewProc("waveInUnprepareHeader")
	waveInAddBuffer       = syscall.NewLazyDLL("winmm.dll").NewProc("waveInAddBuffer")
	waveInGetErrorText    = syscall.NewLazyDLL("winmm.dll").NewProc("waveInGetErrorTextW")
)

const (
	waveMapper    = 0xFFFFFFFF
	waveFormatPCM = 1
	callbackNull  = 0
	mmsysErrNoErr = 0
	whdrDone      = 0x00000001
)

type waveFormatEx struct {
	wFormatTag      uint16
	nChannels       uint16
	nSamplesPerSec  uint32
	nAvgBytesPerSec uint32
	nBlockAlign     uint16
	wBitsPerSample  uint16
	cbSize          uint16
}

type waveHdr struct {
	lpData          uintptr
	dwBufferLength  uint32
	dwBytesRecorded uint32
	dwUser          uintptr
	dwFlags         uint32
	dwLoops         uint32
	lpNext          uintptr
	reserved        uintptr
}

func mmError(code uint32) error {
	if code == mmsysErrNoErr {
		return nil
	}
	buf := make([]uint16, 128)
	_, _, _ = waveInGetErrorText.Call(uintptr(code), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return fmt.Errorf("winmm waveIn 错误 %d: %s", code, windows.UTF16ToString(buf))
}

// Recorder 全局单例：麦克风是独占设备，任何时刻只允许一路录音。
type Recorder struct {
	mu        sync.Mutex
	recording bool
	pcm       []byte
	lastWAV   []byte // 超时自动停止后保留，供下一次 Stop 取走
	quit      chan struct{}
	done      chan struct{}
	handle    uintptr
	bufs      [][]byte
	hdrs      []waveHdr
	pcmHook   func([]byte) // 实时转写 PCM 分片回调；始终在锁外调用
}

// DefaultRecorder 宿主单例。
var DefaultRecorder = &Recorder{}

// CaptureSupported Windows x64 上可用。
func CaptureSupported() bool { return true }

// MaxRecordSeconds 单次最长录音时长（秒）。
func MaxRecordSeconds() int { return captureMaxSeconds }

// IsRecording 是否正在录音。
func (r *Recorder) IsRecording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording
}

// SetPCMHook 注册实时 PCM 分片回调；nil 取消注册。
// 回调在锁外调用，不应阻塞；是否启用实时转写由门面决定。
func (r *Recorder) SetPCMHook(fn func([]byte)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pcmHook = fn
}

// Start 打开默认录音设备并开始采集；已在录音时返回 ErrAlreadyRecording。
func (r *Recorder) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.recording {
		return ErrAlreadyRecording
	}
	wfx := waveFormatEx{
		wFormatTag:      waveFormatPCM,
		nChannels:       captureChannels,
		nSamplesPerSec:  captureSampleRate,
		nAvgBytesPerSec: captureSampleRate * captureBlockAlign,
		nBlockAlign:     captureBlockAlign,
		wBitsPerSample:  captureBits,
	}
	var handle uintptr
	rc, _, _ := waveInOpen.Call(uintptr(unsafe.Pointer(&handle)), waveMapper,
		uintptr(unsafe.Pointer(&wfx)), callbackNull, 0, 0)
	if err := mmError(uint32(rc)); err != nil {
		return fmt.Errorf("打开录音设备失败: %w", err)
	}

	r.handle = handle
	r.pcm = make([]byte, 0, captureSampleRate*captureBlockAlign*10)
	r.bufs = make([][]byte, captureBufCount)
	r.hdrs = make([]waveHdr, captureBufCount)
	bufLen := captureBufFrames * captureBlockAlign
	for i := 0; i < captureBufCount; i++ {
		r.bufs[i] = make([]byte, bufLen)
		r.hdrs[i] = waveHdr{
			lpData:         uintptr(unsafe.Pointer(&r.bufs[i][0])),
			dwBufferLength: uint32(bufLen),
		}
		rc, _, _ := waveInPrepareHeader.Call(handle, uintptr(unsafe.Pointer(&r.hdrs[i])), uintptr(unsafe.Sizeof(r.hdrs[i])))
		if err := mmError(uint32(rc)); err != nil {
			r.releaseLocked()
			return err
		}
		rc, _, _ = waveInAddBuffer.Call(handle, uintptr(unsafe.Pointer(&r.hdrs[i])), uintptr(unsafe.Sizeof(r.hdrs[i])))
		if err := mmError(uint32(rc)); err != nil {
			r.releaseLocked()
			return err
		}
	}
	rc, _, _ = waveInStart.Call(handle)
	if err := mmError(uint32(rc)); err != nil {
		r.releaseLocked()
		return fmt.Errorf("开始录音失败: %w", err)
	}
	r.quit = make(chan struct{})
	r.done = make(chan struct{})
	r.recording = true
	go r.poll(handle)
	return nil
}

func (r *Recorder) poll(handle uintptr) {
	defer close(r.done)
	deadline := time.NewTimer(captureMaxSeconds * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(capturePoll)
	defer ticker.Stop()
	var autoStop bool
	for {
		select {
		case <-r.quit:
			return
		case <-deadline.C:
			autoStop = true
		case <-ticker.C:
		}
		r.mu.Lock()
		if !r.recording || r.handle != handle {
			r.mu.Unlock()
			return
		}
		var chunks [][]byte
		for i := range r.hdrs {
			h := &r.hdrs[i]
			if h.dwFlags&whdrDone == 0 {
				continue
			}
			n := int(h.dwBytesRecorded)
			if n > 0 && n <= len(r.bufs[i]) {
				r.pcm = append(r.pcm, r.bufs[i][:n]...)
				chunks = append(chunks, append([]byte(nil), r.bufs[i][:n]...))
				h.dwBytesRecorded = 0
			}
			if autoStop {
				continue
			}
			h.dwFlags &^= whdrDone
			rc, _, _ := waveInAddBuffer.Call(handle, uintptr(unsafe.Pointer(h)), uintptr(unsafe.Sizeof(*h)))
			if rc != mmsysErrNoErr {
				// 设备异常：停止轮询，由 Stop 统一回收。
				autoStop = true
			}
		}
		hook := r.pcmHook
		r.mu.Unlock()
		if hook != nil {
			for _, chunk := range chunks {
				hook(chunk)
			}
		}
		if autoStop {
			// 超时/设备异常自动停：异步收尾并保留音频，避免超时后白录。
			go func() { _, _ = r.stopInternal(true) }()
			return
		}
	}
}

// Stop 停止录音并返回封装好的内存 WAV；超时自动停止的结果也能取回。
func (r *Recorder) Stop() ([]byte, error) {
	return r.stopInternal(false)
}

func (r *Recorder) stopInternal(keepLast bool) ([]byte, error) {
	r.mu.Lock()
	if !r.recording {
		if len(r.lastWAV) > 0 {
			wav := r.lastWAV
			r.lastWAV = nil
			r.mu.Unlock()
			return wav, nil
		}
		r.mu.Unlock()
		return nil, ErrNotRecording
	}
	quit := r.quit
	done := r.done
	handle := r.handle
	r.mu.Unlock()

	close(quit)
	<-done

	r.mu.Lock()
	if !r.recording || r.handle != handle {
		r.mu.Unlock()
		return nil, ErrNotRecording
	}
	_, _, _ = waveInStop.Call(handle)
	_, _, _ = waveInReset.Call(handle)
	// 回收尚未被轮询取走的最后一块数据。
	var tail [][]byte
	for i := range r.hdrs {
		h := &r.hdrs[i]
		n := int(h.dwBytesRecorded)
		if n > 0 && n <= len(r.bufs[i]) {
			chunk := append([]byte(nil), r.bufs[i][:n]...)
			r.pcm = append(r.pcm, chunk...)
			tail = append(tail, chunk)
		}
		h.dwBytesRecorded = 0
	}
	hook := r.pcmHook
	r.recording = false
	wav := wrapWAV(r.pcm)
	r.pcm = nil
	r.releaseLocked()
	r.mu.Unlock()
	if hook != nil {
		for _, chunk := range tail {
			hook(chunk)
		}
	}
	if len(wav) <= 44 {
		if !keepLast {
			return nil, errors.New("未录到声音，请检查麦克风后再试")
		}
		return nil, nil
	}
	r.mu.Lock()
	if keepLast {
		r.lastWAV = wav
	} else {
		r.lastWAV = nil
	}
	r.mu.Unlock()
	return wav, nil
}

// Cancel 丢弃当前录音缓冲并释放设备。
func (r *Recorder) Cancel() error {
	r.mu.Lock()
	if !r.recording {
		r.mu.Unlock()
		return nil
	}
	r.recording = false
	r.pcmHook = nil
	r.pcm = nil
	r.lastWAV = nil
	quit := r.quit
	done := r.done
	r.mu.Unlock()
	close(quit)
	<-done
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releaseLocked()
	return nil
}

// releaseLocked 必须持 r.mu 调用；幂等释放 winmm 句柄与缓冲。
func (r *Recorder) releaseLocked() {
	if r.handle == 0 {
		return
	}
	_, _, _ = waveInReset.Call(r.handle)
	for i := range r.hdrs {
		if r.hdrs[i].dwFlags&0x00000002 != 0 { // WHDR_PREPARED
			_, _, _ = waveInUnprepareHeader.Call(r.handle, uintptr(unsafe.Pointer(&r.hdrs[i])), uintptr(unsafe.Sizeof(r.hdrs[i])))
		}
	}
	_, _, _ = waveInClose.Call(r.handle)
	r.handle = 0
	r.bufs = nil
	r.hdrs = nil
}

// wrapWAV 给 16kHz/16bit/mono PCM 套标准 RIFF/WAVE 头。
func wrapWAV(pcm []byte) []byte {
	dataSize := len(pcm)
	out := make([]byte, 44+dataSize)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+dataSize))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], waveFormatPCM)
	binary.LittleEndian.PutUint16(out[22:24], captureChannels)
	binary.LittleEndian.PutUint32(out[24:28], captureSampleRate)
	binary.LittleEndian.PutUint32(out[28:32], captureSampleRate*captureBlockAlign)
	binary.LittleEndian.PutUint16(out[32:34], captureBlockAlign)
	binary.LittleEndian.PutUint16(out[34:36], captureBits)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(dataSize))
	copy(out[44:], pcm)
	return out
}
