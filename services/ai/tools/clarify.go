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
)

// ClarifyQuestion 一道澄清题。Options 为空 = 自由回答（只给输入框）。
type ClarifyQuestion struct {
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
}

func registerClarify(d Deps) {
	r := registrar{d: d, domain: mcpsrv.CategoryCode}
	str := mcpsrv.Str

	r.add(clarify, mcpsrv.LevelRead, "clarify",
		"向用户提出澄清问题（界面上会渲染成带选项的确认卡，用户点选或补充后回答）。"+
			"任务存在多种合理解释、选错就要返工时调用：一次列出 2~4 个关键问题，每个问题给 2~4 个互斥选项。"+
			"凡是需要用户给方向、做选择，一律调本工具出卡，不要在正文里列 1234 让用户挑；"+
			"哪怕你计划先做只读的侦察步骤，方向卡也要先发——选择是后续一切步骤的前提。"+
			"你有倾向的方案：在你认为最合适的那个选项末尾加「（推荐）」（每题最多标一个），用户据此快速决策。"+
			"调用后立即结束本轮回复等待用户回答——不要再调用任何工具，也不要自行假设答案继续执行",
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
						"options": map[string]any{
							"type":        "array",
							"description": "候选方向，2~4 个互斥选项；省略表示自由回答。最推荐的选项末尾加「（推荐）」，每题最多一个",
							"items":       str("选项文字，越短越好"),
						},
					},
					"required": []string{"question"},
				},
			},
		},
		withAlwaysOn())
}

// clarify 校验并归一化问题列表。前端从 args 渲染卡片，这里返回的只是给模型的
// 确认回执——内容重点在 hint：结束回复，等答案。
func clarify(_ Deps, args map[string]any) (any, error) {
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
		if n := len([]rune(q)); n > clarifyQuestionMax {
			q = string([]rune(q)[:clarifyQuestionMax]) + "…"
		}
		cq := ClarifyQuestion{Question: q}
		if opts, ok := m["options"].([]any); ok {
			for _, o := range opts {
				s := strings.TrimSpace(fmt.Sprint(o))
				if s == "" {
					continue
				}
				if n := len([]rune(s)); n > clarifyOptionMax {
					s = string([]rune(s)[:clarifyOptionMax]) + "…"
				}
				cq.Options = append(cq.Options, s)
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

	intro := strings.TrimSpace(mcpsrv.Arg(args, "intro"))
	if n := len([]rune(intro)); n > clarifyIntroMax {
		intro = string([]rune(intro)[:clarifyIntroMax]) + "…"
	}

	return map[string]any{
		"ok":      true,
		"count":   len(questions),
		"message": fmt.Sprintf("已向用户提出 %d 个澄清问题，等待回答", len(questions)),
		"hint":    "问题已展示给用户。立即结束本轮回复，不要再调用任何工具；收到用户的回答后再继续。不要自行假设方向",
	}, nil
}
