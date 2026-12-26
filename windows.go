package main

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"quickdock/internal/lock"
	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/services"
	diagsvc "quickdock/services/diag"
	"quickdock/services/editor"
	sshxsvc "quickdock/services/sshx"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/kvstore"
)

// lockAwareURL 给浮窗 URL 附加「建窗时是否已锁定」。
//
// 浮窗是懒创建 + 复用的：锁定态下首次按热键打开剪贴板，Vue 还没挂载完，
// 会先画一帧窗内的真实内容——剪贴板浮窗闪一帧历史列表，等于锁没生效。
// 把锁状态放进 query（必须放在 hash 之前，否则会变成 hash 的一部分），
// 前端首帧就能直接渲染锁层。窗口复用后 URL 不再更新，后续状态变化由
// lock:changed 事件同步，所以这里只是首帧兜底。
//
// 窗口排版浮层例外：它锁定期间照常可用（只对别的应用贴边/等分，不读 QuickDock
// 数据），前端对 #/window-manager 也不渲染锁层。若给它也带上 locked=1，
// index.html 会保留启动遮罩等 LockStatus 回来，白白多闪一下遮罩。
func lockAwareURL(path string) string {
	if !lock.IsLocked() || strings.HasPrefix(path, "/#/window-manager") {
		return path
	}
	return "/?locked=1" + strings.TrimPrefix(path, "/")
}

// 单实例检查已迁移到 Wails v3 框架：main.go 中 application.Options.SingleInstance。
// 框架实现为 CreateMutex + 隐藏事件窗口：二次启动自动通知首实例（OnSecondInstanceLaunch
// 回调里把主窗口带到前台）后以 ExitCode 退出，等价于旧的 CreateMutexW + EnumWindows 方案。

// clipboardWinLock 保护剪贴板窗口的懒创建（与 paletteWinLock 同模式）
var clipboardWinLock sync.Mutex

// winmgrWinLock 保护窗口管理浮窗的懒创建（与 clipboardWinLock 同模式）
var winmgrWinLock sync.Mutex
var winmgrWin *application.WebviewWindow

// sshWinLock 保护 SSH 终端窗口的懒创建（与 clipboardWinLock 同模式）
var sshWinLock sync.Mutex
var sshWin *application.WebviewWindow

// editorWinLock 保护内置编辑器窗口的懒创建（与 sshWinLock 同模式）
var editorWinLock sync.Mutex
var editorWin *application.WebviewWindow

// editorDropFn 把「拖进编辑器窗口的文件」转成「授权 + 打开标签」，
// 由 main.go 在创建 EditorService 之后注入。
//
// 为什么用包级变量：编辑器窗口是懒创建的，注册 WindowFilesDropped 的位置
// （initEditorWindow）拿不到 main() 里的 editorSvc，而窗口工厂签名又不该只为
// 这一个用途加参数。同 winPosKV 的处理方式。
var editorDropFn func(paths []string)

// currentThemeDark 记录当前 App 主题（默认深色，与 style.css 默认档一致）。
// ApplyTheme 由前端在挂载与切换主题时调用，经 ApplyFloatingThemeFn 更新这里；
// 之后懒创建的浮窗直接读它取底色，避免浅色主题下首帧露出写死的深色块。
var currentThemeDark atomic.Bool

// floatingWindowBackground 返回浮窗建窗时应使用的底色。
// 必须与 services.WindowBackground / style.css --color-bg-primary 同源。
func floatingWindowBackground() application.RGBA {
	return services.WindowBackground(currentThemeDark.Load())
}

// ApplyFloatingTheme 把主题同步到 main 包持有的全部独立浮窗。
// 注入到 AppService.ApplyFloatingThemeFn，由 ApplyTheme 调用。
// palette 窗口刻意用 Alpha=1 透明底（靠系统材质透出），不参与实色底色同步。
func ApplyFloatingTheme(isDark bool) {
	currentThemeDark.Store(isDark)
	bg := services.WindowBackground(isDark)
	for _, win := range []*application.WebviewWindow{clipboardWin, noteWin, winmgrWin, sshWin} {
		if win != nil {
			win.SetBackgroundColour(bg)
		}
	}
}

// ===== WebView2 优化配置（全局，所有窗口共享）=====

// memoryOptimizedArgs 减少 WebView2 内存/进程数量的 Chromium 标志
// 这些标志传递给全局 WebView2 浏览器进程，影响所有窗口。
//
// 注意（2026-09-18 修正，修复"时间一长页面空白"）：
//   - 已移除 --in-process-gpu：该标志把 GPU 进程合并进浏览器进程。一旦 GPU 出故障，
//     整个浏览器进程会死，本应用所有 WebView2 窗口一起永久白屏且无法恢复（Wails v3
//     未挂 ProcessFailed 恢复）。改为 GPU 独立进程后，GPU 故障可被 WebView2 重启，不再连坐。
//   - 已移除 --renderer-process-limit=4：该限制让主窗口/浮窗/插件窗口共用同一渲染进程池，
//     任一渲染进程崩溃会拖垮共用它的其它窗口。移除后每个 WebView2 窗口各自独立渲染进程，
//     崩溃隔离，代价是任务管理器里多几个 msedgewebview2 进程（几 MB/个，可接受）。
//   - 不传 --disable-renderer-backgrounding：让 WebView2 在 PutIsVisible(false) 时
//     自动释放渲染/GPU 资源（后台窗口降级）。
//   - 已解除 Printing 禁用（2026-09-21，为"字帖打印"插件的 window.print()）：
//     Chromium 的 Printing 特性被禁用时 window.print() 变成空操作（不报错、不弹框），
//     插件侧无法自救。该禁用原本只为收敛功能面，与内存优化无关，解除后无额外收益损失。
//     代价：所有 WebView2 窗口（含插件 iframe）都恢复了打印能力，属全局变更。
var memoryOptimizedArgs = []string{
	"--disable-features=msSmartScreenProtection,Translate,ReadingList,MediaSessionService,NotificationService,PasswordManager,ChromeWhatsNewUI",
	"--disable-sync",
	"--disable-background-networking",
	"--disable-background-timer-throttling",
	"--disable-extensions",
	"--disable-component-update",
	"--disable-default-apps",
	"--mute-audio",
	"--autoplay-policy=user-gesture-required",
}

// disabledFeatures 禁用的 Chromium 特性
// 注意：不含 Printing——字帖打印插件需要 window.print()，见上方 memoryOptimizedArgs 注释。
var disabledFeatures = []string{
	"msSmartScreenProtection",
	"Translate",
	"ReadingList",
}

// ===== 窗口材质（Mica / Acrylic）=====

