// Package aitools 是内置 AI 专用的工具集，不属于 MCP 对外能力。
//
// 分界很重要：MCP（services/mcp + internal/mcp）对外提供的是「QuickDock 这个软件
// 本身能干什么」——环境管理、快捷项、笔记、待办、剪贴板、诊断、定时、监控、插件。
// 本包提供的是另一类东西：抓网页、列目录、看 git 差异、改文件、跑命令。
// 它们的意义来自「AI 和你在某个目录里一起干活」，而不是「这个软件能配置什么」，
// 外部客户端本来就有自己的文件与终端工具，再暴露一遍只会让模型在两套同名能力
// 之间反复挑。
//
// 因此这里注册进 mcpsrv.Agent（另一个注册表），而不是 mcpsrv.Global。
//
// 注意**两个注册表各自的暴露策略也是两份**：外部 MCP 那份存在 MCP 配置里，
// 内置 AI 这份存在 settings 的 ai_tool_policy 里。面板上在这里关掉 file_edit
// 只影响 AI；想影响外部客户端得去 MCP 面板关另一份（见 internal/mcp/policy.go）。
//
// 目录里的文件分工：register.go 装配、web.go 抓网页、dir.go 列目录、
// git.go 看仓库状态、code.go 改文件与跑命令、zip.go 打包、ocr.go 识别图片里的文字。
package aitools

import (
	"context"

	"quickdock/internal/db"
	envengine "quickdock/internal/env"
	mcpsrv "quickdock/internal/mcp"
)

// NotifyPayload 后台任务通知的宿主负载。
//
// Title/Body 是按当前界面语言生成的兜底原文（桌面气泡/webhook/旧前端用）；
// TitleKey/BodyKey 给通知中心按前端当前语言渲染（宿主转成 services.NotifyI18n）。
type NotifyPayload struct {
	Title     string
	Body      string
	ConvID    string
	TitleKey  string
	TitleArgs map[string]interface{}
	BodyKey   string
	BodyArgs  map[string]interface{}
}

// Deps agent 工具允许接触的外部状态。
//
// 用两个具体依赖而不是 *services.AppService：工具只需要「库里的快捷项」和
// 「托管运行时的 bin 目录」，拿到整个 AppService 就意味着它们随时可以去调
// 窗口、插件宿主、AI 门面——那才是让这个包和宿主耦合的东西。
type Deps struct {
	// DB 直接给的库（单测与一次性调用用）；宿主请走 DBFn。
	DB *db.Database
	// DBFn 运行时取宿主数据库。
	//
	// 为什么不能只在注册时传 *db.Database：AIService 在 main 里构造，而库要到
	// ServiceStartup 才打开——那一刻 app.DB 还是 nil，快照下来就是永久 nil。
	// 表现是后台任务一律报「数据库不可用」，模型于是自己写一个 detached 的
	// 启动脚本绕过去，任务从此不进 ai_jobs、面板与状态点都看不见（2026-11-02）。
	// 顺带失效的还有 fsguard（写盘白名单）与项目 hooks——它们都读这个字段。
	DBFn func() *db.Database
	// Env 同上：托管运行时管理器也是启动期才挂上来的。
	Env   *envengine.Manager
	EnvFn func() *envengine.Manager
	// Notify 推一条应用内通知（宿主实现，未注入时静默跳过）。
	//
	// 后台任务结束时要靠它来叫人：这个任务的全部意义就是「用户去干别的了」，
	// 结果回来不提醒，模型下次被问起才说「早就跑完了」。convID 一并传出，
	// 通知中心点这条记录时才能跳回发起任务的那条会话。
	// 用函数而不是直接持 *services.AppService：services/ai/tools 反向 import
	// services 会成环（services 已经 import 了这个包）。
	Notify func(p NotifyPayload)
	// Emit 向前端推一条 Wails 事件（宿主实现，未注入时静默跳过）。
	// 后台任务的结束与对话轮次无关：没有它，前端只能等用户重新开口才知道结果。
	Emit func(name string, data any)
	// MemoryRoot 把「工作目录」映射成「记忆目录」（MEMORY.md 所在目录）。
	//
	// 由 services/ai 注入，工具自己判不了：它只拿到 cwd，而这个 cwd 可能是系统给
	// 无空间任务新建的空目录——那种情况记忆要落在数据目录下跨任务共享的那份，
	// 而不是空目录里再建一个 .quickDock（那会让每条对话的记忆都从零开始）。
	// 未注入时退回 <cwd>/.quickDock，与旧行为一致。
	MemoryRoot func(cwd string) string
	// MemoryRefresh 让 MEMORY.md 的「分册索引」立刻跟上（工具刚写了分册时）。
	//
	// 索引由扫描 memory/_distill/ 得出，那条逻辑在 services/ai；工具不去复刻一份
	// （两份实现迟早对不上），只回调宿主刷新。
	MemoryRefresh func(cwd string)
	// DailyNote 把 AI 主动写的「本轮做了什么」追加到当天工作日志。
	//
	// 每轮结束系统已经自动记流水账（诉求/文件/轮次，见 ai_memory.go 的
	// appendDailyMemory）；这个回调补 AI 视角的总结，落进当天该会话的小节。
	// 会话小节与每日文件格式都在宿主那侧，工具不该复刻——和 MemoryRefresh
	// 同一个理由。未注入时 memory_log 工具明确报错，不静默丢内容。
	DailyNote func(convID, cwd, content string)
}

