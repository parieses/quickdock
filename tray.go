package main

// 托盘 / 全局热键 / 窗口显隐调度。
//
// 本文件全部基于 Wails v3 框架 API 实现（app.SystemTray / app.GlobalShortcut），
// 不含任何 Win32 调用，可跨平台编译：
//   - 托盘：SystemTray.SetIcon/SetMenu/OnClick，右键默认弹出菜单（框架 smart default）
//   - 全局热键：GlobalShortcut.Register，支持 Win/macOS/Linux(X11+Wayland portal)
//   - 剪贴板监听：平台相关，拆分至 clipboard_listener_windows.go（Win32 消息窗口）
//     与 clipboard_listener_unix.go（darwin / linux no-op 占位）

import (
	_ "embed"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	envengine "quickdock/internal/env"
	"quickdock/internal/lock"
	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/internal/screenshot"
	"quickdock/internal/sysutil"
	"quickdock/internal/winmgr"
	"quickdock/services"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// 热键修饰位与虚拟键码常量（与 DB 中 "modifiers,vk" 存储格式兼容）
const (
	MOD_ALT     = 0x0001
	MOD_CONTROL = 0x0002
	MOD_SHIFT   = 0x0004
	VK_SPACE    = 0x20
	VK_OEM_3    = 0xC0
)

// ctrlBackquote 反引号字符：Go 源码中反引号是 raw string 定界符，只能拼接生成。
const ctrlBackquote = "`"

// CTRL_BACKQUOTE 剪贴板热键回退加速器（Ctrl+`）
const CTRL_BACKQUOTE = "Ctrl+" + ctrlBackquote

// SSH_ACCEL SSH 终端全局热键的默认值（Ctrl+Alt+S），可在「设置 → 快捷键」里改。
//
// 设置键 ssh_hotkey 存 "modifiers,vk"；本常量只在 DB 无配置时作为默认、
// 以及注册失败回退时的兜底使用——真实生效的键以 getSshAccel() 为准。
const SSH_ACCEL = "Ctrl+Alt+S"

// EDITOR_ACCEL 编辑器窗口全局热键的默认值（Ctrl+Alt+E，E=Editor）。
//
// 与 ssh_hotkey 同族：设置键 editor_hotkey 存 "modifiers,vk"，
// 本常量只在 DB 无配置时作为默认、以及注册失败回退时的兜底——
// 真实生效的键以 getEditorAccel() 为准。
const EDITOR_ACCEL = "Ctrl+Alt+E"

//go:embed build/tray.ico
var trayIcoEmbed []byte

// ICO 文件结构常量（见 ICONDIR / ICONDIRENTRY 规范）。
const (
	icondirSize      = 6  // ICONDIR: reserved(2) + type(2) + count(2)
	icondirEntrySize = 16 // ICONDIRENTRY
)

// trayIconData 从内嵌 ICO 中抽出最适合作托盘小图标的一帧的资源载荷（PNG/DIB）。
//
// 框架 w32.CreateSmallHIconFromImage 会把传入的整份 .ico（含 ICONDIR 头）
// 直接交给 Windows CreateIconFromResourceEx，而该 API 期望的是"去掉 ICONDIR 头的
// 帧内资源数据"；整份文件传入会创建失败，并留下误导性的
// "The operation completed successfully."（ERROR_SUCCESS 残留）警告。
// 此函数先按面积最小抽出一帧，再交给框架转换——与旧版手工 loadIconFromEmbed 等价，
// 但保持本文件纯净（零 Win32 调用，跨平台可编译）。解析失败时回退原字节。
func trayIconData() []byte {
	data := trayIcoEmbed
	if len(data) < icondirSize {
		return data
	}
	count := int(data[4]) | int(data[5])<<8
	// 目录必须容纳 count 个 16 字节条目，否则视为损坏、回退原字节。
	// （此前只校验 6+16 这个「头 + 单条目」下限，声称的条目多于实际时靠循环内
	//   break 兜底；这里一次性校验完整目录，语义更明确。）
	if count == 0 || len(data) < icondirSize+count*icondirEntrySize {
		return data
	}
	// 选面积最小的一帧（托盘小图标，缩放损耗最小；同面积取首个）
	best, bestArea := 0, 1<<30
	for i := 0; i < count; i++ {
		off := icondirSize + i*icondirEntrySize
		// 目录已整体校验，理论不会越界；保留判断以防 int 溢出等异常。
		if off+icondirEntrySize > len(data) {
			break
		}
		w, h := int(data[off]), int(data[off+1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		if a := w * h; a < bestArea {
			bestArea = a
			best = i
		}
	}
	eOff := icondirSize + best*icondirEntrySize
	imgOff := int(data[eOff+12]) | int(data[eOff+13])<<8 | int(data[eOff+14])<<16 | int(data[eOff+15])<<24
	imgSize := int(data[eOff+8]) | int(data[eOff+9])<<8 | int(data[eOff+10])<<16 | int(data[eOff+11])<<24
	if imgSize == 0 || imgOff+imgSize > len(data) {
		return data
	}
	return data[imgOff : imgOff+imgSize]
}

// 全局状态
var (
	hotkeyApp     *application.App
	hotkeyAppLock sync.Mutex

	// trayQuitRequested 标记「真退出」：托盘菜单退出时置位，
	// 主窗口 WindowClosing 钩子据此放行关闭（否则隐藏到托盘）。
	trayQuitRequested atomic.Bool

	mainWin     *application.WebviewWindow
	mainWinLock sync.Mutex

	clipboardWin *application.WebviewWindow

	// appSvc 全局服务引用（热键/托盘回调使用）
	appSvc atomic.Pointer[services.AppService]

	// 当前注册的 GlobalShortcut 加速器（供 Suspend/Resume/Reregister 使用）
	currentAppAccel         string
	currentClipAccel        string
	currentPaletteAccel     string
	currentShotAccel        string
	currentSshAccel         string
	currentEditorAccel      string
	currentLockAccel        string
	currentRecordGifAccel   string
	currentRecordMp4Accel   string
	currentWinmgrAccels     []string
	currentWinmgrFloatAccel string
	accelMu                 sync.Mutex

	noteWin     *application.WebviewWindow
	noteWinLock sync.Mutex

	paletteWin     *application.WebviewWindow
	paletteWinLock sync.Mutex

	// trayInstance 托盘实例引用，供切换服务后重建菜单（SetMenu 在运行时会实时更新 impl）。
	trayInstance *application.SystemTray
)

// uiLang 返回当前界面语言（"zh" / "en"）。
//
// 窗口标题、托盘菜单、锁屏通知都是 Go 侧生成的文案，而语言偏好存在
// app_state 的 locale 键（前端设置页 SetValue 写入）。切语言时前端只广播事件、
// 不会重启进程，所以这里每次现读一次，不缓存 —— 让下一次重建菜单 / 建窗
// 就能拿到新语言。DB 未就绪或读取失败一律回落中文（默认语言）。
func uiLang() string {
	svc := appSvc.Load()
	if svc == nil || svc.DB == nil {
		return "zh"
	}
	v, err := svc.DB.GetSetting("locale")
	if err != nil {
		return "zh"
	}
	if strings.HasPrefix(v, "en") {
		return "en"
	}
	return "zh"
}

// uiText 按当前语言取一组文案：[0] 中文 [1] 英文。
// 刻意用内联表而不是 i18n 框架：这里只有托盘/标题几十条固定串，
// 且不能反向 import 前端字典。
func uiText(zh, en string) string {
	if uiLang() == "en" {
		return en
	}
	return zh
}

func SetHotkeyApp(app *application.App) {
	hotkeyAppLock.Lock()
	defer hotkeyAppLock.Unlock()
	hotkeyApp = app
}

func getHotkeyApp() *application.App {
	hotkeyAppLock.Lock()
	defer hotkeyAppLock.Unlock()
	return hotkeyApp
}

func SetMainWindow(win *application.WebviewWindow) {
	mainWinLock.Lock()
	defer mainWinLock.Unlock()
	mainWin = win
}

func GetMainWindow() *application.WebviewWindow {
	mainWinLock.Lock()
	defer mainWinLock.Unlock()
	return mainWin
}

// showMainWindow 显示主窗口：若处于最小化状态则先恢复，并定位到鼠标所在屏幕。
func showMainWindow(win *application.WebviewWindow) {
	logger.I("[tray] showMainWindow 触发（来源可能是热键/托盘/二次启动）")
	if win.IsMinimised() {
		win.Restore()
	}
	platform.SetWindowToCursorScreen(win, appWidth, appHeight)
	win.Show()
	windowFlags.Main.Store(true)
}

// hideMainWindow 隐藏主窗口并同步状态标志。
func hideMainWindow(win *application.WebviewWindow) {
	win.Hide()
	windowFlags.Main.Store(false)
	windowFlags.Clipboard.Store(false)
}

// ===== 锁定期间的热键拦截 =====
//
// 锁定态下浮窗**不打开、也不渲染密码框**。这样做是为了避开「每个窗口都要有一份
// 解锁界面」的一致性难题：剪贴板 480×540、命令面板、笔记、SSH、窗口排版各有各的
// 尺寸和紧凑样式，锁层得逐个适配；更麻烦的是浮窗底下的面板都挂着 document 级
// 键盘监听，密码框里的按键会漏下去（回车被当成「复制并关闭」、被发给 SSH 远端）。
// 改成「热键一律不弹浮窗，只唤出主窗口」，密码输入就只剩主窗口一处。
//
// 拦截范围：剪贴板 Ctrl+` / 命令面板 Ctrl+K / SSH Ctrl+Alt+S / 编辑器 Ctrl+Alt+E。
// **窗口排版 Ctrl+Alt+W 放行**，截图 F1 与贴边 Ctrl+Alt+方向键同样放行——三者都只
// 操作别的应用的窗口或屏幕像素，不读 QuickDock 的任何用户数据。
//
// 不做成「静默无效」：按了热键没有任何反应，第一反应是程序卡死了。唤出主窗口是
// 最直接的提示，再补一条桌面气泡（5 秒节流，连按几次不会刷屏），以防主窗口开在
// 另一块显示器上、或者被别的窗口挡住时用户找不到。
var lastLockHotkeyNotice atomic.Int64

// lockBlocksHotkey 在锁定期间统一拦截浮窗类热键，返回 true 表示调用方应直接 return。
func lockBlocksHotkey() bool {
	if !lock.IsLocked() {
		return false
	}
	if win := GetMainWindow(); win != nil {
		if windowFlags.Main.Load() || win.IsVisible() {
			// 已经在屏幕上就只前置，别把窗口从别的显示器拽到鼠标这边
			win.Focus()
		} else {
			showMainWindow(win)
		}
	}
	notifyLockedOnce()
	return true
}

// notifyLockedOnce 提醒用户去主窗口解锁（5 秒内只发一次）。
func notifyLockedOnce() {
	now := time.Now().Unix()
	prev := lastLockHotkeyNotice.Load()
	if now-prev < 5 || !lastLockHotkeyNotice.CompareAndSwap(prev, now) {
		return
	}
	if svc := appSvc.Load(); svc != nil {
		svc.NotifyDesktop("qd-locked-hotkey",
			uiText("快启坞已锁定", "QuickDock is locked"),
			uiText("请前往主窗口输入密码解锁", "Open the main window and enter your password to unlock"))
	}
}

// toggleMainWindow 切换主窗口显隐，供热键/托盘回调统一调用。
func toggleMainWindow() {
	win := GetMainWindow()
	if win == nil {
		return
	}
	if windowFlags.Main.Load() {
		hideMainWindow(win)
	} else {
		showMainWindow(win)
	}
}

// StartHotkeyListener 启动托盘、全局热键与剪贴板监听（由 services.ServiceStartup 回调）。
//
// 托盘与热键均为框架跨平台实现，不再限制 GOOS；
// 剪贴板监听依赖平台消息机制，见 internal/platform/clipboard_listener_*.go。
func StartHotkeyListener(app *application.App, svc *services.AppService) {
	SetHotkeyApp(app)
	appSvc.Store(svc)

	createSystemTray(app)
	// 锁状态变化要按锁定/解锁切换菜单项（services 不能反向 import main，故注入）。
	// 必须放在 createSystemTray 之后：rebuildTrayMenu 依赖 trayInstance 就位。
	svc.RebuildTrayFn = rebuildTrayMenu
	// 锁定触发时要收起所有浮窗（services 同样不能 import main）。
	svc.HideFloatingWindowsFn = hideAllFloatingWindows
	registerAllHotkeys(app)

	// 跟随前端语言切换：设置页改语言后持久化 locale 并广播 quickdock:locale-changed
	// （SettingsModal.setLocale），Go 侧文案（托盘菜单、窗口标题）据此即时换语言。
	// 托盘菜单整体重建（buildTrayMenu 里的文案按 uiLang() 现读现取），
	// 已创建窗口的标题由 refreshLocalizedTitles 刷新。
	// rebuildTrayMenu 可在任意 goroutine 调用（SetMenu 内部 InvokeSync 回主线程），
	// 与服务启停后的重建走同一条路径。
	app.Event.On("quickdock:locale-changed", func(*application.CustomEvent) {
		rebuildTrayMenu()
		refreshLocalizedTitles()
	})

	// 回调在 Win32 消息线程上触发，OnClipboardChange 内部的入库逻辑自行异步。
	platform.StartClipboardListener(func() {
		if svc := appSvc.Load(); svc != nil {
			svc.OnClipboardChange()
		}
	})
}

// createSystemTray 用框架 SystemTray 创建托盘图标与菜单。
// 左键显示主窗口；右键未设置回调时框架自动弹出菜单（applySmartDefaults）。
func createSystemTray(app *application.App) {
	menuAt := time.Now()
	menu := buildTrayMenu(app)
	menuCost := time.Since(menuAt)

	// SetIcon / SetMenu / Show 三个方法在框架内部都走 InvokeSync（见 wails v3
	// systemtray.go）：impl 已就绪时会把调用投递到主线程并 wg.Wait()。而本函数是在
	// ServiceStartup 里被调用的，主线程此刻正串行跑启动序列、还没轮到 Run 窗口，
	// 一旦 impl 非 nil 这些调用就只能干等——现场日志里 02.2s→04.1s 那段没有任何
	// 打点的空档，位置正好在这里。所以把构建与「建+配+显示」分开计时，
	// 下次启动能直接看出这段到底占了多少，再决定要不要挪到后台。
	trayAt := time.Now()
	tray := app.SystemTray.New()
	// SetIcon 接收一帧资源数据（见 trayIconData）：框架 CreateSmallHIconFromImage
	// 会按 SM_CXSMICON 缩放到托盘标准尺寸。注意不能传整份 .ico 文件，否则框架会
	// 把含 ICONDIR 头的整包交给 CreateIconFromResourceEx 而创建失败（误导性 WARN）。
	tray.SetIcon(trayIconData())
	tray.SetTooltip("快启坞 QuickDock")
	tray.SetMenu(menu)
	trayCost := time.Since(trayAt)

	trayInstance = tray
	tray.OnClick(func() {
		if win := GetMainWindow(); win != nil {
			showMainWindow(win)
		}
	})

	showAt := time.Now()
	tray.Show()
	logger.I("QuickDock: 系统托盘已创建 (Wails SystemTray) 构建菜单=%v 创建配置=%v 显示=%v",
		menuCost.Round(time.Millisecond), trayCost.Round(time.Millisecond), time.Since(showAt).Round(time.Millisecond))
}

// buildTrayMenu 构建托盘右键菜单（框架 smart default 已处理右键弹出）。
// 每次重建都实时反映服务运行状态，托盘切换启停后会调用 rebuildTrayMenu 刷新。
// 锁定态与解锁态是两套菜单：锁定时「服务启停 / 打开设置 / 重启」都能绕过锁层
// 改动应用状态，必须整体隐藏，只留下「解锁」（唤出锁层）与退出。
func buildTrayMenu(app *application.App) *application.Menu {
	menu := app.Menu.New()

	if lock.IsLocked() {
		menu.Add(uiText("解锁", "Unlock")).OnClick(func(*application.Context) {
			if win := GetMainWindow(); win != nil {
				showMainWindow(win) // 主窗口里是锁层，密码在那边输
			}
		})
		menu.AddSeparator()
		menu.Add(uiText("退出", "Quit")).OnClick(func(*application.Context) {
			requestQuit()
		})
		return menu
	}

	menu.Add(uiText("显示窗口", "Show Window")).OnClick(func(*application.Context) {
		if win := GetMainWindow(); win != nil {
			showMainWindow(win)
		}
	})
	menu.Add(uiText("隐藏窗口", "Hide Window")).OnClick(func(*application.Context) {
		if win := GetMainWindow(); win != nil {
			hideMainWindow(win)
		}
	})
	menu.Add(uiText("打开设置", "Open Settings")).OnClick(func(*application.Context) {
		if win := GetMainWindow(); win != nil {
			showMainWindow(win)
			if a := getHotkeyApp(); a != nil {
				a.Event.Emit("app:open-settings")
			}
		}
	})
	// 未设密码时点「锁定」会失败（LockNow 返回未设密码），这里直接不显示，
	// 避免用户点了一个永远报错的菜单项。
	if svc := appSvc.Load(); svc != nil && lock.HasPassword() {
		menu.Add(uiText("锁定", "Lock")).OnClick(func(*application.Context) {
			svc.LockNow()
		})
	}
	menu.Add(uiText("重启", "Restart")).OnClick(func(*application.Context) {
		restartApp()
	})

	// 服务快速启停子菜单：列出本机已装且支持服务管理的运行时，勾选=正在运行，
	// 点击即切换启停（无需打开主窗口）。
	svcSub := menu.AddSubmenu(uiText("服务", "Services"))
	populateServiceSubmenu(svcSub)

	menu.AddSeparator()

	// 开机自启动：勾选态在托盘菜单创建时读一次，用户在设置页改动后这里会陈旧，
	// 所以点击时一律以系统真实状态取反，执行完再把显示纠正过来。
	autoStartItem := menu.AddCheckbox(uiText("开机自启动", "Launch at Startup"), autoStartEnabled())
	autoStartItem.OnClick(func(*application.Context) {
		svc := appSvc.Load()
		if svc == nil {
			return
		}
		want := !autoStartEnabled()
		if r := svc.SetAutoStart(want); r == nil || r.Code != 0 {
			msg := "unknown error"
			if r != nil {
				msg = r.Msg
			}
			logger.W("[tray] 开机自启动设置失败: %s", msg)
			autoStartItem.SetChecked(autoStartEnabled()) // 回读真实状态，避免显示与实际不符
			return
		}
		autoStartItem.SetChecked(want)
		logger.I("[tray] 开机自启动已%s", map[bool]string{true: "开启", false: "关闭"}[want])
	})

	menu.AddSeparator()
	menu.Add(uiText("退出", "Quit")).OnClick(func(*application.Context) {
		requestQuit()
	})

	return menu
}

// populateServiceSubmenu 向「服务」子菜单填充「已装且支持服务管理」的运行时，
// 每项以勾选态 + ●/○ 显示运行状况，点击切换启停。
func populateServiceSubmenu(sub *application.Menu) {
	svc := appSvc.Load()
	if svc == nil || svc.Env == nil {
		sub.Add(uiText("(环境未就绪)", "(Environment not ready)"))
		return
	}
	list := svc.Env.List()
	var n int
	for _, ri := range list {
		if !ri.HasService || len(ri.Installed) == 0 {
			continue
		}
		rt := envengine.Runtime(ri.ID)
		running := len(serviceRunningVersions(rt)) > 0
		label := ri.Name
		if running {
			label = "● " + ri.Name
		}
		item := sub.AddCheckbox(label, running)
		item.OnClick(func(*application.Context) {
			toggleService(rt)
			rebuildTrayMenu()
		})
		n++
	}
	if n == 0 {
		sub.Add(uiText("(无可用服务)", "(No available services)"))
	}
}

// serviceRunningVersions 返回该运行时当前正在运行的已装版本列表（用于托盘状态展示与停止）。
func serviceRunningVersions(rt envengine.Runtime) []string {
	svc := appSvc.Load()
	if svc == nil || svc.Env == nil {
		return nil
	}
	installs, err := svc.Env.InstalledVersions(rt)
	if err != nil || len(installs) == 0 {
		return nil
	}
	var running []string
	for _, ins := range installs {
		if st, err := svc.Env.Status(rt, ins.Version); err == nil && st.Running {
			running = append(running, ins.Version)
		}
	}
	return running
}

// pickServiceVersion 选择用于启动的版本：激活版本优先，否则首个已装版本。
func pickServiceVersion(rt envengine.Runtime) string {
	svc := appSvc.Load()
	if svc == nil || svc.Env == nil {
		return ""
	}
	installs, err := svc.Env.InstalledVersions(rt)
	if err != nil || len(installs) == 0 {
		return ""
	}
	for _, ins := range installs {
		if ins.Active {
			return ins.Version
		}
	}
	return installs[0].Version
}

// toggleService 切换单个运行时的服务启停：有运行中的版本则全部停止，
// 否则以「激活版本优先、否则首个已装版本」启动。结果经日志、托盘菜单刷新与主窗口事件回显。
func toggleService(rt envengine.Runtime) {
	svc := appSvc.Load()
	if svc == nil || svc.Env == nil {
		return
	}
	if running := serviceRunningVersions(rt); len(running) > 0 {
		for _, v := range running {
			if err := svc.Env.Stop(rt, v); err != nil {
				logger.W("[tray] 停止 %s@%s 失败: %v", rt, v, err)
			} else {
				logger.I("[tray] 已停止 %s@%s", rt, v)
			}
		}
	} else {
		v := pickServiceVersion(rt)
		if v == "" {
			logger.W("[tray] %s 无可用版本，无法启动", rt)
			return
		}
		if err := svc.Env.Start(rt, v, nil); err != nil {
			logger.W("[tray] 启动 %s@%s 失败: %v", rt, v, err)
		} else {
			logger.I("[tray] 已启动 %s@%s", rt, v)
		}
	}
	// 通知主窗口同步状态（环境页监听该事件刷新列表）
	if a := getHotkeyApp(); a != nil {
		a.Event.Emit("quickdock:env:refreshed")
	}
}

// trayRebuildSeq 托盘重建序号，用于丢弃「构建慢、提交晚」的过期菜单。
//
// buildTrayMenu 的服务子菜单要对每个已装运行时跑一次状态探测（进程树 / 端口），
// 已装运行时一多就是几百毫秒起。所以解锁路径上它被丢到后台跑（见 services/lock.go），
// 后台跑就可能乱序：先发的请求后完成，把旧状态盖在新菜单上。有了序号就能丢弃过期结果。
var trayRebuildSeq atomic.Uint64

// rebuildTrayMenu 重建托盘菜单以反映最新服务状态（切换启停后调用）。
//
// 可以在任意 goroutine 调用：SystemTray.SetMenu 内部用 InvokeSync 回主线程。
// 但构建（buildTrayMenu）是本函数里最慢的部分，调用方在意时延的话应把它放后台。
func rebuildTrayMenu() {
	tray := trayInstance
	app := getHotkeyApp()
	if tray == nil || app == nil {
		return
	}
	seq := trayRebuildSeq.Add(1)
	menu := buildTrayMenu(app)
	if trayRebuildSeq.Load() != seq {
		return // 期间有更新的重建请求，本次结果已过期
	}
	tray.SetMenu(menu)
}

// requestQuit 统一退出路径：确认未保存内容 → 置真退出标记 → 移除剪贴板监听 → app.Quit()。
//
// 确认必须放在置标记之前：trayQuitRequested 一旦置位，各窗口的 WindowClosing 钩子
// 就会放行销毁，而用户此时可能还没看到弹层、或正要点「取消」。
func requestQuit() {
	// Swap 而不是 Load+Store：重启路径已经问过一次并置位，这里必须跳过，
	// 否则同一次退出会弹两个一模一样的确认框。
	if !quitConfirmed.Swap(true) && !confirmQuitIfDirty() {
		quitConfirmed.Store(false) // 用户取消：下次点退出还要再问
		return
	}
	trayQuitRequested.Store(true)
	saveAllFloatingPositions()
	platform.StopClipboardListener()
	if app := getHotkeyApp(); app != nil {
		app.Quit()
	} else {
		os.Exit(0)
	}
}

// ===== 重启 / 开机自启动 =====

const (
	// restartWaitFlag 重启时传给新进程的参数前缀，值为待等待退出的旧进程 PID。
	// 新进程在 main 早期据此等待（见 waitForRestartPredecessor）。
	restartWaitFlag = "--restart-wait="
	// restartWaitTimeout 新进程等待旧进程退出的上限；超时也继续启动，
	// 由单实例互斥兜底（旧进程还在 → 新进程被判定为重复启动并自行退出，不会双开）。
	restartWaitTimeout = 15 * time.Second
	// restartExitTimeout 点了重启后留给本进程正常退出的时间。超时仍未退出
	// （典型：页面假死拖住 app.Quit）就强制结束——新进程正等着这个 PID 消失。
	restartExitTimeout = 8 * time.Second
)

// autoStartEnabled 读取当前开机自启状态，失败按未开启处理（仅影响菜单勾选态）。
func autoStartEnabled() bool {
	svc := appSvc.Load()
	if svc == nil {
		return false
	}
	r := svc.GetAutoStart()
	if r == nil || r.Code != 0 {
		return false
	}
	enabled, _ := r.Data.(bool)
	return enabled
}

// restartApp 重启应用：先以「脱离」方式拉起新进程，再走正常退出路径。
//
// 顺序不能反——Wails 的单实例互斥在 application.New 里，检测到已有实例时
// 新进程会先通知首实例、再直接 os.Exit(0)。所以新进程启动后必须先等本进程
// 退出才继续初始化（等待逻辑在 waitForRestartPredecessor，main 早期调用）。
//
// 用 StartDetached 而非普通 Start：让它脱离本进程所属的作业/进程组，
// 否则本进程退出时新进程会被一并带走。
func restartApp() {
	// 确认要在拉起新进程之前：否则用户点「取消」时新进程已经在等本进程退出，
	// 它会在 15s 超时后被单实例互斥判成重复启动自行退出——一次白等的启动。
	if !confirmQuitIfDirty() {
		return
	}
	quitConfirmed.Store(true)

	exe, err := os.Executable()
	if err != nil {
		logger.E("[tray] 重启失败：无法定位可执行文件: %v", err)
		quitConfirmed.Store(false) // 没重启成，下次退出还得照常确认
		return
	}
	cmd := sysutil.Command(exe, restartWaitFlag+strconv.Itoa(os.Getpid()))
	if err := sysutil.StartDetached(cmd); err != nil {
		logger.E("[tray] 重启失败：拉起新进程出错: %v", err)
		quitConfirmed.Store(false)
		return
	}
	logger.I("[tray] 重启：新进程已拉起 (pid=%d)，本进程开始退出", cmd.Process.Pid)

	// 看门狗：页面假死时 app.Quit() 可能迟迟不返回，用户点了重启却卡在原地。
	go func() {
		time.Sleep(restartExitTimeout)
		logger.W("[tray] 重启：本进程 %s 内未退出，强制结束", restartExitTimeout)
		// 走到这里说明正常退出链路（ServiceShutdown）没跑完或卡住了，
		// 下面这段是最后一个能停掉孤儿进程的机会：不清理就直接 os.Exit(0)，
		// redis / caddy / 插件子进程会留在后台，下次启动还会被对账误判为「已在运行」。
		cleanupBeforeForcedExit(forcedExitCleanupTimeout)
		os.Exit(0)
	}()

	requestQuit()
}

// forcedExitCleanupTimeout 强杀前清理的总预算。清理本身卡住不能把强杀也拖住，
// 否则「8 秒强退」变成「无限等待」。
const forcedExitCleanupTimeout = 3 * time.Second

// cleanupBeforeForcedExit 退出前的最后清理：停剪贴板监听、停插件、停 env 服务。
//
// 三个操作都幂等（ShutdownAll / StopAllOnExit 内部有 once 语义，重复调用无副作用），
// 所以与 ServiceShutdown 的正常链路重叠也没关系。整段带超时：某个进程卡死不响应
// 终止信号时，不能连累「强制退出」本身。
func cleanupBeforeForcedExit(timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		platform.StopClipboardListener()
		svc := appSvc.Load()
		if svc == nil {
			return
		}
		if svc.PluginMgr != nil {
			svc.PluginMgr.ShutdownAll()
		}
		if svc.Env != nil {
			svc.Env.StopAllOnExit()
		}
	}()
	select {
	case <-done:
		logger.I("[tray] 重启：强制退出前清理完成")
	case <-time.After(timeout):
		logger.W("[tray] 重启：强制退出前清理超时（%s），继续退出", timeout)
	}
}

// waitForRestartPredecessor 若本次启动由托盘「重启」拉起（命令行带 --restart-wait=<pid>），
// 先等旧进程退出再返回。必须在 application.New 之前调用：单实例互斥就在 New 里，
// 旧进程还活着的话新进程会被判为重复启动而直接退出（表现为「点了重启，应用没了」）。
func waitForRestartPredecessor() {
	var pid int
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, restartWaitFlag) {
			p, err := strconv.Atoi(strings.TrimPrefix(arg, restartWaitFlag))
			if err != nil {
				logger.W("[tray] 重启：%s 参数无法解析为 PID: %q", restartWaitFlag, arg)
				break
			}
			pid = p
			break
		}
	}
	if pid <= 0 {
		return
	}
	start := time.Now()
	if sysutil.WaitProcessExit(pid, restartWaitTimeout) {
		logger.I("[tray] 重启：旧进程 %d 已退出（等待 %.2fs），继续启动", pid, time.Since(start).Seconds())
	} else {
		logger.W("[tray] 重启：等待旧进程 %d 退出超时（%.0fs），仍继续启动", pid, restartWaitTimeout.Seconds())
	}
}