// floatingWindowBackdropEnabled 控制四个无边框浮窗（剪贴板 / 笔记 / 命令面板 /
// 窗口管理）是否套系统材质（Acrylic）。**开启**，配套措施有三条，缺一不可：
//
//  1. 首次唤起等首帧：浮窗是懒创建的，第一次按热键才建 WebView2 + 加载整套 SPA。
//     窗口是 Translucent（chromium 底色 (0,0,0,0)），若建完立刻 Show，DWM 会先
//     合成一帧只有 Acrylic、没有内容的空窗。newFloatingWindowOnMainThread 里的
//     waitFloatingFirstPaint 把首次 Show 推到首帧画完（超时兜底，见该函数注释）。
//  2. 隐藏系统红 ×：Win11 会给「设了 DWM 材质的 Frameless 窗口」画回原生关闭
//     按钮，stripGhostCaptionButtons 移除 WS_SYSMENU（代价：浮窗不再响应 Alt+F4）。
//  3. 前端 App.vue 按 effective 给浮窗也加 .qd-backdrop，根背景转透明让材质透出；
//     否则只露出 chromium 的实色底，是半吊子样式。
//
// 仍需如实说明的边界：Wails v3 的 hide() 除了 SW_HIDE 还会调 chromium.Hide()，
// show() 先 SW_SHOW 容器、再 chromium.Show()。因此**每次** Hide/Show 复用时
// WebView2 合成层都会断开重连，那一次重连会丢一帧内容。实测这一帧在深色与浅色
// 主题下都是**纯白**（与材质、BackgroundColour 无关：它画在 WebView2 子窗口内部，
// 压在我们客户区之上），所以不能靠调底色或补写材质盖掉。
// 现在的处理在 platform.ShowFloatingWindow：Show 之前先把窗口挪到屏幕外，让重连的
// 那一帧落在用户看不到的地方，90ms 后移回目标位置。详见 windowshow_windows.go。
// 不能改成「不调 chromium.Hide()」——那会重新引入 Wails 特意修过的
// DirectComposition 输入死区（桌面右键点不动）。
const floatingWindowBackdropEnabled = true

// firstPaintWaitTimeout 是「浮窗首次唤起等首帧」的兜底上限。
// WebView2 新建 + SPA 首屏渲染实测 100~300ms；runtime ready 事件到了就立刻放行，
// 超时也必须放行，否则任何加载异常都会表现为「按了热键没反应」（项目踩过这个坑）。
const firstPaintWaitTimeout = 300 * time.Millisecond

// firstPaintSettle 是 runtime ready 之后额外留的一点点余量：
// wails:runtime:ready 只说明 Wails 注入完成，Vue 挂载与首个 paint 还在随后一两帧里。
const firstPaintSettle = 40 * time.Millisecond

// skipFirstPaintWait 供「启动预建」路径使用：预建跑在主线程的 InvokeAsync 回调里，
// 在那里等 WindowRuntimeReady 会把消息循环堵死（该事件的关闭恰恰依赖消息循环派发），
// 只能走满 300ms 超时，表现为启动后主窗口卡一下。预建本来就不 Show，不需要门控。
// 只在预建回调执行期间置位，其余路径（热键首次唤起，跑在 goroutine）正常等待。
var skipFirstPaintWait atomic.Bool

// waitFloatingFirstPaint 只在窗口「懒创建」那一次被调用，等 WebView2 把首帧画出来
// 再让调用方 Show()。Hide/Show 复用不会再走这里，所以后续唤起**没有**额外等待。
//
// 用 Wails 的 WindowRuntimeReady（前端 wails:runtime:ready 触发）而不是自定义前端
// 事件：Go 侧内部事件，不依赖 bindings 是否重新生成，也不会因为浮窗组件还没订阅
// 而漏掉。事件在 NewWithOptions 返回后注册，理论上极快导航可能抢先触发，故必须
// 配 300ms 超时；即使漏事件，最坏也只是首次多等 300ms，不会卡住热键。
func waitFloatingFirstPaint(win *application.WebviewWindow) {
	if win == nil || !floatingWindowBackdropEnabled ||
		platform.EffectiveWindowBackdrop() == platform.BackdropOff ||
		skipFirstPaintWait.Load() {
		return
	}
	ready := make(chan struct{})
	var once sync.Once
	win.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		once.Do(func() { close(ready) })
	})
	select {
	case <-ready:
		time.Sleep(firstPaintSettle)
	case <-time.After(firstPaintWaitTimeout):
	}
}

// applyWindowBackdrop 按本次启动生效的材质给窗口选项套上系统半透明材质。
//
// 生效值由 main() 里的 platform.ResolveWindowBackdrop() 判定并缓存：Win10 /
// 非 Windows / 设置「关」时恒为 off，本函数直接返回，窗口保持原来的
// BackgroundTypeSolid + 实色 —— 这条路径与加材质功能之前完全一致。
//
// 主窗口 / SSH / 四个浮窗 / 插件独立窗口**统一跟随用户选的档位**
// （mica / acrylic / tabbed）；档位映射只有一份，在 platform.ApplyWindowBackdrop。
// floating 参数只用于 floatingWindowBackdropEnabled 这个总开关。
//
// 这里是**保留式赋值** opts.Windows.BackdropType，不整字段覆盖 WindowsWindow：
// 浮窗的 HiddenOnTaskbar 等属性由 applyWindowPlatformOptions 单独设置，
// 整字段覆盖会把它们冲掉（旧的 applyWindowPlatformOptions 正是这么写的）。
func applyWindowBackdrop(opts *application.WebviewWindowOptions, floating bool) {
	if floating && !floatingWindowBackdropEnabled {
		return
	}
	platform.ApplyWindowBackdrop(opts)
}

// ===== 浮窗位置记忆（kvstore Service 持久化，main.go 注入）=====

var winPosKV *kvstore.KVStoreService

// saveWinPos 记录浮窗位置；失败静默（位置记忆属锦上添花，不值得打扰用户）。
func saveWinPos(key string, x, y int) {
	if winPosKV == nil {
		return
	}
	_ = winPosKV.Set("winpos/"+key, map[string]any{"x": x, "y": y})
}

// saveWinSize 记录可缩放浮窗的宽高（DIP）。仅剪贴板浮窗调用：
// 其它定尺寸浮窗（笔记/命令面板/窗口管理）布局按固定宽高设计，拖大反而会变形。
func saveWinSize(key string, w, h int) {
	if winPosKV == nil || w <= 0 || h <= 0 {
		return
	}
	_ = winPosKV.Set("winsize/"+key, map[string]any{"w": w, "h": h})
}

// loadWinSize 读取记忆的浮窗宽高；缺失或明显越界（换屏/缩放变更）时忽略回默认。
func loadWinSize(key string) (int, int, bool) {
	if winPosKV == nil {
		return 0, 0, false
	}
	m, ok := winPosKV.Get("winsize/" + key).(map[string]any)
	if !ok {
		return 0, 0, false
	}
	toInt := func(v any) (int, bool) {
		switch n := v.(type) {
		case float64:
			return int(n), true
		case int:
			return n, true
		}
		return 0, false
	}
	w, okw := toInt(m["w"])
	h, okh := toInt(m["h"])
	if !okw || !okh {
		return 0, 0, false
	}
	minW, minH := int(360*uiZoom), int(360*uiZoom)
	maxW, maxH := int(2400*uiZoom), int(1800*uiZoom)
	if w < minW || w > maxW || h < minH || h > maxH {
		return 0, 0, false
	}
	return w, h, true
}

// loadWinPos 读取并校验浮窗位置：越出所有屏幕（拔掉外接显示器等场景）时
// 按最近屏幕收拢，避免窗口"消失"在不可达坐标。
func loadWinPos(app *application.App, key string, w, h int) (int, int, bool) {
	if winPosKV == nil {
		return 0, 0, false
	}
	raw := winPosKV.Get("winpos/" + key)
	m, ok := raw.(map[string]any)
	if !ok {
		return 0, 0, false
	}
	toInt := func(v any) (int, bool) {
		switch n := v.(type) {
		case float64:
			return int(n), true
		case int:
			return n, true
		}
		return 0, false
	}
	x, okx := toInt(m["x"])
	y, oky := toInt(m["y"])
	if !okx || !oky {
		return 0, 0, false
	}
	x, y = clampWinPos(app, x, y, w, h)
	return x, y, true
}

