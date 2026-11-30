//go:build !windows

package screenshot

// CaptureScreen 非 Windows 占位：抓屏能力只在 Windows 落地（与仓库发布链路一致）。
func CaptureScreen(r Rect, maxW int) ([]byte, CaptureMeta, error) {
	return nil, CaptureMeta{}, ErrUnsupported
}
