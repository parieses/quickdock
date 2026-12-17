package sshx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"quickdock/internal/aiutil"
	"quickdock/internal/db"
	sshcore "quickdock/internal/sshx"
	"quickdock/services"
	"quickdock/services/ai"
)

// errAIDisabled 当前没有可用的 AI 档案时问 AI 的报错。
//
// 抽成变量而不是每处 errors.New：调用方（Wails 绑定与 SSE 通道）要把同一句话
// 展示给用户，措辞只能有一份。
var errAIDisabled = errors.New("AI 能力不可用")

// SSH 场景的 AI 问答：把当前会话与终端屏显交给模型，拿回可执行命令。
//
// 三条约定，都是踩过坑定下来的：
//
//  1. 只给命令，不自动执行。用户复制粘贴自己跑，模型输出到卡片为止。
//  2. 屏显文本由前端传入，后端不取 Replay——Replay 是带 ANSI 转义序列的原始
//     字节，喂给模型只会得到乱码；xterm buffer 里的纯文本前端本来就有。
//  3. 多轮对话不落库，走 AIService.AIAsk（一次性、无会话），不污染聊天历史。
//
// 围栏解析与风险判定在 internal/aiutil，本文件只保留 SSH 特有的部分：系统提示词、
// 环境约束、风险规则表。新增场景域直接复用公共层，不要另写一套。
const (
	// aiScreenMaxRune 终端屏显送入模型的长度上限。
	//
	// 取 3000 而非更多：屏显是滚动窗口的尾巴，再长通常也是无关历史。
	// 同时它在成本上是第一道闸门——屏显每多 1000 rune 就多一份 token 费用，
	// 而超过 3000 rune 后模型对"刚才那段报错"的注意力反而被稀释。
	aiScreenMaxRune = 3000

	// aiSelectionMaxRune 用户选中输出的送入上限。
	//
	// 远小于屏显上限：既然是"特意圈出来的几行"，超过这个长度基本是误操作全选，
	// 喂进来的大量无关行反而会淹没真正被关注的报错。
	aiSelectionMaxRune = 2000

	// aiQuestionMaxRune 用户单次提问长度上限。
	aiQuestionMaxRune = 500

	// aiTimeoutSec 一次问答的超时。运维问题不需要长思考，30s 足够。
	aiTimeoutSec = 30

	// aiHistoryMaxTurns 前端多轮时最多带回的历史轮次（兜底裁剪用）。
	aiHistoryMaxTurns = 6
)

// sshAiSystemPrompt 是 SSH 场景的系统提示词。
//
// 写法上的两个要点：
//   - 要求模型自己声明前提，而不是假装确定。用户是在生产机上敲命令，
//     一个基于错误假设的"确定"答案比明说"我需要你确认版本"的答案危险得多。
//   - 命令放代码块围栏里，因为前端要靠围栏解析出命令卡片做复制，
//     解析不出来就退化成纯文本展示（见 aiutil.ExtractSegments）。
//
// 围栏用 mdFence 拼接而非直接写在原始字符串里：反引号无法在 Go 的原始字符串
// （反引号界定）中转义，直接写会提前闭合字符串并让后续中文变成语法错误。
const mdFence = "```"

// sshAiSystemPrompt 用 +拼接而非单一原始字符串，原因见 mdFence。
var sshAiSystemPrompt = strings.Join([]string{
	"你是一名资深 Linux/Unix 运维工程师助手，服务于一个 SSH 终端工具。",
	"",
	"你的输出会被解析成命令卡片供用户复制，因此必须遵守以下格式：",
	"",
	"1. 所有可执行命令放进 " + mdFence + "bash 代码块，一条命令一个块。",
	"2. 代码块之外用中文简短说明：这条命令做什么、有什么风险、需要什么前提。",
	"3. 不要在代码块里写注释占位符（如 <你的路径>），不确定的地方用真实可运行的探测命令代替。",
	"4. 禁止臆造：若缺少信息（发行版、路径、进程名、服务名），",
	"   先给一条只读的探测命令（如 uname -a、cat /etc/os-release、ps aux | grep xxx），",
	"   并说明拿到结果后再来问。",
	"5. 涉及删除、覆盖磁盘、改防火墙、改系统服务、重启的命令，必须显式标注风险等级与不可逆后果。",
	"6. 不要输出交互式全屏程序（vim、top、less），用户无法在此确认。",
	"",
	// 屏显不一定是报错：可能是正常命令输出、日志滚动、程序界面（TOP/htop）、
	// 或者一个空提示符。若这里写成"屏显里若有报错……"，模型会把任何画面都当故障
	// 来解释——用户只是想问"现在是什么情况"时，会得到一段他并不需要的排查方案。
	"终端屏显可能不是报错，也可能是正常输出、命令结果或正在运行的程序界面；",
	"请先判断画面属于哪种情况，再据此回答。确有报错时，先解释原因，再给修复命令。",
}, "\n")