// clampWinPos 把坐标收拢到中心点命中的屏幕（未命中取中心最近屏），
// 坐标空间与框架窗口一致（Bounds 为 DIP）。
func clampWinPos(app *application.App, x, y, w, h int) (int, int) {
	if app == nil {
		return x, y
	}
	screens := app.Screen.GetAll()
	if len(screens) == 0 {
		return x, y
	}
	cx, cy := x+w/2, y+h/2
	best, bestDist := 0, int64(1)<<62
	for i, s := range screens {
		b := s.Bounds
		if cx >= b.X && cx < b.X+b.Width && cy >= b.Y && cy < b.Y+b.Height {
			best = i
			break
		}
		mbx, mby := b.X+b.Width/2, b.Y+b.Height/2
		dx, dy := cx-mbx, cy-mby
		if d := int64(dx)*int64(dx) + int64(dy)*int64(dy); d < bestDist {
			bestDist = d
			best = i
		}
	}
	b := screens[best].Bounds
	if x < b.X {
		x = b.X
	}
	if y < b.Y {
		y = b.Y
	}
	if x+w > b.X+b.Width {
		x = b.X + b.Width - w
	}
	if y+h > b.Y+b.Height {
		y = b.Y + b.Height - h
	}
	return x, y
}

// saveAllFloatingPositions 退出前统一保存三个浮窗的当前位置（未创建则跳过）。
func saveAllFloatingPositions() {
	// 构造 entry 切片前先各自持锁读取全局窗口指针：直接在切片字面量里读 clipboardWin 等全局变量
	// 未持锁，会与窗口创建/销毁 goroutine 的写发生 data race（指针读/写非原子）。
	clipboardWinLock.Lock()
	clipboardW := clipboardWin
	clipboardWinLock.Unlock()
	paletteWinLock.Lock()
	paletteW := paletteWin
	paletteWinLock.Unlock()
	noteWinLock.Lock()
	noteW := noteWin
	noteWinLock.Unlock()
	winmgrWinLock.Lock()
	winmgrW := winmgrWin
	winmgrWinLock.Unlock()
	type entry struct {
		key string
		w   *application.WebviewWindow
	}
	for _, e := range []entry{
		{"clipboard", clipboardW},
		{"palette", paletteW},
		{"note", noteW},
		{"winmgr", winmgrW},
	} {
		if e.w == nil {
			continue
		}
		x, y := e.w.Position()
		saveWinPos(e.key, x, y)
		if e.key == "clipboard" {
			w, h := e.w.Size()
			saveWinSize(e.key, w, h)
		}
	}
}

// applySavedWinPos 若有记忆位置则写入选项（含越界校正）。
func applySavedWinPos(app *application.App, opts *application.WebviewWindowOptions, key string) {
	if x, y, ok := loadWinPos(app, key, opts.Width, opts.Height); ok {
		opts.X, opts.Y = x, y
	}
}

// refreshLocalizedTitles 语言切换后刷新已创建窗口的标题。
//
// 标题在建窗时经 uiText 生成，语言切换不会重建窗口，已存在的窗口会停在旧语言。
// 这里把五个自建窗口都刷一遍：SSH 是有边框标题栏的窗口，用户直接可见；其余四个
// 无边框浮窗标题虽不显示，但任务栏 / 系统枚举窗口时仍用到，一并更新无副作用。
// 未创建的窗口跳过——下次懒创建时自然用新语言的标题。
//
// 调用时机见 tray.go 对 quickdock:locale-changed 事件的订阅。
func refreshLocalizedTitles() {
	// 每个窗口引用都要持各自的锁取，理由同 saveAllFloatingPositions：
	// 直接读包级变量会与懒创建 goroutine 的写构成 data race。
	clipboardWinLock.Lock()
	clipboardW := clipboardWin
	clipboardWinLock.Unlock()
	paletteWinLock.Lock()
	paletteW := paletteWin
	paletteWinLock.Unlock()
	noteWinLock.Lock()
	noteW := noteWin
	noteWinLock.Unlock()
	winmgrWinLock.Lock()
	winmgrW := winmgrWin
	winmgrWinLock.Unlock()
	sshWinLock.Lock()
	sshW := sshWin
	sshWinLock.Unlock()

	for _, e := range []struct {
		title string
		win   *application.WebviewWindow
	}{
		{uiText("快启坞 - 剪贴板", "QuickDock - Clipboard"), clipboardW},
		{uiText("快启坞 - 笔记", "QuickDock - Notes"), noteW},
		{uiText("快启坞 - SSH", "QuickDock - SSH"), sshW},
		{uiText("快启坞 - 窗口管理", "QuickDock - Window Manager"), winmgrW},
		{uiText("快启坞 - 命令面板", "QuickDock - Command Palette"), paletteW},
	} {
		if e.win != nil {
			e.win.SetTitle(e.title)
		}
	}
}

// ===== 延迟窗口工厂 =====

// hideOnCloseHook 返回一个 WindowClosing 钩子：默认取消关闭并隐藏窗口，
// 仅当「真退出」标记置位（托盘退出/更新重启）时才放行销毁。
//
// 必须用 RegisterHook 而不能是 OnWindowEvent，原因见 initSshWindow 的长注释：
// Wails 建窗时就给自己注册了一个 WindowClosing 监听，那个监听无条件销毁窗口；
// 普通监听器各自起 goroutine 并发派发，谁先跑完不可控，于是 Cancel() 经常晚一步——
// 窗口已被销毁并从 Window 列表摘除，随后执行的 Hide() 又把 options.Hidden 置回 true，
// 下次 Show() 走「已销毁 → Run()」分支重建出一个看不见的窗口。
// 表现就是「关掉后再点热键/侧栏完全没反应」，要重启进程才恢复。
//
// onHide 在真正隐藏前调用，用于清窗口标志位、发 before-hide 事件等各窗口自己的收尾。
// 这里刻意不做超时/重试：竞态的根源是派发顺序，Hook 的同步语义才是解药。
func hideOnCloseHook(onHide func()) func(event *application.WindowEvent) {
	return func(event *application.WindowEvent) {
		if trayQuitRequested.Load() {
			return // 真退出：放行销毁，否则托盘退出时窗口会拦着不让关
		}
		event.Cancel()
		if onHide != nil {
			onHide()
		}
	}
}

