package ai

import (
	"context"
	"fmt"
	"strings"
	"time"

	"quickdock/internal/logger"
	"quickdock/services"
)

// 一次性问答（非流式）的公共能力边界。
//
// 为什么单独开一组常量而不在调用点写魔法数字：这些上限是成本与稳定性的第一道闸门。
// 插件和 SSH 面板都会走到这里，两者都可能被第三方内容驱动（插件参数 / 终端屏显文本）。
// 上限散落在各自文件里迟早会被某一处"忘了检查"。
const (
	// askMaxSystemRune 系统提示词长度上限（rune 而非 byte：中文一个字 3 字节，
	// 按字节算会让中文提示词在远未到语义上限时就被截断，报错还很难懂）。
	// 放宽到 24000 以容纳插件携带的完整 API 参考等长系统提示词；
	// SSH/剪贴板/笔记等场景使用各自固定的短系统提示词，不受此值影响。
	askMaxSystemRune = 24000

	// askMaxUserRune 用户输入 + 上下文总长度上限。
	// 4000 rune ≈ 2000 个中文字符，够放一段典型报错 + 一次提问，
	// 再大就该让调用方主动裁剪上下文，而不是由后端默默截断成半句话。
	//
	// 注意：截断是从头保留，所以调用方必须自己保证最重要内容排在前、
	// 且总长不超预算——否则被砍掉的正是末尾（往往是用户本次的问题）。
	// 这个上限已经导出（见下方 AskMaxUserRune），调用方应引用它做预算，
	// 而不是各自复制一个数字。
	askMaxUserRune = 4000

	// AskMaxUserRune 暴露给用户侧开支做预算裁剪的上限。
	//
	// 为什么必须导出：AIAsk 的截断没有协商余地，调用方只能自己提前裁。
	// 若各调用方各自维护一份数字，一旦这里调整，那些地方就会静默超预算，
	// 而超预算的后果是"用户的问题被悄悄砍掉"，很难复现也很难排查。
	AskMaxUserRune = askMaxUserRune

	// askMaxPromptHardRune 显式声明更大预算时的绝对上限。
	// 一次性问答不再静默截断 question：超过预算直接报错让调用方裁剪；
	// 编辑器整文件修改等确实需要长上下文的调用方显式传预算，但不得超过这里。
	askMaxPromptHardRune = 100000

	// askMaxTokens 输出上限（下限保护 + 兜底）：档案里配的 MaxTokens 更小时
	// 沿用档案值（用户可能故意调小省钱），配得更大时压到这里。
	// 之前是 2048——返回裁剪上限是 32000 字，两边严重失配：长回答在 token
	// 层就被腰斩，32000 的裁剪永远轮不到出场，且档案里配 8192 也会被静默
	// 压回 2048（实机反馈 2026-12-01）。抬到 16384 与返回裁剪同一量级；
	// 实际输出仍受 askTimeout（30s，最多 120s）约束，不会真的跑飞。
	askMaxTokens = 16384

	// askTimeout 一次性调用超时。非流式没有理由跑几分钟——超过 30s 基本是
	// 端点配错了或网络黑洞，再等下去只会让 UI 卡住。
	askTimeout = 30 * time.Second

	// askMaxReturnRune 模型返回文本的裁剪上限，防止异常端点返回超长内容把内存打满。
	askMaxReturnRune = 32000
)