// sshEnvLabel 主机环境取值到中文标签的映射。
//
// 用中文而不是把 prod/staging/test 原样拼进主机描述：一行中英混排的附带
// 信息模型几乎不会作出反应，而「生产环境」这四个字会实实在在改变它的保守程度。
var sshEnvLabel = map[string]string{
	db.SshEnvProd:    "生产",
	db.SshEnvStaging: "预发",
	db.SshEnvTest:    "测试",
}

// sshEnvGuidance 针对不同环境的额外约束，拼进 prompt 的连接信息小节。
//
// 为什么必须显式写进提示词而不是只靠风险规则表兜：规则表只能拦住已被收录
// 的写法，而真实的生产事故绝大多数来自表里没有的组合——sed -i 改错配置、
// docker rm 删错容器、一条没写完的 DELETE。所以要约束的是模型的默认行为：
// 先探查再变更、变更必须带回滚，而不是等命令生成后再去匹配词表。
func sshEnvGuidance(env string) string {
	switch env {
	case db.SshEnvProd:
		return "这是【生产环境】。请保守输出：默认先给只读探查命令确认现状；" +
			"任何写入、删除、重启、改配置的命令都要先写明影响范围、不可逆之处与回滚方式。"
	case db.SshEnvStaging:
		return "这是【预发环境】，可以给出变更命令，但仍需说明影响范围。"
	default:
		// 测试/未标注环境不加约束：这里本来就是用来试错的，额外的保守要求
		// 只会让模型给出一堆"请先确认"的废话。
		return ""
	}
}

// sshAiSummarySystem 历史摘要压缩用的系统提示词。
//
// 与 AIPage 的 summarizeAndStore 同源：把旧问答压成精炼摘要。区别在 SSH 历史
// 是前端内存态、不落库，所以压缩态要在前后端之间传递（见 compressSshHistory）。
var sshAiSummarySystem = "你是一个对话压缩助手。请把用户给的历史问答（交替的「用户」与「AI」条目）" +
	"压缩为简洁的中文摘要，保留关键命令、结论、已尝试过的操作与待办，便于后续延续上下文。" +
	"摘要必须精炼（控制在 400 字以内）。只输出摘要本身，不要任何解释或前缀。"

const (
	// sshHistoryKeepRecent 触发压缩时保留原文的最近条目数（4 条 = 2 轮「问+答」）。
	// 最近两轮足以承接连贯追问，更早的进摘要，不至于压缩后追问立刻断片。
	sshHistoryKeepRecent = 4
	// sshHistorySumBatch 可压缩条目累积到这么多才真正触发一次摘要。
	//
	// 为什么要批次：若每轮都调一次模型做摘要，等于给每次提问多加一次往返延迟
	// ——而用户抱怨的恰恰是「越问越卡」。按 2 轮（4 条）一批触发，把额外调用
	// 摊薄到大约每两轮一次；未达批次时旧轮次仍以原文进 prompt，不额外耗时。
	sshHistorySumBatch = 4
)

// compressSshHistory 对过长的多轮历史做摘要压缩，返回 (recent, summary)。
//
// 设计（与 AIPage 的 buildAIMessages 同源，但适配 SSH 的内存态历史）：
//   - recent  本轮直接进 prompt 的历史（未压缩时是全部，压缩后是最近 sshHistoryKeepRecent 条）；
//   - summary 旧轮次经模型压缩后的摘要，可能等于入参 prevSummary（本轮未触发压缩）。
//
// 摊销：每轮只把「积累到批次阈值」的旧轮次连同 prevSummary 重算一次摘要，
// 整体 O(n)，且约每两轮才多打一次模型，避免压缩本身成为新的卡顿来源。
//
// 模型不可用/超时（askFn 为 nil 或调用失败）不致命：退回用 prevSummary，recent 仍可用，
// 不会比「不压缩」更差。
func compressSshHistory(askFn func(string, string, int) (string, string, error), prevSummary string, history []string) (recent []string, summary string) {
	summary = prevSummary
	if len(history) <= sshHistoryKeepRecent {
		return history, summary
	}
	overflow := len(history) - sshHistoryKeepRecent
	// 未达批次：旧轮次还没多到值得单独压缩，全部原文进 prompt（不额外调模型）。
	if overflow < sshHistorySumBatch {
		return history, summary
	}
	recent = history[overflow:]
	toSum := history[:overflow]
	if len(toSum) == 0 || askFn == nil {
		return recent, summary
	}
	if s, err := summarizeSshHistory(askFn, prevSummary, toSum); err == nil && s != "" {
		summary = s
	}
	return recent, summary
}

