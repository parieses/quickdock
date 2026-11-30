//go:build windows

package screenshot

import (
	"bytes"
	"fmt"
	"image"
	"image/png"

	xdraw "golang.org/x/image/draw"
)

// CaptureScreen 抓取虚拟桌面上的指定区域并编码为 PNG。
// r 为空时抓整个虚拟桌面（多显示器包围盒，见 VirtualDesktopBounds）。
// maxW>0 且原图更宽时按宽度等比缩放——只影响返回的图片与 ImgW/ImgH，
// 落盘原图由调用方决定（本函数不写盘）。
func CaptureScreen(r Rect, maxW int) ([]byte, CaptureMeta, error) {
	if r.Empty() {
		r = VirtualDesktopBounds()
	}
	bmp, err := captureRect(r)
	if err != nil {
		return nil, CaptureMeta{}, err
	}
	defer bmp.Close()
	pngBytes, iw, ih, err := encodeScaledPNG(bmp, maxW)
	if err != nil {
		return nil, CaptureMeta{}, err
	}
	return pngBytes, CaptureMeta{Rect: r, W: r.W, H: r.H, ImgW: iw, ImgH: ih}, nil
}

// encodeScaledPNG 把 BGRA 位图编码为 PNG；maxW>0 且位图更宽时先按宽度等比缩放。
// 返回缩放后的尺寸（未缩放时与位图一致）。
//
// 缩放用 x/image/draw 的 BiLinear：对截图这种「缩小到 1280 宽」的场景，
// BiLinear 与 CatmullRom 的观感差异肉眼难辨，但速度快一倍以上。
func encodeScaledPNG(b *Bitmap, maxW int) ([]byte, int, int, error) {
	if b.Empty() {
		return nil, 0, 0, fmt.Errorf("screenshot: 位图为空")
	}
	// GDI 抓出的 alpha 不可靠（多为 0），先强制不透明再编码，
	// 否则 alpha=0 会被 PNG 编码成全透明图。
	b.ensureOpaque()
	src := b.ToNRGBA()

	iw, ih := b.W, b.H
	if maxW > 0 && b.W > maxW {
		iw = maxW
		ih = b.H * maxW / b.W
		if ih < 1 {
			ih = 1
		}
		dst := image.NewNRGBA(image.Rect(0, 0, iw, ih))
		xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
		src = dst
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		return nil, 0, 0, fmt.Errorf("screenshot: PNG 编码失败: %w", err)
	}
	return buf.Bytes(), iw, ih, nil
}
