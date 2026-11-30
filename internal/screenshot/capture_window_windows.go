//go:build windows

package screenshot

import (
	"errors"
	"fmt"
	"unsafe"
)

// pwRenderFullContent PrintWindow 标志（Win8.1+）：让目标窗口把自己完整重绘到
// 目标 DC，含 DirectComposition 内容（Chrome / Edge 等硬件加速窗口的合成层）。
// 不带它，PrintWindow 对这类窗口只能拿到空壳或过期帧。
const pwRenderFullContent = 0x00000002

// CaptureWindowPNG 离屏抓取指定窗口，即使窗口被其他窗口部分遮挡也能截到完整内容。
//
// 主路径 PrintWindow(PW_RENDERFULLCONTENT)：窗口自己把自己画进内存 DC，不受遮挡
// 影响；失败（个别 GPU 加速窗口会返回失败或截出黑屏）时兜底 GetWindowRect +
// captureRect 抓屏幕对应区域——兜底结果与普通截屏一致，受遮挡影响。
// 调用方（computer use 工具链）不需要区分走了哪条路：两者返回的 CaptureMeta
// 都以窗口矩形为坐标基准。
func CaptureWindowPNG(hwnd uintptr, maxW int) ([]byte, CaptureMeta, error) {
	if hwnd == 0 {
		return nil, CaptureMeta{}, errors.New("screenshot: 窗口句柄为空")
	}
	var rc rectStruct
	if r, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return nil, CaptureMeta{}, fmt.Errorf("screenshot: GetWindowRect 失败")
	}
	r := Rect{X: int(rc.Left), Y: int(rc.Top), W: int(rc.Right - rc.Left), H: int(rc.Bottom - rc.Top)}
	if r.Empty() {
		return nil, CaptureMeta{}, fmt.Errorf("screenshot: 窗口尺寸无效 %dx%d", r.W, r.H)
	}

	bmp, err := printWindowBitmap(hwnd, r)
	if err != nil {
		fb, ferr := captureRect(r)
		if ferr != nil {
			return nil, CaptureMeta{}, fmt.Errorf("screenshot: PrintWindow 失败(%v)，抓屏兜底也失败(%v)", err, ferr)
		}
		bmp = fb
	}
	defer bmp.Close()

	pngBytes, iw, ih, err := encodeScaledPNG(bmp, maxW)
	if err != nil {
		return nil, CaptureMeta{}, err
	}
	return pngBytes, CaptureMeta{Rect: r, W: r.W, H: r.H, ImgW: iw, ImgH: ih}, nil
}

// printWindowBitmap 用 PrintWindow 把窗口渲染进内存位图并读回像素。
// 返回的 Bitmap 的 Pix 在 Go 堆上（GetDIBits 拷贝），无需 Close 也安全，
// 但调用方统一 defer Close（对 release==nil 的位图是空操作）。
func printWindowBitmap(hwnd uintptr, r Rect) (*Bitmap, error) {
	hScreenDC, _, _ := procGetDC.Call(0)
	if hScreenDC == 0 {
		return nil, fmt.Errorf("screenshot: GetDC(桌面) 失败")
	}
	defer procReleaseDC.Call(0, hScreenDC)

	hMemDC, _, _ := procCreateCompatibleDC.Call(hScreenDC)
	if hMemDC == 0 {
		return nil, fmt.Errorf("screenshot: CreateCompatibleDC 失败")
	}
	hBmp, _, _ := procCreateCompatibleBitmap.Call(hScreenDC, uintptr(r.W), uintptr(r.H))
	if hBmp == 0 {
		procDeleteDC.Call(hMemDC)
		return nil, fmt.Errorf("screenshot: CreateCompatibleBitmap 失败")
	}

	oldBmp, _, _ := procSelectObject.Call(hMemDC, hBmp)
	ok, _, _ := procPrintWindow.Call(hwnd, hMemDC, pwRenderFullContent)
	// GetDIBits 要求位图不在任何 DC 里选中，先解绑再读像素。
	procSelectObject.Call(hMemDC, oldBmp)
	if ok == 0 {
		procDeleteObject.Call(hBmp)
		procDeleteDC.Call(hMemDC)
		return nil, fmt.Errorf("screenshot: PrintWindow 失败")
	}

	// 负 height 读出 top-down 行序，与 Bitmap.Pix 的约定一致。
	bi := bitmapInfo{
		Header: bitmapInfoHeader{
			Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			Width:       int32(r.W),
			Height:      -int32(r.H),
			Planes:      1,
			BitCount:    32,
			Compression: biRGB,
		},
	}
	pix := make([]byte, r.W*r.H*4)
	ret, _, _ := procGetDIBits.Call(
		hMemDC, hBmp, 0, uintptr(r.H),
		uintptr(unsafe.Pointer(&pix[0])),
		uintptr(unsafe.Pointer(&bi)), 0, // DIB_RGB_COLORS
	)
	procDeleteObject.Call(hBmp)
	procDeleteDC.Call(hMemDC)
	if ret == 0 {
		return nil, fmt.Errorf("screenshot: GetDIBits 失败")
	}

	// PrintWindow 出来的位图 alpha 不可靠，与抓屏同策略强制不透明。
	b := &Bitmap{W: r.W, H: r.H, Pix: pix}
	b.ensureOpaque()
	return b, nil
}
