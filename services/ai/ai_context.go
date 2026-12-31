package ai

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"quickdock/internal/logger"
)

// 上下文窗口（context window）的判定与预算。
//
// 为什么不能用一个固定值：窗口从 8K（本地小模型）到 1M（2026 年的主流旗舰）差了
// 一百多倍。固定 3000 的选择等于让两百万 token 的对话在第 5 轮就被摘要掉，
// 而固定 1M 又会让本地 8K 模型每轮都撞 400。所以这里做三层：
//
//  1. 档案里显式填的 ContextWindow（用户最清楚自己在跑什么）；
//  2. 内置模型表（按模型名匹配，2026-12 快照）；
//  3. 上游报错里学到的真实窗口（最权威：厂商自己说的）。
//
// 第 3 层是关键补充：用户接自建网关、私有模型名、厂商新发的模型都匹配不到表，
// 但超窗那次 400 的报文里几乎都写着 "maximum context length is N tokens"，
// 读出来后写进进程缓存，之后不必再撞一次。

// aiContextDefaultWindow 未知模型的兜底窗口。
//
// 取 32K 而不是 128K：内置表、能力快照（caps.json）与上游超窗报文学到的值
// 都排在它前面，能走到这里的都是「完全查不到」的私有/自建模型。这类部署
// 常见 8K/16K/32K，默认 128K 会一上来就超窗、反复重试；猜小了最多是早压
// 一点历史，而超窗后还会按反馈下调，代价远低于每轮撞 400。
const aiContextDefaultWindow = 32000

// aiHistoryLinePercent 历史压缩线：占到出站上限的百分之多少就该压缩。
//
// 早先这里是一个固定的 12 万「软上限」：历史预算 = min(出站上限的 70%, 12 万)。
// 小窗口上没问题，1M 窗口上就变成了「弹框显示才用了 18%，却提示上下文已压缩」——
// 12 万只占 748K 出站上限的 16%，而进度条的分母又是出站上限。用户看到的是
// 「才用了一点你怎么就忘了」，实际发生的是「历史上限和历史进度条用了两套刻度」。
//
// 现在压缩线直接取出站上限的百分比，弹框上的百分比与压缩时机是同一个口径：
// 进度条走到 80% 才压，看得见的数字就是真正在用的线。
//
// 留 20% 而不是贴着 100%：我们按「字数 ÷ 1.6」估 token，中文与 JSON 的真实分词
// 普遍更贵；剩下的余量还要装系统提示、工具定义与 @ 引用。真要贴边了还有
// 请求前守卫（85% 实测载荷）兜底，那条线与这里分工不同，不要合并。
const aiHistoryLinePercent = 80

// aiContextMinBudget 预算下限：再小的窗口也得给历史留一点，
// 否则每轮发送前都要压缩，等于每轮多花一次模型调用。
const aiContextMinBudget = 8000

