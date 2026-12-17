package editor

import (
	"strings"
	"unicode/utf8"

	"quickdock/services"
)

// aiEditMaxRunes 整份文件喂给模型的长度上限。行内补全只要一个函数，这里是
// 整个文件：6 万 rune ≈ 一个 2000 行的源码文件。再大模型的输出稳定性会塌
// （省略中间、复述不全），写回去就是截断事故——不如直接拒绝。
const aiEditMaxRunes = 60000

const aiEditSystemPrompt = `你是代码编辑器里的文件修改引擎。用户会给你一个文件的完整内容和修改要求。
只输出修改后的完整文件内容：不要解释、不要 Markdown 代码围栏、不要文件名标题、不要省略任何未改动的部分。
保持原文的缩进风格、字符串引号习惯与既有代码组织方式；无法满足或要求与文件无关时输出空。`

// stripWholeFence 只剥「整个输出被一圈围栏包住」的情况：模型常给整份文件套
// ```lang 围栏，但 markdown 源文件正文里合法的围栏不能动——所以只认开头一行
// 是围栏、结尾一行也是围栏的组合，中间的围栏原样保留。
func stripWholeFence(out string) string {
	s := strings.TrimSpace(out)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	i := strings.IndexByte(s, '\n')
	if i <= 0 {
		return s
	}
	body := strings.TrimRight(s[i+1:], " \t\n")
	if !strings.HasSuffix(body, "```") {
		return s
	}
	return strings.TrimRight(body[:len(body)-3], "\n")
}

// EditorAiEditFile AI 修文件（窄版）：对单个文件描述需求，AI 返回整份改后的
// 文件，直接落盘，然后由前端打开逐 hunk 视图让用户留/撤每一块。
//
// 为什么落盘而不是返回给前端「确认后再写」：逐 hunk 的撤销机制（aiDiffApply）
// 的基线就是「AI 写完时的磁盘正文」，主窗口 AI 卡片写文件走的正是这套——
// 编辑器窗口复用同一条链，用户看到的工作流完全一致：AI 改完 → 弹逐 hunk →
// 不满意的块点撤销 → 应用。落盘复用 saveText：原子写、冲突校验、本地历史
// 快照全部继承，撤销还有本地历史兜底。
func (s *EditorService) EditorAiEditFile(path, instruction string) *services.ApiResult {
	if s.App == nil || s.App.AskAIFn == nil {
		return fail(CodeAIUnavailable, "AI 能力不可用：先在设置里配置一个 AI 档案")
	}
	if s.App.AIAvailableFn != nil {
		if ok, reason, _, _ := s.App.AIAvailableFn(); !ok {
			return fail(CodeAIUnavailable, "AI 不可用："+reason)
		}
	}
	if strings.TrimSpace(instruction) == "" {
		return fail(CodeInvalidInput, "修改要求是空的，无从改起")
	}
	f, err := s.readText(path)
	if err != nil {
		return failErr(err)
	}
	if n := utf8.RuneCountInString(f.Content); n > aiEditMaxRunes {
		return fail(CodeInvalidInput, "文件太大（超过 6 万字符），AI 修改暂不支持，请拆分后修改")
	}
	lang := f.Path[strings.LastIndexByte(f.Path, '.')+1:]

	user := strings.Builder{}
	user.WriteString("文件：" + f.Path + "\n")
	if lang != "" && len(lang) <= 12 {
		user.WriteString("语言/文件类型：" + lang + "\n")
	}
	user.WriteString("【修改要求】\n" + strings.TrimSpace(instruction) + "\n")
	user.WriteString("【文件内容】\n" + f.Content)

	// 120s：整份文件的重写比补全慢得多，但也不能无限等——超时报错让用户重试
	// 整文件改写需要把完整文件内容送到模型（上限 aiEditMaxRunes），显式声明预算；
	// 不能再依赖默认 4000 字上限，否则大文件会被拒绝或截断。
	text, _, err := s.App.AskAIFn(aiEditSystemPrompt, user.String(), 120, aiEditMaxRunes+4096)
	if err != nil {
		return failAI(err)
	}
	out := stripWholeFence(text)
	if strings.TrimSpace(out) == "" {
		return fail(CodeAIFailed, "AI 没有给出修改后的内容")
	}
	if out == f.Content {
		return fail(CodeAIFailed, "AI 没有做出任何修改")
	}
	// baseDigest 用刚读到的那份：读与写之间磁盘若被别人动过，saveText 的
	// 冲突校验会挡住，不会盖掉第三方的修改
	if _, err := s.saveText(f.Path, out, f.Digest, f.Encoding, f.EOL); err != nil {
		return failErr(err)
	}
	return services.Ok(map[string]any{"content": out})
}