// AIAskRequest 一次性问答的入参。
//
// System 与 Question 分开而不是拼成一个大字符串：两者长度上限不同，
// 且分开能保证用户的终端屏显永远进不了 system 位置（见 AIAsk 的实现）。
type AIAskRequest struct {
	// System 可选的系统提示词。留空则用档案里的 SystemPrompt。
	System string `json:"system"`
	// Question 必填，用户实际问的内容。
	Question string `json:"question"`
	// TimeoutSec 可选超时秒数，0 用默认 30s，上限 120s。
	TimeoutSec int `json:"timeoutSec"`
	// MaxPromptRunes 覆盖本次 question 的预算上限（0 = 默认 AskMaxUserRune）。
	// 超过时 prepareAsk 直接拒绝而不是静默截断；调用方必须自己裁剪内容。
	MaxPromptRunes int `json:"maxPromptRunes,omitempty"`
	// MaxTokens 可选上限，0 用档案配置或默认值。
	MaxTokens int `json:"maxTokens"`
	// DisableThinking 这一轮强制不思考。
	//
	// 为什么是「关」而不是「开」：思考本来由档案决定（ThinkingEnabled / 推理档位），
	// 调用方默认没意见。做成两态布尔会让「没意见」和「明确要求开」挤在同一个值上，
	// 于是每个调用点都得先知道档案里原本是什么——那正是要避免的耦合。
	//
	// SSH 面板的思考开关关掉时置 true：模型不用先想再答，首字时间显著下降。
	DisableThinking bool `json:"disableThinking"`
	// ConvID 可选的归属会话。
	//
	// 一次性的意思是「不新建会话、不写对话历史」，不是「不记账」。
	// SSH 面板已经有自己的任务会话（见 services/sshx/ai_session.go），
	// 不把用量挂上去的话，那条任务的花费永远是 0，统计面板按会话看就是错的。
	// 空串 = 确实没有归属（笔记 / 剪贴板 / 插件），只进全量明细。
	ConvID string `json:"convId"`
	// Task 可选的任务来源名，仅用于网关按来源区分请求（如「提示词优化」）。
	//
	// 与 ConvID 的区别：ConvID 是会话归属（会记用量、会出现在会话详情），
	// Task 只是一个 header 标签，不建会话、不写历史、不记到任何会话下。
	// 增强提示词这类一次性调用没有 convId，但网关看板仍要能看出来源。
	Task string `json:"task"`
	// Model 可选的模型名。留空则用档案配置的默认 modelId。
	// 一次性问答（SSH/剪贴板/笔记/插件/增强提示词）允许调用方显式指定模型，
	// 上层知道当前会话选了什么，能显式覆盖。前端已做过模型可用性校验（不在 cfg.Models 里会被 AiModelSelect 挡掉），
	// 这里直接覆盖，不过滤。
	Model string `json:"model,omitempty"`
}

// AIAskResult 一次性问答的返回。
type AIAskResult struct {
	// Text 模型返回的正文（已裁剪到上限）。
	Text string `json:"text"`
	// Model 实际使用的模型名，供前端展示与排障。
	Model string `json:"model"`
	// Profile 实际使用的档案名。
	Profile string `json:"profile"`
	// Truncated 文本是否因超长被尾部截断。
	Truncated bool `json:"truncated"`
	// ElapsedMs 耗时毫秒数。
	ElapsedMs int64 `json:"elapsedMs"`
}

// AIAvailable 报告当前是否具备可用的 AI 档案。
//
// 单独开这个接口而不是让调用方从 AIAsk 的报错里猜：SSH 面板需要在渲染前
// 就决定 AI 按钮是否置灰，用户没配 API Key 时不该先看到一个输入框，
// 点了才告诉他"没配"。
func (a *AIService) AIAvailable() *services.ApiResult {
	cfg, ok := a.askProfile()
	if !ok {
		return services.Ok(map[string]interface{}{"available": false, "reason": "no_profile"})
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return services.Ok(map[string]interface{}{"available": false, "reason": "no_endpoint"})
	}
	return services.Ok(map[string]interface{}{
		"available": true,
		"profile":   cfg.Name,
		"model":     cfg.Model,
	})
}

// askPrepared 一次性问答两条入口（AIAsk / AIAskStreamReason）的公共前置产物。
//
// 为什么抽出来：两个入口的入参校验、全局设定拼装、截断、超时、maxTokens
// 折算逐字相同，改一处忘另一处就是两条路径行为分叉（askMaxTokens 曾经
// 只在一边生效过）。origCfg 保存未折算的原档案：返回值里的 Model/Profile
// 要报「用户配的那个」，不是副本上折算过的值。
type askPrepared struct {
	// cfg 带最终 MaxTokens 与思考口径的档案副本。绝不能用缓存里的原件：
	// MaxTokens 折算、withoutThinking 都只该作用于这一次调用。
	cfg     AIProfile
	origCfg AIProfile
	// system / question 截断后的系统提示词与问题。
	system   string
	question string
	// ctx 带超时的调用上下文；cancel 必须由调用方 defer。
	ctx    context.Context
	cancel func()
}

