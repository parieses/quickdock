//go:build windows

package platform

import (
	"bytes"
	"image"
	"image/png"
	"syscall"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

// GetClipboardImage 读取系统剪贴板里的图片，按 PNG → CF_DIBV5 → CF_DIB 的顺序探测。
//
// 它是「主动读取」（截图贴图、AI 取图这类用户触发的动作），与后台剪贴板监听走同一套
// WithClipboardRead 保护：进入临界区前先探测 owner 是否响应，避免卡在延迟渲染的
// GetClipboardData 上、把整个系统的剪贴板一起锁死。
//
// 剪贴板里没有图片时返回 (nil, nil)——调用方据此走「无图片」分支而不是报错。
func GetClipboardImage() (image.Image, error) {
	var data []byte
	var isPNG bool

	ok := WithClipboardRead(0, func() {
		// PNG 是注册格式（截图工具常写它，带 alpha 更准）。
		if fmtID := registeredPNGFormat(); fmtID != 0 {
			if h := w32.GetClipboardData(fmtID); h != 0 {
				if b := clipboardGlobalBytes(h, 50<<20); isPNGHeader(b) {
					data, isPNG = b, true
					return
				}
			}
		}
		// 17=CF_DIBV5, 8=CF_DIB
		for _, id := range []uint{17, 8} {
			if h := w32.GetClipboardData(id); h != 0 {
				if b := clipboardGlobalBytes(h, 50<<20); len(b) > 0 {
					data = b
					return
				}
			}
		}
	})
	if !ok || len(data) == 0 {
		return nil, nil
	}

	if isPNG {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return img, nil
	}
	return DibToImage(data)
}

var (
	procRegisterClipboardFormatW = modUser32.NewProc("RegisterClipboardFormatW")
	pngClipboardFormat           uint32
)

// registeredPNGFormat 注册（或取回）"PNG" 剪贴板格式，0 表示系统不支持。
func registeredPNGFormat() uint {
	if pngClipboardFormat != 0 {
		return uint(pngClipboardFormat)
	}
	name, err := syscall.UTF16PtrFromString("PNG")
	if err != nil {
		return 0
	}
	f, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(name)))
	pngClipboardFormat = uint32(f)
	return uint(f)
}

// clipboardGlobalBytes 锁定全局内存句柄并复制出内容，超过 maxBytes 视为异常返回 nil。
func clipboardGlobalBytes(h w32.HANDLE, maxBytes int) []byte {
	if h == 0 {
		return nil
	}
	ptr := w32.GlobalLock(h)
	if ptr == nil {
		return nil
	}
	defer w32.GlobalUnlock(h)
	size := int(globalSize(uintptr(h)))
	if size <= 0 || size > maxBytes {
		return nil
	}
	return append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(ptr)), size)...)
}

func isPNGHeader(b []byte) bool {
	return len(b) >= 8 && b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G'
}
