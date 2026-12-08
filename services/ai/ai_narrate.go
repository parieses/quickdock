package ai

import (
	"context"
	"strings"
	"time"

	"quickdock/services"
)

// 一次性叙述：把一段已经算好的事实（周复盘的数字、早间简报的条目）交给模型写成一段话。
//
// 与「问答」的区别：没有会话、没有工具、没有历史，输入就是这段事实，输出就是一段文字。
// 因此直接走 callAIOnce，也不往 ai_messages 里写——写进去只会在对话列表里多出一条没有提问的会话。
//
// 为什么让调用方把事实排版好再传：数字的口径在服务端算，但「怎么念出来」是展示层的事
// （今天有 3 件事 / 昨晚 1 个站点异常），放在前端才能跟着语言与文案一起变。

const aiNarrateInputRune = 6000

const aiNarrateSystemZH = `你是一个个人效率工具的复盘助手。用户会给你一组客观统计数字，
请把它们写成一段自然、克制的中文叙述。

要求：
- 只依据给到的数字，不编造原因、不推测用户情绪、不提建议清单；
- 有值得说的地方才说，数字为 0 的项直接省略，不要逐项罗列；
- 用第二人称（你）或无人称，不要用「我们」；
- 一段话，80~160 字，不要标题、不要列表、不要 Markdown 标记；
- 数字与单位保持原样（分钟、元、次）。`

const aiNarrateSystemEN = `You are the review assistant of a personal productivity tool. The user gives you
a set of objective statistics; turn them into one natural, restrained English paragraph.

Rules:
- Use only the given numbers. Do not invent causes, guess feelings, or add advice lists.
- Mention what is worth mentioning; skip zeros instead of listing every field.
- One paragraph, 80-160 words, no heading, no list, no Markdown.
- Keep numbers and units as given.`

// AINarrate 生成一段复盘叙述。kind 只用于用量归集（weekly / daily），
// lang 决定输出语言（zh-CN / en-US），facts 是已经排版好的事实文本。
func (a *AIService) AINarrate(kind, lang, facts string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	facts = strings.TrimSpace(facts)
	if facts == "" {
		return services.FailMsg("没有可复盘的数据")
	}
	cfg, ok := a.askProfile()
	if !ok {
		return services.FailMsg("还没有配置 AI 模型")
	}
	// 叙述属于「输入短、输出短、失败不致命」，走廉价档。
	cfg = aiCheapProfile(cfg)

	system := aiNarrateSystemZH
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		system = aiNarrateSystemEN
	}

	// 输入上限：正常复盘只有十几行，这条只防调用方把整份日志拼进来。
	if r := []rune(facts); len(r) > aiNarrateInputRune {
		facts = string(r[:aiNarrateInputRune])
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	text, usage, err := a.callAIOnce(ctx, cfg, []map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": facts},
	})
	if err != nil {
		return services.Fail(err)
	}
	a.recordAIUsage("", usageKindNarrate, cfg, usage)
	text = strings.TrimSpace(text)
	if text == "" {
		return services.FailMsg("模型返回了空内容")
	}
	return services.Ok(text)
}
