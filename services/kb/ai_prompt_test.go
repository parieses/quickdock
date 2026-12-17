package kb

import (
	"fmt"
	"strings"
	"testing"

	aisvc "quickdock/services/ai"
)

// TestBuildKBPrompt_QuestionSurvivesBudget 守住「问题永远在末尾、永远不裁剪」：
// 5 块命中各 1200 字时原实现总长超过 AskMaxUserRune，AIAsk 从头截断会把问题砍掉。
func TestBuildKBPrompt_QuestionSurvivesBudget(t *testing.T) {
	hits := make([]SearchHit, 5)
	for i := range hits {
		hits[i] = SearchHit{
			SourceName: "手册",
			Page:       i + 1,
			Text:       strings.Repeat("资料", 900),
		}
	}
	q := "这个配置项默认值是多少"
	prompt, used := buildKBPrompt(q, hits)

	if len(used) != len(hits) {
		t.Fatalf("used 数量 = %d，期望 %d", len(used), len(hits))
	}
	if !strings.HasSuffix(strings.TrimSpace(prompt), q) {
		t.Errorf("问题被挤掉或截断，末尾不是 %q：…%s", q, prompt[len(prompt)-120:])
	}
	if n := len([]rune(prompt)); n > aisvc.AskMaxUserRune {
		t.Errorf("prompt 超预算: %d > %d", n, aisvc.AskMaxUserRune)
	}
	for i := 1; i <= len(hits); i++ {
		mark := fmt.Sprintf("[#%d]", i)
		if !strings.Contains(prompt, mark) {
			t.Errorf("缺少引用编号 %s（下标与 Citations 必须对齐）", mark)
		}
	}
}