// db 取数据库：手给的那份优先，否则问宿主（见 Deps.DB 的说明）。
func (d Deps) db() *db.Database {
	if d.DB != nil {
		return d.DB
	}
	if d.DBFn != nil {
		return d.DBFn()
	}
	return nil
}

// env 取运行时管理器，规则同上。
func (d Deps) env() *envengine.Manager {
	if d.Env != nil {
		return d.Env
	}
	if d.EnvFn != nil {
		return d.EnvFn()
	}
	return nil
}

// Register 把全部 agent 工具注册进 mcpsrv.Agent。由 AIService 构造时调用。
func Register(d Deps) {
	registerWeb(d)
	registerOCR(d)
	registerDir(d)
	registerGit(d)
	registerCode(d)
	registerDoc(d)
	registerDocRead(d)
	registerZip(d)
	registerJob(d)
	registerEnv(d)
	registerMemory(d)
	registerPlan(d)
	registerPlanSubmit(d)
	registerClarify(d)
	registerToolResult(d)
	registerComputer(d)
	registerBrowser(d)
}

// registrar 单个域的注册入口：把域写进每个 Tool.Domain，并统一补 InputSchema。
//
// Handler 收的是 (Deps, args) 而不是闭包里直接捕获 Deps：注册处与实现处之间
// 只靠这一个签名对接，实现函数因此都是可单测的纯函数（传一个空 Deps 就能跑）。
type registrar struct {
	d      Deps
	domain string
}

func (r registrar) add(run func(Deps, map[string]any) (any, error), level int, name, desc string, required []string, props map[string]any, opts ...toolOption) {
	t := mcpsrv.Tool{
		Name:        name,
		Description: desc,
		InputSchema: mcpsrv.Schema("", required, withActiveForm(props)),
		Level:       level,
		Domain:      r.domain,
		Handler:     func(args map[string]any) (any, error) { return run(r.d, args) },
	}
	for _, o := range opts {
		o(&t)
	}
	mcpsrv.Agent.Add(t)
}

// addCtx 注册一个需要 ctx 的工具（走 Tool.HandlerCtx，CallAgentContext 会自动优先用它）。
//
// 只有写类工具用它：快照（A3）要知道「哪个会话的哪一次调用在改这个文件」，
// 这个信息只能在 ctx 里。其余工具继续用 add——给一个不需要 ctx 的函数加参数，
// 只会让 10 个实现里 7 个写着 `_ context.Context`。
func (r registrar) addCtx(run func(context.Context, Deps, map[string]any) (any, error), level int, name, desc string, required []string, props map[string]any, opts ...toolOption) {
	t := mcpsrv.Tool{
		Name:        name,
		Description: desc,
		InputSchema: mcpsrv.Schema("", required, withActiveForm(props)),
		Level:       level,
		Domain:      r.domain,
		HandlerCtx:  func(ctx context.Context, args map[string]any) (any, error) { return run(ctx, r.d, args) },
	}
	for _, o := range opts {
		o(&t)
	}
	mcpsrv.Agent.Add(t)
}

// withActiveForm 把 _activeForm 用途短句补进工具 schema。
//
// 只在系统提示词里讲这个内部键不够：模型按 schema 生成参数时不会输出未声明的字段，
// 后台任务名称与工具卡标题因此一直回退到命令原文。执行前由 prepareToolCall 剥掉。
func withActiveForm(props map[string]any) map[string]any {
	out := make(map[string]any, len(props)+1)
	for k, v := range props {
		out[k] = v
	}
	out["_activeForm"] = mcpsrv.Str("可选。一句不超过 24 个字的中文短句，说明这一步在做什么；" +
		"命令类工具写这条命令的用途（如「复核 SA1019 清零」「运行 Go 漏洞扫描」），界面用它作工具卡标题和后台任务名称")
	return out
}

// toolOption 给 add / addCtx 附加审批元数据（可变参数：既有注册点零改动）。
//
// 审批的「记住粒度」「风险说明」「参数摘要」跟着工具走，而不是堆在审批代码里
// 按工具名 switch——后者每加一个工具都要回去改一次，而且离工具定义很远。
type toolOption func(*mcpsrv.Tool)

func withGrantKey(fn func(args map[string]any) (key string, rememberable bool)) toolOption {
	return func(t *mcpsrv.Tool) { t.GrantKey = fn }
}

func withRiskNote(fn func(args map[string]any) string) toolOption {
	return func(t *mcpsrv.Tool) { t.RiskNote = fn }
}

func withArgBrief(fn func(args map[string]any) string) toolOption {
	return func(t *mcpsrv.Tool) { t.ArgBrief = fn }
}

// withReady / withNotReadyNote 运行环境就绪门（与 MCP 侧 Tool.Ready 同一机制，
// agent 注册器此前没有）：Ready=false 时工具不进装配，模型与面板都看不到。
func withReady(fn func() bool) toolOption {
	return func(t *mcpsrv.Tool) { t.Ready = fn }
}

// withAlwaysOn 标记为内置工具：不受策略（等级/开关）与场景门约束，恒进装配；
// 面板清单不展示。目前只有 clarify 用——它是「问用户要方向」的对话机制，
// 关掉它模型只能瞎猜，给它配开关属于分类错误（2026-12-02 用户指出）。
func withAlwaysOn() toolOption {
	return func(t *mcpsrv.Tool) { t.AlwaysOn = true }
}

func withNotReadyNote(fn func() string) toolOption {
	return func(t *mcpsrv.Tool) { t.NotReadyNote = fn }
}