// aiContextWindows 内置窗口表（2026-12 快照）。
//
// 匹配规则是「模型名包含 match」且取最长命中（见 contextWindowOf），
// 所以细粒度的条目要写全（gpt-5.4-mini 必须先于 gpt-5 命中），
// 顺序本身无所谓。数字来源是各厂商当期文档；厂商改窗口不会通知我们，
// 所以这里只当初始值用，一旦上游报过真实值就以那个为准。
var aiContextWindows = []struct {
	match  string
	window int
}{
	// ---- 1M 档 ----
	{"claude-opus-4.6", 1000000},
	{"claude-opus-4.7", 1000000},
	{"claude-opus-4.8", 1000000},
	{"claude-opus-5", 1000000},
	{"claude-sonnet-4.6", 1000000},
	{"claude-sonnet-5", 1000000},
	{"claude-haiku-5", 1000000},
	{"claude-fable", 1000000},
	{"gpt-5.5", 1050000},
	{"gpt-5.6", 1050000},
	{"gpt-6", 1050000},
	{"gemini-2.5", 1048576},
	{"gemini-3", 1048576},
	{"gemini-4", 1048576},
	{"gemini-helium", 1048576},
	{"deepseek-v4", 1000000},
	{"deepseek-flash", 1048576},
	{"qwen3.5-plus", 1131072},
	{"qwen3.5-flash", 1000000},
	{"qwen3.6-plus", 1000000},
	{"qwen3.6-flash", 1000000},
	{"qwen3.7", 1000000},
	{"qwen3.8", 1000000},
	{"qwen4", 1000000},
	{"qwen-plus", 1000000},
	{"qwen-flash", 1000000},
	{"glm-5.2", 1048576},
	{"glm-5.3", 1000000},
	{"glm-5.4", 1000000},
	{"kimi-k2.8", 1048576},
	{"kimi-k3", 1048576},
	{"minimax-m3", 1000000},
	{"minimax-m4", 1000000},
	{"grok-4.3", 1000000},
	{"grok-4.20", 1000000},
	{"hy4", 1048576},
	{"xing4.1", 1000000},
	{"step-5", 1000000},
	{"mimo", 1000000},
	{"longcat", 1000000},
	{"llama-4", 1000000},
	{"gpt-4.1", 1047576},

	// ---- 500K 档（Grok 4.5 起）----
	{"grok-4.5", 500000},
	{"grok-4.6", 500000},
	{"grok-4.7", 500000},

	// ---- 400K 档 ----
	{"gpt-5.4-mini", 400000},
	{"gpt-5.4-nano", 400000},
	{"gpt-5.4", 1050000},
	{"gpt-5", 400000},

	// ---- 256/262K 档 ----
	{"kimi-k2.5", 262144},
	{"kimi-k2.6", 262144},
	{"kimi-k2.7", 262144},
	{"qwen3-max", 262144},
	{"qwen3.5", 262144},
	{"qwen3.6", 262144},
	{"step-3", 256000},
	{"mistral-large-3", 262144},
	{"grok", 256000},

	// ---- 200K 档 ----
	{"claude", 200000},
	{"glm-5", 200000},
	{"glm-4.7", 200000},
	{"glm-4.6", 200000},
	{"minimax", 200000},
	{"o3", 200000},
	{"o4", 200000},

	// ---- 128/131K 档 ----
	{"deepseek", 128000},
	{"gpt-4o", 128000},
	{"qwen", 131072},
	{"glm", 131072},
	{"kimi", 131072},
	{"moonshot", 131072},
	{"llama", 131072},
	{"mistral", 131072},
	{"qwen2.5", 131072},

	// ---- 32K 及以下：本地/老模型，认得就别猜 128K ----
	{"qwen2", 32768},
	{"phi-3", 4096},
}

// learnedWindows 从上游 400 报文里学到的真实窗口（key 为小写模型名）。
//
// 进程内缓存即可：重启后重新学一次的成本是「撞一次 400」，
// 而那一次本来就会走兜底重试，用户几乎无感。落库反而要处理
// 「换了 baseURL 但模型同名」的失效问题——同名模型在 vLLM 上是 8K、
// 在官方 API 上是 128K，按模型名落库会把两种部署混成一条。
var learnedWindows sync.Map

// loweredWindows 超窗但报错不带数字时，按反馈下调的猜测窗口（进程内）。
//
// 与 learnedWindows 区分：learned 是上游亲口报的真值，这里是保守猜测，
// 一旦拿到真值就直接由 learned 盖过。不落库的原因同 learnedWindows。
var loweredWindows sync.Map

// lowerWindowGuess 在超窗且报文无数字时下调猜测窗口，返回新值。
// 已经从上游学到真值的模型不再下调，避免用猜测盖掉确证的值。
func lowerWindowGuess(model string, current int) int {
	key := strings.ToLower(strings.TrimSpace(model))
	if key != "" {
		if _, ok := learnedWindows.Load(key); ok {
			return current
		}
	}
	next := current * 6 / 10
	if next < 4096 {
		next = 4096
	}
	if next >= current {
		return current
	}
	if key != "" {
		loweredWindows.Store(key, next)
	}
	return next
}