// ===== GlobalShortcut 加速器 =====

func setAccelerators(appAccel, clipAccel, paletteAccel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentAppAccel = appAccel
	currentClipAccel = clipAccel
	currentPaletteAccel = paletteAccel
}

func getAppAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentAppAccel
}

func getClipAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentClipAccel
}

func getPaletteAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentPaletteAccel
}

// SSH 热键与截图热键一样单独存取，不进 setAccelerators 的批量签名——
// 新增一个热键不必去改那一圈调用点。空串表示「当前没注册成功」，跳过注销。
func getSshAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentSshAccel
}

func setSshAccel(accel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentSshAccel = accel
}

// 编辑器热键（默认 Ctrl+Alt+E）同样单独存取，理由同 SSH 热键。
func getEditorAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentEditorAccel
}

func setEditorAccel(accel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentEditorAccel = accel
}

// 截图热键单独存取：它不在 setAccelerators 的批量签名里，
// 以免为新增一个热键去改 5 处调用点（Reregister* 系列各自只改自己那一个）。
func getShotAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentShotAccel
}

// 启动锁热键（默认 Ctrl+Alt+L）同样单独存取，理由同上。
func getLockAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentLockAccel
}

func setLockAccel(accel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentLockAccel = accel
}

func setShotAccel(accel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentShotAccel = accel
}

