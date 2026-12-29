package ai

// 用户可见的「过程提示 / 报错」的统一出口。
//
// 为什么要结构化：后端不知道界面当前是中文还是英文，也不该知道。这里只给
// code + params，由前端按 locale 取 i18n 文案（zh-CN / en-US 两份字典）；
// message 仍然保留，只承担三件事——日志排障、不认识 code 的老前端兜底、
// 以及前端漏配键时的降级。此前十几条提示直接把中文写进 message，英文界面
// 里就会突然冒出一句中文。
//
// 边界：**给模型看的文案不在此列**。system 提示、工具结果里的拒绝理由、
// 收尾指令都保持中文——提示词本来就是中文写的，翻译过去只会让模型理解变差。
const (
	// 致命错误（走 event: error，前端画报错横幅）
	aiEvtKeyMissing   = "keyMissing"
	aiEvtEmptyMessage = "emptyMessage"
	aiEvtDBNotReady   = "dbNotReady"
	aiEvtConvGone     = "convGone"
	aiEvtConvBusy     = "convBusy"

	// 过程提示（走 event: notice，前端弹 toast）
	aiEvtWireTrimmed      = "wireTrimmed"
	aiEvtSkillNarrowed    = "skillNarrowed"
	aiEvtContextPressure  = "contextPressure"
	aiEvtUpstreamRetry    = "upstreamRetry"
	aiEvtModelFallback    = "modelFallback"
	aiEvtBudgetWrapUp     = "budgetWrapUp"
	aiEvtBudgetWrapUpSub  = "budgetWrapUpSub"
	aiEvtDeadlineWrapUp   = "deadlineWrapUp"
	aiEvtOverflowCompact  = "overflowCompacted"
	aiEvtReasoningOnly    = "reasoningOnly"
	aiEvtNoProgress       = "noProgress"
	aiEvtToolErrors       = "toolErrors"
	aiEvtRoundLimit       = "roundLimit"
	aiEvtAttachRejected   = "attachRejected"
	aiEvtAttachReading    = "attachReading"
	aiEvtMentionsRejected = "mentionsRejected"
)

// aiEvent 组装一条带 code 的事件负载。
//
// level 只对 notice 有意义（"warn" / "error" / 空）；error 事件不带 level，
// 前端按事件名区分。params 为空时不写这个键，前端就不必判空对象。
// fallback 是中文兜底文案：老前端会直接显示它，与改造前行为一致。
func aiEvent(level, code string, params map[string]any, fallback string) map[string]any {
	out := map[string]any{"code": code}
	if level != "" {
		out["level"] = level
	}
	if len(params) > 0 {
		out["params"] = params
	}
	if fallback != "" {
		out["message"] = fallback
	}
	return out
}