// summarizeSshHistory 调用模型把一批旧问答压成中文摘要，并与已有 prevSummary 合并。
func summarizeSshHistory(askFn func(string, string, int) (string, string, error), prevSummary string, turns []string) (string, error) {
	var b strings.Builder
	b.WriteString("请把下面的历史问答（交替的「用户」与「AI」）压缩为简洁的中文摘要，" +
		"保留关键命令、结论、已尝试的操作与待办，便于后续延续上下文。只输出摘要本身，不要解释或加前缀：\n\n")
	if prevSummary != "" {
		b.WriteString("[已有的更早摘要]\n" + prevSummary + "\n\n")
	}
	b.WriteString("[本轮待压缩的历史]\n")
	for _, t := range turns {
		if t = strings.TrimSpace(t); t != "" {
			b.WriteString("- " + t + "\n")
		}
	}
	text, _, err := askFn(sshAiSummarySystem, b.String(), aiTimeoutSec)
	if err != nil {
		return "", err
	}
	if text = strings.TrimSpace(text); text == "" {
		return "", fmt.Errorf("摘要为空")
	}
	return text, nil
}

// sshDangerRule 危险命令规则。
//
// 为什么不写一个通用的"危险词表"给全局用：SSH 场景的危害评估必须结合
// "这条命令在远程生产机上跑"这个前提，比如 `systemctl restart nginx`
// 在本地无害、在生产上要停服务。这类语义没法靠通用词表覆盖。
// 规则表因此留在 SSH 域内，公共层只提供判定机制（aiutil.RiskRules.Eval）。
//
// 名字里没有 AI：批量执行（batch.go）用的是同一张表，因为判定前提完全一致
// ——都是"这段命令要在远程机上跑"。它一度叫 sshAiDangerRule，那会让人
// 误以为只服务 AI 面板，从而在批量执行里另抄一份、两份规则迟早漂移。
//
// 规则表的顺序不代表优先级：判定取最高等级的那条（见 aiutil.RiskRules.Eval），
// 因此新增规则可以直接追加，不必担心插错位置导致等级被降级。
//
// 表是有限收录而非穷举：它覆盖的是不可逆或影响整机/服务的常见写法，
// 拦不住所有危险命令。所以生产环境还有一层提示词约束（sshEnvGuidance），
// 以及「高风险不给一键执行」这条界面底线——三层各自独立，不互为替代。
var sshDangerRule = aiutil.RiskRules{
	{Pattern: regexp.MustCompile(`\brm\s+(-[a-zA-Z]*\s+)*-[a-zA-Z]*[rR][a-zA-Z]*f|\brm\s+-[a-zA-Z]*f[a-zA-Z]*[rR]|\brm\s+-fr\b|\brm\s+-rf\b`), Level: "high", Note: "递归强制删除，不可恢复，执行前务必确认路径"},
	{Pattern: regexp.MustCompile(`\bdd\s+if=|\bdd\s+of=/dev/`), Level: "high", Note: "直接写裸设备，数据会被覆盖且无法恢复"},
	{Pattern: regexp.MustCompile(`\bmkfs\b|\bfdisk\b|\bparted\b`), Level: "high", Note: "会重写分区表或格式化文件系统，磁盘数据全部丢失"},
	{Pattern: regexp.MustCompile(`>\s*/dev/(sd|nvme|hd|vd)`), Level: "high", Note: "重定向覆盖磁盘设备，破坏分区"},
	{Pattern: regexp.MustCompile(`\bchmod\s+(-R\s+)?777\b|\bchmod\s+.*\s+a\+rwx`), Level: "medium", Note: "过度放开的权限，可能引入越权访问"},
	{Pattern: regexp.MustCompile(`\bchown\s+-R\b`), Level: "medium", Note: "批量改属主，范围过大会影响整机文件权限"},
	{Pattern: regexp.MustCompile(`\b(iptables|ip6tables|nft)\b.*\s(-F|--flush|-X|-P)\b`), Level: "high", Note: "清空或改动防火墙规则，可能让自己失联"},
	{Pattern: regexp.MustCompile(`\b(shutdown|reboot|halt|poweroff|init\s+0)\b`), Level: "high", Note: "会立刻中断系统，远端操作等于断线"},
	{Pattern: regexp.MustCompile(`\bkill(all)?\s+-9\s+-1\b|\bpkill\s+-9\b`), Level: "high", Note: "强杀范围内所有进程，可能杀掉 SSH 服务本身导致断线"},
	{Pattern: regexp.MustCompile(`\bcurl\b[^|]*\|\s*(ba)?sh\b|\bwget\b[^|]*\|\s*(ba)?sh\b`), Level: "high", Note: "下载并直接执行远端脚本，内容不可预知"},
	{Pattern: regexp.MustCompile(`\b(rm|mv|truncate)\b[^|;]*\s+[^\s;]*/(etc|usr|bin|sbin|boot|lib)\b`), Level: "high", Note: "改动系统关键目录，可能让系统无法启动"},
	{Pattern: regexp.MustCompile(`>\s*\/(etc|usr|bin|sbin)\/\S+`), Level: "high", Note: "覆盖系统文件，出错后无法通过命令自行修复"},
	{Pattern: regexp.MustCompile(`\b(systemctl|service)\s+(stop|restart|disable)\b`), Level: "medium", Note: "会影响服务可用性，生产环境请确认维护窗口"},
	{Pattern: regexp.MustCompile(`\biptables\b.*(-A|-I)\b.*\bDROP\b|\bufw\b\s+(disable|default\s+deny)\b`), Level: "medium", Note: "新增阻断规则或关闭防火墙，可能导致远程失联"},

	// ---- 以下为第二批：容器 / 编排 / 数据库 / 包管理 / 版本控制 / 原地改写 ----
	//
	// 第一批只覆盖了"裸机运维"的经典危险动作，而现在的现场命令大量落在
	// 容器与数据库上，一条 `kubectl delete` 或 `DROP TABLE` 的破坏力不亚于 rm -rf，
	// 此前却连一条风险说明都没有。这类命令正是"模型给了、用户顺手一点就跑"的重灾区。
	{Pattern: regexp.MustCompile(`\bkubectl\b.*\b(delete|drain|scale\s+--replicas=0)\b`), Level: "high", Note: "删除或驱逐 Kubernetes 资源，对应服务会立即中断"},
	{Pattern: regexp.MustCompile(`\bdocker\s+rm\b|\bdocker\s+rmi\b`), Level: "high", Note: "删除容器或镜像，容器内未持久化的数据会一并丢失"},
	{Pattern: regexp.MustCompile(`\bdocker\s+(system|volume|image|container)\s+prune\b`), Level: "high", Note: "批量清理未使用的资源，清理范围往往超出预期"},
	{Pattern: regexp.MustCompile(`\bshred\b`), Level: "high", Note: "安全擦除文件内容，擦除后无法恢复"},
	{Pattern: regexp.MustCompile(`\bDROP\s+(DATABASE|TABLE)\b|\bTRUNCATE\s+(TABLE\s+)?\w|\bDELETE\s+FROM\s+\w`), Level: "high", Note: "数据库删除/清空，数据不可恢复，执行前先确认库名与条件"},
	{Pattern: regexp.MustCompile(`\bgit\s+reset\s+--hard\b|\bgit\s+clean\s+-[a-zA-Z]*[fd]`), Level: "high", Note: "丢弃未提交的改动或未跟踪文件，无法找回"},
	{Pattern: regexp.MustCompile(`\bgit\s+push\s+(-f|--force)\b`), Level: "high", Note: "强制推送会覆盖远端提交历史，他人基于旧历史的改动会丢"},
	{Pattern: regexp.MustCompile(`^\s*(sudo\s+)?rm\b[^\n]*\*`), Level: "medium", Note: "通配符删除，匹配范围可能比你以为的更大"},
	{Pattern: regexp.MustCompile(`\bsed\s+-i\b|\bperl\s+-[a-zA-Z]*i\b`), Level: "medium", Note: "原地改写文件内容，建议先备份或先去掉 -i 预览结果"},
	{Pattern: regexp.MustCompile(`\b(apt|apt-get|yum|dnf|apk|zypper)\b[^\n]*\b(remove|purge|erase|autoremove)\b`), Level: "medium", Note: "卸载软件包，可能连带移除依赖并影响其它服务"},
	{Pattern: regexp.MustCompile(`\bcrontab\s+-r\b`), Level: "medium", Note: "清空当前用户的全部定时任务，不只是删掉一条"},
	{Pattern: regexp.MustCompile(`\buserdel\b|\bgroupdel\b`), Level: "medium", Note: "删除用户或用户组，其名下文件会变成无主状态"},
	{Pattern: regexp.MustCompile(`\bchmod\s+-R\b`), Level: "medium", Note: "递归修改权限，范围过大会影响整机可访问性"},
}

