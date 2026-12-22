//go:build !windows

package platform

import "image"

// GetClipboardImage 在 darwin / linux 上尚未实现（截图能力同样只在 Windows 落地）。
func GetClipboardImage() (image.Image, error) { return nil, nil }