// contextWindowOf 判定某个配置的上下文窗口（token）。
func contextWindowOf(cfg AIProfile) int {
	if cfg.ContextWindow > 0 {
		return cfg.ContextWindow
	}
	name := strings.ToLower(strings.TrimSpace(cfg.Model))
	if name == "" {
		return aiContextDefaultWindow
	}
	if v, ok := learnedWindows.Load(name); ok {
		if n, _ := v.(int); n > 0 {
			return n
		}
	}
	if v, ok := loweredWindows.Load(name); ok {
		if n, _ := v.(int); n > 0 {
			return n
		}
	}
	// 最长命中：gpt-5.4-mini 必须赢过 gpt-5。
	best, bestLen := 0, -1
	for _, e := range aiContextWindows {
		if !strings.Contains(name, e.match) {
			continue
		}
		if len(e.match) > bestLen {
			best, bestLen = e.window, len(e.match)
		}
	}
	if best > 0 {
		return best
	}
	// 内置表没命中才查能力快照：它按 provider/model 精确匹配，补上
	// 新模型、渠道前缀模型以及表里没收录的中小模型。内置表人工校对过，
	// 命中时不让快照改动既有口径。
	if w := capsWindowOf(cfg); w > 0 {
		return w
	}
	return aiContextDefaultWindow
}

// capsWindowOf 从能力快照查窗口，与 contextWindowSource 共用同一口径。
//
// 多模型档案里真正生效的模型名是 activeModelEntry 的 ID，档案级 Model 可能
// 是旧值；两处都先查生效名、再回退档案名，避免来源标成 default 却按 caps 算。
func capsWindowOf(cfg AIProfile) int {
	if w, _ := capsFor(modelNameOf(cfg)); w > 0 {
		return w
	}
	w, _ := capsFor(cfg.Model)
	return w
}

// aiContextOverhead 系统提示、工具定义与估算误差的固定预留。
//
// 原来只当「几百 token」处理，实际不是：65 个 MCP 工具的 JSON schema
// 本身就有一两万 token，再加上系统提示、记忆、规则文件，光固定部分就
// 能吃掉小窗口的一大半。这一项只做兜底——真正发出去之前会用
// aiPayloadTokens 把工具定义实测一遍（见 agent_run.go 的请求前守卫）。
const aiContextOverhead = 2000

// aiContextLimits 一次请求的上下限快照。
//
// 「上下限」是四个数而不是一个，因为它们回答的是不同的问题：
//
//	Window  硬上限：模型的物理窗口，超了上游直接 400；
//	Ceiling 出站上限：窗口扣掉输出预留后的可用输入空间，这是请求真正的天花板；
//	History 压缩线：历史到这条线就摘要压缩（出站上限的 aiHistoryLinePercent）；
//	Floor   下限：压缩之后至少要留住的历史量，低于它就没有压的意义了。
//
// 分成四个数是因为「拿窗口当一个阈值」两头都错：按 Window 判太晚（一定 400），
// 按 History 判太早（还没超窗就把能留住的历史压掉了）。
type aiContextLimits struct {
	Window  int
	Output  int
	Ceiling int
	History int
	Floor   int
	// Measured 上一发请求的实测输入 token（上游 usage 报的，0 = 还没有）。
	// 它比任何估算都准，有它时判断超限就以它为准。
	Measured int
}