// SshAiAskRequest SSH 场景 AI 问答入参。
type SshAiAskRequest struct {
	// SessionID 目标会话。用于取主机信息（让模型知道自己在跟哪台机器说话）。
	SessionID string `json:"sessionId"`
	// Question 用户问题。
	Question string `json:"question"`
	// ScreenText 终端当前屏显（由前端从 xterm buffer 取出的纯文本）。
	ScreenText string `json:"screenText"`
	// Selection 用户在终端里选中的那一段输出（右键「问 AI」带来）。
	// 与 ScreenText 的区别：屏显是"整屏画面"，选区是用户特意圈出来的部分，
	// 它表达的是"我关心的就是这几行"，因此在 prompt 里优先于屏显、且不参与屏显的裁剪。
	Selection string `json:"selection"`
	// History 可选的历史问答，用于多轮追问。每项取 text 字段作为纯文本。
	History []string `json:"history"`
	// PrevSummary 上一轮返回的「历史摘要」（见 Summary）。随请求回传，
	// 后端据此只对「本轮新晋升为旧的」那一轮做增量摘要，避免每轮重算全部历史。
	// 首轮或历史尚短时为空。
	PrevSummary string `json:"prevSummary"`
	// StreamID 流式标识。非空时后端会经 Wails 事件 ai:ask-delta 逐段推送增量，
	// 前端按此 ID 区分不同轮次；空则退化为一次性返回（插件等无前端通道的调用方）。
	StreamID string `json:"streamId"`
	// DisableThinking 本轮关闭模型的思考（面板头部的「思考」开关）。
	//
	// 关掉的主要收益是首字更快：开了 thinking 的模型在吐出第一个正文 token 前
	// 会先把整段推理写完，SSH 场景里那几秒到十几秒完全是干等。
	// 代价是复杂问题的推理质量下降，所以这是用户自己的选择，不在后端一刀切。
	DisableThinking bool `json:"disableThinking"`
}