// prepareAsk 一次性问答的公共前置：校验、拼 system、截断、超时与 maxTokens。
// 返回 fail 非 nil 时调用方直接透传，其余字段不可用。
func (a *AIService) prepareAsk(req AIAskRequest) (*askPrepared, *services.ApiResult) {
	question := strings.TrimSpace(req.Question)
	if question == "" {
		return nil, services.FailMsg("问题不能为空")
	}
	cfg, ok := a.askProfile()
	if !ok {
		return nil, services.FailMsg("未配置可用的 AI 档案")
	}

	// req.Model 是「调用方指定的模型」，而不是档案里的 modelId：
	// 一次性问答（SSH/剪贴板/笔记/插件/增强提示词）用不上会话级 modelId，
	// 但上层知道当前会话选了什么，能显式覆盖——于是 enhancement 走对了模型。
	// 前端已经做过模型可用性校验（不在 cfg.Models 里会被 AiModelSelect 挡掉），
	// 这里直接覆盖，不过滤。
	if strings.TrimSpace(req.Model) != "" {
		cfg.Model = req.Model
	}

	system := strings.TrimSpace(req.System)
	if system == "" {
		system = cfg.SystemPrompt
	}
	// 全局设定对所有一次性问答入口（SSH/剪贴板/笔记/插件/知识库）同样生效。
	// 先拼再截断：设定在最前，超长时砍的是尾部场景提示，不会把用户要求截掉。
	if g := a.globalInstructionBlock(); g != "" {
		system = g + "\n\n" + system
	}
	if n := len([]rune(system)); n > askMaxSystemRune {
		system = string([]rune(system)[:askMaxSystemRune])
	}
	limit := askMaxUserRune
	if req.MaxPromptRunes > 0 {
		limit = req.MaxPromptRunes
		if limit > askMaxPromptHardRune {
			limit = askMaxPromptHardRune
		}
	}
	if n := len([]rune(question)); n > limit {
		// 不再静默截断：截断会把调用方放在末尾的关键内容（常常就是问题本身）
		// 悄悄砍掉。超限直接拒绝，强制调用方按预算裁剪或显式声明 MaxPromptRunes。
		logger.W("[ai] 一次性问答 question 超过预算 %d rune（当前 %d），拒绝执行", limit, n)
		return nil, services.FailMsg(fmt.Sprintf("一次性问答输入超过 %d 字上限（当前 %d 字），请精简后重试", limit, n))
	}

	timeout := askTimeout
	if req.TimeoutSec > 0 {
		if req.TimeoutSec > 120 {
			req.TimeoutSec = 120
		}
		timeout = time.Duration(req.TimeoutSec) * time.Second
	}
	// 任务来源名挂到 ctx，由 applyGatewayIdentity 转成 X-Agent-Task。
	// 必须在 WithTimeout 之前挂：cancel 要与最终 ctx 配对，不能挂完再换一层。
	baseCtx := context.Background()
	if task := strings.TrimSpace(req.Task); task != "" {
		baseCtx = withSessionInfo(baseCtx, sessionInfo{Task: task})
	}
	ctx, cancel := context.WithTimeout(baseCtx, timeout)

	maxTok := cfg.MaxTokens
	if maxTok <= 0 {
		maxTok = aiDefaultMax
	}
	if req.MaxTokens > 0 && req.MaxTokens < maxTok {
		maxTok = req.MaxTokens
	}
	if maxTok > askMaxTokens {
		maxTok = askMaxTokens
	}
	// 必须把结果挂到这次调用真正读的那份配置上：callAIOnce / streamAIChat
	// 只认 cfg.MaxTokens，算出来却不用等于这两个上限（req.MaxTokens 的收紧、
	// askMaxTokens 的兜底）形同虚设——用户把上限调到 200 想省钱，请求里发的
	// 仍是档案里的 8192。用局部副本而不是改 a 的缓存：一次性问答不该污染
	// 对话流用的档案。
	askCfg := cfg
	askCfg.MaxTokens = maxTok
	if req.DisableThinking {
		askCfg = withoutThinking(askCfg)
	}
	return &askPrepared{cfg: askCfg, origCfg: cfg, system: system, question: question, ctx: ctx, cancel: cancel}, nil
}