// contextLimitsOf 算出某个档案当前的上下限。
func contextLimitsOf(cfg AIProfile) aiContextLimits {
	// 用「有效值」：多模型档案里每个模型可以各自声明窗口与输出上限
	// （见 ai_model_entry.go），没声明才回落到按模型名推断。
	w := modelContextWindowOf(cfg)
	out := modelMaxOutputOf(cfg)
	if out <= 0 {
		out = aiDefaultMax
	}
	// 输出预留不该吃掉超过四分之一：模型再能写，一次回复也用不到 25 万 token，
	// 而 MaxTokens 配大了（有人直接填 100 万）会把输入空间挤没。
	if out > w/4 {
		out = w / 4
	}
	ceiling := w - out - aiContextOverhead
	if ceiling < 1024 {
		ceiling = 1024
	}
	// 只取八成：我们自己的 token 估算与真实分词器之间有 1.5 倍以上的差距，
	// 压到边上等于每轮都撞 400。
	history := ceiling * aiHistoryLinePercent / 100
	// 软上限是**可选的额外封顶**（0 = 不封顶，只受上面那条百分比约束）。
	// 想「大窗口也只带几万历史」的用户自己填；默认不再替他做这个决定——
	// 那正是「18% 就压缩」的来源。
	if soft := softCapOf(cfg); soft > 0 && history > soft {
		history = soft
	}
	if history < aiContextMinBudget {
		history = aiContextMinBudget
	}
	if history > ceiling {
		history = ceiling
	}
	// 下限同时受两头夹：不超过压缩线（小窗口上压缩线本来就很小），
	// 也不低于 1K（再低等于把历史清空，下一句就接不上了）。
	floor := aiContextMinBudget
	if floor > history {
		floor = history
	}
	if floor < 1024 {
		floor = 1024
	}
	return aiContextLimits{Window: w, Output: out, Ceiling: ceiling, History: history, Floor: floor}
}

// aiContextBudget 返回「历史 + 工具结果」可用的 token 预算（= 历史压缩线）。
func aiContextBudget(cfg AIProfile) int {
	return contextLimitsOf(cfg).History
}

// aiTurnBudgetBaseCap 轮次预算的基准上限。
//
// 轮次预算原来直接是「历史预算 × 倍数」。压缩线改按出站上限的 80% 之后，
// 1M 窗口的历史预算涨到约 60 万，再乘 2 就是 120 万——等于把 2026-11-24
// 那次「主循环预算收紧到 24 万」的结论悄悄撤销。两件事必须解耦：
// 改压缩时机不该顺手放宽单轮花费。
//
// 取 75 万作基准：主对话 2× = 150 万、定时任务 1× = 75 万，硬顶 3× = 450 万。
//
// 原先取 12 万（24 万 / 72 万硬顶），在 1M 窗口上实测会让长任务一路续到 72 万
// 就被强制收尾（上下文才用 21.4%，见 2026-12-31 的 conv 161e780a）。抬到 75 万
// 后主对话硬顶 450 万，run 总账 450 万 + 10×50 万子 agent = 950 万，仍在
// agentRunBudgetMax（1000 万）内，不挤占子 agent 配额。小窗口仍按自己的历史预算走。
const aiTurnBudgetBaseCap = 750000

// aiTurnBudgetBase 轮次预算的基准值：历史预算，但不超过 aiTurnBudgetBaseCap。
func aiTurnBudgetBase(cfg AIProfile) int {
	b := aiContextBudget(cfg)
	if b > aiTurnBudgetBaseCap {
		b = aiTurnBudgetBaseCap
	}
	return b
}

// requestSizes 每条会话最近一次请求的实测输入 token（上游 usage 报的）。
//
// 为什么值得缓存：我们自己的估算与真实分词器差得很远（中文、代码、JSON
// 的偏差方向都不一样），而 usage.prompt_tokens 是厂商自己数的。一次真实值
// 就能把后面每一轮的判断校准回来——尤其是「上一发已经占了 9 成、这一发
// 还要再塞 3 万 token 的工具结果」这种靠估算永远判不准的情况。
//
// 按会话缓存、进程内即可：重启后第一发按估算走，拿到 usage 就补回来。
var requestSizes sync.Map

