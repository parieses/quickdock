// Package ai 承载原 AppService 的 AI 领域方法（档案/对话/聊天/本地流式服务）。
// AI 逻辑纯 DB + platform 依赖，无独立引擎可下沉，门面即实现：
// 通过 App 回指宿主 AppService 访问共享 DB 与应用实例，services 不反向 import 本包。
package ai

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"quickdock/internal/db"
	envengine "quickdock/internal/env"
	"quickdock/internal/logger"
	"quickdock/internal/speech"
	"quickdock/services"
	aitools "quickdock/services/ai/tools"
)

// AIService 承载 AI 领域方法。App 回指宿主 AppService；
// AI 专用运行状态（流式服务/档案缓存/HTTP 客户端）随拆分下沉到本包。
type AIService struct {
	App *services.AppService

	// 本地 AI 流式服务（127.0.0.1 随机端口，前端 fetch 读取分块响应）
	// aiStreamMu 保护 aiStream 字段（启动/停止/查询可并发调用）
	aiStreamMu sync.Mutex
	aiStream   *aiStreamServer

	// 局域网手机访问服务（0.0.0.0:9231，固定密码登录，复用 runAgent）
	// lanMu 保护 lanCfg / lanSrv，与本地流式服务各自独立启停。
	lanMu  sync.Mutex
	lanCfg *lanConfig
	lanSrv *lanServer

	// 共享 HTTP 客户端（连接复用，避免每次 AI 请求新建 TLS 握手）
	aiHTTPClient *http.Client

	// 当前激活 AI 档案缓存：聊天流式请求会高频调用 getActiveAIProfile（读库+DPAPI 解密）。
	// 保存档案时通过 invalidateAICache 失效。mu 保护可重入。
	aiCacheMu   sync.RWMutex
	aiCachedCfg AIProfile
	aiCachedOK  bool

	// 会话 → 审批通道索引（见 ai_approval.go）。
	//
	// 用一张 map 而不是单个字段：前台可能同时开着几条对话，各自都有待确认的工具调用，
	// 单字段必然串台（「点 A 的允许、放下了 B 的操作」）。runAgent 进入时注册、
	// 退出时注销，漏了注销就是每问一次泄漏一个 gate。
	gatesMu sync.Mutex
	gates   map[string]*approvalGate

	// 会话 → 澄清通道索引（见 ai_clarify.go）。
	//
	// 与 gates 共用 gatesMu：两者都是「会话 → 通道」的一对一索引，
	// 生命周期也一样（runAgent 注册、退出注销），拆两把锁只是多一份容易漏的代码。
	clarifyGates map[string]*clarifyGate

	// 会话 → 运行中待插入的消息队列（见 ai_inject.go）。
	//
	// 与审批闸门同构：一条会话同时只跑一轮，而用户可能在这一轮跑着的时候又发一句，
	// 那句话要落到「正在跑的那一轮」里，就必须有一个按会话索引的落点。
	injectsMu sync.Mutex
	injects   map[string]*injectQueue

	// 会话 → 正在跑那一轮的取消函数（见 ai_stop.go）。
	//
	// 存在的唯一理由：用户点停止与页面断开（刷新 / 关窗 / 网络断）在 HTTP 层
	// 完全一样——都是 r.Context() 取消，不附带任何信息。没有这条显式信号，
	// 后端只能把两者都当「用户中断」，于是刷一下页面，通知中心就多一条
	// 「AI 回答已停止」，而用户根本没按过停止。
	stopsMu sync.Mutex
	stops   map[string]*stopSlot

	// nodeID → 该子 agent 的取消函数（见 AICancelAgentNode）。
	//
	// 比「按会话停」细一级：一个 run 里可能有五六个子任务同时跑，用户常常只想砍掉
	// 那个跑偏的，而不是把整条对话全停掉（其余几个已经跑了一半，杀了就白花钱）。
	// 挂在服务上而不是 agentScope 上：绑定方法只有 nodeID，拿不到那次执行的 scope。
	nodeCancels sync.Map

	// convID → 这一会话有一轮正在跑（见 acquireConvRun）。
	//
	// 键集合就是「当前在跑的顶层轮次」：同一条会话只有一串历史，两轮并行写
	// 就是互相踩（前端 send 有 busy 判断，但多窗口 / 定时任务 / 插件绕得过前端，
	// 必须在服务端再兜一道）。子 agent（Fresh）借父会话 id，不参与这把锁。
	runningConvs sync.Map

	// 外部 MCP server 接入状态（见 ext_mcp.go）。
	ext *extManager

	// 面板类「问 AI」的执行入口，按 kind 注册（见 ai_ask_stream.go）。
	//
	// 业务（prompt 组装、命令解析）在 services/sshx 等各域，而这条 HTTP 端点
	// 在本包——本包不能反向 import 它们。所以由 main.go 在装配阶段把
	// 「kind → 执行函数」注册进来，与 App.AskAIFn 的注入是同一种解法。
	askStreamMu sync.RWMutex
	askStreams  map[string]AskStreamFn
}

