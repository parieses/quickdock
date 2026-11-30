//go:build !windows

package screenshot

// CaptureWindowPNG 非 Windows 占位：窗口离屏抓取只在 Windows 落地。
func CaptureWindowPNG(hwnd uintptr, maxW int) ([]byte, CaptureMeta, error) {
	return nil, CaptureMeta{}, ErrUnsupported
}
