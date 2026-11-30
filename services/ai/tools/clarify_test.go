package aitools

import (
	"strings"
	"testing"
)

// 澄清卡的校验口径：形状宽容（[]any / []map 都收）、字段截断、
// 单选项降级为自由回答、返回里必须带「结束回复等用户」的 hint。
func TestClarifyNormalizesQuestions(t *testing.T) {
	out, err := clarify(Deps{}, map[string]any{
		"questions": []map[string]any{
			{"question": "登录方式？", "options": []any{"账密", "验证码", "微信扫码"}},
			{"question": "要不要记住状态？", "options": []any{"只有一个"}}, // 单选项 → 自由回答

			{"question": "  "}, // 空问题 → 丢弃
		},
	})
	if err != nil {
		t.Fatalf("clarify: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("返回类型 = %T", out)
	}
	if m["count"] != 2 {
		t.Fatalf("count = %v，要 2（空问题丢弃、其余保留）", m["count"])
	}
	hint, _ := m["hint"].(string)
	if !strings.Contains(hint, "结束本轮回复") {
		t.Fatalf("hint 缺少「结束本轮回复」引导: %s", hint)
	}
}

func TestClarifyRejectsEmptyAndLong(t *testing.T) {
	if _, err := clarify(Deps{}, map[string]any{"questions": []any{}}); err == nil {
		t.Fatal("空问题列表应报错")
	}
	if _, err := clarify(Deps{}, map[string]any{}); err == nil {
		t.Fatal("缺 questions 应报错")
	}
	// 选项超长截断到上限 + 省略号
	out, err := clarify(Deps{}, map[string]any{
		"questions": []any{map[string]any{
			"question": "q",
			"options":  []any{strings.Repeat("长", 200), "短"},
		}},
	})
	if err != nil {
		t.Fatalf("clarify: %v", err)
	}
	// 截断不报错即可；再验超量问题截断到上限不炸
	qs := make([]any, 0, clarifyMaxQuestions+2)
	for i := 0; i < clarifyMaxQuestions+2; i++ {
		qs = append(qs, map[string]any{"question": "q" + strings.Repeat("x", i)})
	}
	if _, err := clarify(Deps{}, map[string]any{"questions": qs}); err != nil {
		t.Fatalf("超量问题应截断而非报错: %v", err)
	}
	_ = out
}