// requestMaxSizes 每条会话观测过的最大单次输入 token（进程内）。
//
// 与 requestSizes（最新一发）分开：弹框要回答「这个未知模型实际承过多少」，
// 最新一发可能已经压缩过，只有最大值能给出真实窗口的下界。
var requestMaxSizes sync.Map

// rememberRequestSize 记下这一发请求的实测大小。
func rememberRequestSize(convID string, n int) {
	if convID == "" || n <= 0 {
		return
	}
	requestSizes.Store(convID, n)
	if v, ok := requestMaxSizes.Load(convID); !ok || n > v.(int) {
		requestMaxSizes.Store(convID, n)
	}
}

// maxRequestSize 取这条会话观测到过的最大实测输入（0 = 还没测过）。
func maxRequestSize(convID string) int {
	if convID == "" {
		return 0
	}
	if v, ok := requestMaxSizes.Load(convID); ok {
		if n, _ := v.(int); n > 0 {
			return n
		}
	}
	return 0
}

// forgetRequestSize 会话被彻底删除时清掉它的实测水位。
//
// 这个 map 以会话 id 为键、只增不减：会话 id 不复用，删掉的条目永远不会被
// 后续写入覆盖。一条只有两三个整数，但「删了几百条任务」之后它就是一个
// 不再有意义的长尾。
func forgetRequestSize(convID string) {
	if convID = strings.TrimSpace(convID); convID != "" {
		requestSizes.Delete(convID)
		requestMaxSizes.Delete(convID)
	}
}

// lastRequestSize 取这条会话上一发的实测大小（0 = 还没测过）。
func lastRequestSize(convID string) int {
	if convID == "" {
		return 0
	}
	if v, ok := requestSizes.Load(convID); ok {
		if n, _ := v.(int); n > 0 {
			return n
		}
	}
	return 0
}

// aiLoopBudgetThisTurn 这一轮的工具结果预算：以上一发实测用量为准收紧。
//
// 默认预算（aiLoopBudget）是按窗口算的静态值，它假设「上下文是空的、从零开始长」。
// 多轮工具循环里不成立：上一发可能已经占掉窗口八成，这一轮再按三分之一的额度
// 往里塞工具结果，就等于往一条快满的管道里继续加水——表现是循环跑到第三四轮
// 突然 400，而前几轮都好好的。
//
// curTokens 是当前消息列表的估算大小，remain 是「离出站上限还剩多少」，
// 两者相加才是这一轮真正能容忍的体积；再按默认预算封顶（别因为余量大就放宽，
// 历史越长每轮重发越贵）。
func aiLoopBudgetThisTurn(cfg AIProfile, convID string, base, curTokens int) int {
	if base <= 0 {
		base = 24000
	}
	used := lastRequestSize(convID)
	if used <= 0 {
		return base
	}
	lim := contextLimitsOf(cfg)
	if lim.Ceiling <= 0 {
		return base
	}
	// 与请求前守卫同一个 85%：留一成半给分词器差异。
	remain := lim.Ceiling*85/100 - used
	if remain < 8000 {
		// 剩得不多时也不能把预算压成 0：一条全新的工具结果（读一个文件）
		// 至少要几 K，压得太狠的结果是模型反复重试同一个调用。
		remain = 8000
	}
	b := curTokens + remain
	if b > base {
		b = base
	}
	if b < 8000 {
		b = 8000
	}
	return b
}

// aiPayloadTokens 估算「真正要发出去的那一坨」有多大：消息 + 工具定义。
//
// 与 estimateLoopTokens 的分工：那个只看消息（循环内判断要不要折叠工具结果），
// 这个把工具定义也算进去——请求前守卫要回答的是「这一发会不会 400」，
// 而工具 schema 是每一发都要重发的固定成本，漏掉它就会长期系统性低估。
func aiPayloadTokens(messages []map[string]interface{}, tools []map[string]any) int {
	n := estimateLoopTokens(messages)
	if len(tools) > 0 {
		if b, err := json.Marshal(tools); err == nil {
			n += len([]rune(string(b))) * 10 / 16
		}
	}
	return n
}