// GIF / MP4 录屏热键现在可改绑，与截图/启动锁同样单独存取，
// 供 registerAllHotkeys 重注册时先注销旧键。
func getRecordGifAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentRecordGifAccel
}

func setRecordGifAccel(accel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentRecordGifAccel = accel
}

func getRecordMp4Accel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentRecordMp4Accel
}

func setRecordMp4Accel(accel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentRecordMp4Accel = accel
}

func getWinmgrAccels() []string {
	accelMu.Lock()
	defer accelMu.Unlock()
	out := make([]string, len(currentWinmgrAccels))
	copy(out, currentWinmgrAccels)
	return out
}

func setWinmgrAccels(accels []string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentWinmgrAccels = accels
}

func getWinmgrFloatAccel() string {
	accelMu.Lock()
	defer accelMu.Unlock()
	return currentWinmgrFloatAccel
}

func setWinmgrFloatAccel(accel string) {
	accelMu.Lock()
	defer accelMu.Unlock()
	currentWinmgrFloatAccel = accel
}

// hotkeyWarnings 记录本轮注册失败（含回退也失败）的热键加速器字符串，
// 供前端提示用户「热键被其它程序占用」。注册发生在启动早期，此时主窗口
// WebView2 可能尚未挂载，故 registerAllHotkeys 末尾会延迟一小段再 emit 给前端。
var (
	hotkeyWarningsMu sync.Mutex
	hotkeyWarnings   []string
)