// SshAiAskResult SSH 场景 AI 问答返回。
type SshAiAskResult struct {
	// Answer 模型返回的完整正文（含 ```bash 围栏），前端据此渲染文字说明部分。
	Answer string `json:"answer"`
	// Commands 从正文里解析出的命令，供前端渲染成可复制的卡片。
	//
	// 保留这个扁平字段是为了兼容：分段渲染之外的调用方（如插件）仍按扁平列表取命令。
	Commands []aiutil.ScenarioCommand `json:"commands"`
	// Segments 按模型原始顺序排列的内容分段，前端据此交错渲染说明与命令。
	Segments []aiutil.ScenarioSegment `json:"segments"`
	// Model 实际使用的模型名。
	Model string `json:"model"`
	// HasRisk 是否存在高风险命令，前端据此在面板顶部显示警示条。
	HasRisk bool `json:"hasRisk"`
	// ElapsedMs 耗时毫秒。
	ElapsedMs int64 `json:"elapsedMs"`
	// Summary 本轮压缩后的历史摘要。前端回存并在下一轮作为 PrevSummary 回传，
	// 使长对话的历史保持有界——这是「越问越卡」的根治：屏显之外，旧轮次不再
	// 逐字占预算，而是被压成一段精炼摘要随上下文延续。
	Summary string `json:"summary"`
	// HistoryKept 本轮后端实际保留原文的历史条目数。
	// 前端据此收敛本地历史（未压缩=全部，压缩后=最近若干条），避免本地数组无限增长；
	// 由后端决定而不是前端硬编码，避免两侧对 keepRecent 的口径漂移。
	HistoryKept int `json:"historyKept"`
	// ConvID 本轮问答落库到的 AI 任务 id（见 ai_session.go）。
	//
	// 为空表示这次没存（DB 未就绪 / 建任务失败 / 没有 sessionId）。
	// 前端拿它做「在 AI 里打开这条任务」，也是排查「为什么 AI 页看不到」的依据。
	ConvID string `json:"convId"`
}

// Ask 就当前 SSH 会话向 AI 提问。
//
// 只做「组装上下文 + 调用 + 解析命令」，不碰 SSH 连接本身：
// 不执行任何命令、不写任何数据，只读会话元信息。
//
// 增量走 Wails 事件（ai:ask-delta）。前端的正经通道是本地 SSE（见 AskOverStream），
// 这条路留着是为了插件与「前端没起 SSE 服务」的降级：两条路共用 askOnce，
// 提示词、裁剪、解析因此不会漂移。
func (s *SshService) Ask(req SshAiAskRequest) *services.ApiResult {
	var deltaBuf strings.Builder
	emitDelta := func() {
		if deltaBuf.Len() == 0 {
			return
		}
		if s.App.App() != nil {
			s.App.App().Event.Emit("ai:ask-delta", map[string]interface{}{"id": req.StreamID, "delta": deltaBuf.String()})
		}
		deltaBuf.Reset()
	}
	var onToken func(string)
	if req.StreamID != "" {
		onToken = func(delta string) {
			deltaBuf.WriteString(delta)
			if deltaBuf.Len() >= 40 {
				emitDelta()
			}
		}
	}

	res, err := s.askOnce(req, onToken, nil)
	if onToken != nil {
		emitDelta()
	}
	if err != nil {
		// 三种「调用方传错了」的错误沿用原来的错误码，前端据 errorCode 区分
		// 「没配 AI」「会话没了」；其余（上游报错、超时）还是当普通失败。
		if errors.Is(err, errAIDisabled) {
			return failCode(CodeInternal, err.Error())
		}
		if errors.Is(err, errInvalidInput) || errors.Is(err, sshcore.ErrSessionNotFound) {
			return failSsh(err)
		}
		return services.Fail(err)
	}
	return services.Ok(*res)
}