// NewAIService 创建 AI 门面服务
func NewAIService(app *services.AppService) *AIService {
	s := &AIService{
		App: app,
		aiHTTPClient: &http.Client{
			// 不设总超时：流式响应可能持续数分钟，客户端总超时会在读取 body 中途强杀连接，
			// 导致已流出的内容丢失（流式调用改由各自 ctx 控制生命周期）。
			// 仅用 Transport 级别的响应头超时防御「连接成功但永不返回首字节」的挂死。
			Timeout: 0,
			Transport: &userAgentTransport{
				base: &http.Transport{
					MaxIdleConns:          10,
					IdleConnTimeout:       90 * time.Second,
					TLSHandshakeTimeout:   10 * time.Second,
					ResponseHeaderTimeout: 60 * time.Second,
				},
				ua: aiUserAgentFor,
			},
		},
	}
	// agent 工具在这里注册而不是在 services/mcp：那批能力（抓网页、读目录、看 git、
	// 改文件、跑命令）不属于 QuickDock 对外提供的 MCP 能力，只有内置 AI 用得上。
	// 注册到 mcpsrv.Agent 后，环境页的工具面板仍能看到它们并单独开关。
	if app != nil {
		// 系统朗读结束时同步前端按钮状态；失败时让前端弹出明确提示，不静默无声。
		speech.Default.SetEndCallback(func(err error) {
			if app.App() == nil {
				return
			}
			msg := ""
			if err != nil {
				msg = "系统朗读失败：" + err.Error()
			}
			logger.I("system TTS emit voice:done ok=%v", err == nil)
			app.App().Event.Emit("quickdock:ai:voice:done", map[string]any{"ok": err == nil, "error": msg})
		})
		// 后台任务注册表同时装一个通知出口：任务结束时说话的是它自己（没有前端在等），
		// 而 PushNotification 是宿主唯一的通知入口（同时负责扇出 Webhook / 机器人）。
		aitools.Register(aitools.Deps{
			// 这里必须传闭包而不是 app.DB / app.Env 的值：本构造函数在 main 里
			// 跑，早于 ServiceStartup 打开数据库，取到的会是 nil 快照。
			DBFn:  func() *db.Database { return app.DB },
			EnvFn: func() *envengine.Manager { return app.Env },
			Notify: func(p aitools.NotifyPayload) {
				// 通知中心按前端当前语言渲染（Key/Args）；Title/Body 保留中文兜底，
				// 供桌面气泡/旧前端与语言包缺键时显示。
				loc := services.NotifyI18n{}
				if p.TitleKey != "" {
					loc.Title = []services.NotifyPart{services.NotifyKey(p.TitleKey, p.TitleArgs)}
				}
				if p.BodyKey != "" {
					loc.Body = []services.NotifyPart{services.NotifyKey(p.BodyKey, p.BodyArgs)}
				}
				services.PushNotificationI18n(app, "ai", "success", p.Title, p.Body, "ai", p.ConvID, loc)
			},
			Emit: func(name string, data any) {
				if runtimeApp := app.App(); runtimeApp != nil {
					runtimeApp.Event.Emit(name, data)
				}
			},
			// 记忆目录的判定留在本包：它要知道「哪些 cwd 是系统给无空间任务建的空目录」，
			// 而那个规则跟 ai/tasks 的布局绑在一起（见 ai_workdir.go）。
			MemoryRoot: func(cwd string) string { return resolveMemoryScope(cwd).root },
			// 写了分册之后让 MEMORY.md 的索引立刻跟上：否则「写进去了但索引里没有」
			// 会让模型以为没写成功，再写一遍。
			MemoryRefresh: func(cwd string) { refreshMemoryIndex(cwd) },
			// 工作日志（memory_log 工具）落在宿主：小节标题要用会话标题，每日
			// 文件的读-改-写也要与 appendDailyMemory / appendDailyNote 共锁共格式。
			// 标题查不到（会话刚建/已被清）就传空，appendDailyNote 会按空标题兜底。
			DailyNote: func(convID, cwd, content string) {
				title := ""
				if DB := app.DB; DB != nil {
					if conv, err := DB.GetAIConversation(convID); err == nil && conv != nil {
						title = conv.Title
					}
				}
				appendDailyNote(convID, cwd, title, "", time.Now(), strings.Split(content, "\n"))
			},
		})
		// spawn_agent 也走同一个注册表（同样能在面板里关掉），但实现在本包：
		// 它要用 s.runAgent 跑子 agent，还要拿 ctx 里带的编排作用域，
		// 这两样都只有 AIService 实例才有。
		s.registerSpawnTool()
		// dag_run 与 spawn_agent 共用执行核心与工具面开关，同样能在面板里关掉。
		s.registerDAGTool()
		// 回滚点清理注入给宿主：实现在本包（快照目录布局只有它知道），
		// 调用点在 services 的启动后台协程里，与剪贴板、墓碑同一趟做。
		// 不在这里直接起 goroutine：那样每次构造服务都会多一个只跑一次的协程，
		// 而「启动时扫一遍」本来就有明确的归属地（lifecycle.go）。
		app.PurgeAICheckpointsFn = func() { purgeAICheckpoints(app.DB) }
		// 回收站彻底删除任务时清磁盘产物：库行由 db 删，任务目录/工作区/工具结果/
		// 回滚点在数据目录，只有本包知道它们在哪（见 ai_purge.go）。
		app.PurgeAIConversationFn = s.purgeConvArtifacts
		// 后台任务：启动时清过期日志、把上次强杀留下的 running 行改成 killed，
		// 退出时把还在跑的进程整组杀掉。
		// 「重启后把遗留的 running 改掉」和「退出时杀进程」是两件事：
		// 前者是宿主被强杀（任务管理器结束进程）时的补救，后者是正常退出。
		app.PurgeAIJobsFn = func() {
			aitools.ResetStaleJobs(app.DB)
			aitools.PurgeOldJobs(app.DB)
		}
		app.StopAIJobsFn = aitools.StopAllJobs
		app.ShutdownExtAIFn = s.ShutdownExtServers

		// 外部 MCP server：启动时异步连接并注册工具（见 ext_mcp.go）。
		// 构造里就建好 manager（不等待连接），bound 方法任何时候都可用。
		s.ext = newExtManager()
		s.loadExtOnStart()
	}
	return s
}