func resetHotkeyWarnings() {
	hotkeyWarningsMu.Lock()
	hotkeyWarnings = nil
	hotkeyWarningsMu.Unlock()
}

func addHotkeyWarning(accel string) {
	hotkeyWarningsMu.Lock()
	hotkeyWarnings = append(hotkeyWarnings, accel)
	hotkeyWarningsMu.Unlock()
}

func getHotkeyWarnings() []string {
	hotkeyWarningsMu.Lock()
	defer hotkeyWarningsMu.Unlock()
	out := make([]string, len(hotkeyWarnings))
	copy(out, hotkeyWarnings)
	return out
}

// modVKToAccelerator 把 DB 存储的 (modifiers,vk) 转为框架加速器字符串（如 "Ctrl+Space"）。
func modVKToAccelerator(modifiers, vk int) string {
	var parts []string
	if modifiers&MOD_ALT != 0 {
		parts = append(parts, "Alt")
	}
	if modifiers&MOD_CONTROL != 0 {
		parts = append(parts, "Ctrl")
	}
	if modifiers&MOD_SHIFT != 0 {
		parts = append(parts, "Shift")
	}
	if modifiers&8 != 0 {
		parts = append(parts, "Super")
	}
	key := platform.VKToKeyName(vk)
	if key == "" {
		key = fmt.Sprintf("VK_%d", vk)
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

// parseHotkeySetting 解析 DB 中存储的 "modifiers,vk"。
//
// 注意 modifiers 允许为 0：截图热键默认就是无修饰的 F1（0,112）。
// 旧判定 `mods <= 0` 会把它当作脏数据回退成 Ctrl+Space，
// 表现为「F1 设好能用，重启后又变回 Ctrl+Space」。
func parseHotkeySetting(raw string) (int, int) {
	var mods, vk int
	fmt.Sscanf(raw, "%d,%d", &mods, &vk)
	if mods < 0 || vk <= 0 {
		return MOD_CONTROL, VK_SPACE
	}
	return mods, vk
}

func ReregisterHotkey(modifiers, vk uintptr) {
	app := getHotkeyApp()
	if app == nil {
		logger.I("QuickDock: 应用未初始化，跳过热键重注册")
		return
	}

	oldAccel := getAppAccel()
	if oldAccel != "" {
		app.GlobalShortcut.Unregister(oldAccel)
	}

	newAccel := modVKToAccelerator(int(modifiers), int(vk))
	if err := app.GlobalShortcut.Register(newAccel, func() {
		toggleMainWindow()
	}); err != nil {
		logger.W("QuickDock: 新热键 [%s] 注册失败: %v，回退到 Ctrl+Space", newAccel, err)
		fallbackAccel := "Ctrl+Space"
		app.GlobalShortcut.Register(fallbackAccel, func() {
			toggleMainWindow()
		})
		if svc := appSvc.Load(); svc != nil && svc.DB != nil {
			svc.DB.SetSetting("hotkey", "2,32")
		}
		setAccelerators(fallbackAccel, getClipAccel(), getPaletteAccel())
	} else {
		logger.I("QuickDock: 全局快捷键 [%s] 已更新", newAccel)
		setAccelerators(newAccel, getClipAccel(), getPaletteAccel())
	}
}

func ReregisterClipboardHotkey(modifiers, vk uintptr) {
	app := getHotkeyApp()
	if app == nil {
		logger.I("QuickDock: 应用未初始化，跳过热键重注册")
		return
	}

	oldAccel := getClipAccel()
	if oldAccel != "" {
		app.GlobalShortcut.Unregister(oldAccel)
	}

	newAccel := modVKToAccelerator(int(modifiers), int(vk))
	cb := toggleClipboardWindow

	if err := app.GlobalShortcut.Register(newAccel, cb); err != nil {
		logger.W("QuickDock: 剪贴板热键 [%s] 注册失败: %v，回退到 Ctrl+backquote", newAccel, err)
		fallbackAccel := CTRL_BACKQUOTE
		app.GlobalShortcut.Register(fallbackAccel, cb)
		if svc := appSvc.Load(); svc != nil && svc.DB != nil {
			svc.DB.SetSetting("clipboard_hotkey", "2,192")
		}
		setAccelerators(getAppAccel(), fallbackAccel, getPaletteAccel())
	} else {
		logger.I("QuickDock: 剪贴板快捷键 [%s] 已更新", newAccel)
		setAccelerators(getAppAccel(), newAccel, getPaletteAccel())
	}
}

// ReregisterScreenshotHotkey 设置页改截图热键后重新注册。
func ReregisterScreenshotHotkey(modifiers, vk uintptr) {
	app := getHotkeyApp()
	if app == nil {
		logger.I("QuickDock: 应用未初始化，跳过热键重注册")
		return
	}

	oldAccel := getShotAccel()
	if oldAccel != "" {
		app.GlobalShortcut.Unregister(oldAccel)
	}

	newAccel := modVKToAccelerator(int(modifiers), int(vk))
	if err := app.GlobalShortcut.Register(newAccel, handleScreenshotHotkey); err != nil {
		logger.W("QuickDock: 截图热键 [%s] 注册失败: %v，回退到 Ctrl+Shift+A", newAccel, err)
		fallback := "Ctrl+Shift+A"
		app.GlobalShortcut.Register(fallback, handleScreenshotHotkey)
		if svc := appSvc.Load(); svc != nil && svc.DB != nil {
			svc.DB.SetSetting("screenshot_hotkey", "6,65")
		}
		setShotAccel(fallback)
		return
	}
	logger.I("QuickDock: 截图快捷键 [%s] 已更新", newAccel)
	setShotAccel(newAccel)
}

// handleScreenshotHotkey 截图热键回调。
//
// 必须转 goroutine：CaptureSelection 要等窗口收起重绘、再等用户完成框选，
// 在热键回调线程上同步执行会把这个线程占住。
func handleScreenshotHotkey() {
	if !services.ScreenshotSupported() {
		return
	}
	svc := appSvc.Load()
	if svc == nil {
		return
	}
	go svc.CaptureSelection()
}

// handleQuickSaveHotkey 快速保存截图热键（Shift+F1）：抓屏/框选后按 Enter
// 直接落盘，不弹保存对话框。与截图热键同族，转 goroutine 避免占住热键线程。
func handleQuickSaveHotkey() {
	if !services.ScreenshotSupported() {
		return
	}
	svc := appSvc.Load()
	if svc == nil {
		return
	}
	go svc.CaptureQuickSave()
}

// handleScrollCaptureHotkey 滚动长截图热键（Ctrl+Alt+J）：框选后自动滚动拼接长图。
// 与截图热键同族，转 goroutine 避免占住热键线程。
func handleScrollCaptureHotkey() {
	if !services.ScreenshotSupported() {
		return
	}
	svc := appSvc.Load()
	if svc == nil {
		return
	}
	go svc.CaptureScroll()
}

// handleRecordHotkey 录屏热键（Ctrl+Alt+Shift+R）：二段式——平时按下开始录（框选即录），
// 录制中再按等于点状态条的停止键（保留已录内容并编码）。热键回调在独立
// goroutine，与覆盖层消息线程之间用原子标志通信（见 record_windows.go）。
func handleRecordHotkey() {
	if !services.ScreenshotSupported() {
		return
	}
	if screenshot.RecordingActive() {
		screenshot.StopRecording()
		return
	}
	svc := appSvc.Load()
	if svc == nil {
		return
	}
	go svc.CaptureRecord()
}

// handleRecordMp4Hotkey MP4 录屏热键（Ctrl+Alt+Shift+M）：二段式逻辑与 GIF 热键
// 相同，只是格式走 Media Foundation H.264（见 record_mp4_windows.go）。
// 录制进行中的停止信号是共享的——两个热键都能停当前这一场录制。
func handleRecordMp4Hotkey() {
	if !services.ScreenshotSupported() {
		return
	}
	if screenshot.RecordingActive() {
		screenshot.StopRecording()
		return
	}
	svc := appSvc.Load()
	if svc == nil {
		return
	}
	go svc.CaptureRecordMp4()
}

// handlePinClipboardHotkey 剪贴板贴图热键（F3）：把剪贴板里的图片钉到光标处。
// 读图走 platform 的带保护读取，可能触及延迟渲染，转 goroutine 避免占住热键线程。
func handlePinClipboardHotkey() {
	if !services.ScreenshotSupported() {
		return
	}
	go func() { screenshot.PinClipboardAtCursor() }()
}

// handleTogglePinsHotkey 全部隐藏/显示贴图热键（Shift+F3）。
func handleTogglePinsHotkey() {
	if !services.ScreenshotSupported() {
		return
	}
	go func() { screenshot.ToggleAllPinsHidden() }()
}

// showNoteWindow 切换笔记独立窗口的显隐状态。
//
// 2026-12-13：快捷笔记的全局热键（Ctrl+Alt+N）已下线——浮窗内容改用命令面板
// 的「加入到笔记」入口（见 frontend matchers.matchNoteSave）。这里保留实现，
// 但目前**没有任何调用方**（托盘菜单里也没有这一项）：将来要恢复入口，接上
// 一个按钮即可，别当成死代码删掉——NotePanel / #/note 路由 / HideNoteWindow
// 都还挂在它上面。
func showNoteWindow() {
	// 锁定期间不弹浮窗，改为唤出主窗口锁层（见 lockBlocksHotkey 的说明）
	if lockBlocksHotkey() {
		return
	}
	nw := getNoteWindow()
	if nw == nil {
		return
	}
	if windowFlags.Note.Load() {
		windowFlags.Note.Store(false)
		nw.Hide()
	} else {
		windowFlags.Note.Store(true)
		platform.ShowFloatingWindow(nw, clipWinWidth, clipWinHeight)
		// 与剪贴板窗口一致（见 showClipboardWindow）：Hide/Show 复用不会重新 mount，
		// 便签内容可能已被别处（AI 写回 / 主窗口笔记页）改过，唤回时通知前端重读，
		// 否则浮窗里一直是上次显示时的旧文本，一敲字还会把新内容整篇覆盖掉。
		if a := getHotkeyApp(); a != nil {
			a.Event.Emit("note:shown")
		}
	}
}

// getNoteWindow 获取笔记窗口（延迟创建，独立于剪贴板）
func getNoteWindow() *application.WebviewWindow {
	noteWinLock.Lock()
	defer noteWinLock.Unlock()
	if noteWin == nil {
		app := getHotkeyApp()
		if app == nil {
			return nil
		}
		noteWin = newFloatingWindowOnMainThread(initNoteWindow, app)
	}
	return noteWin
}

func SuspendHotkeys() {
	app := getHotkeyApp()
	if app == nil {
		return
	}
	appAccel := getAppAccel()
	if appAccel != "" {
		app.GlobalShortcut.Unregister(appAccel)
	}
	clipAccel := getClipAccel()
	if clipAccel != "" {
		app.GlobalShortcut.Unregister(clipAccel)
	}
	paletteAccel := getPaletteAccel()
	if paletteAccel != "" {
		app.GlobalShortcut.Unregister(paletteAccel)
	}
	shotAccel := getShotAccel()
	if shotAccel != "" {
		app.GlobalShortcut.Unregister(shotAccel)
	}
	sshAccel := getSshAccel()
	if sshAccel != "" {
		app.GlobalShortcut.Unregister(sshAccel)
	}
	editorAccel := getEditorAccel()
	if editorAccel != "" {
		app.GlobalShortcut.Unregister(editorAccel)
	}
	// 锁定热键也要挂起：设置页捕获时不挂，用户想把它改成某个组合键，
	// 按下旧键会直接把应用锁上，根本没有捕获的机会。
	lockAccel := getLockAccel()
	if lockAccel != "" {
		app.GlobalShortcut.Unregister(lockAccel)
	}
	for _, w := range getWinmgrAccels() {
		if w != "" {
			app.GlobalShortcut.Unregister(w)
		}
	}
	if f := getWinmgrFloatAccel(); f != "" {
		app.GlobalShortcut.Unregister(f)
	}
	logger.I("QuickDock: 热键已暂停（设置页捕获中）")
}

func ResumeHotkeys() {
	if app := getHotkeyApp(); app != nil {
		registerAllHotkeys(app)
	}
	logger.I("QuickDock: 热键已恢复")
}

// toggleClipboardWindow 切换剪贴板独立窗口的显隐状态
func toggleClipboardWindow() {
	// 锁定期间不弹浮窗（剪贴板历史是用户数据）。注意监听本身照常记录，解锁后历史完整。
	if lockBlocksHotkey() {
		return
	}
	cw := getClipboardWindow()
	if cw == nil {
		return
	}
	if windowFlags.Clipboard.Load() {
		windowFlags.Clipboard.Store(false)
		if a := getHotkeyApp(); a != nil {
			a.Event.Emit("clipboard:before-hide")
		}
		cw.Hide()
	} else {
		windowFlags.Clipboard.Store(true)
		platform.ShowFloatingWindow(cw, clipWinWidth, clipWinHeight)
		if a := getHotkeyApp(); a != nil {
			a.Event.Emit("clipboard:shown")
		}
	}
}

// ===== 窗口管理热键 =====
//
// 作用于「当前前台窗口」：把前台窗口按布局贴屏 / 置顶 / 跨显示器移动。
// 默认热键统一用 Ctrl+Alt+*，避开系统 Win+方向 的 Snap 冲突（系统层无法稳定拦截）。

// winmgrAction 窗口管理动作表：DB key / winmgr layout / 默认热键。
type winmgrAction struct {
	key    string // DB 设置键
	layout string // 传给 winmgr.ApplyLayout 的布局名
	defMod int
	defVK  int
}

// 默认热键：Ctrl+Alt + 方向/数字/字母。mods = MOD_CONTROL|MOD_ALT = 3。
var winmgrActions = []winmgrAction{
	{"winmgr_left", "left", MOD_CONTROL | MOD_ALT, 0x25},                 // ←
	{"winmgr_right", "right", MOD_CONTROL | MOD_ALT, 0x27},               // →
	{"winmgr_top", "top", MOD_CONTROL | MOD_ALT, 0x26},                   // ↑
	{"winmgr_bottom", "bottom", MOD_CONTROL | MOD_ALT, 0x28},             // ↓
	{"winmgr_tl", "tl", MOD_CONTROL | MOD_ALT, 0x31},                     // 1
	{"winmgr_tr", "tr", MOD_CONTROL | MOD_ALT, 0x32},                     // 2
	{"winmgr_bl", "bl", MOD_CONTROL | MOD_ALT, 0x33},                     // 3
	{"winmgr_br", "br", MOD_CONTROL | MOD_ALT, 0x34},                     // 4
	{"winmgr_center", "center", MOD_CONTROL | MOD_ALT, 0x43},             // C
	{"winmgr_maximize", "maximize", MOD_CONTROL | MOD_ALT, 0x0D},         // Enter
	{"winmgr_restore", "restore", MOD_CONTROL | MOD_ALT, 0x52},           // R
	{"winmgr_minimize", "minimize", MOD_CONTROL | MOD_ALT, 0x4D},         // M
	{"winmgr_topmost", "topmost", MOD_CONTROL | MOD_ALT, 0x54},           // T
	{"winmgr_monitor_prev", "monitor-prev", MOD_CONTROL | MOD_ALT, 0xDB}, // [
	{"winmgr_monitor_next", "monitor-next", MOD_CONTROL | MOD_ALT, 0xDD}, // ]
}

// makeWinmgrCallback 生成某布局的热键回调：取前台窗口并应用布局。
// 直接在主调线程执行——窗口操作同步且极快，且需保证作用于「按热键瞬间」的前台窗口。
func makeWinmgrCallback(layout string) func() {
	return func() {
		hwnd, err := winmgr.ForegroundWindow()
		if err != nil {
			return
		}
		if layout == "topmost" {
			winmgr.ToggleAlwaysOnTop(hwnd)
			return
		}
		ratio := 0.5
		if svc := appSvc.Load(); svc != nil && svc.DB != nil {
			if raw, e := svc.DB.GetSetting("winmgr_ratio"); e == nil && raw != "" {
				if v, e2 := strconv.Atoi(raw); e2 == nil {
					ratio = float64(v) / 100
				}
			}
		}
		winmgr.ApplyLayout(hwnd, layout, ratio, -1)
	}
}

// registerWinmgrHotkeys 注册全部窗口管理热键（DB 配置覆盖默认值）。
// 单个注册失败时回退默认加速器并写回 DB。返回成功注册的加速器列表。
func registerWinmgrHotkeys(app *application.App) []string {
	accels := make([]string, 0, len(winmgrActions))
	for _, a := range winmgrActions {
		mods, vk := a.defMod, a.defVK
		if svc := appSvc.Load(); svc != nil && svc.DB != nil {
			if raw, err := svc.DB.GetSetting(a.key); err == nil && raw != "" {
				mods, vk = parseHotkeySetting(raw)
			}
		}
		accel := modVKToAccelerator(mods, vk)
		if err := app.GlobalShortcut.Register(accel, makeWinmgrCallback(a.layout)); err != nil {
			logger.W("QuickDock: 窗口管理热键 [%s] 注册失败: %v，回退默认", accel, err)
			fallback := modVKToAccelerator(a.defMod, a.defVK)
			if err2 := app.GlobalShortcut.Register(fallback, makeWinmgrCallback(a.layout)); err2 == nil {
				accels = append(accels, fallback)
				if svc := appSvc.Load(); svc != nil && svc.DB != nil {
					svc.DB.SetSetting(a.key, fmt.Sprintf("%d,%d", a.defMod, a.defVK))
				}
			}
			continue
		}
		accels = append(accels, accel)
	}
	return accels
}

// handleWinmgrFloatHotkey Ctrl+Alt+W：唤起排版浮层（9 种布局模板，点格子即把当前窗口贴过去）。
//
// 关键顺序：先把「当前前台窗口」记为排版目标，再显示浮层——浮层一旦拿到焦点，
// GetForegroundWindow 就指向 QuickDock 自己了。浮层已开着时再按一次 = 收起。
func handleWinmgrFloatHotkey() {
	// 锁定期间照常可用：它只对其他应用的窗口做贴边/等分，不暴露任何 QuickDock 数据
	// （9 个布局格子 + 目标窗口标题，标题来自 CaptureTilingTarget，不是库里的内容）。
	// 因此窗口排版是唯一放行的浮窗热键，App.vue 里对 #/window-manager 也不渲染锁层。
	// 再按一次热键 = 收起，此时不应覆盖已捕获的目标窗口。
	if windowFlags.Winmgr.Load() {
		if win := getWinmgrWindow(); win != nil {
			win.Hide()
		}
		windowFlags.Winmgr.Store(false)
		return
	}
	// ① 先捕获目标窗口，必须在「取/建窗口」与 Show 之前：
	//   浮窗的创建动作会抢一次前台，Show+Focus 更是直接把自己变成前台，
	//   之后 GetForegroundWindow 就拿不到用户想排的窗口了。
	if svc := appSvc.Load(); svc != nil {
		svc.CaptureTilingTarget()
	}
	win := getWinmgrWindow()
	if win == nil {
		return
	}
	platform.ShowFloatingWindow(win, winmgrWinWidth, winmgrWinHeight)
	windowFlags.Winmgr.Store(true)
	// ② 通知前端「浮层又显示了一次」：窗口是懒创建 + 复用的，Vue 组件只在首次
	//    加载时 mount，Hide/Show 不会重新 mount。少了这个事件，前端会一直停在
	//    第一次拉到的目标窗口上（首次创建时还必然是空的），表现为永远提示未捕获。
	if a := getHotkeyApp(); a != nil {
		a.Event.Emit("winmgr:shown")
	}
	if winmgrFluidRefresh != nil {
		winmgrFluidRefresh()
	}
}

// registerWinmgrFloatHotkey 注册窗口管理浮层热键（默认 Ctrl+Alt+W），唤起浮层做模板排版。
// 单个注册失败时回退默认加速器并写回 DB，返回成功注册的加速器字符串。
func registerWinmgrFloatHotkey(app *application.App) string {
	mods, vk := 3, 0x57 // Ctrl+Alt+W
	if svc := appSvc.Load(); svc != nil && svc.DB != nil {
		if raw, err := svc.DB.GetSetting("winmgr_float_hotkey"); err == nil && raw != "" {
			mods, vk = parseHotkeySetting(raw)
		}
	}
	accel := modVKToAccelerator(mods, vk)
	cb := handleWinmgrFloatHotkey
	regErr := app.GlobalShortcut.Register(accel, cb)
	if regErr == nil {
		return accel
	}

	// 注册失败（多为被其它程序占用）。仅当当前键不是默认键时才回退默认键再试一次；
	// 若本就失败在默认键上，回退同一个键毫无意义（必然再失败），直接记为冲突。
	defAccel := modVKToAccelerator(3, 0x57)
	if accel != defAccel {
		logger.W("QuickDock: 窗口管理浮层热键 [%s] 注册失败: %v，回退默认 %s", accel, regErr, defAccel)
		if err2 := app.GlobalShortcut.Register(defAccel, cb); err2 == nil {
			if svc := appSvc.Load(); svc != nil && svc.DB != nil {
				svc.DB.SetSetting("winmgr_float_hotkey", fmt.Sprintf("%d,%d", 3, 0x57))
			}
			return defAccel
		}
	}
	logger.W("QuickDock: 窗口管理浮层热键 [%s] 注册失败（可能被其它程序占用）: %v", accel, regErr)
	addHotkeyWarning(accel)
	return ""
}

// registerAllHotkeys 统一注册主窗口/剪贴板/命令面板三个全局快捷键。
// 快捷笔记的热键已下线（2026-12-13）：浮窗内容改为命令面板「加入到笔记」入口。
// 从 DB 读取配置，注册失败时回退到默认值并写回 DB。
func registerAllHotkeys(app *application.App) {
	// 重注册前先注销上一轮已注册的快捷键，避免修改设置保存后旧热键残留、
	// 新旧热键同时生效直到进程重启。与 Reregister* 系列保持一致。
	resetHotkeyWarnings()
	// 固定热键也一并注销：registerAllHotkeys 会在改设置/恢复后重复调用，
	// 漏注销会让旧回调继续占着键，新一轮 Register 还会报 already registered。
	fixedAccels := []string{"Shift+F1", "Ctrl+Alt+J", "F3", "Shift+F3"}
	for _, old := range append(append([]string{getAppAccel(), getClipAccel(), getPaletteAccel(), getShotAccel(), getSshAccel(), getEditorAccel(), getLockAccel(), getRecordGifAccel(), getRecordMp4Accel(), getWinmgrFloatAccel()}, fixedAccels...), getWinmgrAccels()...) {
		if old != "" {
			app.GlobalShortcut.Unregister(old)
		}
	}
	appMods, appVk := MOD_CONTROL, int(VK_SPACE)
	clipMods, clipVk := MOD_CONTROL, int(VK_OEM_3)
	paletteMods, paletteVk := MOD_CONTROL, int(0x4B)
	// 截图热键默认 F1 —— 无修饰键，mods 为 0（parseHotkeySetting 需允许 0）。
	shotMods, shotVk := 0, 0x70
	// SSH 终端窗口热键默认 Ctrl+Alt+S（S=SSH）。
	sshMods, sshVk := MOD_CONTROL|MOD_ALT, int(0x53)
	// 编辑器窗口热键默认 Ctrl+Alt+E（E=Editor，与 SSH 的 S 同族）。
	editorMods, editorVk := MOD_CONTROL|MOD_ALT, int(0x45)
	// 启动锁热键默认 Ctrl+Alt+L（L=Lock）。
	lockMods, lockVk := MOD_CONTROL|MOD_ALT, int(0x4C)
	// GIF / MP4 录屏默认 Ctrl+Alt+Shift+R / M（多带 Shift 避开窗口管理的还原/最小化）。
	recordGifMods, recordGifVk := MOD_CONTROL|MOD_ALT|MOD_SHIFT, int(0x52)
	recordMp4Mods, recordMp4Vk := MOD_CONTROL|MOD_ALT|MOD_SHIFT, int(0x4D)
	if svc := appSvc.Load(); svc != nil && svc.DB != nil {
		if raw, err := svc.DB.GetSetting("hotkey"); err == nil && raw != "" {
			appMods, appVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("clipboard_hotkey"); err == nil && raw != "" {
			clipMods, clipVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("palette_hotkey"); err == nil && raw != "" {
			paletteMods, paletteVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("screenshot_hotkey"); err == nil && raw != "" {
			shotMods, shotVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("ssh_hotkey"); err == nil && raw != "" {
			sshMods, sshVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("editor_hotkey"); err == nil && raw != "" {
			editorMods, editorVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("lock_hotkey"); err == nil && raw != "" {
			lockMods, lockVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("record_gif_hotkey"); err == nil && raw != "" {
			recordGifMods, recordGifVk = parseHotkeySetting(raw)
		}
		if raw, err := svc.DB.GetSetting("record_mp4_hotkey"); err == nil && raw != "" {
			recordMp4Mods, recordMp4Vk = parseHotkeySetting(raw)
		}
	}

	appAccel := modVKToAccelerator(appMods, appVk)
	clipAccel := modVKToAccelerator(clipMods, clipVk)
	paletteAccel := modVKToAccelerator(paletteMods, paletteVk)
	shotAccel := modVKToAccelerator(shotMods, shotVk)
	sshAccel := modVKToAccelerator(sshMods, sshVk)
	editorAccel := modVKToAccelerator(editorMods, editorVk)
	lockAccel := modVKToAccelerator(lockMods, lockVk)
	recordGifAccel := modVKToAccelerator(recordGifMods, recordGifVk)
	recordMp4Accel := modVKToAccelerator(recordMp4Mods, recordMp4Vk)

	// 主窗口热键回调
	//
	// 注册失败 → 回退默认键再试一次，两条都失败就本次不提供该热键；
	// 无论回退是否成功都必须 addHotkeyWarning 提示（用户设的键没生效是事实）。
	// 回退**不写库**：写库等于把用户的配置永久改成默认值，重启后连原来设的是什么都查不到。
	registeredAppAccel := appAccel
	if err := app.GlobalShortcut.Register(appAccel, func() {
		toggleMainWindow()
	}); err != nil {
		logger.W("热键 [%s] 注册失败: %v，回退到 Ctrl+Space", appAccel, err)
		if ferr := app.GlobalShortcut.Register("Ctrl+Space", func() { toggleMainWindow() }); ferr != nil {
			logger.W("回退热键 Ctrl+Space 同样注册失败: %v（主窗口快捷键本次不可用）", ferr)
			registeredAppAccel = ""
		} else {
			registeredAppAccel = "Ctrl+Space"
		}
		addHotkeyWarning(appAccel)
	} else {
		logger.I("全局快捷键 [%s] 已注册", appAccel)
	}

	// 剪贴板窗口热键回调（回退策略同上：判 err、提示、不写库）
	openClipboard := func() {
		cw := getClipboardWindow()
		if cw == nil {
			return
		}
		windowFlags.Clipboard.Store(true)
		platform.ShowFloatingWindow(cw, clipWinWidth, clipWinHeight)
		if a := getHotkeyApp(); a != nil {
			a.Event.Emit("clipboard:shown")
		}
	}
	registeredClipAccel := clipAccel
	if err := app.GlobalShortcut.Register(clipAccel, toggleClipboardWindow); err != nil {
		logger.W("剪贴板热键 [%s] 注册失败: %v，回退到 Ctrl+backquote", clipAccel, err)
		if ferr := app.GlobalShortcut.Register(CTRL_BACKQUOTE, openClipboard); ferr != nil {
			logger.W("回退热键 %s 同样注册失败: %v（剪贴板快捷键本次不可用）", CTRL_BACKQUOTE, ferr)
			registeredClipAccel = ""
		} else {
			registeredClipAccel = CTRL_BACKQUOTE
		}
		addHotkeyWarning(clipAccel)
	} else {
		logger.I("剪贴板快捷键 [%s] 已注册", clipAccel)
	}

	// 命令面板热键（默认 Ctrl+K）：纯开 / 关切换。
	// 打开后再次按下 → 直接 HidePaletteWindow 关闭面板（不再转发 palette:hotkey）。
	// 面板内的「动作菜单」改用 Ctrl+Enter 触发（见 CommandPalette.vue），
	// 避免系统级热键与页面 keydown 抢焦点、导致菜单永远不可达的问题。
	handlePaletteHotkey := func() {
		// 锁定期间不弹面板：它能搜工作空间、笔记、待办，是数据入口
		if lockBlocksHotkey() {
			return
		}
		pw := getPaletteWindow()
		if pw == nil {
			return
		}
		if windowFlags.Palette.Load() {
			if svc := appSvc.Load(); svc != nil {
				svc.HidePaletteWindow()
			}
			return
		}
		windowFlags.Palette.Store(true)
		platform.ShowFloatingWindow(pw, paletteWinWidth, paletteWinHeight)
		if a := getHotkeyApp(); a != nil {
			// 带上「最近一次真实复制」的类型与时刻：面板据此决定要不要把刚复制的内容
			// 预填进输入框（详见 services/clipboard_sys.go 的 ClipboardLastCopyInfo）。
			// 走这里而不是让面板自己听 clipboard:updated：面板此刻可能刚被唤起，
			// 而它需要的是一次完整的、当下的事实。
			kind, at := services.ClipboardLastCopyInfo()
			a.Event.Emit("palette:shown", map[string]any{
				"lastCopyKind": kind,
				"lastCopyAtMs": at,
			})
		}
	}
	registeredPaletteAccel := paletteAccel
	if err := app.GlobalShortcut.Register(paletteAccel, handlePaletteHotkey); err != nil {
		logger.W("命令面板热键 [%s] 注册失败: %v，回退到 Ctrl+K", paletteAccel, err)
		if ferr := app.GlobalShortcut.Register("Ctrl+K", handlePaletteHotkey); ferr != nil {
			logger.W("回退热键 Ctrl+K 同样注册失败: %v（命令面板快捷键本次不可用）", ferr)
			registeredPaletteAccel = ""
		} else {
			registeredPaletteAccel = "Ctrl+K"
		}
		addHotkeyWarning(paletteAccel)
	} else {
		logger.I("命令面板快捷键 [%s] 已注册", paletteAccel)
	}

	// 截图热键（默认 F1，无修饰键）。F1 极易被前台程序占用，注册失败时
	// 回退到 Ctrl+Shift+A（仅本次进程内存生效，不写库——写库会永久改掉用户的配置）。
	registeredShotAccel := shotAccel
	if err := app.GlobalShortcut.Register(shotAccel, handleScreenshotHotkey); err != nil {
		logger.W("截图热键 [%s] 注册失败: %v，回退到 Ctrl+Shift+A", shotAccel, err)
		if ferr := app.GlobalShortcut.Register("Ctrl+Shift+A", handleScreenshotHotkey); ferr != nil {
			logger.W("回退热键 Ctrl+Shift+A 同样注册失败: %v（截图快捷键本次不可用）", ferr)
			registeredShotAccel = ""
		} else {
			registeredShotAccel = "Ctrl+Shift+A"
		}
		addHotkeyWarning(shotAccel)
	} else {
		logger.I("截图快捷键 [%s] 已注册", shotAccel)
	}
	setShotAccel(registeredShotAccel)

	// 快速保存截图（固定键，不进设置页）：Shift+F1 抓屏后按 Enter 直接落盘。
	// 与截图热键同属一个动作族，注册失败只记日志，不影响主截图热键。
	if err := app.GlobalShortcut.Register("Shift+F1", handleQuickSaveHotkey); err != nil {
		logger.W("快速保存热键 [Shift+F1] 注册失败（可能被占用）: %v", err)
	} else {
		logger.I("快速保存热键 [Shift+F1] 已注册")
	}

	// 滚动长截图（固定键，不进设置页）：Ctrl+Alt+J 框选后自动滚动拼接长图。
	// 与截图热键同族，注册失败只记日志，不影响主截图热键。
	if err := app.GlobalShortcut.Register("Ctrl+Alt+J", handleScrollCaptureHotkey); err != nil {
		logger.W("滚动长截图热键 [Ctrl+Alt+J] 注册失败（可能被占用）: %v", err)
	} else {
		logger.I("滚动长截图热键 [Ctrl+Alt+J] 已注册")
	}

	// 录屏 GIF / MP4（可改绑，默认 Ctrl+Alt+Shift+R / M）：框选即录，录制中再按停止。
	// 多带一个 Shift 是因为窗口管理的 15 个贴屏默认键占了 Ctrl+Alt+R（还原）与
	// Ctrl+Alt+M（最小化）；精确组合不同，两套互不抢占。注册失败时回退默认，
	// 与其他可配置热键一致，不写库。
	registeredRecordGifAccel := recordGifAccel
	if err := app.GlobalShortcut.Register(recordGifAccel, handleRecordHotkey); err != nil {
		logger.W("GIF 录屏热键 [%s] 注册失败: %v，回退到 Ctrl+Alt+Shift+R", recordGifAccel, err)
		if ferr := app.GlobalShortcut.Register("Ctrl+Alt+Shift+R", handleRecordHotkey); ferr != nil {
			logger.W("回退热键 Ctrl+Alt+Shift+R 同样注册失败: %v（GIF 录屏快捷键本次不可用）", ferr)
			registeredRecordGifAccel = ""
		} else {
			registeredRecordGifAccel = "Ctrl+Alt+Shift+R"
		}
		addHotkeyWarning(recordGifAccel)
	} else {
		logger.I("GIF 录屏热键 [%s] 已注册", recordGifAccel)
	}
	setRecordGifAccel(registeredRecordGifAccel)

	registeredRecordMp4Accel := recordMp4Accel
	if err := app.GlobalShortcut.Register(recordMp4Accel, handleRecordMp4Hotkey); err != nil {
		logger.W("MP4 录屏热键 [%s] 注册失败: %v，回退到 Ctrl+Alt+Shift+M", recordMp4Accel, err)
		if ferr := app.GlobalShortcut.Register("Ctrl+Alt+Shift+M", handleRecordMp4Hotkey); ferr != nil {
			logger.W("回退热键 Ctrl+Alt+Shift+M 同样注册失败: %v（MP4 录屏快捷键本次不可用）", ferr)
			registeredRecordMp4Accel = ""
		} else {
			registeredRecordMp4Accel = "Ctrl+Alt+Shift+M"
		}
		addHotkeyWarning(recordMp4Accel)
	} else {
		logger.I("MP4 录屏热键 [%s] 已注册", recordMp4Accel)
	}
	setRecordMp4Accel(registeredRecordMp4Accel)

	// 贴图辅助热键（固定键，不进设置页）：F3 从剪贴板贴图、Shift+F3 全部隐藏/显示。
	// 与截图热键同族，注册失败只记日志——它们是锦上添花的入口，不该因为被占用
	// 就影响其它热键；固定键也无需回退/写库。
	if err := app.GlobalShortcut.Register("F3", handlePinClipboardHotkey); err != nil {
		logger.W("贴图热键 [F3] 注册失败（可能被占用）: %v", err)
	} else {
		logger.I("贴图热键 [F3] 已注册")
	}
	if err := app.GlobalShortcut.Register("Shift+F3", handleTogglePinsHotkey); err != nil {
		logger.W("贴图热键 [Shift+F3] 注册失败（可能被占用）: %v", err)
	} else {
		logger.I("贴图热键 [Shift+F3] 已注册")
	}

	// 窗口管理热键：读 DB 覆盖默认，注册失败回退默认并写回 DB。
	setWinmgrAccels(registerWinmgrHotkeys(app))

	// 窗口管理浮层热键：唤起浮层做批量网格排版。
	setWinmgrFloatAccel(registerWinmgrFloatHotkey(app))

	// SSH 终端热键（默认 Ctrl+Alt+S，设置页可改）：与侧栏同一个入口（showSshWindow 转调
	// SshService.OpenSshWindow），不存在「热键开的不刷新清单、侧栏开的才刷新」。
	// 语义是「唤起/前置」而不是「切换」：终端里可能正跑着命令，按一次就隐藏窗口
	// 很容易把用户的活儿弄丢。
	//
	// 回退策略与前五个热键同构：当前键不是默认键时先退回默认键再试一次。
	// 回退只在本进程内存生效，不写库——写库会把用户的键永久改成默认值。
	// 主键注册失败即加提示（无论回退是否成功）。
	registeredSshAccel := sshAccel
	// 默认键的加速器串要按同一套拼接规则生成再比较——SSH_ACCEL 常量写的是
	// "Ctrl+Alt+S"，而 modVKToAccelerator 产出 "Alt+Ctrl+S"（它固定先 Alt 后 Ctrl），
	// 直接拿常量比较会把「用户本来就用默认键」误判成「改过键」。
	defaultSshAccel := modVKToAccelerator(MOD_CONTROL|MOD_ALT, 0x53)
	if err := app.GlobalShortcut.Register(sshAccel, showSshWindow); err != nil {
		logger.W("SSH 热键 [%s] 注册失败: %v，回退到 %s", sshAccel, err, SSH_ACCEL)
		if sshAccel != defaultSshAccel && app.GlobalShortcut.Register(defaultSshAccel, showSshWindow) == nil {
			registeredSshAccel = defaultSshAccel
		} else {
			registeredSshAccel = ""
		}
		addHotkeyWarning(sshAccel)
	} else {
		logger.I("SSH 快捷键 [%s] 已注册", sshAccel)
	}
	setSshAccel(registeredSshAccel)

	// 编辑器窗口热键（默认 Ctrl+Alt+E，设置页可改）：语义是「唤起/前置」而不是
	// 「切换」——编辑器里通常有未保存的改动，按一下把窗口藏起来，用户第一反应是
	// 「内容没了」。回退策略与前几个同构：当前键不是默认键时先退回默认键再试一次，
	// 回退只在本进程内存生效、不写库。
	registeredEditorAccel := editorAccel
	defaultEditorAccel := modVKToAccelerator(MOD_CONTROL|MOD_ALT, 0x45)
	if err := app.GlobalShortcut.Register(editorAccel, showEditorWindow); err != nil {
		logger.W("编辑器热键 [%s] 注册失败: %v，回退到 %s", editorAccel, err, EDITOR_ACCEL)
		if editorAccel != defaultEditorAccel && app.GlobalShortcut.Register(defaultEditorAccel, showEditorWindow) == nil {
			registeredEditorAccel = defaultEditorAccel
		} else {
			registeredEditorAccel = ""
		}
		addHotkeyWarning(editorAccel)
	} else {
		logger.I("编辑器快捷键 [%s] 已注册", editorAccel)
	}
	setEditorAccel(registeredEditorAccel)

	// 启动锁热键（默认 Ctrl+Alt+L）：只在已设密码时有意义，未设密码时直接不注册，
	// 免得用户按下后什么都没发生却以为热键坏了。
	// 锁定状态下按下同样无效（Lock 幂等），不需要额外判断。
	registeredLockAccel := ""
	if lock.HasPassword() {
		registeredLockAccel = lockAccel
		if err := app.GlobalShortcut.Register(lockAccel, func() {
			if svc := appSvc.Load(); svc != nil {
				svc.LockNow()
			}
		}); err != nil {
			logger.W("启动锁热键 [%s] 注册失败: %v", lockAccel, err)
			addHotkeyWarning(lockAccel)
			registeredLockAccel = ""
		} else {
			logger.I("启动锁快捷键 [%s] 已注册", lockAccel)
		}
	}
	setLockAccel(registeredLockAccel)

	setAccelerators(registeredAppAccel, registeredClipAccel, registeredPaletteAccel)

	// 注册失败的热键（多为被其它程序占用）：延迟 4s 再推前端——注册发生在启动早期，
	// 此时主窗口 WebView2 尚未挂载，立即 emit 会丢；延迟后前端已就绪，可弹 toast 提示改绑。
	if w := getHotkeyWarnings(); len(w) > 0 {
		go func() {
			time.Sleep(4 * time.Second)
			app.Event.Emit("hotkey:register-failed", w)
		}()
	}
}
