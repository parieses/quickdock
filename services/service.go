package services

import (
	"context"
	"sync"
	"sync/atomic"

	"quickdock/internal/db"
	dshcore "quickdock/internal/dsh"
	"quickdock/internal/env"
	"quickdock/internal/logger"
	"quickdock/internal/module"
	"quickdock/internal/plugin"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// 工作空间表仍需一行「宿主」记录（scenes/collections/items 的 workspace_id 是
// NOT NULL 外键），这一行由 internal/db 的 defaultWorkspaceID 按需补建，
// 不出现在任何界面与接口参数里。产品层面已无「工作空间」概念。

// envVersionsEvent 上游版本列表刷新完成的事件载荷（quickdock:env:versions）。
// 前端收到后直接替换该运行时的可选版本，不必自己再发一次查询。
type envVersionsEvent struct {
	Runtime  string   `json:"runtime"`
	Versions []string `json:"versions"`
}

// AIHooks 集中收纳由 services/ai 注入宿主的 AI 能力回调。
//
// services/ai 反向 import services（门面需要 ApiResult 与 App 回指），宿主不能
// 直接持具体类型，只能由 main.go / services/ai 在装配阶段注入函数。把这些字段
// 收进一个结构并匿名嵌入 AppService，既让 AppService 的字段表保持可读，又靠
// Go 的字段提升让现有 app.AskAIFn / app.PurgeAIJobsFn 等 90+ 处调用点与装配
// 代码零改动，Wails 绑定签名也不受影响。
type AIHooks struct {
	// AskAIFn 注入「一次性 AI 问答」能力（实现在 services/ai 包，避免循环依赖）。
	//
	// 为什么是函数而不是 *ai.AIService 指针：services/ai 反过来 import services
	// （门面需要 ApiResult 与 App 回指），若这里持具体类型就构成环。
	// 函数签名是唯一能同时被 sshx 与 plugin 复用、又不必 import ai 包的形状。
	//
	// 语义：传入 system 与 question，返回模型正文与所用模型名。
	// 由 main.go 在创建 aiSvc 之后注入；未注入时调用方须判 nil（插件无 AI 配置、
	// AI 服务构造失败等）。
	//
	// 可选 maxPromptRunes 由需要的调用方显式声明更大的问题预算（0/缺省 = 默认
	// AskMaxUserRune）；超过预算会被拒绝而非静默截断。
	AskAIFn func(system, question string, timeoutSec int, maxPromptRunes ...int) (text string, model string, err error)

	// RunAIScheduledFn 注入「定时任务到点跑一段 AI 提示词」（实现在 services/ai 包）。
	//
	// 与 AskAIFn 同因：services/ai 反向 import services，这里不能持具体类型。
	// runAgent 又刻意非导出（EventSink 参数过不了 JSON 绑定），只能由 ai 包内部
	// 提供一个收基本类型的包装方法，再由 main.go 装配成这个函数字段。
	// 未注入（AI 服务没起来）时定时任务返回明确失败，而不是静默跳过。
	//
	// onProgress 是执行期的步骤回调（工具名 + 参数摘要），可为 nil。定时任务
	// 没有 SSE 连接，不给这条通道的话用户在界面上只能看到一个转圈——不知道
	// 它到底在读文件、跑命令，还是卡住了。
	RunAIScheduledFn func(in ScheduledAIRun, onProgress func(tool, args string)) ScheduledAIRunResult

	// EnsureScheduleSpaceFn / SyncScheduleSpaceNameFn 注入「定时任务专属空间」的
	// 建与改名同步（实现在 services/ai 包，原因同 RunAIScheduledFn）。
	// 保存 AI 任务时就要把空间建出来，不能等第一次执行；空间被用户删掉时
	// 执行前也会再 ensure 一次，按原 created_at 重建，名字不会随时间漂移。
	EnsureScheduleSpaceFn   func(taskID, taskName, createdAt string) string
	SyncScheduleSpaceNameFn func(taskID, oldName, newName, createdAt string)

	// AskAIFnStream 与 AskAIFn 同源，但 onToken 逐段回调增量文本，供前端流式渲染。
	// 调用方（SSH / 剪贴板面板）在 onToken 里把增量经 Wails 事件推给前端即可。
	// onToken 允许为 nil（如插件这类拿不到前端通道的调用方，退化成一次性返回）。
	AskAIFnStream func(system, question string, timeoutSec int, onToken func(text string)) (text string, model string, err error)

	// AskAIFnStreamReason 与 AskAIFnStream 同源，多一个 onReason（思考增量）。
	//
	// 单独一个字段而不是改上面那个签名：上面那个被插件宿主 API（goja）直接
	// 复用，改签名要动另一套调用约定；而「要不要显示思考」只有面板关心。
	// 面板正在从 Wails 事件搬到本地 SSE（见 services/ai/ai_ask_stream.go），
	// 顺手把思考流也接上——否则开了 thinking 的模型在首字之前是纯黑屏。
	// thinking=false 表示「这一轮强制不思考」：SSH / 笔记 / 剪贴板面板都给了
	// 用户一个开关，关掉后首字明显更快（不用先想再答），代价是复杂推理变弱。
	//
	// convID 是可选的归属会话：SSH 面板每轮问答都发生在自己的任务会话里，
	// 传进来才能把 token 累加到那条任务上（否则统计里恒为 0）。
	// 笔记 / 剪贴板 / 知识库没有会话，传空串即可。
	AskAIFnStreamReason func(convID, system, question string, timeoutSec int, thinking bool, onToken, onReason func(text string)) (text string, model string, err error)

	// AIAvailableFn 报告当前是否配置了可用的 AI 档案（供插件在调用 host.ai.ask 前预检，
	// 避免「盲目调用 → 拿到未配置/不可用 的裸错」）。
	//
	// 与 AskAIFn 同因：services/ai 反向 import services，这里不能直接持 *ai.AIService，
	// 函数签名是唯一能复用 AIAvailable() 又不构成环的形状。返回值为
	// (可用, 不可用原因, 激活档案名, 激活模型名)；原因取 AIAvailable 的 reason
	// （no_profile / no_endpoint / unavailable），无具体原因时为空串。
	AIAvailableFn func() (available bool, reason, profile, model string)

	// EnsureLocalAIProviderFn 注入「维护一条本机推理服务的 AI 接入」（实现在 services/ai 包）。
	//
	// 用武之地：环境管理里启动 Strata 之后自动注册它的 OpenAI 兼容入口。
	// 端口、模型名、Key 都只有运行时才知道，让用户手抄三个值等于给每个新手挖坑；
	// 由后端按「同名档案就地更新」维护一条，装完即可在 AI 页选中。
	//
	// 与上面几个 Fn 同因：services/ai 反向 import services，不能直接持具体类型。
	EnsureLocalAIProviderFn func(name, baseURL, model, apiKey string) (created bool, err error)

	// EmbedConfigFn 注入「当前激活 AI 档案的接口地址与明文 API Key」（实现在 services/ai 包）。
	//
	// 知识库的 embedding 复用聊天那套供应商配置，只有模型名单独配（见 kb_settings）：
	// 用户填一次模型名就能建向量索引，不必再抄一遍 Key 和 BaseURL。
	// 返回 ok=false 表示没有可用档案，知识库自动降级为纯关键词检索，
	// 而不是让整个功能不可用。
	//
	// 与上面几个 Fn 同因：services/ai 反向 import services，不能直接持具体类型。
	EmbedConfigFn func() (baseURL, apiKey string, ok bool)

	// PurgeAICheckpointsFn 清理过期的 AI 编辑快照（库行 + 磁盘目录）。
	//
	// 与上面几个 Fn 同因：实现在 services/ai（快照目录的布局只有它知道），
	// 而清理要挂在 services 的启动后台协程里与剪贴板、墓碑同一趟做。
	// 未注入时（AI 服务没起来）跳过——那种情况下本来也没有快照。
	PurgeAICheckpointsFn func()

	// PurgeAIJobsFn 清掉过期的 AI 后台任务（库行 + 日志文件），启动时调一次。
	// 与快照同因：日志目录的布局只有 services/ai 知道。
	PurgeAIJobsFn func()

	// PurgeAIConversationFn 彻底删除一条 AI 任务时清掉它在磁盘上的产物
	// （任务目录 / 隔离工作区 / 外置工具结果 / 回滚点快照）。
	//
	// 挂在「真删」的三条路径上（回收站单条彻底删除、清空回收站、墓碑过期），
	// 不挂软删除：软删是进回收站，那一刻还能恢复，产物先删掉会让恢复出来的
	// 对话里图片与回滚点全是残的。
	// 与上面几个 Fn 同因：这些目录怎么布局只有 services/ai 知道，宿主只负责
	// 「什么时候该清」（见 recycle_ai.go 的 PurgeAITombstoneArtifacts）。
	PurgeAIConversationFn func(convID string)

	// StopAIJobsFn 终止所有还在跑的 AI 后台任务，退出时调一次。
	//
	// 必须主动杀：它们是独立进程组（为了能整组杀掉 npm→node 这样的孙子进程），
	// 宿主退出不会带走。留下的 node / dotnet 会一直占着端口，
	// 而用户下次启动只看到「端口被占用」，完全联想不到是 AI 起的。
	// 这也正是「关闭 QuickDock 会终止后台任务」这句话的兑现方式。
	StopAIJobsFn func()
}

// AppService 应用服务 — 所有 Wails 前端绑定方法集中在此
type AppService struct {
	app *application.App
	DB  *db.Database

	// 主窗口引用（由 main.go 在创建窗口后设置）
	MainWindow *application.WebviewWindow

	// ApplyFloatingThemeFn 把主题同步到 main 包持有的独立浮窗（剪贴板/笔记/窗口管理/SSH/命令面板）。
	// 由 main.go 注入：浮窗在 windows.go 懒创建、AppService 在 services 包，不能反向 import。
	// ApplyTheme 会在每次主题切换时调它，新建浮窗则读 currentThemeDark 直接用对应底色。
	ApplyFloatingThemeFn func(isDark bool)

	// 次要窗口延迟创建（由 main.go 注入工厂函数，避免启动时创建所有 WebView2 实例）
	GetClipboardWindow func() *application.WebviewWindow
	GetPaletteWindow   func() *application.WebviewWindow
	GetNoteWindow      func() *application.WebviewWindow
	GetWinmgrWindow    func() *application.WebviewWindow
	GetSshWindow       func() *application.WebviewWindow
	GetEditorWindow    func() *application.WebviewWindow

	// Flags 主窗口与各浮窗的可见/模式标志（见 WindowFlags）。
	// 由 NewAppService 创建，main 包持有同一实例——不再是 4 个跨包注入的裸指针，
	// 故使用点无需判 nil。
	Flags *WindowFlags

	// main 包注入的回调（避免循环依赖）
	StartHotkeyListenerFn func(app *application.App, svc *AppService)
	SuspendHotkeysFn      func()
	ResumeHotkeysFn       func()
	// RegisterPluginHostFn 注入插件 Host API 注册（实现在 services/plugin 包，避免循环依赖）
	RegisterPluginHostFn func()

	// AIHooks 匿名嵌入：字段提升后调用点仍写 app.AskAIFn 等原名。
	AIHooks

	// StopUpdateCheckerFn 令自动更新定时循环退出，退出时调一次。
	// 与 StopAIJobsFn 同理：常驻 goroutine 不随宿主退出自然结束，要给退出信号。
	StopUpdateCheckerFn func()

	// ShutdownExtAIFn 关闭外部 MCP server 连接（stdio 是子进程，退出时杀），
	// 退出时调一次。与 StopAIJobsFn 同因：这些进程不随宿主退出而结束。
	ShutdownExtAIFn func()

	// TakePendingDeepLink 取走一条待前端消费的深链跳转结果（返回 JSON 串，空 = 没有）。
	//
	// 由 main 注入：解析与执行在 main 侧（它握有统一动作目录），这里只做
	// 「交给前端」这一步。设计成「前端来取」而不是「后端往前端推」，是因为
	// 首启带参数时前端可能还没加载完，单纯 Emit 会静默丢掉——pending 是唯一
	// 数据源，emit 只是提醒，两边都安全。
	TakePendingDeepLink func() string

	// 标记"这是一次真退出"，令主窗口的 WindowClosing 钩子放行而不是取消关闭并隐藏到托盘。
	// 更新时（RestartApp 拉起安装器 → app.Quit）必须先调用，否则 cleanup() 里的
	// window.Close() 会被钩子 event.Cancel() 掉，窗口不销毁、进程退出不干净。
	PrepareQuitFn func()

	// RebuildTrayFn 重建托盘菜单（实现在 main 包 tray.go）。
	// 锁状态变化时菜单要按锁定/解锁分叉，而 services 不能反向 import main，
	// 故沿用上面一批 Fn 的注入方式。未注入时（如测试）跳过即可。
	RebuildTrayFn func()

	// StartCredentialAPIFn 启动密码库的本地 HTTP 服务（供浏览器扩展调用），返回实际端口。
	//
	// 只有在用户开着「浏览器集成」时才真正监听（注入的是 StartAPIIfEnabled），
	// 关掉开关的用户不该有一个常驻回环端口在那儿等请求。
	//
	// 为什么走注入而不是在这里直接调：实现在 services/credentials 子包，
	// 而那个包反过来 import services（取 ApiResult），直接引用会成环。
	// 未注入时（测试 / 精简构建）密码库在应用内仍可用，只是扩展连不上。
	StartCredentialAPIFn func() int

	// StopCredentialAPIFn 关闭本地 HTTP 服务，退出时调一次。
	StopCredentialAPIFn func()

	// RunScheduledScriptFn 注入「定时任务跑脚本」（实现在 services/script 子包）。
	//
	// 同 StartCredentialAPIFn 的原因：services/script 反 import services 取 ApiResult，
	// 宿主不能持具体类型。签名带 ctx 是因为调度器的「立即执行 + 取消」走它自己的
	// context，脚本进程必须跟着一起被杀，否则取消按钮只是断了一根等待的线。
	//
	// 未注入时（精简构建/测试）action='script' 的任务返回明确失败，
	// 而不是静默跳过——静默跳过会让任务卡在「下次运行」而不报错。
	RunScheduledScriptFn func(ctx context.Context, scriptID, trigger string) (status, summary string, err error)

	// StartScriptRuntimeFn 注入脚本域的启动钩子（实现在 services/script）。
	//
	// 做三件事，且必须在 DB 就绪后：收尾上次进程遗留的 running 记录
	// （否则并发闸门永久卡死）、启动事件监听循环、按上次状态恢复 HTTP 触发服务。
	// 放在这里而不是 main.go 里直接调：main 里 DB 还没打开。
	StartScriptRuntimeFn func()

	// StartBookmarkHealthFn 注入书签健康检查的常驻循环（实现在 services/bookmark）。
	// 与脚本运行时同因：子包 import services，宿主不能在 lifecycle 里反向引用它。
	StartBookmarkHealthFn func()

	// StartFeedSchedulerFn 注入 RSS/Atom 抓取循环（实现在 services/feed）。
	StartFeedSchedulerFn func()

	// StartUpdateCheckerFn 注入自动更新检查循环（实现在 services/update）。
	//
	// 以前只有 Stop 注入点、Start 在 update 包自己的生命周期里拉起，导致
	// 「设置里关掉更新检查」只能停不能开。现在两边都从这里走，模块开关
	// 才是一对可逆的操作。
	StartUpdateCheckerFn func()

	// StartEnabledModulesFn 按持久化的模块开关拉起后台循环（实现在 services/module_service）。
	//
	// lifecycle 不再逐个直呼 Start*，否则「用户关掉的模块」会在每次启动时
	// 被无条件重新拉起——那正是这次要修的问题。
	StartEnabledModulesFn func()

	// StartMailCheckFn 拉起邮件中心后台定时收信（关页也提醒）；
	// 不进 module 总闸，避免与后台模块开关耦合，仍走调度器退出通道。
	StartMailCheckFn func(quit <-chan struct{})

	// ClipNoteFn 把浏览器扩展的网页剪藏写进笔记树。
	// 同 StartCredentialAPIFn 的原因：实现在 services/note 子包，宿主不能反向引用。
	// HTTP 端点在 services/credentials，笔记服务在 services/note，两边都只认宿主，
	// 靠这个注入点对接，不必让两个子包互相 import。
	ClipNoteFn func(title, content, url, tags string) *ApiResult

	// HideFloatingWindowsFn 收起全部浮窗（剪贴板 / 命令面板 / 笔记 / 窗口排版 / SSH）。
	//
	// 锁定触发时调用：锁定期间浮窗不再渲染锁层输入框（那要每个窗口各维护一套尺寸与
	// 紧凑样式），而是由热键拦截直接不打开，所以锁定瞬间还开着的浮窗必须先收掉，
	// 否则它们会带着锁层后面的真实内容留在屏幕上。只 Hide 不销毁，会话与草稿都还在。
	HideFloatingWindowsFn func()

	// RestartAppFn 注入「重启应用」能力（实现在 main 包 tray.go：脱离式拉起新进程 +
	// --restart-wait 等待旧进程退出，再走统一退出路径）。存储位置切换等场景需要
	// 真正重启才能让新数据目录生效——注意与 UpdateService.RestartApp 区分：
	// 那个是「就地替换更新」专用，无待更新时会失败，不能用于普通重启。
	RestartAppFn func()

	// 插件管理器
	PluginMgr     *plugin.Manager
	PluginHotkeys *PluginHotkeyRegistry
	PluginsDir    string // 插件根目录（用于定位 common.css 等共享资源）

	// 插件窗口管理器（每个插件独立窗口）
	PluginWindowMgr *plugin.PluginWindowManager

	// 应用版本号（由 main.go 在编译时通过 -ldflags -X 注入）
	AppVersion string

	// 系统通知服务（由 main.go 创建并注入，用于待办定时提醒）
	Notifier *notifications.NotificationService

	// 调度器唤醒通道（任务增删改时立即重排，避免空轮询/延迟触发）
	schedWake   chan struct{} // 定时任务调度器
	monitorWake chan struct{} // 网站监控检查器

	// 调度器退出通道：ServiceShutdown 时关闭，令尚未模块化的常驻 goroutine 干净退出。
	schedulerQuit     chan struct{}
	schedulerQuitOnce sync.Once

	// 模块级启停：一个后台模块一条退出通道，让「只关 RSS」不等同于「全停」。
	// modulesMu 保护 map 本身；各通道的关闭由 StopModule 统一收口。
	modulesMu   sync.Mutex
	moduleQuits map[module.ID]chan struct{}

	// schedWG 跟踪三个常驻循环本体；taskWG 跟踪它们派生出的探测/执行协程。
	//
	// 光 close(schedulerQuit) 是不够的：循环收到信号后会立即返回，但此前已 go
	// 出去的执行协程（HTTP 监控最长 30s）仍持有 DB 引用。若紧接着关闭 DB，
	// 这些协程写回执行结果的操作会全部静默失败——用户看到的是「任务明明跑了，
	// 结果却没记录」。退出前必须等它们收尾，超时兜底见 waitForSchedulers。
	schedWG sync.WaitGroup
	taskWG  sync.WaitGroup

	// 剪贴板监听上下文：用于取消正在进行的剪贴板处理 goroutine
	ClipboardCtx    context.Context
	ClipboardCancel func()

	// 本地服务自愈看门狗的取消函数。原先传 context.Background()，应用退出清理时
	// 它会一直跑到进程结束，甚至把刚被 StopAll 停掉的服务又拉起来。
	EnvWatchdogCancel func()

	// 剪贴板变更信号（容量 1，丢弃式发送做合并）：Win32 消息线程只置信号，
	// 真正的读取/解析/入库在 startClipboardWorker 起的协程上执行（见 clipboard_sys.go）。
	clipboardWake chan struct{}

	// 剪贴板捕获看护状态（见 clipboard_sys.go 的 runClipboardCapture / pollClipboardSequence）。
	//
	// clipboardSeq 记录「已处理到哪个剪贴板序号」，兜底轮询靠它发现「序号变了却没收到
	// WM_CLIPBOARDUPDATE」的漏抓；clipboardBusy 防事件与轮询并发捕获；clipboardBusyAt
	// 用于把卡住的捕获写进日志（GetClipboardData 对延迟渲染格式没有超时）。
	clipboardSeq    atomic.Uint32
	clipboardBusy   atomic.Bool
	clipboardBusyAt atomic.Int64

	// 监控在检标记：防止同一监控并发检测（慢探针未更新 last_checked_ts 时被重复选为待检）
	// 导致宕机时重复发送通知。LoadOrStore 原子保证同一时刻仅一个检查协程通过。
	monitorInflight sync.Map // monitorID -> struct{}

	// 定时任务在运行标记：防止慢任务（http 阻塞 / command·open 挂起）重排前被重复选中并发执行。
	// 与 monitorInflight 同款 LoadOrStore 模式。
	schedInflight sync.Map // taskID -> struct{}

	// 手动「立即执行」的取消句柄：taskID -> context.CancelFunc。
	// 只登记手动触发的后台运行（定时触发无人值守，不提供取消）。执行结束即删；
	// CancelScheduledRun 按 id 取到就调，取不到说明任务已不在运行。
	schedRunCancels sync.Map // taskID -> context.CancelFunc

	// DeepSeek Harness 运行环境（检测/下载便携 Node + 安装 dsh）与进程管理
	NodeEnv *dshcore.NodeEnvManager
	DSH     *dshcore.DSHProcessManager

	// 环境管理：Node/PHP/Go/Redis/Nginx 便携运行时（参考 FlyEnv 的部署与版本切换）
	Env *env.Manager
}

// App 返回底层 Wails 应用实例（供拆分到子包的服务通过回指访问未导出字段）。
func (a *AppService) App() *application.App {
	return a.app
}

// NewAppService 创建应用服务实例
func NewAppService() *AppService {
	nodeEnv := dshcore.NewNodeEnvManager()
	envMgr := env.NewManager()
	// 项目级版本切换：把「运行时 id + 期望版本 → bin 目录」的解析能力注入 db 层。
	// db 是叶子包、不 import internal/env，故用回调注入而不是直接引用。
	// 这里做一层 id 转换，让 db 的签名只认裸 string，不沾 env.Runtime 类型。
	db.SetPathEnvResolver(func(rt, version string) string {
		return envMgr.BinDirFor(env.Runtime(rt), version)
	})
	// 内置站点服务的证书由 mkcert 签发；sites 包只认 CertIssuer 接口，不 import env。
	siteMgr.SetCertIssuer(envMgr)
	a := &AppService{
		NodeEnv: nodeEnv,
		DSH:     dshcore.NewDSHProcessManager(nil, nodeEnv),
		Env:     envMgr,
		Flags:   &WindowFlags{},
	}
	// 锁状态变化的副作用（隐藏插件/DSH 窗、重建托盘、广播事件）只挂一次。
	// 放在构造器里而非 ServiceStartup：Init 触发首次通知时订阅必须已经就位。
	a.initLockBridge()
	return a
}

// SetApp 设置 App 引用（由 main.go 在创建后调用）
func (a *AppService) SetApp(app *application.App) {
	a.app = app
	a.NodeEnv.SetApp(app)
	a.DSH.SetApp(app)
	// 启动后台扫描 PATH / 便携目录并重新保存检测结果（触发点之一：自动扫描 PATH），
	// 完成后通知前端刷新——首次运行无缓存、或应用关闭期间系统 PATH 变化时在此对齐。
	if a.Env != nil {
		a.Env.RefreshAllAsync(func() {
			app.Event.Emit("quickdock:env:refreshed")
		})
		// 崩溃自愈看门狗：内部自起 goroutine，首个巡检在 15s 后，不阻塞启动路径。
		// ctx 跟着应用生命周期走，ServiceShutdown 里先取消它再停本地服务。
		watchdogCtx, watchdogCancel := context.WithCancel(context.Background())
		a.EnvWatchdogCancel = watchdogCancel
		a.Env.StartWatchdog(watchdogCtx)
		// 上游版本列表：只在这里推「已刷新」事件，具体缓存与刷新节奏由 env 包负责
		// （内存 + env/verscache.json 落盘 + 按 TTL 后台补拉）。环境管理的「更新总览」
		// 一次要问二十多个运行时，让 UI 每次打开都同步打上游会直接撞上 GitHub 匿名限额，
		// 撞穿后各运行时退回内置清单，表现为「最新版比已装的还旧」。
		env.SetVersionsUpdateHook(func(rt env.Runtime, vs []string) {
			app.Event.Emit("quickdock:env:versions", envVersionsEvent{Runtime: string(rt), Versions: vs})
		})
		// 版本巡检不在这里启动：它已经是普通后台模块（module.Env），由
		// StartEnabled 按用户的启停配置统一拉起，这样「设置里关掉」才真的会停。
		// Everything 启动预热：常驻状态取自 states.json，是整个应用唯一的进程生命周期门禁；
		// 关了常驻却仍被文件搜索开关拉起会让 UI 与后台矛盾。引擎内部再判断已装/未运行/能否建索引，
		// 把冷索引空窗挪出用户交互期。
		if ev := a.Env.EverythingRuntime(); ev != nil {
			go ev.WarmUp(a.Env.Enabled(env.RuntimeEverything))
		}
	}
	// 站点服务：用户此前显式启用过站点则自动拉起。
	// 失败只记日志不弹窗——开机就抛一个「443 绑定失败」没有意义，状态在 SitesList 里可见，
	// 用户点「启动」即可拿到完整报错。
	siteMgr.Resume()
}

// StartEnvServicesAsync 在后台对账拉起「已开启常驻」的本地服务（redis / caddy / php / nginx ...）。
//
// 必须由主窗口显示之后触发（main.go 注册 WindowShow 钩子），不能在启动路径上同步执行：
// ReconcileEnabled 对每个已开启运行时都要跑版本扫描 + 端口占用探测 + 启动前配置校验
// （caddy validate / nginx -t），全是子进程调用，实测 4 个运行时串行吃掉约 7 秒；
// 而它原先在 app.Run() 之前执行，等于把主窗口显示硬生生拖后同样长的时间。
// 改到窗口就绪后触发：主界面先可用，本地服务在后台按「期望状态」补齐。
func (a *AppService) StartEnvServicesAsync() {
	if a.Env == nil {
		return
	}
	go func() {
		defer logger.RecoverToLog("env:reconcile")
		// 先回收上次异常退出遗留的孤儿服务（占着端口会导致后续对账跳过 / 启动冲突），
		// 再按期望态拉起本会话的服务。
		a.Env.ReclaimOrphans(context.Background())
		a.Env.ReconcileEnabled(context.Background())
		// 对账完成前，环境页读到的是「未运行」，与该运行时的期望态不一致；
		// 完成后通知前端重拉一次状态（EnvironmentPage 已监听该事件）。
		if a.app != nil {
			a.app.Event.Emit("quickdock:env:refreshed")
		}
	}()
}

// ShowMainWindow 把主窗口唤起/前置（最小化则还原）。
//
// 供前端从独立浮窗（剪贴板 / SSH）触发「跳转配置」时调用：
// 浮窗里的「问 AI」若发现没配档案，需要把主窗口带上来并打开 AI 设置页，
// 否则用户点完仍在浮窗里，看不到配置界面。
func (a *AppService) ShowMainWindow() {
	w := a.MainWindow
	if w == nil {
		return
	}
	if w.IsMinimised() {
		w.Restore()
	}
	w.Show()
}

// OpenAISettings 跨窗口跳转：唤起主窗口并令其打开 AI 配置页。
//
// 为什么做成一个 Go 方法而不是直接前端 Events.Emit：事件从浮窗发往主窗口
// 虽能送达，但「唤起主窗口」这一步必须落在 Go 侧（窗口控制权在宿主），
// 集中在 Go 里做比前端各自 Emit + 再 Emit 更不易分叉。
func (a *AppService) OpenAISettings() {
	a.ShowMainWindow()
	if a.app != nil {
		a.app.Event.Emit("app:open-ai-settings")
	}
}

// dshAutoStartEnabled 读取 dsh web 自动启动配置（默认开启）。
// 供 lifecycle.go 启动时判断是否延迟拉起 dsh；键与门面 DSHService 共用引擎常量。
func (a *AppService) dshAutoStartEnabled() bool {
	if a.DB == nil {
		return true
	}
	v, err := a.DB.GetSetting(dshcore.AutoStartKey)
	if err != nil || v == "" {
		return true
	}
	return v == "1"
}
