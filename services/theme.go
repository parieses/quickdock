package services

import (
	"reflect"

	"quickdock/internal/platform"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// windowHWND 通过反射从 *application.WebviewWindow 取出底层 Win32 窗口句柄。
// Wails3 未公开 HWND 取值器，impl 是 webviewWindowImpl 接口，运行期具体类型为
// *windowsWebviewWindow（含 hwnd w32.HWND）。取不到时返回 0（调用方应忽略）。
func windowHWND(win *application.WebviewWindow) uintptr {
	if win == nil {
		return 0
	}
	v := reflect.ValueOf(win).Elem()
	implF := v.FieldByName("impl")
	if !implF.IsValid() || implF.IsNil() {
		return 0
	}
	implV := implF.Elem() // 解引用接口，得到具体值（*windowsWebviewWindow 指针）
	if !implV.IsValid() {
		return 0
	}
	// 具体类型是 *windowsWebviewWindow（指针），需再解引用一层拿到结构体
	if implV.Kind() == reflect.Ptr {
		implV = implV.Elem()
	}
	if !implV.IsValid() {
		return 0
	}
	hwndF := implV.FieldByName("hwnd")
	if !hwndF.IsValid() || (hwndF.Kind() != reflect.Uint && hwndF.Kind() != reflect.Uintptr) {
		return 0
	}
	return uintptr(hwndF.Uint())
}

// WindowBackground 返回与 App 主题匹配的原生窗口底色，避免黑底露出。
// 必须与 style.css 的 --color-bg-primary 以及 index.html / plugin.html 的首屏底色同源：
// 深 #0c0e13 (12,14,19)、浅 #eef0f3 (238,240,243)。改任一处都要同步另两处。
func WindowBackground(isDark bool) application.RGBA {
	if isDark {
		return application.RGBA{Red: 12, Green: 14, Blue: 19, Alpha: 255}
	}
	return application.RGBA{Red: 238, Green: 240, Blue: 243, Alpha: 255}
}

// ApplyTheme 将 App 主题应用到所有原生窗口：
//   - 主窗口（Frameless:false，系统原生标题栏）：通过 DWM 沉浸式暗色模式让标题栏
//     跟随 App 主题（浅色下不再发黑）。
//   - 插件窗口（Frameless:true）：原生标题栏不存在，只需让窗口底色跟随主题，
//     消除内容未填满时露出的黑底；同时记录到 PluginWindowMgr 供后续新建窗口沿用。
//
// 由前端 App.vue 在挂载与切换主题时调用。
func (a *AppService) ApplyTheme(isDark bool) *ApiResult {
	// 主窗口：原生标题栏 + WebView2 底色
	if a.MainWindow != nil {
		if hwnd := windowHWND(a.MainWindow); hwnd != 0 {
			// Windows 下通过 DWM 沉浸式暗色让原生标题栏跟随 App 主题；
			// 非 Windows（mac/Linux）由 applyWindowTheme 空实现，仅依赖 SetBackgroundColour。
			// 经验：在本机（Windows 系统主题=浅色）下，这是唯一能让标题栏跟随 App 主题
			// 生效的写法——切换后略有延迟，但稳定可变。单独调 DwmSetWindowAttribute 或
			// 额外加 SetWindowPos/RedrawWindow 强制重绘反而会让标题栏「切了不变」，已验证。
			applyWindowTheme(hwnd, isDark)
		}
		colour := WindowBackground(isDark)
		// 半透明材质生效时把 Alpha 归零。Wails 在 BackgroundTypeTranslucent 下
		// 本来就会忽略入参、强制给 WebView2 设 (0,0,0,0)，这里显式写 0 是为了
		// 「实色」不再从宿主侧传进去 —— 免得以后改框架或加自定义底色时误盖住材质。
		// Solid（Win10 / 未启用材质）下保持 255，行为不变。
		if platform.EffectiveWindowBackdrop() != platform.BackdropOff {
			colour.Alpha = 0
		}
		a.MainWindow.SetBackgroundColour(colour)
	}

	// 插件窗口：底色跟随主题（原生标题栏由 PluginPage 自定义、已随宿主主题）
	if a.PluginWindowMgr != nil {
		a.PluginWindowMgr.SetDarkMode(isDark)
	}

	// 独立浮窗：底色跟随主题，同时记录当前档位供之后懒创建的浮窗取用。
	if a.ApplyFloatingThemeFn != nil {
		a.ApplyFloatingThemeFn(isDark)
	}

	return Ok(nil)
}
