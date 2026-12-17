package editor

import (
	"strings"
	"unicode/utf8"

	"quickdock/services"
)

// aiCompleteContextRunes 喂给模型的上下文长度。太少（几百 rune）模型看不到
// 所在函数的缩进与命名习惯；太多拖慢首字。4000 rune ≈ 一个中等函数体 + 头部。
const aiCompleteContextRunes = 4000

// aiCompleteSuffixRunes 光标后面的内容只用来让模型「别把已有的接出来」，
// 一屏足够，没必要给半屏。
const aiCompleteSuffixRunes = 1200

// clipRunes 按 rune 数截断（diff 里的中文注释/字符串很常见，按 byte 截会把
// 多字节字符拦腰斩断，模型看到乱码反而学着输出乱码）。
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	c := 0
	for i := range s {
		if c == n {
			return s[:i]
		}
		c++
	}
	return s
}

const aiCompleteSystemPrompt = `你是代码编辑器里的行内补全引擎。用户的输入停在光标处，你会拿到光标前后的代码。
只输出从光标处开始「接续」的内容：最多一个语义完整的块（几行到几十行），不解释、不重复光标前已有的代码、不要 Markdown 代码围栏、不要复述后文。若光标处没有合理的接续（比如行刚结束且下一行已有内容），输出空。`

// EditorAiComplete AI 内联补全（窄版）：光标处手动触发的一次性续写建议。
//
// 与 AI 页的对话/工具循环完全两条路：不走 agent、不落盘、不做审批——返回的
// 文本只在前端作为 ghost text 预览，Tab 才真正插进文档（然后走正常保存链路）。
// 触发时机由用户掌握（Ctrl+\ 或菜单），不做自动逐键补全：那需要 FIM 端点，
// 多数 provider 不支持，而且后台无声流量与「免打扰的编辑器」相性很差。
func (s *EditorService) EditorAiComplete(path, prefix, suffix, lang string) *services.ApiResult {
	if s.App == nil || s.App.AskAIFn == nil {
		return fail(CodeAIUnavailable, "AI 能力不可用：先在设置里配置一个 AI 档案")
	}
	if s.App.AIAvailableFn != nil {
		if ok, reason, _, _ := s.App.AIAvailableFn(); !ok {
			return fail(CodeAIUnavailable, "AI 不可用："+reason)
		}
	}
	if strings.TrimSpace(prefix) == "" && strings.TrimSpace(suffix) == "" {
		return fail(CodeInvalidInput, "光标前后没有内容，无从续写")
	}
	lang = strings.TrimSpace(lang)
	if lang == "" {
		// 文件名兜底：取最后一段点后缀，猜不出就空着，不阻塞
		if i := strings.LastIndexByte(path, '.'); i >= 0 {
			lang = path[i+1:]
		}
	}

	user := strings.Builder{}
	if lang != "" {
		user.WriteString("语言/文件类型：" + lang + "\n")
	}
	user.WriteString("【光标前】\n" + clipRunes(prefix, aiCompleteContextRunes) + "\n")
	user.WriteString("【光标】↑ 光标在这里，从这里开始续写\n")
	if strings.TrimSpace(suffix) != "" {
		user.WriteString("【光标后】（不要重复这些内容）\n" + clipRunes(suffix, aiCompleteSuffixRunes) + "\n")
	}

	// 30s：补全要的是「跟着手感」，比提交信息（60s）更要紧，宁可超时报错让用户重试
	text, _, err := s.App.AskAIFn(aiCompleteSystemPrompt, user.String(), 30, aiCompleteContextRunes+aiCompleteSuffixRunes+1024)
	if err != nil {
		return failAI(err)
	}
	out := strings.TrimSpace(text)
	// 模型偶尔包一层围栏或复制光标前最后一行——去掉围栏；重复行去不掉就算了，
	// ghost 只是预览，用户 Tab 前看得见内容是什么。
	out = strings.TrimPrefix(out, "```"+lang+"\n")
	out = strings.TrimSuffix(out, "```")
	if strings.TrimSpace(out) == "" {
		return fail(CodeAIFailed, "AI 没有给出续写建议")
	}
	return services.Ok(map[string]any{"text": out})
}
