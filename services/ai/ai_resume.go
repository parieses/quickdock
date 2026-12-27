package ai

// 任务状态与续跑（WP17）。
//
// 修的是两个同源问题：清单只走 SSE（刷新/中断即丢），而「继续」只是一条普通
// user 消息（模型从零重新规划，清单被重建）。
//
// 做法刻意保持最小：不引入 goal 状态机、不加轮次调度，只用会话上的三个字段
// （goal / plan / plan_status）回答一个问题——「这条对话上次做到哪了」。
// QuickDock 的对话是人盯着、一问一答的形态，不是无人值守长跑，
// 一个目标 + 一份清单覆盖绝大多数场景。

import (
	"encoding/json"
	"fmt"
	"strings"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/textutil"
	aitools "quickdock/services/ai/tools"
)

const (
	// 续跑提示里最多列几条未完成项、每条多长。
	// 上限存在的理由：清单可能有二十条，全塞进 system 会挤掉真正的工作内容。
	aiResumeMaxItems    = 8
	aiResumeItemRunes   = 60
	aiResumeGoalRunes   = 120
	aiResumeSegmentRune = 700
)

// aiGoalOf 把首条用户消息裁成一句「目标」。
//
// 换行折成空格而不是截断成首行：用户常常先写一句总述再换行列要求，
// 只取首行会把「帮我重构这几个文件」这类真正说明意图的部分丢掉。
func aiGoalOf(message string) string {
	s := strings.TrimSpace(strings.ReplaceAll(message, "\r\n", "\n"))
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	return textutil.TruncateRunes(s, aiResumeGoalRunes)
}

// planStatusOf 由清单内容推出状态：还有未完成项就是 running。
//
// 不给模型「手动标完成」的入口：它只要把最后一条改成 done，状态自然变 done。
// 多一个参数就多一种「说完成但没完成」的骗法。
func planStatusOf(items []aitools.PlanItem) string {
	for _, it := range items {
		if strings.TrimSpace(it.Text) == "" {
			continue
		}
		if strings.TrimSpace(it.Status) != "done" {
			return "running"
		}
	}
	return "done"
}

// saveConversationPlan 把清单落到会话上（失败只记 W：清单是旁路，
// 写不进去不该让正在跑的任务中断）。
func (a *AIService) saveConversationPlan(convID string, u aitools.PlanUpdate) {
	if a == nil || a.App == nil || a.App.DB == nil || strings.TrimSpace(convID) == "" {
		return
	}
	raw, err := json.Marshal(u)
	if err != nil {
		logger.W("[ai] 清单序列化失败 conv=%s: %v", convID, err)
		return
	}
	if err := a.App.DB.SetAIConversationPlan(convID, string(raw), planStatusOf(u.Items)); err != nil {
		logger.W("[ai] 清单落库失败 conv=%s: %v", convID, err)
	}
}

// settleConversationPlan 一轮结束后，把库里还挂着的 doing 收成 stopped，与前端
// settlePlanCard 对齐。
//
// 为什么必须做：模型常在最后一步直接给出答案、忘了再调一次 plan_update 把
// 「正在做」那条打勾。只靠前端收口的话，刷新后 hydratePlanOf 从库里读回 doing，
// 那张卡又转起来——用户看到的就是「回答完了，任务列表还在跑」。
// 收成 stopped 而不是 done：那一步没被确认完成，标成已完成是在骗人。
func (a *AIService) settleConversationPlan(convID string) {
	if a == nil || a.App == nil || a.App.DB == nil || strings.TrimSpace(convID) == "" {
		return
	}
	conv, err := a.App.DB.GetAIConversation(convID)
	if err != nil || conv == nil || strings.TrimSpace(conv.Plan) == "" {
		return
	}
	var u aitools.PlanUpdate
	if err := json.Unmarshal([]byte(conv.Plan), &u); err != nil {
		return // 坏数据不动，留给下一轮 plan_update 覆盖
	}
	changed := false
	for i := range u.Items {
		if strings.TrimSpace(u.Items[i].Status) == "doing" {
			u.Items[i].Status = "stopped"
			changed = true
		}
	}
	if changed {
		a.saveConversationPlan(convID, u)
	}
}

// pendingPlanCount 读会话当前清单里还没打勾的条目数（0 = 没有清单或已全部完成）。
//
// 只在收尾时调用（低频），直接读库比维护一份内存副本更可靠：清单由 plan_update
// 每轮写库，中途还可能因超窗重建上下文，内存副本很容易和库里不一致。
func (a *AIService) pendingPlanCount(convID string) int {
	if a == nil || a.App == nil || a.App.DB == nil || strings.TrimSpace(convID) == "" {
		return 0
	}
	conv, err := a.App.DB.GetAIConversation(convID)
	if err != nil || conv == nil || strings.TrimSpace(conv.Plan) == "" {
		return 0
	}
	var u aitools.PlanUpdate
	if err := json.Unmarshal([]byte(conv.Plan), &u); err != nil {
		return 0
	}
	n := 0
	for _, it := range u.Items {
		if strings.TrimSpace(it.Text) != "" && strings.TrimSpace(it.Status) != "done" {
			n++
		}
	}
	return n
}

