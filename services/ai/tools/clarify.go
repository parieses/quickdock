package aitools

// 澄清确认卡：让「方向不确定」从瞎猜变成用户点一下就能回答的问题。
//
// 模型拿到模糊需求时通常硬着头皮选一条路做下去，做错就是整轮返工。clarify
// 给它另一条出路：把关键分叉列成 2~4 个问题（每个带互斥选项），前端渲染成
// 一张带选项 chip 与补充输入框的卡片，用户点选或打字回答后，答案作为新的
// user 消息发回对话，模型按确认的方向继续。
//
// 为什么不需要 SSE hook（与 plan_update 不同）：清单是「随进度变化的状态」，
// 必须实时推给前端；澄清卡的**全部渲染数据都在工具调用的 args 里**，而 SSE
// 的 tool 事件本来就带 args——前端拦下 name=clarify 的调用画专属卡即可，
// 落库后 args 存在 tool_calls 里，刷新/重启后卡片照样渲染。
//
// 为什么校验后只返回「已展示给用户」：提问的意义就是停下来等，工具结果里的
// hint 明确要求模型立即结束本轮回复，不要自己假设答案继续执行。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	mcpsrv "quickdock/internal/mcp"
)

const (
	// clarifyMaxQuestions 一次最多几问。再多就不是「关键分叉」而是需求问卷了。
	clarifyMaxQuestions = 4
	// clarifyMaxOptions 每题最多几个选项。超过 4 个点选就没有「互斥方向」的意义。
	clarifyMaxOptions = 4
	// 各字段长度上限：卡片是给人扫一眼的，不是需求文档。
	clarifyIntroMax    = 300
	clarifyQuestionMax = 200
	clarifyOptionMax   = 80
	// clarifyOptionDescMax 选项后面那行灰色说明。写长了会把行撑成两段，
	// 选项列表就不再是「一眼扫过去」的形状。
	clarifyOptionDescMax = 120
)

// ClarifyOption 一个候选方向。Description 是一行灰色补充说明（选填），
// 用来解释「选它意味着什么」——只有 label 时，选项之间的差别常常要靠猜。
type ClarifyOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// ClarifyQuestion 一道澄清题。Options 为空 = 自由回答（只给输入框）；
// Multi 为真 = 该题选项可多选（默认单选，选项互斥）。
type ClarifyQuestion struct {
	Question string          `json:"question"`
	Multi    bool            `json:"multi,omitempty"`
	Options  []ClarifyOption `json:"options,omitempty"`
}

// ClarifyAsker 把「问用户、等他回答」这件事交给宿主实现。
//
// 工具自己既不能发 SSE、也不该知道前端怎么画卡，更不该在这里起 goroutine 等
// 一个没人能唤醒的 channel。宿主（services/ai）的 clarifyGate 实现这个接口，
// 通过 ctx 注入；子 agent 没有交互通道，ctx 里取不到 asker，按「只出提示」处理。
type ClarifyAsker interface {
	// Ask 挂起等用户回答。
	//
	// status 取值：answered / skipped / timeout / stopped。
	// answer 只在 answered 时有内容，已拼成模型能直接读的自然语言。
	Ask(ctx context.Context, intro string, questions []ClarifyQuestion) (answer, status string)
}

type clarifyAskerKey struct{}

// WithClarifyAsker 给本次执行挂上澄清通道。
func WithClarifyAsker(ctx context.Context, a ClarifyAsker) context.Context {
	return context.WithValue(ctx, clarifyAskerKey{}, a)
}

func clarifyAskerFrom(ctx context.Context) ClarifyAsker {
	a, _ := ctx.Value(clarifyAskerKey{}).(ClarifyAsker)
	return a
}

func registerClarify(d Deps) {
	r := registrar{d: d, domain: mcpsrv.CategoryCode}
	str := mcpsrv.Str

	r.addCtx(clarify, mcpsrv.LevelRead, "clarify",
		"向用户提出澄清问题（界面上会渲染成带勾选项的确认卡，用户点选或补充后回答）。"+
			"任务存在多种合理解释、选错就要返工时调用：一次列出 2~4 个关键问题，每个问题给 2~4 个选项，"+
			"选项之间尽量互斥；确实要让用户同时选多个时才把该题的 multi 设为 true。"+
			"每个选项可以带一行 description 说明选它的后果，用户在卡上能直接看到差别。"+
			"凡是需要用户给方向、做选择，一律调本工具出卡，不要在正文里列 1234 让用户挑；"+
			"哪怕你计划先做只读的侦察步骤，方向卡也要先发——选择是后续一切步骤的前提。"+
			"你有倾向的方案：在你认为最合适的那个选项末尾加「（推荐）」（每题最多标一个），用户据此快速决策。"+
			"调用后这一轮会挂起等用户作答，用户的答案会作为本次工具结果返回给你，你按答案继续执行即可；"+
			"不要自己假设答案往下做，也不要问完再重新问一遍同样的事",
		[]string{"questions"},
		map[string]any{
			"intro": str("可选。一句话说明为什么要确认，显示在卡片顶部"),
			"questions": map[string]any{
				"type":        "array",
				"description": "要确认的问题列表，2~4 个关键分叉",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"question": str("问题本身，一句话说完"),
						"multi": map[string]any{
							"type":        "boolean",
							"description": "该题是否允许多选，默认 false（单选，选项互斥）",
						},
						"options": map[string]any{
							"type": "array",
							"description": "候选方向，2~4 个；省略表示自由回答。每项写 {label, description}，" +
								"description 是跟在 label 后面的灰色说明，用来解释选它的后果；只有一个短标签时才用纯字符串。" +
								"最推荐的选项在 label 末尾加「（推荐）」，每题最多一个",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"label":       str("选项文字，越短越好"),
									"description": str("一行补充说明（可选）"),
								},
								"required": []string{"label"},
							},
						},
					},
					"required": []string{"question"},
				},
			},
		},
		withAlwaysOn())
}