// AIAsk 一次性（非流式）调用当前激活档案。
//
// 与流式链路的区别，也是它存在的理由：
//   - 不落库。不建会话、不写消息表。SSH 面板和插件问的都是一次性问题，
//     存进 AI 对话列表只会污染用户的聊天历史。
//   - 不占用 convId。不会打断前端正在进行的流式对话。
//   - 有超时。流式靠 ctx 控制生命周期，这里必须自带兜底。
//
// 这条路径同时服务三个调用方：SSH 面板（services/sshx）、插件宿主 API
// （services/plugin 的 host.ai.ask）、以及任何未来的内部调用方。
func (a *AIService) AIAsk(req AIAskRequest) *services.ApiResult {
	p, fail := a.prepareAsk(req)
	if fail != nil {
		return fail
	}
	defer p.cancel()

	start := time.Now()
	text, usage, err := a.callAIOnce(p.ctx, p.cfg, []map[string]string{
		{"role": "system", "content": p.system},
		{"role": "user", "content": p.question},
	})
	if err != nil {
		return services.Fail(err)
	}
	// 一次性调用同样花钱，必须记进统计：这条路径服务 SSH 面板、剪贴板 AI、
	// 笔记 AI 与插件 host.ai.ask。早期只记对话流，这几处消耗在统计里完全是空白。
	a.recordAIUsage(req.ConvID, usageKindAsk, p.cfg, usage)

	truncated := false
	if n := len([]rune(text)); n > askMaxReturnRune {
		text = string([]rune(text)[:askMaxReturnRune])
		truncated = true
	}

	return services.Ok(AIAskResult{
		Text:      text,
		Model:     p.origCfg.Model,
		Profile:   p.origCfg.Name,
		Truncated: truncated,
		ElapsedMs: time.Since(start).Milliseconds(),
	})
}

// AIAskStream 与 AIAsk 同源，但每收到一段增量文本就通过 onToken 回调，
// 供前端逐字流式渲染——这正是「问 AI」面板从"等半天出整段"变成"边想边出"的关键。
//
// 约束与 AIAsk 完全一致（见其注释）：不落库、不占 convId、自带超时、
// 返回裁剪后的完整文本。区别只在传输方式：这里把增量交给调用方，
// 最终的完整文本仍按 AIAsk 的口径裁剪后返回，方便调用方做一次性的分段解析。
//
// 为何不导出到前端：onToken 是 func(string)，跨不过 JSON 边界——生成器会为它
// 吐一条 "function types are not supported by encoding/json" 告警，并产出
// 一个参数填不进去的假方法。前端要流式请走 StartAIStreamServer 的 SSE 通道；
// 这里的调用方只有 Go 侧（main.go 的 AskAIFnStream，供 goja 插件的宿主 API）。
//
//wails:ignore
func (a *AIService) AIAskStream(req AIAskRequest, onToken func(text string)) *services.ApiResult {
	return a.AIAskStreamReason(req, onToken, nil)
}

// AIAskStreamReason 在 AIAskStream 基础上把「思考增量」也交出来。
//
// 为什么需要它：开了 thinking 的模型在吐出第一个正文 token 前会先想十几秒。
// 只推正文的话，面板在这段时间里一个字都不显示，用户看到的就是「一直转圈」——
// 这跟真的卡住没有区别。把思考流推出去，等待就变成可见的进展。
//
//wails:ignore
func (a *AIService) AIAskStreamReason(req AIAskRequest, onToken, onReason func(text string)) *services.ApiResult {
	p, fail := a.prepareAsk(req)
	if fail != nil {
		return fail
	}
	defer p.cancel()
	// 关思考时顺手把思考回调摘掉：即使上游根本关不掉（固定推理模型），也不该让
	// 面板继续显示思考流——用户点的是「关闭思考」，看到思考过程只会以为
	// 开关没生效。落库同理：这一轮不算思考内容。
	if req.DisableThinking {
		onReason = nil
	}

	// streamAIChat 收 []map[string]interface{}（与 buildAIMessages 同构），
	// 这里手搓两条消息即可，不必再走一次会话/摘要逻辑。
	messages := []map[string]interface{}{
		{"role": "system", "content": p.system},
		{"role": "user", "content": p.question},
	}

	start := time.Now()
	// 一次性问答不带工具：它的调用方（SSH 面板 / 剪贴板 AI / 笔记 AI / 插件
	// host.ai.ask）都在等一句短回答，没有展示工具调用卡片的位置，
	// 也没有让它连调几轮的预算。工具只对 AI 页的对话流开放。
	turn, err := a.streamAIChat(p.ctx, p.cfg, messages, "ai-ask", nil, onToken, onReason)
	if err != nil {
		return services.Fail(err)
	}
	a.recordAIUsage(req.ConvID, usageKindAsk, p.cfg, turn.Usage)

	text := turn.Content
	truncated := false
	if n := len([]rune(text)); n > askMaxReturnRune {
		text = string([]rune(text)[:askMaxReturnRune])
		truncated = true
	}

	return services.Ok(AIAskResult{
		Text:      text,
		Model:     p.origCfg.Model,
		Profile:   p.origCfg.Name,
		Truncated: truncated,
		ElapsedMs: time.Since(start).Milliseconds(),
	})
}