// planWrapUpHint 给模型的收尾补一句清单交接说明；无未完成项时返回空串。
//
// 收尾提示原本只说「没做完的部分说明一声」，模型在清单做到一半被预算/轮次
// 拦下时往往只回一句「先到这里」，用户看不出哪几步没做、卡在哪。
func planWrapUpHint(pending int) string {
	if pending <= 0 {
		return ""
	}
	return fmt.Sprintf("任务清单还有 %d 项未完成，请在结论里明确写出：已完成哪些、剩下哪些、卡在哪一步。", pending)
}

// planWrapUpFallback 通知文案的中文兜底（前端有 code + params 的双语版本）。
func planWrapUpFallback(pending int) string {
	if pending <= 0 {
		return ""
	}
	return fmt.Sprintf("；清单还剩 %d 项未完成，发「继续」或点清单卡上的「接着做」接着做", pending)
}

// aiResumeMarkers 短指令前缀：只用来判断「这句是不是在说接着干」。
//
// 为什么要判：用户打「继续」两个字时，模型没有任何依据知道「继续什么」；
// 没有这段提示，它只会从零重新规划，于是上一份清单被顶掉（用户看到的就是
// 「任务列表被重建」）。
var aiResumeMarkers = []string{
	"继续", "接着", "往下", "接上", "continue", "go on", "keep going", "carry on", "resume",
}

// isResumeCommand 判断是否纯续跑指令（不是「继续改 auth 中间件」那种带新内容的话）。
//
// 长度上限是关键：带实质要求的句子必须按新诉求处理，否则「继续，但改用另一个方案」
// 会被当成「照旧做」，反而更糟。
func isResumeCommand(message string) bool {
	s := strings.ToLower(strings.TrimSpace(message))
	if s == "" {
		return false
	}
	s = strings.Trim(s, " \t\r\n。，,.!！?？~～…")
	// 6 个汉字 ≈ 一句话的「无内容」上限；英文按字节放宽到 16。
	if len([]rune(s)) > 16 {
		return false
	}
	for _, m := range aiResumeMarkers {
		if !strings.HasPrefix(s, m) {
			continue
		}
		// 前缀之后允许「吧/啊/做/干」这类语气与泛动词，不允许再挂具体名词短语。
		rest := strings.TrimSpace(strings.TrimPrefix(s, m))
		if rest == "" {
			return true
		}
		return len([]rune(rest)) <= 3
	}
	return false
}

// resumeHintFor 生成续跑/清单提示；没有可用清单时返回空串。
//
// 两种语气分开写，因为要模型做的事不同：
//   - 纯「继续」：别重新规划，先更新原清单；
//   - 有新内容但旧清单没做完：新旧可能无关，允许重建，但必须知道有旧清单在。
func resumeHintFor(conv *db.AIConversation, message string) string {
	if conv == nil || strings.TrimSpace(conv.Plan) == "" {
		return ""
	}
	if strings.TrimSpace(conv.PlanStatus) == "done" {
		// 上一份清单已经全打勾：这不是续跑，别拿它干扰新任务。
		return ""
	}
	var p aitools.PlanUpdate
	if err := json.Unmarshal([]byte(conv.Plan), &p); err != nil {
		// 坏数据（历史版本 / 手改过的库）：宁可不提示，也不要给模型一段乱码清单。
		return ""
	}

	var pending []string
	for _, it := range p.Items {
		text := strings.TrimSpace(it.Text)
		if text == "" || strings.TrimSpace(it.Status) == "done" {
			continue
		}
		pending = append(pending, textutil.TruncateRunes(text, aiResumeItemRunes))
		if len(pending) >= aiResumeMaxItems {
			break
		}
	}
	if len(pending) == 0 {
		return ""
	}

	var b strings.Builder
	if isResumeCommand(message) {
		b.WriteString("\n\n【续跑】用户这句话是在让你接着上一次做，不是新任务。\n")
		// 硬性约束必须前置：整段提示有 aiResumeSegmentRune 的硬上限，清单条目
		// 多时尾部会被 TruncateRunes 截掉。原先「不要另起新清单」写在末尾，恰好是
		// 超长时最先丢的那句——模型看不到就照旧重建，这正是续跑后清单变新的
		// 一个成因。前置后即使后半被截，约束仍一定留在模型能看到的地方。
		b.WriteString("硬性要求：用 plan_update 更新下面这份清单——" +
			"保留每条的文字与顺序，只改各条的 status（完成的标 done、接着做的标 doing）；" +
			"不要改写条目、不要增删、不要重新编号，更不要另起一份新清单。" +
			"只有确认用户换了目标时才允许重建。\n")
	} else {
		b.WriteString("\n\n【已有清单】这条对话的清单还没做完（见下）。\n")
	}
	if goal := strings.TrimSpace(conv.Goal); goal != "" {
		b.WriteString("上次的目标：")
		b.WriteString(textutil.TruncateRunes(goal, aiResumeGoalRunes))
		b.WriteString("\n")
	}
	b.WriteString("未完成项：\n")
	for i, t := range pending {
		b.WriteString("  ")
		b.WriteString(itoa(i + 1))
		b.WriteString(". ")
		b.WriteString(t)
		b.WriteString("\n")
	}
	if note := strings.TrimSpace(p.Note); note != "" {
		b.WriteString("上次的进展备注：")
		b.WriteString(textutil.TruncateRunes(note, aiResumeItemRunes))
		b.WriteString("\n")
	}
	if !isResumeCommand(message) {
		b.WriteString("若用户这次仍是同一件事，请更新这份清单而不是重建；若明显是另一件事，可以重建。")
	}
	return textutil.TruncateRunes(b.String(), aiResumeSegmentRune)
}