// AskOverStream 同 Ask，但增量交给 emit（本地 SSE 端点调用，见 ai_ask_stream.go）。
//
// 为什么另开一条而不是让前端继续用 Wails 事件：事件在绑定方法执行期间会被
// 攒到方法返回后才投递，逐字流在面板上表现为「等半天、整段蹦出来」。
//
//wails:ignore
func (s *SshService) AskOverStream(ctx context.Context, body []byte, emit ai.AskStreamEmit) *services.ApiResult {
	var req SshAiAskRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return failSsh(errInvalidInput)
	}
	if ctx != nil && ctx.Err() != nil {
		return services.Fail(ctx.Err())
	}

	// 思考流与正文一样按 ~40 字一批推：逐 token 走 IPC 会把主线程压住，
	// 反而比整段蹦出来更卡。
	var deltaBuf, reasonBuf strings.Builder
	flush := func(b *strings.Builder, event string) {
		if b.Len() == 0 {
			return
		}
		emit(event, map[string]any{"text": b.String()})
		b.Reset()
	}
	onToken := func(d string) {
		deltaBuf.WriteString(d)
		if deltaBuf.Len() >= 40 {
			flush(&deltaBuf, "delta")
		}
	}
	onReason := func(d string) {
		reasonBuf.WriteString(d)
		if reasonBuf.Len() >= 40 {
			flush(&reasonBuf, "reason")
		}
	}

	res, err := s.askOnce(req, onToken, onReason)
	flush(&deltaBuf, "delta")
	flush(&reasonBuf, "reason")
	if err != nil {
		// 与 Ask 同一套错误码映射（没配 AI / 会话没了 / 上游报错）
		if errors.Is(err, errAIDisabled) {
			return failCode(CodeInternal, err.Error())
		}
		if errors.Is(err, errInvalidInput) || errors.Is(err, sshcore.ErrSessionNotFound) {
			return failSsh(err)
		}
		return services.Fail(err)
	}
	return services.Ok(*res)
}

// askOnce 是 Ask 与 AskOverStream 的共同主体：校验 → 组装提示词 → 调用 → 解析。
//
// 分成两层是为了让「增量送到哪」成为调用方的选择，而不是写死在业务里。
// onReason 可能为 nil（没开 thinking 或调用方不关心），此时思考内容直接丢弃。
func (s *SshService) askOnce(req SshAiAskRequest, onToken, onReason func(string)) (*SshAiAskResult, error) {
	if s.App.AskAIFn == nil {
		return nil, errAIDisabled
	}

	question := strings.TrimSpace(req.Question)
	if question == "" {
		return nil, errInvalidInput
	}
	if n := len([]rune(question)); n > aiQuestionMaxRune {
		question = string([]rune(question)[:aiQuestionMaxRune])
	}

	// 会话必须真实存在，否则说明前端传了个过期 sessionId。
	// 这里只校验不建立连接：AI 问答是纯辅助能力，不该在会话已断开时偷偷重连。
	hostLabel := ""
	hostEnv := ""
	if req.SessionID != "" {
		if _, ok := s.manager.Get(req.SessionID); !ok {
			return nil, sshcore.ErrSessionNotFound
		}
		if hostID := s.ownerOf(req.SessionID); hostID != "" {
			if h, err := s.App.DB.GetSshHost(hostID); err == nil && h != nil {
				hostLabel = describeHost(h)
				// 环境单独取一份：主机描述里的"（生产环境）"只是给模型看的背景，
				// 而 hostEnv 要驱动一条行为约束（见 sshEnvGuidance），两者用途不同。
				hostEnv = h.Env
			}
		}
	}

	// 历史摘要压缩：把过长的多轮历史压成有界摘要，避免 prompt 随轮数线性膨胀
	// （即用户感受到的「越问越卡」）。recent 保留最近 2 轮原文，其余进摘要。
	// 摘要压缩的原始问答由前端传入，可能超过默认 4000 预算；给 16000 字上限，
	// 仍超时 compressSshHistory 会按约定退回 prevSummary，不影响主问答。
	recent, summary := compressSshHistory(func(system, question string, timeoutSec int) (string, string, error) {
		return s.App.AskAIFn(system, question, timeoutSec, 16000)
	}, req.PrevSummary, req.History)

	prompt := buildSshAiPrompt(hostLabel, hostEnv, req.ScreenText, question, recent, req.Selection, summary)

	start := time.Now()
	// 顺手聚合一份思考增量：前端要边想边看，落库也要留一份（见 ai_session.go）。
	// 包一层而不是改动调用方签名——Ask 传 nil、AskOverStream 传回调，
	// 两条路都该把思考存进同一个任务里。
	var reasonBuf strings.Builder
	var innerReason = onReason
	wrappedReason := func(d string) {
		reasonBuf.WriteString(d)
		if innerReason != nil {
			innerReason(d)
		}
	}
	// 任务会话先落地：这一轮的 token 用量要挂到它上面（见 AskAIFnStreamReason
	// 的 convID 参数）。提前建的唯一副作用是「模型调用失败会留一条空任务」，
	// 但只有用户真的提过问才走到这里，比「答完了 token 却记不到任务上」更可接受。
	convID := s.ensureAIConv(req.SessionID, hostLabel)

	text, model, err := s.askStream(convID, prompt, onToken, wrappedReason, !req.DisableThinking)
	if err != nil {
		return nil, err
	}

	// 落库：这次问答进「当前 SSH 会话对应的 AI 任务」。
	// 放在答完之后：模型失败时不留半截问答（任务会话本身可能已经建好）。
	s.recordAiTurn(convID, question, text, reasonBuf.String())

	commands := aiutil.ExtractCommands(text, sshDangerRule)
	segments := aiutil.ExtractSegments(text, sshDangerRule)
	hasRisk := false
	for _, c := range commands {
		if c.Risk == "high" {
			hasRisk = true
			break
		}
	}

	return &SshAiAskResult{
		Answer:      text,
		Commands:    commands,
		Segments:    segments,
		Model:       model,
		HasRisk:     hasRisk,
		ElapsedMs:   time.Since(start).Milliseconds(),
		Summary:     summary,
		HistoryKept: len(recent),
		ConvID:      convID,
	}, nil
}

