package ai

import "strings"

// 全局设定的 DB 键：qd_ 前缀已在 internal/db/settings.go 的白名单里，
// 前端可直接 GetValue/SetValue，无需新增绑定接口。
const (
	globalPersonaKey = "qd_ai_persona"
	globalRulesKey   = "qd_ai_rules"
	globalStyleKey   = "qd_ai_style"

	// globalInstructionCap 三段合计上限。system 开头这段对每一轮、每个入口都生效，
	// 截断预算给得比单次场景提示小得多，防止它把真正的任务上下文挤出去。
	globalInstructionCap = 3000
)

// globalInstructionBlock 拼「人物设定 / 常驻要求 / 回复风格」成一段，注入所有 AI 入口
// 的 system 最前面。三项都没配置时返回空串，零开销、不改变任何现有提示词。
//
// 为什么不塞进档案的 SystemPrompt：那是按档案存的，新建档案就丢；而用户要的是
// 「每次对话和任务默认生效」，跟着应用走、不跟着模型配置走。
func (a *AIService) globalInstructionBlock() string {
	if a == nil || a.App == nil || a.App.DB == nil {
		return ""
	}
	var parts []string
	for _, item := range []struct {
		key   string
		label string
	}{
		{globalPersonaKey, "【人物设定】"},
		{globalRulesKey, "【常驻要求】"},
		{globalStyleKey, "【回复风格】"},
	} {
		v := a.globalSetting(item.key)
		if v != "" {
			parts = append(parts, item.label+"\n"+v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	joined := strings.Join(parts, "\n\n")
	// clipRunes 会额外补一个省略号，先留一位，保证整段（含省略号）不超预算。
	return clipRunes(joined, globalInstructionCap-1)
}

// globalSetting 读一个设定键；DB 未初始化或值只有空白时视为未配置。
func (a *AIService) globalSetting(key string) string {
	v, err := a.App.DB.GetValue(key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}