// hideAllFloatingWindows 收起全部浮窗（锁定触发时由 services 注入回调调用）。
//
// 只处理已经创建出来的窗口：getXxxWindow 是懒创建工厂，为了隐藏去调它会把从没
// 打开过的窗口建出来（还带一次 300ms 的首次绘制等待），完全没必要——没创建的窗口
// 本来就不在屏幕上。
//
// 只 Hide 不销毁：SSH 会话在 Go 侧保持连接、笔记草稿留在前端内存里、命令面板的
// 输入也还在，解锁后按热键重开就是原样。按方案约定也不自动恢复，避免解锁瞬间
// 弹出一堆窗口。
func hideAllFloatingWindows() {
	// 先各自持锁取出指针再统一操作：与 saveAllFloatingPositions 同理由，
	// 直接读全局变量会和窗口创建/销毁 goroutine 的写构成 data race。
	clipboardWinLock.Lock()
	clipboardW := clipboardWin
	clipboardWinLock.Unlock()
	paletteWinLock.Lock()
	paletteW := paletteWin
	paletteWinLock.Unlock()
	noteWinLock.Lock()
	noteW := noteWin
	noteWinLock.Unlock()
	winmgrWinLock.Lock()
	winmgrW := winmgrWin
	winmgrWinLock.Unlock()
	sshWinLock.Lock()
	sshW := sshWin
	sshWinLock.Unlock()

	if clipboardW != nil {
		// 与失焦隐藏保持一致：先让前端复位滚动位置，再收起
		if a := getHotkeyApp(); a != nil {
			a.Event.Emit("clipboard:before-hide")
		}
		clipboardW.Hide()
	}
	// 命令面板走服务方法：它要同步 Flags.Palette，否则解锁后热键会判成「面板还开着」
	// 而走隐藏分支，表现为第一次按 Ctrl+K 没反应。
	if paletteW != nil {
		if svc := appSvc.Load(); svc != nil {
			svc.HidePaletteWindow()
		} else {
			paletteW.Hide()
		}
	}
	if noteW != nil {
		noteW.Hide()
	}
	if winmgrW != nil {
		winmgrW.Hide()
	}
	if sshW != nil {
		sshW.Hide()
	}

	windowFlags.Clipboard.Store(false)
	windowFlags.Note.Store(false)
	windowFlags.Winmgr.Store(false)
	logger.I("[lock] 已收起全部浮窗")
}

// hideFloatingWindow 是四个浮窗（剪贴板/笔记/命令面板/窗口管理）共用的失焦隐藏逻辑：
// 记位置 → 清标志位 → 隐藏。closeHook 额外复用它，保证 Alt+F4 与失焦两条路径
// 收尾完全一致，不会出现「Alt+F4 关掉后标志位还留着，热键以为它开着」的状态错位。
func hideFloatingWindow(win *application.WebviewWindow, posKey string, flag *atomic.Bool) func() {
	return func() {
		x, y := win.Position()
		saveWinPos(posKey, x, y)
		if flag != nil {
			flag.Store(false)
		}
		win.Hide()
	}
}

// initClipboardWindow 创建剪贴板独立窗口（延迟初始化）
func initClipboardWindow(app *application.App) *application.WebviewWindow {
	opts := application.WebviewWindowOptions{
		Title:            uiText("快启坞 - 剪贴板", "QuickDock - Clipboard"),
		Width:            clipWinWidth,
		Height:           clipWinHeight,
		// 无边框 Wails v3 窗口保留 WS_OVERLAPPEDWINDOW，边缘可拖拽缩放（与编辑器同）。
		// 给最小尺寸免得拖到只剩一条缝；宽高记忆见 winsize/clipboard。
		MinWidth:         int(400 * uiZoom),
		MinHeight:        int(400 * uiZoom),
		Frameless:        true,
		AlwaysOnTop:      true,
		BackgroundColour: floatingWindowBackground(),
		URL:              lockAwareURL("/#/clipboard"),
		Zoom:             uiZoom,

		// 关掉 WebView2 原生右键菜单（返回 / 刷新 / 另存为 / 打印 / 更多工具）。
		// dev 下框架强制开启默认菜单供调试，正式包由本开关关闭；详见 main.go。
		DefaultContextMenuDisabled: true,
	}
	if w, h, ok := loadWinSize("clipboard"); ok {
		opts.Width, opts.Height = w, h
	}
	applyWindowPlatformOptions(&opts)
	applySavedWinPos(app, &opts, "clipboard")
	win := app.Window.NewWithOptions(opts)
	logWindowCreated("floating", opts.Title)
	stripGhostCaptionButtons(win)
	keepBackdropOnShow(win)
	win.Hide()
	// 拖拽边缘改大小即落盘，下次唤起沿用；ShowFloatingWindow 只按当前物理尺寸居中，
	// 不会把用户拖大的窗口重置回默认值。
	win.RegisterHook(events.Common.WindowDidResize, func(*application.WindowEvent) {
		w, h := win.Size()
		saveWinSize("clipboard", w, h)
	})
	// 剪贴板比其它浮窗多一步：隐藏前要通知前端落盘，否则剪贴板内容会丢。
	hide := hideFloatingWindow(win, "clipboard", &windowFlags.Clipboard)
	hideWithSize := func() {
		w, h := win.Size()
		saveWinSize("clipboard", w, h)
		hide()
	}
	win.OnWindowEvent(events.Common.WindowLostFocus, func(event *application.WindowEvent) {
		if a := getHotkeyApp(); a != nil {
			a.Event.Emit("clipboard:before-hide")
		}
		hideWithSize()
	})
	// Alt+F4 / 系统关闭会触发真实销毁；若此时直接销毁，缓存的指针不会被清空，
	// 之后对应热键仍返回已销毁的窗口、无法恢复，只能重启。因此默认取消关闭并改为隐藏，
	// 仅当「真退出」标记置位（托盘退出/更新重启）时才放行。用 Hook 而非监听器，理由见 hideOnCloseHook。
	win.RegisterHook(events.Common.WindowClosing, hideOnCloseHook(func() {
		if a := getHotkeyApp(); a != nil {
			a.Event.Emit("clipboard:before-hide")
		}
		hideWithSize()
	}))
	return win
}

// initNoteWindow 创建笔记独立窗口（延迟初始化，独立于剪贴板/命令面板）
func initNoteWindow(app *application.App) *application.WebviewWindow {
	opts := application.WebviewWindowOptions{
		Title:            uiText("快启坞 - 笔记", "QuickDock - Notes"),
		Width:            clipWinWidth,
		Height:           clipWinHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		BackgroundColour: floatingWindowBackground(),
		URL:              lockAwareURL("/#/note"),
		Zoom:             uiZoom,

		// 关掉 WebView2 原生右键菜单（返回 / 刷新 / 另存为 / 打印 / 更多工具）。
		// dev 下框架强制开启默认菜单供调试，正式包由本开关关闭；详见 main.go。
		DefaultContextMenuDisabled: true,
	}
	applyWindowPlatformOptions(&opts)
	applySavedWinPos(app, &opts, "note")
	win := app.Window.NewWithOptions(opts)
	logWindowCreated("floating", opts.Title)
	stripGhostCaptionButtons(win)
	keepBackdropOnShow(win)
	win.Hide()
	hide := hideFloatingWindow(win, "note", &windowFlags.Note)
	win.OnWindowEvent(events.Common.WindowLostFocus, func(event *application.WindowEvent) {
		hide()
	})
	// 同剪贴板窗口：默认取消 Alt+F4 销毁并隐藏，仅真退出时放行。理由见 hideOnCloseHook。
	win.RegisterHook(events.Common.WindowClosing, hideOnCloseHook(hide))
	return win
}