// aiLoopBudget 本轮工具循环内的工具结果预算。
//
// 与 aiContextBudget 是两件事：那个管「库里历史有多长」，这个管「这一轮循环
// 里工具结果堆了多少」。**不能按历史软上限的 1/3 来算**：软上限默认 120K
// 是为了压住库里历史、控制每发重发的成本，可循环内的工具结果是另一套账。
// 1M 窗口上旧公式恒等于 40K，模型读三四个文件就撞线、工具结果被折叠，
// 它发现「刚读的内容被摘要掉了」就重读——实测能连转 30 轮不落一个文件。
//
// 也**不能按 ceiling/5 来算**（2026-11-20 放宽）：折叠会改写历史，是前缀缓存
// 的头号杀手——128K 窗口上 24K token 就开始折，长任务每几轮折一次，每次折叠
// 都把已攒的缓存整段作废（看板命中率 76% 的第二主因）。真正的 400 风险由
// aiLoopBudgetThisTurn 的 85% 余量守卫兜着，这里只是「本次循环内允许多少
// 工具结果」的静态上限，取 ceiling 的六成：128K 窗口 ~72K，1M 窗口封顶 400K。
// 折叠时机越晚越好——越晚折，折叠前攒下的缓存轮次越多。
func aiLoopBudget(cfg AIProfile) int {
	b := contextLimitsOf(cfg).Ceiling * 6 / 10
	if b < 24000 {
		b = 24000
	}
	if b > 400000 {
		b = 400000
	}
	return b
}

// 超窗报文的特征词。各家的说法不一样：
//
//	OpenAI   : "Your input exceeds the context window of this model" / code=context_length_exceeded
//	DeepSeek : "This model's maximum context length is N tokens. However, you requested ..."
//	Anthropic: "prompt is too long: N tokens > M maximum"
//	vLLM/SGLang: "The input size is larger than the maximum model length"
//
// 只认「明显是超窗」的说法，宁可漏判（漏了就是普通报错，用户看到原始报文）
// 也不要误判——把一个 401 当成超窗去压缩历史，等于白白丢掉上下文。
var aiOverflowMarkers = []string{
	"context_length_exceeded",
	"maximum context length",
	"context window",
	"prompt is too long",
	"exceeds the maximum",
	"maximum model length",
	"too many tokens",
	"input is too long",
	"reduce your prompt",
	"reduce the length",
}

// aiOverflowWindowRe 从超窗报文里抠出真实窗口，如
// "maximum context length is 1048576 tokens"。
var aiOverflowWindowRe = regexp.MustCompile(`(?i)(?:maximum context length is|context window of|context length of|maximum context size of)\s*([0-9][0-9,]{2,})\s*tokens`)

// contextOverflow 判断错误是否为「上下文超窗」，返回从报文里读到的窗口（读不到为 0）。
func contextOverflow(err error, model string) (int, bool) {
	if err == nil {
		return 0, false
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	hit := false
	for _, m := range aiOverflowMarkers {
		if strings.Contains(lower, m) {
			hit = true
			break
		}
	}
	if !hit {
		return 0, false
	}
	w := 0
	if mm := aiOverflowWindowRe.FindStringSubmatch(msg); len(mm) == 2 {
		if n, e := strconv.Atoi(strings.ReplaceAll(mm[1], ",", "")); e == nil && n >= 1024 {
			w = n
		}
	}
	if w > 0 && model != "" {
		key := strings.ToLower(strings.TrimSpace(model))
		if prev, ok := learnedWindows.Load(key); !ok || prev != w {
			learnedWindows.Store(key, w)
			logger.I("[ai] 从上游报文学到上下文窗口 model=%s window=%d", model, w)
		}
	}
	return w, true
}