// clarify 校验并归一化问题列表，然后把「问用户」交给宿主的澄清通道。
//
// 有通道（顶层对话）时这里会挂起，直到用户点提交 / 跳过 / 超时——答案作为
// 本次工具结果回到模型，同一轮继续跑。没有通道（子 agent、单测）时只返回
// 一份提示，让模型自己收尾。
func clarify(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	raw, ok := args["questions"]
	if !ok {
		return nil, errors.New("questions 不能为空")
	}
	// 两种形状都收，理由同 updatePlan：内置 AI 解码成 []any，
	// Go 直调（测试/未来宿主）可能是 []map[string]any。
	var list []any
	switch v := raw.(type) {
	case []any:
		list = v
	case []map[string]any:
		list = make([]any, 0, len(v))
		for _, m := range v {
			list = append(list, m)
		}
	default:
		return nil, errors.New("questions 必须是数组")
	}
	if len(list) == 0 {
		return nil, errors.New("至少要有一个问题")
	}
	if len(list) > clarifyMaxQuestions {
		list = list[:clarifyMaxQuestions]
	}

	questions := make([]ClarifyQuestion, 0, len(list))
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		q := strings.TrimSpace(fmt.Sprint(m["question"]))
		if q == "" {
			continue
		}
		q = truncRunes(q, clarifyQuestionMax)
		cq := ClarifyQuestion{Question: q}
		if b, ok := m["multi"].(bool); ok {
			cq.Multi = b
		}
		if opts, ok := m["options"].([]any); ok {
			for _, o := range opts {
				opt, ok := normalizeClarifyOption(o)
				if !ok {
					continue
				}
				opt.Label = truncRunes(opt.Label, clarifyOptionMax)
				opt.Description = truncRunes(opt.Description, clarifyOptionDescMax)
				cq.Options = append(cq.Options, opt)
				if len(cq.Options) >= clarifyMaxOptions {
					break
				}
			}
			// 只剩一个「选项」没有选择的意义，降级成自由回答
			if len(cq.Options) < 2 {
				cq.Options = nil
			}
		}
		questions = append(questions, cq)
	}
	if len(questions) == 0 {
		return nil, errors.New("没有有效的问题")
	}

	// intro 一并归一化后回执给模型：前端渲染读的是 args 原文，这里保持回执
	// 与卡片上显示的文案一致，也顺带守住长度上限。
	intro := truncRunes(strings.TrimSpace(mcpsrv.Arg(args, "intro")), clarifyIntroMax)

	asker := clarifyAskerFrom(ctx)
	if asker == nil {
		// 没有交互通道（子 agent / 单测）：只把问题交给模型，等它自己收尾。
		return map[string]any{
			"ok":      true,
			"count":   len(questions),
			"intro":   intro,
			"message": fmt.Sprintf("已向用户提出 %d 个澄清问题，等待回答", len(questions)),
			"hint":    "问题已展示给用户。立即结束本轮回复，不要再调用任何工具；收到用户的回答后再继续。不要自行假设方向",
		}, nil
	}

	answer, status := asker.Ask(ctx, intro, questions)
	switch status {
	case "answered":
		return map[string]any{
			"ok":       true,
			"answered": true,
			"answer":   answer,
			"hint": "用户已回答。按这个答案继续完成当前任务，不要重复提问，" +
				"也不要再让用户确认同一件事",
		}, nil
	case "skipped":
		return map[string]any{
			"ok":       true,
			"answered": false,
			"status":   "skipped",
			"hint": "用户跳过了这次澄清。按你认为最合理的方向继续，" +
				"并在回答里说明你选的方向；不要再出卡问同一件事",
		}, nil
	case "timeout":
		return map[string]any{
			"ok":       true,
			"answered": false,
			"status":   "timeout",
			"hint": "用户没有回答（等待超时）。不要假设答案；无法安全推进时，" +
				"直接说明卡在哪个选择上，等用户回来再继续",
		}, nil
	default:
		return nil, errors.New("已停止：用户中止了这一轮任务，等待澄清时被中断")
	}
}

// truncRunes 按字符（不是字节）截断，避免把中文切成半个字。
func truncRunes(s string, max int) string {
	if n := len([]rune(s)); n > max {
		return string([]rune(s)[:max]) + "…"
	}
	return s
}

// normalizeClarifyOption 收两种形状：纯字符串（短标签的旧写法）与
// {label, description} 对象（带说明行的写法）。缺 label 的项直接丢掉。
func normalizeClarifyOption(v any) (ClarifyOption, bool) {
	var opt ClarifyOption
	switch t := v.(type) {
	case string:
		opt.Label = strings.TrimSpace(t)
	case map[string]any:
		opt.Label = strings.TrimSpace(fmt.Sprint(t["label"]))
		if d, ok := t["description"].(string); ok {
			opt.Description = strings.TrimSpace(d)
		}
	default:
		opt.Label = strings.TrimSpace(fmt.Sprint(v))
	}
	// 字段缺失时 fmt.Sprint(nil) 会得到 "<nil>"，不能当成选项文字。
	if opt.Label == "" || opt.Label == "<nil>" {
		return opt, false
	}
	return opt, true
}