// initSshWindow 创建 SSH 终端独立窗口（延迟初始化）。
//
// 形态参考 DSH 窗口（internal/dsh/dsh_runtime.go 的 createDSHWindow）：面积大、
// 有边框、可缩放、显示在任务栏。与上面四个浮窗刻意不同：
//
//  1. 有边框、可缩放（Frameless=false + MinWidth/MinHeight）。终端是长会话工作台，
//     用户会一边看文档一边敲命令、会拉大窗口看日志，固定尺寸不可接受。
//  2. 失焦不隐藏。浮窗的「失焦即 Hide」套在终端上，会导致点到浏览器复制一条命令
//     窗口就消失，完全没法用。这里只在失焦时保存位置。
//  3. 显示在任务栏（显式 HiddenOnTaskbar:false，不调 applyWindowPlatformOptions）。
//     它是主窗口之外唯一需要 Alt+Tab / 点击任务栏切回的窗口；隐藏会让用户无从下手。
//
// 关闭 = 隐藏复用（与四个浮窗一致），不是销毁。
//
// 曾经为省内存改成「关闭即销毁」：SSH 页是常驻重页面，WebView / xterm 实例 /
// 整棵 Vue 子树一直留着确实占内存；会话本身在 Go 侧 Manager、关窗不断连，重建时
// restoreTabs() 按 sessionId 接回终端（滚动缓冲由后端回放补齐），看起来代价可控。
// 但实测每次关掉再点开都要重新建 WebView2 + 重新加载整个 SPA + 重放会话，
// 侧栏得转圈一两秒（App.vue 的 sshOpening 就是为盖住这段空窗期加的），
// 比浮窗 Hide 复用的秒开差得明显。按用户反馈改回 Hide 复用：
//   - 包级引用不清空，GetSshWindow() 直接返回既有窗口 Show + Focus；
//   - Vue 不会重新 mount，滚动缓冲和终端状态原样保留，连回放都省了；
//   - 清单 / 会话状态靠 OpenSshWindow() 每次唤回时发的 quickdock:ssh:shown 刷新。
//
// 代价就是上面那笔常驻内存；进程退出时窗口随进程一起释放。
//
// 真退出（托盘退出 / 更新重启）时 hook 放行销毁，不做 Cancel。
func initSshWindow(app *application.App) *application.WebviewWindow {
	opts := application.WebviewWindowOptions{
		Title:  uiText("快启坞 - SSH", "QuickDock - SSH"),
		Width:  sshWinWidth,
		Height: sshWinHeight,
		// 按 uiZoom 放大：否则 1.15 缩放下把窗口拖到最小时，80 列终端仍会被裁。
		MinWidth:         int(640 * uiZoom),
		MinHeight:        int(420 * uiZoom),
		Frameless:        false,
		AlwaysOnTop:      false,
		BackgroundColour: floatingWindowBackground(),
		Windows:          application.WindowsWindow{HiddenOnTaskbar: false},
		URL:              lockAwareURL("/#/ssh"),
		Zoom:             uiZoom,
		// 建窗即隐藏，理由同 applyWindowPlatformOptions：SSH 也用保存的位置，
		// 让 Wails 先按可见创建会在屏幕内闪一帧再被 Hide()。
		Hidden: true,

		// 同上：关掉 WebView2 原生右键菜单（终端有自己的复制/粘贴菜单）。
		// dev 下走框架默认菜单，右键「检查」仍可用。
		DefaultContextMenuDisabled: true,
	}
	// SSH 与插件/DSH 窗口不同：它加载的是本应用主 SPA（App.vue 会跑），所以也要
	// 套同一套材质，否则前端加了 qd-backdrop、窗口却还是实色，两边对不上。
	// 用常驻窗口档位（用户选的那个），不是浮窗的 Acrylic。
	applyWindowBackdrop(&opts, false)
	applySavedWinPos(app, &opts, "ssh")
	win := app.Window.NewWithOptions(opts)
	logWindowCreated("floating", opts.Title)
	win.Hide()
	win.OnWindowEvent(events.Common.WindowLostFocus, func(event *application.WindowEvent) {
		// 只记位置，不隐藏（与浮窗相反，见函数注释）。
		x, y := win.Position()
		saveWinPos("ssh", x, y)
	})
	// 关闭必须用 RegisterHook，不能用 OnWindowEvent：Wails 建窗时自注册的
	// WindowClosing 监听会无条件销毁窗口，普通监听器并发派发时 Cancel() 常常晚一步。
	// 根因分析见 hideOnCloseHook 的注释（四个浮窗是同一个 bug）。
	//
	// 没直接复用 hideOnCloseHook，只因为它不会在真退出时保存位置；语义与浮窗一致：
	// Cancel 关闭 + Hide，**不清空 sshWin 引用**（下次秒开就靠它）。
	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		x, y := win.Position()
		saveWinPos("ssh", x, y)
		// 隐藏超时自动销毁（见 sweepHiddenWorkbenchWindows）：置位后放行销毁，
		// 不 Cancel。必须在这里清全局指针——hook 同步先跑，框架那个销毁 listener
		// 在其后异步执行；指针清早了的话（发起方清），热键在销毁完成前取到旧指针。
		if sshAutoDestroying.Load() {
			sshAutoDestroying.Store(false)
			sshWinLock.Lock()
			if sshWin == win {
				sshWin = nil
			}
			sshWinLock.Unlock()
			logger.I("[窗口] SSH 窗口已隐藏超时，自动销毁（会话仍在 Go 侧保持，重开自动接回终端）")
			return
		}
		if trayQuitRequested.Load() {
			return // 真退出：放行销毁，进程即将结束
		}
		event.Cancel()
		win.Hide()
	})
	return win
}

