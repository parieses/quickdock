package ai

import (
	"strings"

	"quickdock/internal/textutil"
)

// 全局设定的 DB 键：qd_ 前缀已在 internal/db/settings.go 的白名单里，
// 前端可直接 GetValue/SetValue，无需新增绑定接口。
const (
	globalPersonaKey = "qd_ai_persona"
	globalRulesKey   = "qd_ai_rules"
	globalStyleKey   = "qd_ai_style"

	// globalSectionCaps 各段独立预算，合计约 2900（与旧的全局上限 3000 同量级）。
	// system 开头这段对每一轮、每个入口都生效，预算给得比单次场景提示小得多，
	// 防止它把真正的任务上下文挤出去。
	//
	// 之前三段共享一个总池、整段拼完再从尾部截断——人物设定写得长一点，
	// 「常驻要求」「回复风格」连同标题一起被静默吞掉，而界面上三段都显示
	// 「保存成功」。逐段保底后，写得最长的那段只会挤掉自己的溢出部分，
	// 不会连累后面几段（实机反馈 2026-12-01）。
)

var globalSectionCaps = []int{
	1200, // 人物设定
	1000, // 常驻要求
	700,  // 回复风格
}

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
	for i, item := range []struct {
		key   string
		label string
	}{
		{globalPersonaKey, "【人物设定】"},
		{globalRulesKey, "【常驻要求】"},
		{globalStyleKey, "【回复风格】"},
	} {
		v := a.globalSetting(item.key)
		if v != "" {
			// 逐段裁剪（每段独立预算，见 globalSectionCaps）：超长只截自己，
			// 不挤掉后面的段。裁完的段落带省略号，用户能看出被截过。
			parts = append(parts, item.label+"\n"+textutil.TruncateRunes(v, globalSectionCaps[min(i, len(globalSectionCaps)-1)]))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n")
}

// globalSetting 读一个设定键；DB 未初始化或值只有空白时视为未配置。
func (a *AIService) globalSetting(key string) string {
	v, err := a.App.DB.GetValue(key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}
