package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"quickdock/internal/asr"
	"quickdock/internal/cli"
	"quickdock/internal/db"
	"quickdock/internal/deeplink"
	envengine "quickdock/internal/env"
	"quickdock/internal/logger"
	"quickdock/internal/module"
	"quickdock/internal/netlog"
	"quickdock/internal/platform"
	"quickdock/internal/plugin"
	"quickdock/internal/sysutil"
	"quickdock/services"
	aisvc "quickdock/services/ai"
	bookmarksvc "quickdock/services/bookmark"
	clipboardsvc "quickdock/services/clipboard"
	collectionsvc "quickdock/services/collection"
	credentialssvc "quickdock/services/credentials"
	dashboardsvc "quickdock/services/dashboard"
	dashfeedsvc "quickdock/services/dashfeed"
	diagsvc "quickdock/services/diag"
	downloadsvc "quickdock/services/download"
	dshsvc "quickdock/services/dsh"
	editorsvc "quickdock/services/editor"
	envsvc "quickdock/services/env"
	feedsvc "quickdock/services/feed"
	frecencysvc "quickdock/services/frecency"
	gitsvc "quickdock/services/git"
	itemsvc "quickdock/services/item"
	kbsvc "quickdock/services/kb"
	logtailsvc "quickdock/services/logtail"
	mailboxsvc "quickdock/services/mailbox"
	mailclientsvc "quickdock/services/mailclient"
	mcpsvc "quickdock/services/mcp"
	monitorsvc "quickdock/services/monitor"
	netactivitysvc "quickdock/services/netactivity"
	netdisksvc "quickdock/services/netdisk"
	notesvc "quickdock/services/note"
	notifysvc "quickdock/services/notify"
	pluginsvc "quickdock/services/plugin"
	portsvc "quickdock/services/port"
	recyclesvc "quickdock/services/recycle"
	scenesvc "quickdock/services/scene"
	scriptsvc "quickdock/services/script"
	shelfsvc "quickdock/services/shelf"
	snapshotsvc "quickdock/services/snapshot"
	sshxsvc "quickdock/services/sshx"
	systemsvc "quickdock/services/system"
	terminalsvc "quickdock/services/terminal"
	todosvc "quickdock/services/todo"
	updatesvc "quickdock/services/update"
	weathersvc "quickdock/services/weather"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/kvstore"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/endpoint"
)