// initEditorWindow 创建内置编辑器窗口（延迟初始化）。
//
// 与 SSH 窗口一样是「任务栏可见 / 可缩放 / 关闭即隐藏复用」的工作台窗口，
// 理由同 initSshWindow：编辑器是「主窗口旁边长期开着改文件」的地方，
// 失焦即隐或固定尺寸都会让「一边看文档一边改」变得不可能。
//
// **唯一不同：编辑器是无边框窗口**。菜单要并进系统标题栏那一行（见前端
// editor/EditorTitleBar.vue），有原生标题栏就做不到——那一行是 DWM 画的，
// 里面塞不进 HTML。Wails v3 的 Frameless 用的是「保留 WS_OVERLAPPEDWINDOW
// 样式 + WM_NCCALCSIZE 把客户区撑满」的做法，所以阴影、圆角、贴边分屏、
// 最小化动画、以及前端的八向边框拖拽都还在，只是标题栏换成了自己画的。
func initEditorWindow(app *application.App) *application.WebviewWindow {
	opts := application.WebviewWindowOptions{
		Title:            uiText("快启坞 - 编辑器", "QuickDock - Editor"),
		Width:            editorWinWidth,
		Height:           editorWinHeight,
		MinWidth:         int(720 * uiZoom),
		MinHeight:        int(480 * uiZoom),
		Frameless:        true,
		AlwaysOnTop:      false,
		BackgroundColour: floatingWindowBackground(),
		Windows:          application.WindowsWindow{HiddenOnTaskbar: false},
		URL:              lockAwareURL("/#/editor"),
		Zoom:             uiZoom,
		// 建窗即隐藏：与 SSH 同理，先可见创建会在屏幕内闪一帧再被 Hide。
		Hidden: true,

		// 拖文件进来直接开标签。WebView2 的 dataTransfer.files 只给文件名，
		// 真实路径必须由宿主事件带回来（同主窗口置物架，见 main.go 的注释）。
		EnableFileDrop: true,

		DefaultContextMenuDisabled: true,
	}
	// 不套系统材质（SSH 窗口套了，这里刻意不同）：Win11 会给「有 DWM 材质的
	// 无边框窗口」画回原生关闭按钮，要去掉就得 stripGhostCaptionButtons 摘掉
	// WS_SYSMENU，代价是该窗口不再响应 Alt+F4 与系统菜单。编辑器是常驻工作台，
	// Alt+F4 比一条材质值钱；而且 EditorPage 的根背景是实色的 bg-primary，
	// 材质本来就透不出来，两边视觉上没有区别。
	applySavedWinPos(app, &opts, "editor")
	win := app.Window.NewWithOptions(opts)
	logWindowCreated("floating", opts.Title)
	win.Hide()
	win.OnWindowEvent(events.Common.WindowLostFocus, func(event *application.WindowEvent) {
		// 只记位置，不隐藏（与浮窗相反）。
		x, y := win.Position()
		saveWinPos("editor", x, y)
	})
	// 关闭 = 隐藏复用，理由与坑同 SSH 窗口（普通监听器 Cancel 常常晚一步）。
	// 隐藏超时自动销毁的分支也与 SSH 同构：置位后放行并在 hook 同步段内清指针，
	// 编辑器有额外的脏标签闸（扫掠侧 editor.DirtyCount() == 0 才发起）。
	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		x, y := win.Position()
		saveWinPos("editor", x, y)
		if editorAutoDestroying.Load() {
			editorAutoDestroying.Store(false)
			editorWinLock.Lock()
			if editorWin == win {
				editorWin = nil
			}
			editorWinLock.Unlock()
			logger.I("[窗口] 编辑器窗口已隐藏超时且无未保存内容，自动销毁（标签列表由会话持久化恢复）")
			return
		}
		if trayQuitRequested.Load() {
			return // 真退出：放行销毁
		}
		event.Cancel()
		win.Hide()
	})
	// 拖入文件 = 打开标签。投递目标由前端在编辑器根节点标 data-file-drop-target
	// （只有标了的元素会被 Wails 认作落点），这里再按 id 确认一次，避免别处
	// 误加标记时把路径塞给编辑器。
	//
	// 必须用 OnWindowEvent，不能用 RegisterHook：Wails v3.0.0 的拖放派发走
	// WebviewWindow.handleDragAndDropMessage，那里只遍历 eventListeners
	// （OnWindowEvent 写的那张表），完全绕开 eventHooks（RegisterHook 写的表），
	// 所以 hook 注册在这个事件上收不到任何回调——注册成功、编译通过、就是不触发。
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		files := event.Context().DroppedFiles()
		if len(files) == 0 {
			return
		}
		details := event.Context().DropTargetDetails()
		if !elementIs(details, "ed-drop", "ed-root") {
			// 落点判定失败时打一行，用来区分「事件根本没到」和「到了但没认成落点」：
			// 前者是框架派发问题（见上面的注释），后者是前端标记/布局被改坏了。
			id := ""
			if details != nil {
				id = details.ElementID
			}
			logger.I("[编辑器] 拖放忽略：落点不是编辑区（element=%q）", id)
			return
		}
		if editorDropFn == nil {
			logger.W("[WRN] 编辑器拖放：打开方式尚未注入")
			return
		}
		logger.I("[编辑器] 拖入 %d 个文件，转为打开标签", len(files))
		editorDropFn(files)
	})
	return win
}

// initWinmgrWindow 创建窗口管理浮窗（延迟初始化：9 种布局模板，点格子把当前窗口贴过去）
func initWinmgrWindow(app *application.App) *application.WebviewWindow {
	opts := application.WebviewWindowOptions{
		Title:            uiText("快启坞 - 窗口管理", "QuickDock - Window Manager"),
		Width:            winmgrWinWidth,
		Height:           winmgrWinHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		BackgroundColour: floatingWindowBackground(),
		URL:              lockAwareURL("/#/window-manager"),
		Zoom:             uiZoom,

		// 关掉 WebView2 原生右键菜单（返回 / 刷新 / 另存为 / 打印 / 更多工具）。
		// dev 下框架强制开启默认菜单供调试，正式包由本开关关闭；详见 main.go。
		DefaultContextMenuDisabled: true,
	}
	applyWindowPlatformOptions(&opts)
	applySavedWinPos(app, &opts, "winmgr")
	win := app.Window.NewWithOptions(opts)
	logWindowCreated("floating", opts.Title)
	stripGhostCaptionButtons(win)
	keepBackdropOnShow(win)
	win.Hide()
	hide := hideFloatingWindow(win, "winmgr", &windowFlags.Winmgr)
	win.OnWindowEvent(events.Common.WindowLostFocus, func(event *application.WindowEvent) {
		hide()
	})
	// 同剪贴板窗口：默认取消 Alt+F4 销毁并隐藏，仅真退出时放行。理由见 hideOnCloseHook。
	// 这个窗口尤其需要：它是被 Alt+F4 关得最多的一个，修之前关掉后再唤起会没反应。
	win.RegisterHook(events.Common.WindowClosing, hideOnCloseHook(hide))
	return win
}

// initPaletteWindow 创建命令面板独立窗口（延迟初始化）
func initPaletteWindow(app *application.App) *application.WebviewWindow {
	opts := application.WebviewWindowOptions{
		Title:            uiText("快启坞 - 命令面板", "QuickDock - Command Palette"),
		Width:            paletteWinWidth,
		Height:           paletteWinHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		BackgroundColour: application.RGBA{Red: 0, Green: 0, Blue: 0, Alpha: 1},
		URL:              lockAwareURL("/#/command-palette"),
		Zoom:             uiZoom,

		// 关掉 WebView2 原生右键菜单（返回 / 刷新 / 另存为 / 打印 / 更多工具）。
		// dev 下框架强制开启默认菜单供调试，正式包由本开关关闭；详见 main.go。
		DefaultContextMenuDisabled: true,
	}
	applyWindowPlatformOptions(&opts)
	applySavedWinPos(app, &opts, "palette")
	win := app.Window.NewWithOptions(opts)
	logWindowCreated("floating", opts.Title)
	stripGhostCaptionButtons(win)
	keepBackdropOnShow(win)
	win.Hide()
	win.OnWindowEvent(events.Common.WindowLostFocus, func(event *application.WindowEvent) {
		x, y := win.Position()
		saveWinPos("palette", x, y)
		if foregroundIsOwnedModal() {
			return // 自家模态对话框（文件选择框等）导致失焦，不隐藏
		}
		windowFlags.Palette.Store(false)
		win.Hide()
	})
	// 同剪贴板窗口：默认取消 Alt+F4 销毁并隐藏，仅真退出时放行。理由见 hideOnCloseHook。
	// 失焦路径不能复用 hideFloatingWindow：它要先把位置存下来，再判断是不是自家
	// 模态框导致的失焦（模态框弹出时也要记住位置，只是不隐藏）。
	win.RegisterHook(events.Common.WindowClosing, hideOnCloseHook(hideFloatingWindow(win, "palette", &windowFlags.Palette)))
	return win
}

// quickdockBaseWindowStats 统计主窗口与各浮窗（不含插件独立窗口）的已创建 / 可见数。
// 诊断页「活动窗口数」由 main 注入诊断服务时与插件窗口数相加。
func quickdockBaseWindowStats() (created, visible int) {
	add := func(win *application.WebviewWindow) {
		if win == nil {
			return
		}
		created++
		if win.IsVisible() {
			visible++
		}
	}
	add(GetMainWindow())
	clipboardWinLock.Lock()
	add(clipboardWin)
	clipboardWinLock.Unlock()
	paletteWinLock.Lock()
	add(paletteWin)
	paletteWinLock.Unlock()
	noteWinLock.Lock()
	add(noteWin)
	noteWinLock.Unlock()
	winmgrWinLock.Lock()
	add(winmgrWin)
	winmgrWinLock.Unlock()
	sshWinLock.Lock()
	add(sshWin)
	sshWinLock.Unlock()
	editorWinLock.Lock()
	add(editorWin)
	editorWinLock.Unlock()
	return
}