// ShutdownExtServers 退出时关闭外部 MCP 连接（stdio 会杀子进程）。
// 宿主生命周期不知道 extManager 的存在，通过这个入口收尾。
func (a *AIService) ShutdownExtServers() {
	if a.ext != nil {
		a.ext.Close()
	}
}

// dbOK 检查宿主 DB 是否就绪（原 AppService.dbOK 的包内副本，跨包不可访问宿主私有方法）
func (a *AIService) dbOK() *services.ApiResult {
	return services.CheckDB(a.App.DB)
}

// aiUserAgentFor 返回发给模型服务商的 User-Agent：固定全小写 quickdock，不带版本。
//
// 为什么必须自己设：Go 的 net/http 默认发 "Go-http-client/1.1"。多数网关会把它
// 归成「脚本流量」——日志里分不清是谁在调，部分厂商还会按客户端维度做限流与
// 风控，症状是「同样的请求，浏览器/curl 能过，我们这边偶发 403/429」。
//
// 为什么不带版本：网关按 UA 的 product token 归 agent，大小写敏感。之前同时存在
// 小写的 "quickdock/3"（写死）与大写的 "QuickDock/<打包版本>"（ldflags 注入），
// 看板上裂成两条 agent，统计被拆成两份。统一成固定串后连版本漂移也没有了——
// agent 身份由 X-Agent-Name 表达，排查具体版本看打包产物即可。
func aiUserAgentFor() string {
	return "quickdock"
}

// userAgentTransport 给「调用方没自己设 UA」的请求补上 quickdock UA。
//
// 放在 Transport 而不是逐个请求点设置：AI 侧有四处发请求（流式对话、
// 通道握手、连通性测试、模型列表），任何一处漏设都会退回 Go 默认 UA，
// 而这种差异只会在服务商后台才看得出来——本地毫无症状。
type userAgentTransport struct {
	base http.RoundTripper
	ua   func() string
}

func (t *userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if req.Header.Get("User-Agent") != "" {
		return base.RoundTrip(req)
	}
	// RoundTripper 的约定是不改调用方的请求，所以先 Clone 再改头。
	clone := req.Clone(req.Context())
	clone.Header.Set("User-Agent", t.ua())
	return base.RoundTrip(clone)
}
