//go:build !windows

package screenshot

// SelectQuickSave 在 darwin / linux 上尚未实现（截图能力只在 Windows 落地）。
func SelectQuickSave(_ *Overlay) (Result, error) { return Result{}, ErrUnsupported }