// quickdockWindowModules 列出内置模块窗口的创建 / 可见状态（诊断页「窗口模块」）。
// 每个已创建窗口对应一个 WebView2 渲染进程；任务管理器里这些进程同名，靠这份清单对号。
// 顺序固定（主窗口在前，其余按浮窗常用度），前端按 id 映射模块名。
func quickdockWindowModules() []diagsvc.WindowModule {
	mods := make([]diagsvc.WindowModule, 0, 6)
	add := func(id string, win *application.WebviewWindow) {
		if win == nil {
			mods = append(mods, diagsvc.WindowModule{ID: id})
			return
		}
		mods = append(mods, diagsvc.WindowModule{ID: id, Created: true, Visible: win.IsVisible()})
	}
	add("main", GetMainWindow())
	clipboardWinLock.Lock()
	clip := clipboardWin
	clipboardWinLock.Unlock()
	add("clipboard", clip)
	paletteWinLock.Lock()
	pal := paletteWin
	paletteWinLock.Unlock()
	add("palette", pal)
	sshWinLock.Lock()
	sshW := sshWin
	sshWinLock.Unlock()
	add("ssh", sshW)
	editorWinLock.Lock()
	ed := editorWin
	editorWinLock.Unlock()
	add("editor", ed)
	winmgrWinLock.Lock()
	wm := winmgrWin
	winmgrWinLock.Unlock()
	add("winmgr", wm)
	return mods
}

// ===== AppService 注入工厂函数 =====

// paletteWindowGetter 返回 AppService 使用的命令面板窗口 getter
func paletteWindowGetter(app *application.App) func() *application.WebviewWindow {
	return func() *application.WebviewWindow {
		paletteWinLock.Lock()
		defer paletteWinLock.Unlock()
		if paletteWin == nil {
			if app == nil {
				return nil
			}
			paletteWin = newFloatingWindowOnMainThread(initPaletteWindow, app)
		}
		return paletteWin
	}
}

// clipboardWindowGetter 返回 AppService 使用的剪贴板窗口 getter
// 由 main.go 注入到 appService.GetClipboardWindow
func clipboardWindowGetter(app *application.App) func() *application.WebviewWindow {
	return func() *application.WebviewWindow {
		clipboardWinLock.Lock()
		defer clipboardWinLock.Unlock()
		if clipboardWin == nil {
			if app == nil {
				return nil
			}
			clipboardWin = newFloatingWindowOnMainThread(initClipboardWindow, app)
		}
		return clipboardWin
	}
}

// noteWindowGetter 返回 AppService 使用的快捷笔记窗口 getter
// 由 main.go 注入到 appService.GetNoteWindow
func noteWindowGetter(app *application.App) func() *application.WebviewWindow {
	return func() *application.WebviewWindow {
		noteWinLock.Lock()
		defer noteWinLock.Unlock()
		if noteWin == nil {
			if app == nil {
				return nil
			}
			noteWin = newFloatingWindowOnMainThread(initNoteWindow, app)
		}
		return noteWin
	}
}

// editorWindowGetter 返回 AppService 使用的编辑器窗口 getter
// 由 main.go 注入到 appService.GetEditorWindow
func editorWindowGetter(app *application.App) func() *application.WebviewWindow {
	return func() *application.WebviewWindow {
		editorWinLock.Lock()
		defer editorWinLock.Unlock()
		if editorWin == nil {
			if app == nil {
				return nil
			}
			editorWin = newFloatingWindowOnMainThread(initEditorWindow, app)
		}
		return editorWin
	}
}

// newFloatingWindowOnMainThread 保证 WebView2 窗口一定在主线程创建。
//
// 热键回调跑在 Wails 的 goroutine 上，直接在那里 app.Window.NewWithOptions 会踩
// Wails v3 的跨线程建窗问题（死锁 / 次级窗口白屏）。原先靠「启动时同步预建三个
// 浮窗」绕开，代价是每个渲染进程空闲也常驻 30–80MB。改成按需创建后由这里补上
// 线程约束：InvokeSyncWithResult 会把创建投递到主线程并同步等结果；若调用方本来
// 就在主线程，Wails 的 dispatchOnMainThread 会直接执行，不会自己等自己死锁。
//
// 建窗后调 waitFloatingFirstPaint：只有「窗口对象从无到有」这一次会经过这里，
// 让首次 Show 落在 WebView2 首帧之后（材质开启时）。窗口复用期间的 Hide/Show
// 不会再创建窗口，也就不会再有任何等待。SSH 同样懒创建，顺带受益于首帧门控，
// 它首次打开慢本来也有一部分花在 SPA 首屏上。
func newFloatingWindowOnMainThread(
	init func(*application.App) *application.WebviewWindow,
	app *application.App,
) *application.WebviewWindow {
	if app == nil {
		return nil
	}
	win := application.InvokeSyncWithResult(func() *application.WebviewWindow {
		return init(app)
	})
	waitFloatingFirstPaint(win)
	return win
}

// InjectWindowGetters 将延迟窗口创建函数注入到 AppService（由 main.go 调用）
// 剪贴板/命令面板窗口均延迟创建，确保都在 app.Run() 之后初始化 WebView2 运行时，
// 避免在主窗口之前预创建导致次级窗口白屏（Wails v3 已知约束）。
func InjectWindowGetters(svc *services.AppService, app *application.App) {
	svc.GetClipboardWindow = clipboardWindowGetter(app)
	svc.GetPaletteWindow = paletteWindowGetter(app)
	svc.GetNoteWindow = noteWindowGetter(app)
	svc.GetWinmgrWindow = winmgrWindowGetter(app)
	svc.GetSshWindow = sshWindowGetter(app)
	svc.GetEditorWindow = editorWindowGetter(app)
}

// ===== 热键回调用的窗口 getter =====

func getClipboardWindow() *application.WebviewWindow {
	clipboardWinLock.Lock()
	defer clipboardWinLock.Unlock()
	if clipboardWin == nil {
		app := getHotkeyApp()
		if app == nil {
			return nil
		}
		clipboardWin = newFloatingWindowOnMainThread(initClipboardWindow, app)
	}
	return clipboardWin
}

func getPaletteWindow() *application.WebviewWindow {
	paletteWinLock.Lock()
	defer paletteWinLock.Unlock()
	if paletteWin == nil {
		app := getHotkeyApp()
		if app == nil {
			return nil
		}
		paletteWin = newFloatingWindowOnMainThread(initPaletteWindow, app)
	}
	return paletteWin
}

// getWinmgrWindow 返回窗口管理浮窗（热键回调用，懒创建）
func getWinmgrWindow() *application.WebviewWindow {
	winmgrWinLock.Lock()
	defer winmgrWinLock.Unlock()
	if winmgrWin == nil {
		app := getHotkeyApp()
		if app == nil {
			return nil
		}
		winmgrWin = newFloatingWindowOnMainThread(initWinmgrWindow, app)
	}
	return winmgrWin
}

// winmgrWindowGetter 返回 AppService 使用的窗口管理浮窗 getter
func winmgrWindowGetter(app *application.App) func() *application.WebviewWindow {
	return func() *application.WebviewWindow {
		winmgrWinLock.Lock()
		defer winmgrWinLock.Unlock()
		if winmgrWin == nil {
			if app == nil {
				return nil
			}
			winmgrWin = newFloatingWindowOnMainThread(initWinmgrWindow, app)
		}
		return winmgrWin
	}
}

