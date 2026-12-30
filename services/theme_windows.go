//go:build windows

package services

import (
	"quickdock/internal/platform"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

// captionColor 从与内容区同源的窗口底色算出 DWMWA_CAPTION_COLOR 需要的 COLORREF（0x00BBGGRR）。
// 必须与 WindowBackground / style.css --color-bg-primary 同源：
// 深 #0d0d0f、浅 #eef0f3。
func captionColor(isDark bool) uint32 {
	r, g, b := byte(0xee), byte(0xf0), byte(0xf3)
	if isDark {
		r, g, b = 0x0d, 0x0d, 0x0f
	}
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

// applyWindowTheme 在 Windows 下通过 w32.SetTheme 让原生标题栏跟随 App 主题：
// 内部先 DwmSetWindowAttribute(20, dark) 设沉浸式暗色属性，再 SetMenuTheme 调
// AllowDarkModeForWindow + SetWindowTheme + InvalidateRect，让非客户区（标题栏）真正生效。
//
// 材质开时**绝不设** DWMWA_CAPTION_COLOR：它只收 COLORREF（无 alpha），
// 一旦设成实色，DWM 标题栏就不再透 Mica / Acrylic，壁纸材质直接消失。
// 只在材质关时设：没有系统材质兜底，DWM 会按壁纸/系统色把标题栏染成暖棕，
// 用窗口底色覆盖后与内容区同色。必须在 SetTheme 之后设置——SetTheme 内部会重绘标题栏。
func applyWindowTheme(hwnd uintptr, isDark bool) {
	w32.SetTheme(hwnd, isDark)
	if platform.EffectiveWindowBackdrop() != platform.BackdropOff {
		return
	}
	c := captionColor(isDark)
	// SetTitleBarColour 是 w32 对 DwmSetWindowAttribute(hwnd, 35, &c, 4) 的封装。
	w32.SetTitleBarColour(hwnd, c)
}
