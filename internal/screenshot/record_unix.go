//go:build !windows

package screenshot

// 录屏 GIF 的非 Windows 占位：darwin / linux 尚未实现截图链路，
// 与其他 Select* 入口同规格直接返回不支持。

// SelectRecord 录屏 GIF（Ctrl+R）入口，非 Windows 平台不支持。
func SelectRecord(o *Overlay) (Result, error) {
	return Result{}, ErrUnsupported
}

// RecordingActive 非 Windows 平台恒 false。
func RecordingActive() bool { return false }

// StopRecording 非 Windows 平台空操作。
func StopRecording() {}