// sshWindowGetter 返回 AppService 使用的 SSH 终端窗口 getter。
// 与浮窗一致采用懒创建：SSH 只在用户真正打开时才初始化 WebView2，不拖慢启动。
// 入口只有一个（services/sshx.OpenSshWindow），所以这里不另设包级 getSshWindow——
// 避免出现两条「一个发事件、一个不发」的显示路径。
func sshWindowGetter(app *application.App) func() *application.WebviewWindow {
	return func() *application.WebviewWindow {
		sshWinLock.Lock()
		defer sshWinLock.Unlock()
		if sshWin == nil {
			if app == nil {
				return nil
			}
			sshWin = newFloatingWindowOnMainThread(initSshWindow, app)
		}
		return sshWin
	}
}

// sshServiceRef 保存 SSH 门面服务，供全局热键走与前端完全相同的打开路径。
var sshServiceRef *sshxsvc.SshService

// setSshService 在服务装配完成后注入（见 main.go）。
func setSshService(s *sshxsvc.SshService) { sshServiceRef = s }

// showSshWindow 唤起/前置 SSH 终端窗口（全局热键入口）。
//
// 只转调服务层的 OpenSshWindow，不自己写一套 Show+Focus+Emit：显示逻辑一旦分成两份，
// 迟早会出现「热键打开的不刷新清单、侧栏打开的才刷新」这类不一致。
func showSshWindow() {
	// 锁定期间不弹 SSH 窗口：主机列表、凭据、终端输出都是高敏感数据
	if lockBlocksHotkey() {
		return
	}
	if sshServiceRef == nil {
		logger.W("QuickDock: SSH 服务未就绪，热键忽略")
		return
	}
	sshServiceRef.OpenSshWindow()
}

// showEditorWindow 唤起/前置编辑器窗口（全局热键入口，默认 Ctrl+Alt+E）。
//
// 语义与 SSH 窗口一致：「唤起/前置」而不是「切换」——编辑器里通常有未保存的改动，
// 按一下热键就把窗口藏起来，用户第一反应是「内容没了」。要收起来用最小化或关闭
// （关闭即隐藏，下次按热键还能回来），那是用户明确做过的动作。
//
// 也不在这里自己判断窗口在不在：窗口是懒创建的，Getter 内部负责在主线程建窗，
// 这里再加一层判断只会让「首次按热键」多出一种失败形态。
func showEditorWindow() {
	// 锁定期间不弹编辑器：打开过的文件路径、内容都是敏感信息
	if lockBlocksHotkey() {
		return
	}
	svc := appSvc.Load()
	if svc == nil || svc.GetEditorWindow == nil {
		logger.W("QuickDock: 编辑器窗口未就绪，热键忽略")
		return
	}
	win := svc.GetEditorWindow()
	if win == nil {
		logger.W("QuickDock: 编辑器窗口创建失败，热键忽略")
		return
	}
	// 与 EditorOpenWindow 同一套唤回顺序：最小化时 SW_SHOW 不生效，必须先还原
	win.UnMinimise()
	win.Show()
	win.Focus()
}

// EnsureConfigDir 确保配置目录存在（用于 WebviewUserDataPath）
func EnsureConfigDir() string {
	dir := platform.DefaultConfigDir()
	os.MkdirAll(dir, 0755)
	return dir
}

// ===== 常驻窗口隐藏超时自动销毁（SSH / 编辑器）=====

// winAutoDestroyAfter 窗口连续隐藏多久后销毁；winAutoDestroySweep 扫掠间隔。
//
// 为什么做这件事：SSH / 编辑器是「关闭即隐藏复用」的常驻工作台窗口（秒开靠它），
// 代价是整条重页面（WebView + xterm / 整棵 Vue 子树）隐藏后照样常驻内存，
// 用户忘在后台时白占一两百 MB。销毁后下次唤起走懒创建重建（一两秒），
// SSH 会话在 Go 侧 Manager 保持连接、重开按 sessionId 接回终端；
// 编辑器标签列表由会话持久化恢复。注意不能复用「关闭即销毁」的老教训：
// 那是每次关窗都付重建延迟，这里只对「已经晾了半小时」的窗口付。
const (
	winAutoDestroyAfter = 30 * time.Minute
	winAutoDestroySweep = 5 * time.Minute
)

// 两个放行标记：自动销毁走 win.Close()，而 SSH / 编辑器的 WindowClosing hook
// 默认会 Cancel（见 initSshWindow / initEditorWindow）。置位后 hook 放行销毁，
// 并在 hook 的同步段内清掉全局窗口指针——这比在发起方清更稳：hook 一定先于
// 框架那个「无条件销毁」的 listener 跑（hook 同步、listener 异步），清完指针
// 之后才可能有新窗口创建，不会出现两个窗口叠加。
var (
	sshAutoDestroying    atomic.Bool
	editorAutoDestroying atomic.Bool
)

// sshHiddenSince / editorHiddenSince 各自窗口「从什么时候起一直不可见」。
// 只被扫掠协程（startWindowAutoDestroySweeper）这一个 goroutine 读写，不加锁。
// 零值 = 窗口可见或不存在。可见时窗口方法自身线程安全，指针读取按项目惯例持锁。
var (
	sshHiddenSince    time.Time
	editorHiddenSince time.Time
)

// startWindowAutoDestroySweeper 启动隐藏超时扫掠协程，appQuit 关闭时退出。
func startWindowAutoDestroySweeper(appQuit <-chan struct{}) {
	go func() {
		ticker := time.NewTicker(winAutoDestroySweep)
		defer ticker.Stop()
		for {
			select {
			case <-appQuit:
				return
			case <-ticker.C:
			}
			sweepHiddenWorkbenchWindows()
		}
	}()
}

// sweepHiddenWorkbenchWindows 巡检 SSH / 编辑器窗口：隐藏满 30 分钟的销毁。
//
// 编辑器多一道安全闸：editor.DirtyCount() > 0 时跳过——未保存内容只活在前端
// 内存里（会话持久化只存路径与光标，恢复快照只写当前活动标签），脏着销毁等于
// 丢数据。跳过时保留 hiddenSince：用户保存后下一轮扫掠即可销毁，不重置计时。
func sweepHiddenWorkbenchWindows() {
	now := time.Now()

	sshWinLock.Lock()
	win := sshWin
	sshWinLock.Unlock()
	if win == nil || win.IsVisible() {
		sshHiddenSince = time.Time{}
	} else if sshHiddenSince.IsZero() {
		sshHiddenSince = now
	} else if now.Sub(sshHiddenSince) >= winAutoDestroyAfter {
		sshHiddenSince = time.Time{}
		sshAutoDestroying.Store(true)
		win.Close()
	}

	editorWinLock.Lock()
	win = editorWin
	editorWinLock.Unlock()
	if win == nil || win.IsVisible() {
		editorHiddenSince = time.Time{}
	} else if editor.DirtyCount() > 0 {
		if editorHiddenSince.IsZero() {
			editorHiddenSince = now
		}
	} else if editorHiddenSince.IsZero() {
		editorHiddenSince = now
	} else if now.Sub(editorHiddenSince) >= winAutoDestroyAfter {
		editorHiddenSince = time.Time{}
		editorAutoDestroying.Store(true)
		win.Close()
	}
}
