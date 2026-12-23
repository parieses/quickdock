//go:build !windows

package kb

// 非 Windows 平台的整页渲染占位：只靠 pdftoppm（pdf_render.go 里已先探测）。
// macOS 未来可以走 CoreGraphics（qlmanage / CoreGraphics C API），暂不做。

import "context"

func renderPDFPagesLocal(ctx context.Context, path, dir string, maxPages int) ([]string, error) {
	return nil, errRenderUnavailable
}