// askStream 优先走「带思考增量」的通道，未装配时退回只有正文的那条。
//
// 退回分支不是形式主义：AppService 的这两个 Fn 由 main.go 装配，测试与
// 裁剪构建里可能只注入了旧的 AskAIFnStream。退回时 thinking 无法生效（那条
// 通道没有这个参数），但问答本身照常——关思考是加速手段，不是正确性前提。
func (s *SshService) askStream(convID, prompt string, onToken, onReason func(string), thinking bool) (string, string, error) {
	if s.App.AskAIFnStreamReason != nil {
		return s.App.AskAIFnStreamReason(convID, sshAiSystemPrompt, prompt, aiTimeoutSec, thinking, onToken, onReason)
	}
	return s.App.AskAIFnStream(sshAiSystemPrompt, prompt, aiTimeoutSec, onToken)
}

// describeHost 生成主机描述，标注环境以提醒模型（也提醒用户）。
//
// 环境用中文标签（见 sshEnvLabel）而不是数据库里的英文原值：
// 一行「root@10.0.0.1（prod环境）」对模型来说只是一段背景噪声，
// 而「（生产环境）」才是它据此收紧输出的信号。
func describeHost(h *db.SshHost) string {
	if h == nil {
		return ""
	}
	label := h.User + "@" + h.Host
	if h.Port > 0 && h.Port != 22 {
		label += ":" + strconv.Itoa(h.Port)
	}
	if h.Env != "" {
		if l, ok := sshEnvLabel[h.Env]; ok {
			label += "（" + l + "环境）"
		} else {
			// 未收录的取值（老数据或将来新增）原样保留，
			// 好过静默丢掉环境信息让模型以为这是台无关紧要的机器。
			label += "（" + h.Env + "环境）"
		}
	}
	return label
}