// ---- 主窗口尺寸/位置记忆 ----
// 启动时 DB 尚未初始化（ServiceStartup 在 app.Run 内执行），故用独立的 JSON 文件
// 持久化窗口矩形，避免依赖数据库时序。启动时 loadWindowState 恢复，移动/缩放后防抖写回。
//
// Width/Height 存的是**逻辑尺寸**（= 物理 DIP / uiZoom），不是屏幕上量到的那两个数。
// 为什么：窗口的 Width 是 DIP、Zoom 是 WebView 的 CSS 缩放，两者独立——同一份
// 「1100×800」记录在 zoom 1.0 下给内容 1100 CSS px，在 zoom 1.2 下只剩 917。
// 用户调大缩放是为了「字大一点」，不是「能看见的东西少一点」，所以记录必须按
// 缩放归一化存储，恢复时再乘当前档位。
//
// Zoom 字段标记这份记录是在哪个档位下存的：0 表示旧版本写的（当时只有 1.0 档，
// 逻辑尺寸恰好等于屏幕上的值），按当前档位直接换算即可。
type windowState struct {
	X      int     `json:"x"`
	Y      int     `json:"y"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Zoom   float64 `json:"zoom,omitempty"`
}

// mainWinWidth/mainWinHeight 等：主窗口的尺寸同样要乘 uiZoom。
//
// 浮窗（剪贴板/命令面板/窗口管理）一直是这么做的，主窗口漏了——于是把缩放从
// 1.0 调到 1.2，浮窗的内容空间不变、主窗口的内容空间却少了 1/6：
// 167px 的宽度差看着不多，但侧栏还占 210，剩下给内容的不足 710，一票固定
// 宽度的弹层（680 的任务弹窗）当场溢出。
func windowPx(logical int) int {
	if uiZoom == 1 || logical <= 0 {
		return logical
	}
	return int(math.Round(float64(logical) * uiZoom))
}

// unwindowPx 是 windowPx 的逆运算，用于落盘。
func unwindowPx(px int) int {
	if uiZoom == 1 || px <= 0 {
		return px
	}
	return int(math.Round(float64(px) / uiZoom))
}

func windowStatePath() string {
	return filepath.Join(EnsureConfigDir(), "window_state.json")
}

func loadWindowState() *windowState {
	data, err := os.ReadFile(windowStatePath())
	if err != nil {
		return nil
	}
	var s windowState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil
	}
	// 基本合理性校验：小于最小尺寸或越界视为无效
	if s.Width < 800 || s.Height < 500 {
		return nil
	}
	return &s
}

var (
	windowStateMu        sync.Mutex
	windowStateSaveTimer *time.Timer
	windowStateQuit      atomic.Bool // app.Run 返回后置位，阻止延迟 timer 回调操作已销毁窗口
)

// scheduleSaveWindowState 防抖保存窗口矩形。最大化/最小化态不记录，避免恢复成畸形窗口。
func scheduleSaveWindowState(w *application.WebviewWindow) {
	if w == nil || w.IsMaximised() || w.IsMinimised() {
		return
	}
	windowStateMu.Lock()
	if windowStateSaveTimer != nil {
		windowStateSaveTimer.Stop()
	}
	windowStateSaveTimer = time.AfterFunc(400*time.Millisecond, func() {
		// 取 Bounds 必须在 windowStateMu 内，且与退出路径的 Stop 串行：
		// 否则「Quit.Load()==false 通过之后、w.Bounds() 之前」窗口可能已被销毁 → panic（TOCTOU）。
		windowStateMu.Lock()
		if windowStateQuit.Load() {
			windowStateMu.Unlock()
			return
		}
		b := w.Bounds()
		windowStateMu.Unlock()

		// 落盘前归一化到逻辑尺寸：见 windowState 的注释——存屏幕上的值，
		// 换个缩放档位打开就变成「内容被挤」或「窗口莫名变大」。
		s := windowState{
			X: b.X, Y: b.Y,
			Width: unwindowPx(b.Width), Height: unwindowPx(b.Height),
			Zoom: uiZoom,
		}
		data, err := json.Marshal(s)
		if err != nil {
			return
		}
		if err := os.WriteFile(windowStatePath(), data, 0644); err != nil {
			logger.W("[窗口状态] 保存失败: %v", err)
		}
	})
	windowStateMu.Unlock()
}

// logWindowCreated 打印一条带窗口名的宿主侧建窗日志。
//
// 框架的 "[WebView2] Environment created successfully" 来自 Wails v3 模块里的
// internal/webview2/pkg/edge，本仓库改不到那一行：日志点在 edge.Chromium 的
// EnvironmentCompleted 回调里，结构体没有 Title 字段，上层也没把窗口名透传进来。
// 更重要的是同一个 WebviewUserDataPath 下所有窗口共享一个底层 environment，
// Wails 对每个窗口各发起一次创建、各打印一行（渲染进程崩溃重建还会再打一次），
// 那一行本来就不对应唯一窗口。所以窗口名只能在宿主侧补。
//
// 不用 app.Window.OnCreate 统一 hook：框架的 Window 接口只有 Name()，没有
// Title getter，而本项目建窗时都只设了 Title、没设 Name，hook 里拿不到名字。
func logWindowCreated(source, title string) {
	logger.I("[窗口] 已创建 name=%s source=%s", title, source)
}

// logStartupDetail 在 app.Run() 前打印宿主侧 WebView2 启动细节，
// 补足框架那行笼统的 "[WebView2] Environment created successfully"。
func logStartupDetail(app *application.App, mainOpts application.WebviewWindowOptions, saved *windowState) {
	wvPath := EnsureConfigDir() + "\\WebView2"
	rect := "默认"
	if saved != nil {
		// 记录里是逻辑尺寸，日志要打实际会用的 DIP，否则「记录 917、窗口 1100」
		// 看着像 bug（其实只是减掉缩放档位）。
		rect = fmt.Sprintf("%dx%d @(%d,%d)", windowPx(saved.Width), windowPx(saved.Height), saved.X, saved.Y)
		switch {
		case saved.Zoom == 0:
			// 旧版本写的记录没有档位字段，按当前档位当逻辑值处理（一次性迁移误差）
			rect += "（旧记录，无档位标记）"
		case saved.Zoom != uiZoom:
			rect += fmt.Sprintf("（记录于 %.1f 档，已换算到当前档位）", saved.Zoom)
		}
	} else {
		rect = fmt.Sprintf("%dx%d @默认", mainOpts.Width, mainOpts.Height)
	}
	screens := 0
	if app != nil {
		screens = len(app.Screen.GetAll())
	}
	logger.I("[启动] 应用版本=%s | WebView2 数据目录=%s | 屏幕数=%d | 界面缩放=%.1f", appVersion, wvPath, screens, uiZoom)
	logger.I("[启动] 窗口计划：主窗口=%s（内容区 CSS 宽 %d）；浮窗=剪贴板/命令面板/笔记（懒创建，Run 后预创建并 Hide）",
		rect, int(float64(mainOpts.Width)/uiZoom))
	logger.I("[启动] WebView2 优化：附加参数 %d 项（--in-process-gpu / --renderer-process-limit=4 等），禁用特性 %d 项（%s）",
		len(memoryOptimizedArgs), len(disabledFeatures), strings.Join(disabledFeatures, ","))
}

// startRenderHeartbeat 渲染进程看门狗心跳：每 5s 向所有窗口广播 qd:heartbeat。
// 前端据此检测 WebView2 渲染/桥接卡死（日志里表现为 "Eval failed: not in correct state"），
// 自动重载页面自我恢复，避免"时间一长页面空白"需手动重启。发射失败（前端未就绪/桥接已断）静默忽略。
func startRenderHeartbeat(app *application.App, quit <-chan struct{}) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				// app.Run() 返回后窗口已销毁，再 Emit 只会打出一串
				// "Eval failed: not in correct state"，且 goroutine 永远不退出。
				return
			case <-ticker.C:
				if app == nil {
					continue
				}
				app.Event.Emit("qd:heartbeat", time.Now().Unix())
			}
		}
	}()
}

// ---- 启动后预建浮窗 ----
const (
	// precreateReadyTimeout 兜底：主窗口就绪事件漏掉（Vite 动态导入 504、前端加载异常）
	// 时仍要尝试预建，否则热键首次唤起会一直走懒创建。此时 app.Run() 还在跑，框架
	// impl 已就绪，投递是安全的。
	precreateReadyTimeout = 8 * time.Second
	// precreateDelay 首屏稳定后再错峰；起点是「主窗口就绪」而不是「进程启动」。
	precreateDelay = 1500 * time.Millisecond
	precreateGap   = 400 * time.Millisecond
)

// precreateFloatingWindows 在主窗口首屏稳定后，把剪贴板 / 命令面板两个浮窗提前建好。
//
// 为什么只预建这两个：它们是热键高频入口（剪贴板热键、Ctrl+K），按下就期望立刻出现，
// 而懒创建那一次要建 WebView2 + 加载整套 SPA（100~300ms）。代价是常驻两个渲染进程
// （各 30–80MB）；不想要时设 QD_PRECREATE_WINDOWS=0 退回全部懒创建。
//
// 关键不是「要不要预建」，而是「在哪儿建」：WebView2 窗口必须在主线程创建，又不能
// 挤在 app.Run() 之前拖慢首屏（Wails v3 在主窗口之前创建次级窗口会白屏）。所以后台
// goroutine 等主窗口就绪后再逐个用 InvokeAsync 投递到主线程，中间留出间隔让消息循环
// 处理完用户自己的第一批操作。getter 内部还有 newFloatingWindowOnMainThread，
// 此时已在主线程会直接执行，不会重入。
//
// 时序（2026-11-08 修 panic-precreate-floating-windows）：旧实现在 app.Run() 之前
// 起 goroutine、固定 sleep 1.5s 就调 application.InvokeAsync。但框架的
// globalApplication.impl 要到 Run() 内 newPlatformApp 才赋值；启动慢、单实例第二实例
// 让 Run() 提前返回、或 1.5s 内关窗，dispatchOnMainThread 第一句
// a.impl.isOnMainThread() 就是 nil 解引用（Windows 实现要读 m.mainThreadID），
// 被 RecoverToLog 收进 crash 目录、侧栏还多一个红点。现在改成：
//
//	① 先等主窗口就绪事件（那时 impl 必然已赋值），超时兜底防事件漏掉；
//	② 全程用 quit（app.Run() 返回即关闭）取消，退出后不再投递主线程任务；
//	③ 回调执行前再查一次 quit，覆盖「投递成功但排队期间应用退出」。
//
// 预建期间置 skipFirstPaintWait：这些回调就在主线程上，等 WindowRuntimeReady 会把
// 消息循环堵死（事件本身要靠它派发），只能走满超时，表现为启动后主窗口卡顿。
func precreateFloatingWindows(svc *services.AppService, ready, quit <-chan struct{}) {
	go func() {
		defer logger.RecoverToLog("precreate-floating-windows")

		readyTimer := time.NewTimer(precreateReadyTimeout)
		select {
		case <-quit:
			readyTimer.Stop()
			return
		case <-ready:
			readyTimer.Stop()
		case <-readyTimer.C:
			// 事件没来但 Run() 还在跑：按兜底继续，别让热键一直走懒创建。
		}
		if !sleepOrQuit(precreateDelay, quit) {
			return
		}

		getters := []func() *application.WebviewWindow{
			svc.GetClipboardWindow, svc.GetPaletteWindow,
		}
		for _, get := range getters {
			select {
			case <-quit:
				return
			default:
			}
			g := get
			application.InvokeAsync(func() {
				select {
				case <-quit:
					return
				default:
				}
				skipFirstPaintWait.Store(true)
				// 用 defer 复位：即使建窗中途 panic（RecoverToLog 只兜住 goroutine 顶层），
				// 也不能让这个标志一直挂着 —— 那会让之后笔记 / SSH 首次唤起都跳过首帧门控。
				defer skipFirstPaintWait.Store(false)
				w := g()
				if w != nil {
					w.Hide() // 幂等：建窗时已 Hidden，这里只是兜底
				}
			})
			if !sleepOrQuit(precreateGap, quit) {
				return
			}
		}
	}()
}

// sleepOrQuit 可取消的等待；false 表示应用已退出，调用方应立刻停止预建。
func sleepOrQuit(d time.Duration, quit <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-quit:
		return false
	case <-t.C:
		return true
	}
}

// elementIs 判断投放目标是哪个元素：ElementID 是主判据，ClassList 兜底
// （不同平台上 Wails 回填的 id 可能为空）。
func elementIs(d *application.DropTargetDetails, id, class string) bool {
	if d == nil {
		return false
	}
	if d.ElementID == id {
		return true
	}
	for _, c := range d.ClassList {
		if c == class {
			return true
		}
	}
	return false
}

// 前端资源的内嵌与资源服务按构建标签分流：开发构建嵌 frontend/dist 并走
// Wails 原生服务（保留 dev server 代理），生产构建嵌预压缩的 frontend/dist_gz。
// 见 asset_dev.go / asset_production.go / asset_serve.go。

// 插件共享资源（common.css / common.js）：随 exe 打包，每次启动同步到
// ~/.quickdock/plugins/builtin/ 供历史外部插件引用。
//
// 目录里不再有内置插件：内置插件方案已搁置（插件一律来自市场或本地 zip 安装），
// 故 plugins/ 下只留这一份共享样式，不参与插件的注册与加载。
//
//go:embed all:plugins/shared
var sharedPluginAssets embed.FS

//go:embed updater.key.pub
var updaterPublicKey []byte

// CHANGELOG.md 随 exe 内嵌：设置 → 关于的「版本更新日志」数据源（中英两份，按界面语言选）。
// 为什么在 main 包 embed 而不在 services/update：//go:embed 引不到上级目录文件，
// 只能在根目录 embed 后经 NewUpdateService 构造器注入。
//
//go:embed CHANGELOG.md
var changelogMD string

//go:embed CHANGELOG.en.md
var changelogEnMD string

// appVersion 在编译时通过 -ldflags="-X main.appVersion=0.2.0" 注入版本号
var appVersion = "0.0.0"

const (
	appTitle  = "快启坞 QuickDock"
	appWidth  = 1100
	appHeight = 800

	// 主窗口允许的最小尺寸（逻辑值，见下方 windowPx）。800×600 是「侧栏 210 +
	// 主区 590」的下限：再窄，页头的标题 + 按钮组就放不下一行（会横向滚动）。
	appMinWidth  = 800
	appMinHeight = 600
)

// uiZoom 是全局 UI 等比缩放（WebView ZoomFactor），主窗口与所有独立浮窗共用，
// 改这一个值即统一改全部窗口的文字/图标/间距大小。
//
// 取值来自「设置 → 基础 → 界面缩放」，由 platform.LoadUiZoom 读持久化配置，默认 1.0（标准）。
// 用 var 而非 const 是有意的：窗口的 Zoom 与尺寸在创建时即固定，而配置只有进程启动
// 后才读得到（此时数据库尚未打开，缩放因此存在数据目录之外的 quickdock.json，见
// internal/platform/uizoom.go）。包级 var 在 main() 之前完成初始化，且 Go 按依赖顺序
// 初始化——下面各尺寸依赖 uiZoom，必然排在其后，故无需显式的初始化函数。
//
// 定尺寸浮窗（剪贴板/笔记/命令面板/窗口管理）的宽高必须按同一系数推导：
// 这些窗口 Frameless 且宽高固定，若只放大内容（Zoom）不改窗口尺寸，
// 放大后的内容会被固定窗口裁掉或整块溢出滚动——两者必须同步。
// 下面尺寸写成「基准 × uiZoom」即为此；SSH 可缩放，同样缩放保持默认观感一致。
var (
	uiZoom = platform.LoadUiZoom()

	// 剪贴板浮窗默认 560×640：常用语页多了页签/分组搜索/连续选用条，480×540 下列表过矮。
	// 用户拖拽边缘改过大小后由 windows.go 持久化宽高，下次唤起按记忆尺寸显示。
	clipWinWidth     = int(560 * uiZoom)
	clipWinHeight    = int(640 * uiZoom)
	paletteWinWidth  = int(900 * uiZoom)
	paletteWinHeight = int(600 * uiZoom)
	winmgrWinWidth   = int(900 * uiZoom)
	winmgrWinHeight  = int(700 * uiZoom)

	// SSH 终端窗口比浮窗大得多：终端 + 会话列表 + 状态条需要横向空间，
	// 且 80 列终端在 640px 以下会挤（见 windows.go 的 MinWidth，已按 uiZoom 放大）。
	sshWinWidth  = int(1000 * uiZoom)
	sshWinHeight = int(680 * uiZoom)

	// 编辑器窗口：比终端宽（标签栏 + 文件树 + 编辑区三栏），高度略小，
	// 好让它和主窗口并排时不至于必须最大化。
	editorWinWidth  = int(1180 * uiZoom)
	editorWinHeight = int(760 * uiZoom)
)

// 主窗口与各浮窗的可见/模式标志：与 services 共享同一实例（见 services.WindowFlags）。
// 此前是 4 个独立包级 atomic.Bool 逐个以裸指针注入 AppService，跨包共享裸指针，
// 归属与生命周期都不清晰；收成单一对象后由 main 持有并显式交给 AppService。
var windowFlags = &services.WindowFlags{}

func main() {
	// 端到端启动计时的起点。logger 此时还没 Init，先在内存里记着，
	// 等窗口就绪时统一算「进程启动 → 主窗口可用」的总账。
	bootAt := time.Now()

	// 提权子进程快速路径：必须早于 logger.Init 与 application.New（单实例互斥在 New 里），
	// 详见 elevated_cli.go。
	runElevatedCLI()

	// 首启就带深链（应用还没在跑，用户直接点了链接）：先记下来，等主窗口就绪再执行。
	// 此处只取参数、不解析：解析与执行都要用到后面才装配好的动作目录。
	startupDeepLink := deeplink.Extract(os.Args)
	// 终端里的 `qd <命令>` 桥接：翻译成同一条深链，复用解析/白名单/动作目录。
	// 必须先于下面任何对 startupDeepLink 的判断，否则 qd 启动的进程会被当成普通启动。
	if startupDeepLink == "" {
		startupDeepLink = cli.Parse(os.Args[1:])
	}

	// 数据目录迁移的收尾：把数据库搬到新目录，并删掉旧目录。
	//
	// 之所以在启动时做（而不是迁移当时），是因为迁移发生在应用运行时——
	// 数据库正被本进程独占，Windows 上既不能复制（WAL 拆分导致快照不一致）
	// 也不能删除（文件被占用）。重启后句柄已释放，才能用 VACUUM INTO 导出
	// 一致快照、再整体删除旧目录。
	//
	// 必须早于 logger.Init 与 DB 打开——此时应用尚未触碰任何数据目录，最安全。
	if old := platform.PendingCleanupDir(); old != "" {
		if err := db.FinishDataDirMigration(old, platform.DefaultDataDir()); err != nil {
			fmt.Fprintf(os.Stderr, "[quickdock] 旧数据目录清理失败: %v\n", err)
		}
	}

	// 数据目录迁移的兜底路径：正常流程是用户在「设置 → 存储与同步」里点迁移，
	// 由 StorageService 在运行时执行（这样才有进度条）。这里只处理一种遗留情况：
	// 上一版实现把「迁移」记录成 config 里的 migrateFrom 标记，等下次启动时搬。
	// 若检测到该标记（旧版本留下的），仍在此静默完成，避免数据卡在两处。
	//
	// 必须早于 logger.Init 与 DB 打开——此时应用尚未触碰任何数据目录，拷贝最安全。
	if platform.HasPendingDataDirMigration() {
		if err := platform.ApplyPendingDataDirMigration(nil); err != nil {
			fmt.Fprintf(os.Stderr, "[quickdock] 数据目录迁移失败: %v\n", err)
		}
	}

	// 全局日志：先于一切初始化，之后所有包（services/plugin/tray）的关键事件统一落盘
	// ~/.quickdock/logs/quickdock-YYYYMMDD.log
	logger.Init(filepath.Join(platform.DefaultDataDir(), "logs"))
	// 第三方库日志汇入统一日志面板：slog 默认记录器与标准库 log 都桥接到 logger
	logger.EnableSlogBridge()
	// 顶层兜底：panic 落盘完整堆栈后原样重抛（不吞异常），崩溃现场留在 <logs>/crash/
	defer logger.CapturePanic("main")
	logger.I("QuickDock 启动 -------------------------------------------------------------")

	// AI 目录布局升级：旧版把 ai_checkpoints / ai_jobs / ai_memory / ai_tasks /
	// ai_tool_results / ai-images / skills 平铺在数据目录根上，现在统一收进 ai/。
	// 搬目录必须在 DB 打开之前，库里那些路径由 db.RewriteAIPaths 在打开之后改写
	// （见 services/lifecycle.go）。幂等：没有旧目录就什么都不做，两边都在时逐条目合并。
	platform.MigrateAILayout()

	// 窗口材质（Mica / Acrylic）在「窗口创建时」就固定了，必须在下面建主窗口之前
	// 一次性判定系统能力 + 读持久化档位。浮窗是懒创建，读同一份缓存即可。
	// 不支持的系统（Win10 / 非 Windows）恒判定为 off，后面所有窗口都走原来的实色路径。
	if backdrop := platform.ResolveWindowBackdrop(); platform.SupportsWindowBackdrop() {
		logger.I("[启动] 窗口材质：系统支持，本次生效=%s", backdrop)
	} else {
		logger.I("[启动] 窗口材质：系统不支持（需 Win11 22621+），保持实色窗口")
	}

	// 托盘「重启」拉起的新进程带 --restart-wait=<旧PID>：先等旧进程退出再继续。
	// 必须早于 application.New——单实例互斥在 New 里，旧进程还在的话本进程
	// 会被判为重复启动而直接 os.Exit(0)（表现为「点了重启，应用没了」）。
	waitForRestartPredecessor()

	// 自建隐藏控制台，供后续所有子进程继承（Windows）：原先靠 CREATE_NO_WINDOW 让子进程
	// "隐藏"，实际语义是每个子进程分配一个新控制台 → 各带一个 conhost.exe（约 6.5MB）。
	// 47 插件全启用时 29 个后代进程白吃约 190MB。改为继承后全系统只剩 1 个 conhost。
	// 失败（或 dev 版已有可见控制台）时自动退回 CREATE_NO_WINDOW，功能不受影响。
	if sysutil.InitHiddenConsole() {
		logger.I("[启动] 已建立隐藏控制台：子进程统一继承，不再各自创建 conhost")
	} else {
		logger.I("[启动] 未建立隐藏控制台：子进程退回 CREATE_NO_WINDOW 兜底")
	}

	// macOS 无开发者账号时 ad-hoc 签名产物带 quarantine 隔离属性会被 Gatekeeper 拦截；
	// 启动时自检并清除（仅 darwin 生效，其他平台 no-op）。
	platform.ClearSelfQuarantine()

	// 创建 AppService 实例
	appService := services.NewAppService()

	// 共享窗口状态标志（main 与 AppService 持有同一实例）
	appService.Flags = windowFlags

	// 注入热键监听回调（避免循环依赖）
	appService.StartHotkeyListenerFn = StartHotkeyListener
	appService.SuspendHotkeysFn = SuspendHotkeys
	appService.ResumeHotkeysFn = ResumeHotkeys

	// 真退出标记：与托盘"退出"走同一路径，让 WindowClosing 钩子放行
	appService.PrepareQuitFn = func() { trayQuitRequested.Store(true) }

	// 重启应用（存储位置切换等场景的前端入口）：复用托盘同一套脱离式重启逻辑
	appService.RestartAppFn = restartApp

	// 初始化插件管理器
	pluginsDir := filepath.Join(platform.DefaultDataDir(), "plugins")
	os.MkdirAll(pluginsDir, 0755)
	pluginMgr := plugin.NewManager(pluginsDir)
	appService.PluginMgr = pluginMgr
	appService.PluginHotkeys = services.NewPluginHotkeyRegistry()
	appService.PluginsDir = pluginsDir

	// 插件服务：领域逻辑下沉到 services/plugin 子包，单独绑定为独立 Wails service
	pluginSvc := pluginsvc.NewPluginService(appService)
	appService.RegisterPluginHostFn = func() {
		pluginSvc.RegisterPluginHostMethods()
		// 撤销表必须在插件加载前灌回 Manager：否则先跑起来的插件
		// 会在恢复前那段时间里仍能调用用户已经关掉的能力。
		pluginSvc.RestorePermRevocations()
	}

	// 环境管理服务门面：承载 Env 领域方法（引擎在 internal/env），单独绑定为独立 Wails service
	envSvc := envsvc.NewEnvironmentService(appService)

	// 存储迁移服务门面：承载数据目录迁移（复制核心数据 + 清理旧目录 + 环境数据重装），
	// 单独绑定为独立 Wails service（前端要订阅其进度事件）
	storageSvc := services.NewStorageService(appService)

	// dsh 服务门面：承载 DeepSeek Harness 领域方法（引擎在 internal/dsh），单独绑定为独立 Wails service
	dshSvc := dshsvc.NewDSHService(appService)

	// AI 服务门面：承载 AI 档案/对话/聊天领域方法（门面即实现，纯 DB 依赖），单独绑定为独立 Wails service
	aiSvc := aisvc.NewAIService(appService)

	// 定时任务的 AI 动作：把 ai 包内的无头执行入口回注宿主。
	//
	// 不直接把 *aisvc.AIService 存进 AppService：services/ai 反向 import services，
	// 持具体类型会成环。这里只做一层同构结构的搬运，参数全是基本类型。
	appService.RunAIScheduledFn = func(in services.ScheduledAIRun, onProgress func(tool, args string)) services.ScheduledAIRunResult {
		r := aiSvc.RunScheduledPrompt(aisvc.ScheduledPromptRequest{
			Prompt:        in.Prompt,
			Cwd:           in.Cwd,
			Mode:          in.Mode,
			TaskID:        in.TaskID,
			TaskName:      in.TaskName,
			TaskCreatedAt: in.TaskCreatedAt,
			TimeoutSec:    in.TimeoutSec,
			OnProgress:    onProgress,
		})
		return services.ScheduledAIRunResult{
			ConvID: r.ConvID,
			Text:   r.Text,
			ErrMsg: r.ErrMsg,
		}
	}
	// 保存 AI 任务时就把专属空间建好：用户建完应该立刻能在侧栏看到那个闹钟分组，
	// 而不是等第一次触发。改名同步同理，但要避开用户手动改过的空间名（判定在 db 层）。
	appService.EnsureScheduleSpaceFn = func(taskID, taskName, createdAt string) string {
		return aiSvc.EnsureTaskSpace(taskID, taskName, createdAt)
	}
	appService.SyncScheduleSpaceNameFn = func(taskID, oldName, newName, createdAt string) {
		aiSvc.SyncTaskSpaceName(taskID, oldName, newName, createdAt)
	}

	// 把「一次性 AI 问答」能力回注宿主，供 SSH 面板与插件复用。
	//
	// 走一次性接口（不落库、不占流式 convId）而不是复用流式对话：
	// 这两类调用都是一次性问答，写进用户的 AI 对话历史只会污染列表；
	// 且流式接口靠前端 SSE 驱动，插件与 Go 侧调用方拿不到那条通道。
	appService.AskAIFn = func(system, question string, timeoutSec int, maxPromptRunes ...int) (string, string, error) {
		maxRunes := 0
		if len(maxPromptRunes) > 0 {
			maxRunes = maxPromptRunes[0]
		}
		r := aiSvc.AIAsk(aisvc.AIAskRequest{
			System:         system,
			Question:       question,
			TimeoutSec:     timeoutSec,
			MaxPromptRunes: maxRunes,
		})
		if r == nil {
			return "", "", errors.New("AI 服务无响应")
		}
		if r.Code != 0 {
			msg := r.Msg
			if msg == "" {
				msg = "AI 调用失败"
			}
			return "", "", errors.New(msg)
		}
		res, ok := r.Data.(aisvc.AIAskResult)
		if !ok {
			return "", "", errors.New("AI 返回结构异常")
		}
		return res.Text, res.Model, nil
	}

	// 流式版本：onToken 把增量交给调用方，最终完整文本仍一次性返回。
	// 与 AskAIFn 共用 AIAskStream（见 services/ai），保证两套路径的截断/超时/档案选择一致。
	appService.AskAIFnStream = func(system, question string, timeoutSec int, onToken func(string)) (string, string, error) {
		r := aiSvc.AIAskStream(aisvc.AIAskRequest{
			System:     system,
			Question:   question,
			TimeoutSec: timeoutSec,
		}, onToken)
		if r == nil {
			return "", "", errors.New("AI 服务无响应")
		}
		if r.Code != 0 {
			msg := r.Msg
			if msg == "" {
				msg = "AI 调用失败"
			}
			return "", "", errors.New(msg)
		}
		res, ok := r.Data.(aisvc.AIAskResult)
		if !ok {
			return "", "", errors.New("AI 返回结构异常")
		}
		return res.Text, res.Model, nil
	}

	// 本机推理服务的 AI 接入维护：环境管理启动 Strata 后自动注册它的 OpenAI 兼容入口。
	// 端口/模型/Key 都只有运行时知道，由 ai 包按「同名档案就地更新」维护一条，
	// 装完即可在 AI 页直接选中，不必手抄 BaseURL。
	appService.EnsureLocalAIProviderFn = func(name, baseURL, model, apiKey string) (bool, error) {
		return aiSvc.EnsureLocalProvider(name, baseURL, model, apiKey)
	}

	// goja 插件跑在宿主的 goja VM 里：没有 stdin、也没有前端，拿不到 stdio 通知
	// 与 Wails 事件，只能靠同步回调（api.aiStream）拿增量，故单独回注一份。
	pluginMgr.SetAIStreamFn(appService.AskAIFnStream)

	// 带思考增量的版本：只给面板用（SSH / 剪贴板 / 笔记走本地 SSE 时）。
	// 插件拿不到前端通道，思考流对它没有意义。
	appService.AskAIFnStreamReason = func(convID, system, question string, timeoutSec int, thinking bool, onToken, onReason func(string)) (string, string, error) {
		r := aiSvc.AIAskStreamReason(aisvc.AIAskRequest{
			System:     system,
			Question:   question,
			TimeoutSec: timeoutSec,
			// 面板的开关是「允不允许思考」，请求字段是「强制不思考」：
			// 默认（thinking=true）不能往上送任何东西，否则会把档案的配置覆盖掉。
			DisableThinking: !thinking,
			// 归属会话：SSH 传自己的任务会话，用量才会累加到那条任务上。
			ConvID: convID,
		}, onToken, onReason)
		if r == nil {
			return "", "", errors.New("AI 服务无响应")
		}
		if r.Code != 0 {
			msg := r.Msg
			if msg == "" {
				msg = "AI 调用失败"
			}
			return "", "", errors.New(msg)
		}
		res, ok := r.Data.(aisvc.AIAskResult)
		if !ok {
			return "", "", errors.New("AI 返回结构异常")
		}
		return res.Text, res.Model, nil
	}

	// 把「AI 是否可用」能力回注宿主，供插件在调用 host.ai.ask 前预检
	// （宿主自身面板用 Wails 绑定 AIAvailable 判断，插件走 JSON-RPC 拿不到那条路）。
	// 解包 ApiResult.Data 里的 available/reason/profile/model，未配置时返回
	// (false, reason, "", "") 让插件直接提示「去设置配置 AI 档案」，而非盲目调用后拿裸错。
	appService.AIAvailableFn = func() (bool, string, string, string) {
		r := aiSvc.AIAvailable()
		if r == nil || r.Code != 0 {
			return false, "unavailable", "", ""
		}
		d, ok := r.Data.(map[string]interface{})
		if !ok {
			return false, "unavailable", "", ""
		}
		var available bool
		if b, ok := d["available"].(bool); ok {
			available = b
		}
		var reason, profile, model string
		if s, ok := d["reason"].(string); ok {
			reason = s
		}
		if s, ok := d["profile"].(string); ok {
			profile = s
		}
		if s, ok := d["model"].(string); ok {
			model = s
		}
		return available, reason, profile, model
	}

	// 知识库的 embedding 复用激活档案的接口地址与 Key（模型名由知识库设置单独配）。
	// 不配 Key 也没关系：知识库会降级成纯关键词检索，而不是整个功能不可用。
	appService.EmbedConfigFn = func() (string, string, bool) {
		baseURL, apiKey, _, ok := aiSvc.AIActiveEndpoint()
		if !ok || baseURL == "" {
			return "", "", false
		}
		return baseURL, apiKey, true
	}

	// 更新服务门面：承载自动更新领域方法（检测/下载/重启/后台检查），单独绑定为独立 Wails service
	updateSvc := updatesvc.NewUpdateService(appService, changelogMD, changelogEnMD)

	// 模块总闸：把「导航可见」与「后台是否真跑」绑到一起，可热启停。
	moduleSvc := services.NewModuleService(appService)

	// 网络活动：QuickDock 自己的后台外发记录 + 整机连接快照（只读、不常驻）。
	netActivitySvc := netactivitysvc.NewNetActivityService(appService)

	// 剪贴板服务门面：承载剪贴板历史领域方法（宿主保留系统监听层），单独绑定为独立 Wails service
	clipSvc := clipboardsvc.NewClipboardService(appService)

	// 诊断/系统/待办/监控 门面：承载对应领域 CRUD（宿主保留常驻循环），单独绑定为独立 Wails service
	diagSvc := diagsvc.NewDiagService(appService)
	systemSvc := systemsvc.NewSystemService(appService)
	todoSvc := todosvc.NewTodoService(appService)
	monitorSvc := monitorsvc.NewMonitorService(appService)

	// 日志尾随门面：会话/轮询/事件推送（读取内核在 internal/logtail）
	logtailSvc := logtailsvc.NewLogTailService(appService)

	// 通知中心门面：读/已读/删除（写入统一走 appService.PushNotification）
	notifySvc := notifysvc.NewNotifyService(appService)

	// 回收站门面：误删的项目/集合/场景/笔记在此恢复（墓碑由 db 删除路径写入）
	recycleSvc := recyclesvc.NewRecycleService(appService)

	// 笔记/收藏/场景/快照/项目/端口/频率 门面：承载剩余纯 CRUD 领域方法，单独绑定为独立 Wails service
	noteSvc := notesvc.NewNoteService(appService)
	// 浏览器扩展 /vault/clip-note 的落库口：credentials 的 HTTP handler 只认宿主，
	// 不直接依赖 note 子包。必须在 API 启动前注入，否则剪藏会报「笔记服务不可用」。
	appService.ClipNoteFn = func(title, content, url, tags string) *services.ApiResult {
		return noteSvc.ClipNote(title, content, url, tags)
	}
	collectionSvc := collectionsvc.NewCollectionService(appService)
	frecencySvc := frecencysvc.NewFrecencyService(appService)
	sceneSvc := scenesvc.NewSceneService(appService)
	snapshotSvc := snapshotsvc.NewSnapshotService(appService)
	itemSvc := itemsvc.NewItemService(appService)
	// 书签门面：浏览器书签导入（解析在 internal/bookmark）+ 死链检查（internal/linkcheck）
	// + 查重 + 策展统计。书签就是「网页」类型项目，不另开表，故与资源树共用 items。
	bookmarkSvc := bookmarksvc.NewBookmarkService(appService)
	// 书签健康检查（含正文变化）的常驻循环由 lifecycle 统一启动，DB 就绪后才有意义。
	appService.StartBookmarkHealthFn = bookmarkSvc.StartLinkCheckScheduler
	// RSS / Atom 订阅抓取循环同样由 lifecycle 统一启动。
	feedSvc := feedsvc.NewFeedService(appService)
	appService.StartFeedSchedulerFn = feedSvc.StartScheduler
	portSvc := portsvc.NewPortService(appService)
	// 天气请求必须留在宿主：WebView2 跟随系统代理，代理端口没起时前端 fetch 全超时。
	weatherSvc := weathersvc.NewWeatherService()
	// 总览轻量数据卡（热搜 / 一言 / 诗词 / 假期）：免 key 公共接口的薄门面，
	// 按需取用不挂常驻循环。
	dashfeedSvc := dashfeedsvc.NewDashFeedService(appService)

	// 邮件验证码与文件置物架：两个常驻/有状态能力都是宿主单例。
	// 前者持有 IMAP 长连接与唯一快照，后者在窗口拖放事件里被直接调用。
	mailboxSvc := mailboxsvc.NewMailboxService(appService)
	mailClientSvc := mailclientsvc.NewService(appService, mailboxSvc)
	appService.StartMailCheckFn = mailClientSvc.StartBackgroundCheck
	shelfSvc := shelfsvc.NewShelfService(appService)

	// Git 面板门面：仓库清单/状态/分支/提交历史与 fetch/pull/切分支。
	// 仓库清单落 app_state（KV），不建表——它只是路径串，没有关联查询。
	gitSvc := gitsvc.NewGitService(appService)

	// 知识库：本地文档（Word/Excel/PDF/Markdown）解析 → 切片 → 关键词 + 向量混合检索。
	// 文件本体不复制，只登记路径与指纹；向量存 SQLite BLOB 并在进程内暴力扫描
	// （纯 Go 无 CGO，用不了 sqlite-vec；个人规模也用不上 ANN）。
	kbSvc := kbsvc.NewKBService(appService)

	// 下载器：aria2 daemon 由环境管理托管（安装 / 启停 / 崩溃自愈），
	// 本门面只代理任务指令、合并任务元数据并推送进度快照。
	downloadSvc := downloadsvc.NewDownloadService(appService)

	// 网盘页门面：网关（OpenList）由环境管理托管，本门面只做 WebDAV 列目录与
	// 下载代理（引擎在 internal/netdisk）。
	netdiskSvc := netdisksvc.NewNetdiskService(appService)
	// 网盘页的「交给下载器」按钮复用下载器同一套任务链路（元数据、分类、进度轮询
	// 全都在那边），这里只注入接口，不复制一份 aria2 客户端。
	netdiskSvc.Downloader = downloadSvc
	// 提前挂上预览代理：aria2 重启后会按会话恢复网盘任务并立刻来拉流，
	// 懒到打开网盘页才监听会让这批任务先撞 502 而失败。
	netdiskSvc.Startup()

	// SSH 服务门面：主机管理/指纹信任/连通性测试/命令执行（引擎在 internal/sshx），
	// 单独绑定为独立 Wails service。
	sshSvc := sshxsvc.NewSshService(appService)
	// 供全局热键走同一条打开路径（见 windows.go 的 showSshWindow）
	setSshService(sshSvc)

	// 本机终端门面：编辑器侧栏的本地 shell（PTY 能力在 internal/platform）。
	// 与 sshx 刻意分开：SSH 终端连远端主机，本包只拉起本机 shell 进程。
	terminalSvc := terminalsvc.NewTerminalService(appService)

	// 密码库门面：条目管理 + 浏览器扩展本地 API（引擎在 internal/credentials）。
	// 注入的两个函数让 services 生命周期能启动/关闭本地 API，而 services 包
	// 不必 import 本子包（会成环：子包要取 services.ApiResult）。
	credentialsSvc := credentialssvc.NewCredentialsService(appService)
	appService.StartCredentialAPIFn = credentialsSvc.StartAPIIfEnabled
	appService.StopCredentialAPIFn = credentialsSvc.StopAPI

	// 脚本任务门面（青龙式）：脚本正文在 dataDir/scripts/<id>/，DB 只存索引。
	// 两条注入都是「services 生命周期 → script 子包」的反向调用，理由同密码库：
	// 子包要取 services.ApiResult，宿主不能直接 import 它。
	scriptSvc := scriptsvc.NewService(appService)
	// 定时任务 action='script' 走这条路（同步等结果，好让调度器记成败与重试）。
	appService.RunScheduledScriptFn = scriptSvc.RunScriptSyncCtx
	// 启动收尾：清掉上次进程遗留的 running 记录（否则并发闸门永久卡死）、
	// 恢复 HTTP 触发监听、起事件监听循环。必须在 DB 就绪之后。
	appService.StartScriptRuntimeFn = scriptSvc.Startup

	// 内置编辑器的文件层：独立一套授权（用户显式打开才授权），
	// 与 AI 的 fsguard 白名单互不放行。窗口与前端外壳另建。
	editorSvc := editorsvc.NewService(appService)
	// 条目「用 QuickDock 编辑器打开」走这条注入：db 不认识 services（会成环）。
	db.SetBuiltinOpener(func(scheme, value, _ string) error {
		if scheme != "qd" {
			return fmt.Errorf("不支持的内置打开方式：%s", scheme)
		}
		if res := editorSvc.EditorOpenWindow([]string{value}); res != nil && res.Code != 0 {
			return fmt.Errorf("%s", res.Msg)
		}
		return nil
	})
	// 拖进编辑器窗口的文件：同样走 EditorOpenWindow（顺手授权、追加标签、
	// 窗口已在前台时只是加一个 tab）。
	editorDropFn = func(paths []string) {
		if res := editorSvc.EditorOpenWindow(paths); res != nil && res.Code != 0 {
			logger.W("[WRN] editor drop: %s", res.Msg)
		}
	}

	// 统一动作目录：深链与 MCP 的 dispatch 工具共用同一批动作（见 internal/action）。
	// 装配在这里是因为它需要三个门面实例；执行器只在真正被调用时才读 DB，
	// 因此此时 DB 尚未打开也不影响装配。
	actionCatalog = buildActionCatalog(todoSvc, noteSvc, scriptSvc, editorSvc)
	// SSH 面板的「问 AI」走本地 SSE（见 services/ai/ai_ask_stream.go）。
	// 注册只能发生在这里：prompt 组装在 sshx、流式端点在 ai，两边互相 import 会成环。
	aiSvc.RegisterAskStream("ssh", sshSvc.AskOverStream)
	// 剪贴板 / 笔记的「问 AI」同理，同一条 SSE（kind 区分场景）。
	aiSvc.RegisterAskStream("clipboard", clipSvc.AskAIOverStream)
	aiSvc.RegisterAskStream("note", noteSvc.AskAIOverStream)
	// 知识库问答同样走 SSE：前端逐字显示，最终答案只取结果不叠加增量。
	aiSvc.RegisterAskStream("kb", kbSvc.AskOverStream)

	// MCP 服务门面：协议/传输在 internal/mcp，本门面注册业务工具并提供前端启停接口。
	// 依赖剪贴板/工作空间/待办/诊断/系统/笔记/收藏/端口/集合/监控/知识库/下载器门面
	// （工具复用其能力，且必须复用同一实例而非另建），故在其后创建。
	envengine.SetMCPAppVersion(appVersion)
	mcpSvc := mcpsvc.NewMCPService(appService, clipSvc, pluginSvc, todoSvc, diagSvc, systemSvc, noteSvc, frecencySvc, portSvc, collectionSvc, monitorSvc, kbSvc, downloadSvc, sshSvc, envSvc, netdiskSvc, mailboxSvc, credentialsSvc, shelfSvc, sceneSvc, itemSvc, appVersion)
	// 脚本域工具（script_list / script_runs / script_log / script_run）复用同一实例，
	// 不另建一份：并发闸门（同一脚本不许并发）在实例内部，另建等于开了后门。
	mcpSvc.Script = scriptSvc
	// 统一动作目录：action_dispatch 与深链走同一批执行器（见 deeplink_main.go）。
	mcpSvc.Actions = actionCatalog

	// 总览聚合门面：九路首屏数据一次返回，800ms 内回多少给多少。
	// 依赖上面的领域门面实例，顺序不能提前到它们创建之前。
	dashboardSvc := dashboardsvc.NewDashboardService(
		appService, todoSvc, scriptSvc, monitorSvc, envSvc, dshSvc, portSvc,
		gitSvc, aiSvc, appService,
	)

	// 系统通知服务（用于待办定时提醒）
	notifier := notifications.New()

	// KV 持久化服务（浮窗位置记忆等轻量状态）。
	//
	// 必须显式给 Filename：kvstore.New() 是纯内存 store，进程退出即丢，
	// 浮窗位置记忆等于从来没生效过。落在数据目录下，随「整机迁移」的整目录打包一起走。
	// NewWithConfig 不会自动 Load（只有框架的 ServiceStartup 会）。这里先读一次，
	// 免得 ServiceStartup 之前的读取路径拿到空 store。
	winPosFile := filepath.Join(platform.DefaultDataDir(), "winpos.json")
	kvStore := kvstore.NewWithConfig(&kvstore.Config{
		Filename: winPosFile,
		AutoSave: true,
	})
	if err := kvStore.Load(); err != nil {
		// 文件损坏（断电写坏 / 手工编辑）不能让整个应用起不来：
		// 框架的 ServiceStartup 会再 Load 一次并直接返回错误，删掉重来即可。
		logger.W("浮窗位置文件损坏，已重置: %v", err)
		_ = os.Remove(winPosFile)
	}

	opts := application.Options{
		Name:        "快启坞",
		Description: "快启坞 QuickDock — 开发者资源集合与快速启动工具",
		// 单实例：框架内置实现（CreateMutex + 隐藏事件窗口）。二次启动时框架先通知
		// 首实例（OnSecondInstanceLaunch 把主窗口带到前台），再以 ExitCode 退出本进程。
		// UniqueID 与旧 Local\\QuickDock-Instance 同义：dev/prod 共用数据目录与同一把锁。
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "QuickDock-Instance",
			ExitCode: 0,
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if win := GetMainWindow(); win != nil {
					showMainWindow(win)
				}
				// 第二次启动时带的参数里可能有 quickdock:// 深链（用户点了链接，
				// 系统拉起新进程，单实例机制把它带到这里）。先显示窗口再执行：
				// 动作失败时至少有界面能弹出原因，而不是「点了链接什么都没发生」。
				// 放到 goroutine：回调在框架的实例协调路径里，同步做 DB 写入会拖住发送方。
				raw := deeplink.Extract(data.Args)
				// 也可能是终端里敲的 `qd ...`：第二个实例把 argv 原样带过来，
				// 没有现成深链时按 CLI 翻译一次（与首启同一套翻译/白名单）。
				if raw == "" {
					args := data.Args
					if len(args) > 0 {
						args = args[1:]
					}
					raw = cli.ParseInDir(args, data.WorkingDir)
				}
				if raw != "" {
					go dispatchDeepLink(raw)
				}
			},
		},
		Services: []application.Service{
			application.NewService(appService),
			application.NewService(moduleSvc),
			application.NewService(netActivitySvc),
			application.NewService(envSvc),
			application.NewService(storageSvc),
			application.NewService(dshSvc),
			application.NewService(aiSvc),
			application.NewService(updateSvc),
			application.NewService(clipSvc),
			application.NewService(diagSvc),
			application.NewService(systemSvc),
			application.NewService(todoSvc),
			application.NewService(monitorSvc),
			application.NewService(dashboardSvc),
			application.NewService(logtailSvc),
			application.NewService(notifySvc),
			application.NewService(recycleSvc),
			application.NewService(noteSvc),
			application.NewService(collectionSvc),
			application.NewService(frecencySvc),
			application.NewService(sceneSvc),
			application.NewService(snapshotSvc),
			application.NewService(itemSvc),
			application.NewService(bookmarkSvc),
			application.NewService(feedSvc),
			application.NewService(portSvc),
			application.NewService(weatherSvc),
			application.NewService(dashfeedSvc),
			application.NewService(mailboxSvc),
			application.NewService(mailClientSvc),
			application.NewService(shelfSvc),
			application.NewService(gitSvc),
			application.NewService(kbSvc),
			application.NewService(downloadSvc),
			application.NewService(netdiskSvc),
			application.NewService(sshSvc),
			application.NewService(terminalSvc),
			application.NewService(credentialsSvc),
			application.NewService(scriptSvc),
			application.NewService(editorSvc),
			application.NewService(mcpSvc),
			application.NewService(pluginSvc),
			application.NewService(notifier),
			application.NewService(kvStore),
		},
		Assets: application.AssetOptions{
			Handler: assetHandler(),
		},
	}

	applyPlatformAppOptions(&opts)
	app := application.New(opts)
	// 深链执行完要广播事件，而它只能在 New 之后存在（opts 里的二次启动回调
	// 是闭包，调用时这个变量已经赋值）。
	appInstance = app

	// 先把插件共享资源（common.css / common.js）同步到 ~/.quickdock/plugins/builtin/
	// 必须早于插件加载，确保宿主注入的兼容样式/脚本是最新版本。
	// 放在 application.New 之后：二次启动已在 New 内部退出，避免与首实例并发写插件目录。
	extractSharedPluginAssets(pluginMgr, &sharedPluginAssets)

	// 插件扫描与加载不在这里：磁盘目录只代表「曾经被放到这里」，真正的启用状态在数据库里，
	// 而数据库要到 ServiceStartup 才打开。改由 services/lifecycle.go 在 DB 就绪后按启用列表加载。

	// 传入 App 引用给 AppService
	appService.SetApp(app)

	// 深链结果槽：前端挂载后主动来取一次（首启带参数时 Emit 会丢，槽不会）。
	appService.TakePendingDeepLink = takePendingDeepLink

	// 启动本地 AI 流式服务（127.0.0.1 随机端口，供前端 fetch 流式读取）
	aiSvc.StartAIStreamServer()
	// 局域网手机访问服务（仅环境管理中开启且设过密码时监听）
	if err := aiSvc.StartAILanServer(); err != nil {
		logger.W("[ai-lan] 启动失败: %v", err)
	}

	// 初始化自动更新器（GitHub Releases Provider）
	if err := initUpdater(app, appVersion); err != nil {
		logger.E("更新器初始化失败（非关键错误，自动更新不可用）: %v", err)
	} else {
		// 核对上一次就地替换更新是否真的把版本提上去（防"反复提示同一个装不上的版本"）
		updatesvc.ResolvePendingUpdate(appVersion)
	}

	// 自动更新检查：包进 StartModule，让「设置里关掉」与「退出应用」共用同一条
	// 停止路径。首次启动不再在这里直接拉起——交给 ServiceStartup 的模块总闸，
	// 否则用户关掉它之后每次启动都会被强行打开。
	appService.StartUpdateCheckerFn = func() {
		appService.StartModule(module.Update, func(quit <-chan struct{}) {
			updateSvc.StartAutoUpdateChecker()
			<-quit
			updateSvc.StopAutoUpdateChecker()
		})
	}
	// 退出路径统一收尾：常驻循环要能被退出信号终止（与 StopAIJobsFn 同纪律）
	appService.StopUpdateCheckerFn = updateSvc.StopAutoUpdateChecker

	// 后台模块总闸：ServiceStartup 里按持久化开关逐个拉起（关闭的不启动）。
	appService.StartEnabledModulesFn = moduleSvc.StartEnabled

	// 注入版本号到 AppService（供前端获取）
	appService.AppVersion = appVersion

	// 注入通知服务引用（供待办提醒调度器使用）
	appService.Notifier = notifier

	// 浮窗位置记忆：windows.go 的延迟工厂在创建窗口时读取、失焦/退出时保存。
	// 必须在 app.Run() 前赋值——kvstore 的数据在 ServiceStartup 时才加载，
	// 而浮窗均为懒创建（Run 之后），时序安全。
	winPosKV = kvStore

	// 独立浮窗底色随主题切换（剪贴板/笔记/窗口管理/SSH；palette 刻意透明不参与）
	appService.ApplyFloatingThemeFn = ApplyFloatingTheme

	// 创建插件窗口管理器（需要 app 引用，只能放在 New 之后）
	appService.PluginWindowMgr = plugin.NewPluginWindowManager(app, pluginMgr, uiZoom)

	// 诊断页「活动窗口数」：主窗口/浮窗 + 插件独立窗口。必须在窗口管理器创建后注入。
	diagSvc.WindowStatsFn = func() diagsvc.WindowStats {
		created, visible := quickdockBaseWindowStats()
		if pm := appService.PluginWindowMgr; pm != nil {
			pc, pv := pm.WindowCount()
			created += pc
			visible += pv
		}
		return diagsvc.WindowStats{Visible: visible, Created: created}
	}

	// 诊断页「窗口模块」：每个已创建窗口对应一个 WebView2 渲染进程（任务管理器里同名，
	// 这张表负责对上号）。插件独立窗口按数量聚合成一行，与上面的统计口径保持一致。
	diagSvc.WindowModulesFn = func() []diagsvc.WindowModule {
		mods := quickdockWindowModules()
		if pm := appService.PluginWindowMgr; pm != nil {
			if total, visible := pm.WindowCount(); total > 0 {
				mods = append(mods, diagsvc.WindowModule{
					ID: "plugin", Created: true, Visible: visible > 0, Count: total,
				})
			}
		}
		return mods
	}

	// 注入窗口可见性判定，供插件管理器闲置自动降级时跳过「正打开」的插件。
	pluginMgr.SetWindowVisibleChecker(appService.PluginWindowMgr.IsWindowVisible)

	// 创建主窗口（启动时恢复上次记住的尺寸/位置）
	mainRect := loadWindowState()
	mainOpts := application.WebviewWindowOptions{
		Title:  appTitle,
		Width:  windowPx(appWidth),
		Height: windowPx(appHeight),
		// 最小尺寸同样按档位放大：否则 zoom 1.2 时用户能把窗口拖到 CSS 视口
		// 800/1.2 = 667，一票 680~780px 的弹层直接溢出屏幕。
		MinWidth:         windowPx(appMinWidth),
		MinHeight:        windowPx(appMinHeight),
		Frameless:        false,
		BackgroundColour: services.WindowBackground(true), // 首帧默认深色，前端挂载后 ApplyTheme 会按实际主题纠正
		URL:              "/",
		// 文件置物架需要真实绝对路径：WebView2 下 HTML5 dataTransfer.files 只给文件名，
		// 路径只能由宿主的 WindowFilesDropped 事件传回来。只有带
		// data-file-drop-target 的元素会触发，不会干扰其它页面的内部拖拽排序。
		EnableFileDrop: true,
		// 整体等比缩放（值见常量 uiZoom，主窗口与所有独立浮窗共用同一系数）。
		Zoom: uiZoom,

		// 关掉 WebView2 原生右键菜单（返回 / 刷新 / 另存为 / 打印 / 更多工具）。
		// 这是给正式包用的框架级开关：Wails v3 的 Windows 实现写成
		//   AreDefaultContextMenusEnabled = debugMode || !DefaultContextMenuDisabled
		// 调试模式（本机常开的 wails3 dev）会无条件把菜单打开、把本选项短路，
		// 这个默认菜单正是留给右键「检查」调试用的，故主窗口 index.html 不再做
		// 页面级拦截；插件 / DSH 独立窗口仍由 plugin.html 与插件桥脚本兜底，
		// 避免 dev 下右键刷新丢掉编辑中的状态。
		DefaultContextMenuDisabled: true,
	}
	if mainRect != nil {
		// 记录里是逻辑尺寸，还原成当前档位下的 DIP。
		mainOpts.Width = windowPx(mainRect.Width)
		mainOpts.Height = windowPx(mainRect.Height)
		mainOpts.X = mainRect.X
		mainOpts.Y = mainRect.Y
	}
	// 按档位放大后的初始尺寸可能超出小屏工作区（1.2 档 = 1320 宽，1280 的屏放不下）。
	// 收到工作区的 95%，但不得低于最小尺寸——低于 min 时 Wails 会自己夹，窗口比例
	// 会变得很怪，不如让超宽那侧由系统去处理。
	if scr := app.Screen.GetPrimary(); scr != nil && scr.WorkArea.Width > 0 {
		wa := scr.WorkArea
		if maxW := wa.Width * 95 / 100; mainOpts.Width > maxW && maxW >= mainOpts.MinWidth {
			mainOpts.Width = maxW
		}
		if maxH := wa.Height * 95 / 100; mainOpts.Height > maxH && maxH >= mainOpts.MinHeight {
			mainOpts.Height = maxH
		}
	}
	// 主窗口用用户选的档位（浮窗在 applyWindowPlatformOptions 里统一用 Acrylic）。
	// off 时是 no-op，不会动 BackgroundType / Windows，保持原有实色配置。
	applyWindowBackdrop(&mainOpts, false)
	mainWindow := app.Window.NewWithOptions(mainOpts)
	logWindowCreated("main", mainOpts.Title)

	// 主窗口就绪 = Wails 平台层已初始化（app.Run 里的 newPlatformApp 已完成）。
	// 浮窗预建必须等这个信号，不能再用「进程启动后固定睡 1.5s」去赌 impl 就绪。
	// WindowShow / WindowRuntimeReady 谁先到都算，Once 保证 channel 只关一次；
	// 两个事件都漏掉时由 precreateFloatingWindows 的超时兜底接住。
	mainWindowReady := make(chan struct{})
	var mainWindowReadyOnce sync.Once
	markMainWindowReady := func(*application.WindowEvent) {
		mainWindowReadyOnce.Do(func() { close(mainWindowReady) })
	}
	mainWindow.OnWindowEvent(events.Common.WindowShow, markMainWindowReady)
	mainWindow.OnWindowEvent(events.Common.WindowRuntimeReady, markMainWindowReady)

	// 保存主窗口引用供 tray.go 使用
	SetMainWindow(mainWindow)
	appService.MainWindow = mainWindow

	// 首启深链：等主窗口就绪再执行（动作可能需要 DB，且失败时要能弹 toast）。
	// 不等前端加载完成——结果进 pending 槽，前端挂载后自己来取，
	// 这样「窗口刚起、页面还没渲染」这种时序不会被当成失败。
	if startupDeepLink != "" {
		raw := startupDeepLink
		go func() {
			select {
			case <-mainWindowReady:
			case <-time.After(10 * time.Second):
				logger.W("[deeplink] 主窗口 10s 内未就绪，仍尝试执行启动深链")
			}
			dispatchDeepLink(raw)
		}()
	}
	// 让插件窗口创建时对齐到主窗口所在显示器（多屏场景）
	appService.PluginWindowMgr.SetMainWindow(mainWindow)

	// 窗口尺寸/位置记忆：移动或缩放结束后（防抖）把矩形写入配置文件，
	// 下次启动 loadWindowState() 恢复。最大化/最小化态不记录，避免恢复成畸形窗口。
	mainWindow.RegisterHook(events.Common.WindowDidResize, func(*application.WindowEvent) {
		scheduleSaveWindowState(mainWindow)
	})
	mainWindow.RegisterHook(events.Common.WindowDidMove, func(*application.WindowEvent) {
		scheduleSaveWindowState(mainWindow)
	})

	// 窗口关闭时隐藏到托盘（而不是退出）
	mainWindow.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !trayQuitRequested.Load() {
			windowFlags.Main.Store(false)
			windowFlags.Clipboard.Store(false)
			event.Cancel()
			go mainWindow.Hide()
		}
	})

	// 同步窗口可见状态
	mainWindow.RegisterHook(events.Common.WindowMinimise, func(event *application.WindowEvent) {
		windowFlags.Main.Store(false)
	})
	mainWindow.RegisterHook(events.Common.WindowRestore, func(event *application.WindowEvent) {
		windowFlags.Main.Store(true)
	})

	// 主窗口就绪后，才在后台对账拉起「已开启常驻」的本地服务（redis / caddy / php ...）。
	// 这些服务启动前的探测与校验（端口占用 / caddy validate / 版本扫描）全是子进程调用，
	// 串行耗时 7s 以上；原先同步跑在 SetApp 里、也就是 app.Run() 之前，把主窗口显示拖到 16s。
	// 拆开后主界面先可用，本地服务随后在后台按期望态补齐。
	//
	// 锚点是 mainWindowReady（WindowShow 或 WindowRuntimeReady 谁先到就算），**不是** WindowShow：
	// 对账是进程级的后台动作，跟「窗口有没有画出来」没有逻辑关系。挂在 WindowShow 上时，
	// 只要窗口不以可见态出现（启动密码保护的初始隐藏、将来的静默启动），WindowShow 就不发，
	// 对账被无限期拖住——端口干净时 watchdog 15s 后还能兜住，但上次异常退出留下的孤儿
	// 会一直占着端口（ReclaimOrphans 只在 ReconcileEnabled 之前跑一次，watchdog 没有等价逻辑），
	// 表现为「开机后 redis/caddy 一直不起」。
	//
	// 8s 兜底：两个就绪事件都漏掉（窗口创建失败等）也不能把对账拖死。
	go func() {
		select {
		case <-mainWindowReady:
		case <-time.After(8 * time.Second):
			logger.W("[启动] 主窗口 8s 内未就绪，仍开始后台对账本地服务（进程启动 → 此处 = %v）",
				time.Since(bootAt).Round(time.Millisecond))
		}
		logger.I("[启动] 主窗口已就绪，转后台对账启动本地服务（进程启动 → 就绪 = %v）",
			time.Since(bootAt).Round(time.Millisecond))
		appService.StartEnvServicesAsync()
	}()

	// 文件拖放：只认显式声明了 data-file-drop-target 的落点。
	// 置物架收文件；下载页的种子 / Metalink 需要真实路径（WebView2 的 File 只给文件名），
	// 这里只把路径转发给前端，加任务仍走页面自己的新建弹框，保存目录与高级选项照样可改。
	//
	// 用 OnWindowEvent 而不是 RegisterHook：Wails v3.0.0 的拖放派发
	// （handleDragAndDropMessage）只遍历 eventListeners，不看 eventHooks，
	// hook 在这类事件上静默收不到回调。详见 windows.go 的 initEditorWindow。
	mainWindow.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		details := event.Context().DropTargetDetails()
		if details == nil {
			return
		}
		files := event.Context().DroppedFiles()
		if len(files) == 0 {
			return
		}
		if elementIs(details, "dl-drop-target", "dl-drop") {
			app.Event.Emit("download:files-dropped", files)
			return
		}
		if !elementIs(details, "qd-shelf-drop", "qc-drop") {
			return
		}
		if res := shelfSvc.AddPaths(files); res != nil && res.Code != 0 {
			logger.W("[WRN] shelf drop: %s", res.Msg)
			return
		}
		app.Event.Emit("shelf:changed")
	})

	// 剪贴板/命令面板/插件窗口使用延迟创建（按需初始化，减少启动内存占用）
	// 将延迟工厂函数注入 AppService，供前端 Wails 绑定调用
	InjectWindowGetters(appService, app)

	// 应用退出信号：app.Run() 返回即关闭。心跳与浮窗预建都靠它收尾——
	// 预建 goroutine 若在退出后还投递 InvokeAsync，框架 impl 已不可用，必然 panic。
	appQuit := make(chan struct{})

	// 剪贴板 / 命令面板默认在启动后预建（热键高频入口，见 precreateFloatingWindows）。
	// 笔记 / 窗口管理仍「首次用到才创建」：它们的渲染进程空闲也常驻 30–80MB，
	// 而多数会话根本用不到。
	//
	// 历史：这里原本是全部懒创建，更早则是在 app.Run() 之前同步预建三个浮窗。
	// 同步预建的代价是一开机多占 100–240MB，且把主窗口显示推后；现在改由
	// newFloatingWindowOnMainThread 承担跨线程建窗约束，预建挪到 Run 之后错峰执行。
	if os.Getenv("QD_PRECREATE_WINDOWS") != "0" {
		precreateFloatingWindows(appService, mainWindowReady, appQuit)
	}

	// 预创建截图覆盖窗口（原生 Win32 分层窗口，不走 WebView）。
	// 放在 app.Run() 之前的原因同上面的浮窗：预创建后热键触发路径只剩
	// 「抓屏 + 显示窗口」，不必在热键回调 goroutine 上承担建窗开销。
	services.InitScreenshotOverlay()
	// 贴图钉屏的右键菜单要用到宿主能力（剪贴板 / 原生保存对话框），注入进去。
	// 钉图窗口是纯 GDI 的原生窗口，自己在独立线程上跑消息泵。
	services.InitScreenshotPins(app)

	// 渲染进程看门狗：先于 Run 启动，给前端提供自愈所需的心跳信号。
	startRenderHeartbeat(app, appQuit)

	// SSH / 编辑器窗口隐藏超时自动销毁的扫掠协程（省常驻内存，见 windows.go）。
	startWindowAutoDestroySweeper(appQuit)

	// 运行应用
	// 注意：Wails 框架会为每个窗口各打印一行笼统的
	// "[WebView2] Environment created successfully"（同一 UDF 下底层 environment
	// 其实是共享的，那行日志不对应某个具体窗口；窗口名由 logWindowCreated 单独打）。
	// 此处补充宿主侧细节日志，让启动信息更具可读性
	//（数据目录 / 版本 / 优化参数 / 窗口计划 / 屏幕数）。
	logStartupDetail(app, mainOpts, mainRect)

	err := app.Run()
	// Run 返回即主窗口已销毁：先广播退出信号，停掉心跳与尚未执行的浮窗预建，
	// 否则它们还会对着已销毁窗口 Emit / 往已失效的 impl 投递主线程任务。
	close(appQuit)
	// CPU profile 与执行追踪必须在进程退出前 Stop，确保文件尾部与采样数据完整落盘。
	if r := diagSvc.StopCPUProfile(); r != nil && r.Code != 0 {
		logger.W("停止 CPU profile 失败: %s", r.Msg)
	}
	if r := diagSvc.StopTrace(); r != nil && r.Code != 0 {
		logger.W("停止执行追踪失败: %s", r.Msg)
	}
	if err != nil {
		// 启动失败必须让用户「当场」看到，而不只是躺在日志里。
		//
		// 三条通道各管一段，互不替代：
		//   ① logger.E → 日志文件（排障的事实来源，带时间戳与上下文）
		//   ② stderr   → dev 构建有真实控制台，由 logger 的 tee 自动带走
		//   ③ 原生弹窗 → 正式版是 -H windowsgui，没有控制台；不弹窗的话
		//      用户看到的就是「双击了，窗口没起来，也没有任何提示」。
		// v0.0.25 的迁移失败正是这样被漏掉的：控制台空白，只有翻 log 才知道
		// 是哪条 SQL 报错。
		logger.E("应用运行失败: %v", err)
		sysutil.ShowFatalError("QuickDock 无法启动",
			fmt.Sprintf("%v\n\n详细日志：\n%s", err, logger.LogDir()))
		// 不调用 log.Fatal，确保下面的 ShutdownAll 执行
	}

	// 标记窗口态保存已停用：app.Run 返回后主窗口将被销毁，延迟的 timer 回调若仍触发
	// 会操作已销毁窗口 → panic。Stop 双重保险（guard 已能挡住绝大多数情况）。
	windowStateQuit.Store(true)
	windowStateMu.Lock()
	if windowStateSaveTimer != nil {
		windowStateSaveTimer.Stop()
	}
	windowStateMu.Unlock()

	// 退出清理（安全网）：停止 AI 流式服务、关闭所有插件进程与窗口。
	// 与 AppService.ServiceShutdown 中的 ShutdownAll/CloseAll 形成双重保险——
	// 两条退出路径（托盘退出 vs v3 生命周期）各自兜底；ShutdownAll/CloseAll 内部
	// 以 guard 保证幂等，重复调用安全无副作用，故此处与 ServiceShutdown 重复是有意设计。
	aiSvc.StopAIStreamServer()
	aiSvc.StopAILanServer()
	asr.Default.StopResident()
	pluginMgr.ShutdownAll()
	// 关闭 SSH 终端会话：会话常驻在 Go 侧（关窗口不断连），
	// 进程退出时必须主动收掉，否则远端会残留一串没断的 shell 进程。
	sshSvc.Shutdown()
	// 本机终端同理：不主动收掉会留下挂在进程组里的 shell。
	_ = terminalSvc.ServiceShutdown()
	// 取消网盘所有在途传输（下载/上传/列目录共用 transferCtx）。进程退出时正在
	// 跑的 .part 会由 transport 取消触发清理，不留半截文件；Close 内部 cancel 幂等。
	netdiskSvc.Close()
	// 脚本域：关掉 HTTP 触发监听，并取消所有在途脚本进程（取消 → taskkill 连孙进程）。
	scriptSvc.Shutdown()
	if appService.PluginWindowMgr != nil {
		appService.PluginWindowMgr.CloseAll()
	}
	// env 服务（redis / caddy / nginx / php-cgi ...）是独立子进程，不随宿主退出而结束，
	// 主动停止以免留下孤儿（孤儿会被下次启动的对账误判为「已在运行」而永久脱管）。
	// 与 ServiceShutdown 中的调用互为安全网，StopAllOnExit 幂等。
	if appService.Env != nil {
		appService.Env.StopAllOnExit()
	}
}

// initUpdater 初始化 Wails 自动更新器（endpoint provider + Ed25519 签名验证）
//
// 安全模型：
//
//	CI 用 Ed25519 私钥（仓库 Secret UPDATER_PRIVATE_KEY）对裸二进制签名，
//	产出 manifest.json（含 sha512 摘要 + ed25519ph 签名），随每个 release 发布。
//	应用经 GitHub 稳定地址 releases/latest/download/manifest.json 拉取该 manifest，
//	用编译期内嵌的公钥（updater.key.pub，见文件顶部 //go:embed）验签——
//	fail closed：签名或摘要不符直接报错、不安装。
//	这能防"发布账号 / CI 被攻破"级别的供应链攻击：攻击者即便替换了 release 资产，
//	没有私钥也伪造不出有效签名，更新会被拒绝。（相较于此前的 SHA256 校验和，
//	校验和只能防传输损坏 / 下错文件，挡不住发布者被冒充。）
func initUpdater(app *application.App, version string) error {
	// 自定义 HTTP 客户端：
	// 1) 沿用 Go 默认传输层各项超时（连接/TLS 握手等）。
	// 2) 代理优先级：环境变量 HTTP_PROXY/HTTPS_PROXY/NO_PROXY 优先；
	//    未配置时回退读取 Windows 系统代理注册表（Clash/v2rayN 等工具的"系统代理"模式
	//    只写 WinINET 注册表、不设环境变量，Go 的 ProxyFromEnvironment 默认读不到）。
	// 3) 不设整体 Timeout（默认 30s 会把大体积安装包下载直接掐断），
	//    真正的超时由调用方传入的 ctx 控制（见 services/update.go）。
	// 自定义 HTTP 传输层：沿用 Go 默认传输层的各项超时。
	// http.DefaultTransport 默认为 *http.Transport，但可能被第三方库替换；用类型断言失败兜底新建，
	// 避免非 *http.Transport 时断言 panic（此前若被替换会直接崩在启动期）。
	baseTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		baseTransport = &http.Transport{}
	}
	transport := baseTransport.Clone()
	transport.Proxy = updaterProxyFunc
	// 挂 netlog：更新检查是每 24 小时一次的后台外发，用户应当能在
	// 「网络活动」里看到它到底连了 GitHub 还是镜像站。
	httpClient := &http.Client{Transport: netlog.Wrap(netlog.Update, transport), Timeout: 0}

	// endpoint provider：从签名 manifest 拉取更新信息并验签。
	// 镜像重试由 NewMirrorUpdaterProvider 包装（国内网络加速），Check/Download
	// 直连失败都会自动走镜像重试。
	ep, err := endpoint.New(endpoint.Config{
		URL:        updatesvc.ManifestURL,
		HTTPClient: httpClient,
	})
	if err != nil {
		return fmt.Errorf("创建 endpoint provider 失败: %w", err)
	}

	// 用镜像 provider 包装：直连 GitHub 失败时自动尝试加速镜像（国内网络）。
	// 签名验证不受影响（镜像只改传输 URL，无法篡改内容）。
	provider := updater.Provider(updatesvc.NewMirrorUpdaterProvider(ep, httpClient, updatesvc.ManifestURL))

	return app.Updater.Init(updater.Config{
		CurrentVersion: version,
		Providers:      []updater.Provider{provider},
		PublicKey:      updaterPublicKey,
		// 不启用 Wails 内置周期检查：它会走 CheckAndInstall 自动下载却永不重启
		// （Restart 仅由 Wails 内置窗口触发，本项目用自定义 UI）。后台"检查+通知"
		// 改由 AppService.StartAutoUpdateChecker 驱动，复用手动检测的同一套 UI 与重启逻辑。
		CheckInterval: 0,
	})
}

// extractSharedPluginAssets 把插件共享资源（common.css / common.js）增量同步到
// ~/.quickdock/plugins/builtin/，供早期安装的外部插件引用——它们的前端仍写着
// ../builtin/common.css，新版插件自带 qd-theme.css，不再依赖它。
//
// 在插件加载（services/lifecycle.go 按 DB 启用列表扫描）之前调用，确保宿主注入的
// 兼容样式/脚本是最新版本；仅覆盖内容变化的文件。
//
// 这里不再有内置插件：内置插件方案搁置，插件一律来自市场或本地 zip 安装，
// 因此本函数只同步共享资源，不注册也不加载任何插件。
func extractSharedPluginAssets(mgr *plugin.Manager, sharedFS *embed.FS) {
	// 目标目录沿用 builtin 这个名字：它已经写进历史插件前端的 <link> 路径，
	// 改名会让已装插件丢样式。仓库侧源目录已改为 plugins/shared。
	sharedDir := filepath.Join(mgr.PluginsDir(), "builtin")
	if err := os.MkdirAll(sharedDir, 0755); err != nil {
		logger.W("QuickDock: 创建插件共享资源目录失败: %v", err)
		return
	}
	for _, name := range []string{"common.css", "common.js"} {
		data, err := sharedFS.ReadFile(path.Join("plugins/shared", name))
		if err != nil {
			logger.W("QuickDock: 读取共享资源 %s 失败: %v", name, err)
			continue
		}
		if err := syncEmbeddedFile(filepath.Join(sharedDir, name), data); err != nil {
			logger.W("QuickDock: 同步共享资源 %s 失败: %v", name, err)
		}
	}
}

// syncEmbeddedFile 写入文件，内容与本地一致时跳过（避免每次启动全量重写磁盘）
func syncEmbeddedFile(dstPath string, data []byte) error {
	if cur, err := os.ReadFile(dstPath); err == nil && bytes.Equal(cur, data) {
		return nil
	}
	return os.WriteFile(dstPath, data, 0644)
}
