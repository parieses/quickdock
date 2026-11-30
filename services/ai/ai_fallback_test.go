package ai

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// fallback 链的判定口径：什么错值得换模型、什么错不值得。
func TestAiFallbackEligible(t *testing.T) {
	// 可换：限流 / 网关抖动 / 服务器错误 / 参数不被接受 / 模型不存在 / 网络层失败
	for _, st := range []int{400, 404, 429, 500, 502, 503, 504, 0} {
		if !aiFallbackEligible(&aiUpstreamError{Status: st, Err: fmt.Errorf("HTTP %d", st)}) {
			t.Fatalf("status %d 应可 fallback", st)
		}
	}
	// 不可换：鉴权失败（换模型没用）
	for _, st := range []int{401, 403} {
		if aiFallbackEligible(&aiUpstreamError{Status: st, Err: fmt.Errorf("HTTP %d", st)}) {
			t.Fatalf("status %d 不应 fallback", st)
		}
	}
	// 不可换：用户取消
	if aiFallbackEligible(context.Canceled) {
		t.Fatal("用户取消不应 fallback")
	}
	if aiFallbackEligible(fmt.Errorf("wrapped: %w", context.Canceled)) {
		t.Fatal("包装过的取消也不应 fallback")
	}
	// 鉴权错误内部包着 context.DeadlineExceeded 这类边界——errors.As/Is 各走各的，
	// 取消判定必须在结构化判定之前兜住
	if aiFallbackEligible(nil) {
		t.Fatal("nil 错误不应 fallback")
	}
	_ = errors.Is
}

func TestFallbackModelsOf(t *testing.T) {
	cfg := AIProfile{
		Model: "gpt-a",
		Models: []AIModelEntry{
			{ID: "gpt-a"},
			{ID: "gpt-b"},
			{ID: "gpt-c"},
			{ID: "gpt-d"},
			{ID: "gpt-e"},
		},
	}
	got := fallbackModelsOf(cfg)
	// 排除当前模型 + 上限 3
	if len(got) != aiFallbackMax {
		t.Fatalf("备选 %d 个，要 %d", len(got), aiFallbackMax)
	}
	if got[0].ID != "gpt-b" || got[2].ID != "gpt-d" {
		t.Fatalf("备选顺序不对: %v", got)
	}
	// ModelID 指向中间某条时以它为当前
	cfg.ModelID = "gpt-c"
	got = fallbackModelsOf(cfg)
	for _, m := range got {
		if m.ID == "gpt-c" {
			t.Fatal("ModelID 指向的模型不该出现在备选里")
		}
	}
	// 单模型 / 无 Models：没有备选
	if fallbackModelsOf(AIProfile{Model: "gpt-a"}) != nil {
		t.Fatal("无 Models 应无备选")
	}
	if fallbackModelsOf(AIProfile{Model: "a", Models: []AIModelEntry{{ID: "a"}}}) != nil {
		t.Fatal("单模型应无备选")
	}
}

func TestWithModelEntry(t *testing.T) {
	cfg := AIProfile{Model: "a", ModelID: "a", Models: []AIModelEntry{{ID: "a"}, {ID: "b", ReasoningLevel: "high"}}}
	got := withModelEntry(cfg, cfg.Models[1])
	if got.Model != "b" || got.ModelID != "b" {
		t.Fatalf("切换后 Model/ModelID = %s/%s，要 b/b", got.Model, got.ModelID)
	}
	e, ok := activeModelEntry(got)
	if !ok || e.ID != "b" || e.ReasoningLevel != "high" {
		t.Fatalf("activeModelEntry 应解析到备选条目（含其档位声明）: %+v ok=%v", e, ok)
	}
	// 原档案不被污染
	if cfg.Model != "a" || cfg.ModelID != "a" {
		t.Fatal("withModelEntry 不得修改原档案")
	}
}
