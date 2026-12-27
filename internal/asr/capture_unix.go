//go:build !windows

package asr

import "errors"

// ErrUnsupportedCapture 非 Windows 平台没有 waveIn 录音实现。
var errUnsupportedCapture = errors.New("语音录音目前仅支持 Windows")

// Recorder 非 Windows 平台空实现，保持门面一致。
type Recorder struct{}

var DefaultRecorder = &Recorder{}

func CaptureSupported() bool          { return false }
func MaxRecordSeconds() int           { return 0 }
func (r *Recorder) IsRecording() bool { return false }
func (r *Recorder) Start() error      { return errUnsupportedCapture }
func (r *Recorder) Stop() ([]byte, error) {
	return nil, errUnsupportedCapture
}
func (r *Recorder) SetPCMHook(func([]byte)) {}
func (r *Recorder) Cancel() error           { return nil }