// buildSshAiPrompt 组装用户提示词。
//
// 结构固定为「环境 → 屏显 → 历史 → 本次问题」。
// 顺序有两层讲究：
//   - 注意力：屏显贴近问题、问题放最末尾，让模型优先看当前实际状态，
//     而不是被前面的历史对话带偏。
//   - 但 AIAsk 超预算时是从头截断，末尾的"本次问题"最容易被砍掉。
//     所以顺序的好處与超预算的风险是冲突的，必须由预算机制兜住（见下）。
//
// 预算：调用 services/ai.AskMaxUserRune 而不是自己定数字。
// 优先级从高到低：本次问题 > 屏显 > 历史。
// 原因很直接——问题丢了 AI 答非所问，屏显丢了 AI 看不见现场，
// 而历史少了最多让多轮追问没那么连贯。历史超预算时按"丢最旧的"逐条剔除。
//
// hostEnv 与 hostLabel 分开传：后者是展示用的主机串，前者驱动行为约束。
// 合成一个参数的话，将来想在描述里加别的信息就会把环境判定也一起改坏。
func buildSshAiPrompt(hostLabel, hostEnv, screenText, question string, history []string, selection string, summary string) string {
	// 连接信息 + 环境约束，永远保留：这是模型判断"该有多保守"的唯一依据，
	// 屏显和历史再长也不能把它挤掉（否则生产机上的输出会变得和测试机一样随意）。
	var head strings.Builder
	if hostLabel != "" {
		head.WriteString("当前连接的主机：" + hostLabel + "\n")
	} else {
		head.WriteString("当前连接的主机：未知（会话未建立）\n")
	}
	if g := sshEnvGuidance(hostEnv); g != "" {
		head.WriteString(g + "\n")
	}

	sections := []aiutil.Section{
		// Pinned：不是"细节"，而是回答口径的前提。
		{Title: "连接信息", Body: head.String(), Pinned: true},
	}

	// 屏显/选区/摘要/历史在进入分节之前统一脱敏。
	// 为什么在 buildSshAiPrompt 里做，而不是让调用方各自处理：这两条路
	// （Wails 事件降级通道 Ask、本地 SSE 通道 AskOverStream）共用本函数，
	// 在调用方做就得写两遍，漏一处就等于给凭据开了后门。
	// question 刻意不脱敏：用户可能就是在问「这串 sk-xxx 是什么格式」，
	// 抹掉会让问答失去对象。风险由用户自己这一次输入决定，不是屏显旁路。
	screenText = aiutil.RedactSecrets(screenText)
	selection = aiutil.RedactSecrets(selection)
	summary = aiutil.RedactSecrets(summary)
	history = aiutil.RedactSecretsIn(history)

	// 选区是用户主动圈出的重点，单独成节且不参与屏显裁剪。
	if sel := strings.TrimSpace(selection); sel != "" {
		// 上限比屏显严格得多：既然是"圈出来的几行"，超过这个长度基本是误操作全选，
		// 喂进来的大量无关行反而会淹没真正被关注的那段报错。
		sel = aiutil.TrimRunes(sel, aiSelectionMaxRune, false) + "\n…"
		sections = append(sections, aiutil.Section{
			Title:  "用户选中的输出（这是提问所指的部分）",
			Body:   mdFence + "\n" + sel + "\n" + mdFence,
			Pinned: true,
		})
	}

	if screen := stripAnsi(screenText); strings.TrimSpace(screen) != "" {
		screen = aiutil.TrimRunes(screen, aiScreenMaxRune, true)
		sections = append(sections, aiutil.Section{
			Title: "终端当前屏显（用户正在看的画面）",
			Body:  mdFence + "\n" + screen + "\n" + mdFence,
			// 屏显保留尾部（最新画面），最多占一半预算：
			// 另一半留给历史与多轮连贯性，屏显吃满会让追问彻底断片。
			KeepTail: true,
			MaxShare: 0.5,
		})
	}

	// 历史摘要：更早的轮次已被压成一段精炼摘要（见 compressSshHistory）。
	// 不 Pinned——它只是上下文补充，预算极紧时让位于屏显/问题也无妨；
	// 用 MaxShare 把它限制在 35% 预算内，既延续上下文又不挤占当前画面与问题。
	if sum := strings.TrimSpace(summary); sum != "" {
		sections = append(sections, aiutil.Section{
			Title:    "历史对话摘要（更早的轮次已压缩，供延续上下文）",
			Body:     sum,
			MaxShare: 0.35,
		})
	}

	// 预算分配、历史打包、问题保底都在 aiutil.BuildPrompt 里（各域共用一份实现）。
	return aiutil.BuildPrompt(aiutil.Prompt{
		Max:             ai.AskMaxUserRune,
		Sections:        sections,
		History:         history,
		HistoryTitle:    "之前的对话",
		HistoryItemMax:  800,
		HistoryMaxTurns: aiHistoryMaxTurns,
		Task:            question,
		TaskTitle:       "本次问题",
	})
}

// stripAnsi 去掉 ANSI 转义序列。
//
// 前端理论上已经给出纯文本，这里仍做一遍清洗：xterm buffer 取出的内容在某些
// 终端下仍会带颜色标记（SGR），而 ESC 字符进到 JSON 里会让模型读到噪声，
// 也可能撑大请求体积。
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*(\x07|\x1b\\)|\x1b[()][A-B0-9]`)

func stripAnsi(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	s = ansiRe.ReplaceAllString(s, "")
	// 去掉退格与回车覆盖的残留：终端重绘留下的重复行会让模型误读结构。
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}
