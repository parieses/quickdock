//go:build !windows

package screenshot

// SelectScroll 在 darwin / linux 上未实现（滚动长截图只在 Windows 落地）。
func SelectScroll(_ *Overlay) (Result, error) { return Result{}, ErrUnsupported }
