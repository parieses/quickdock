package aitools

import (
	"context"
	"testing"
)

func TestPlanDAGFields(t *testing.T) {
	var got PlanUpdate
	ctx := WithPlanHook(context.Background(), func(u PlanUpdate) { got = u })
	args := map[string]any{
		"items": []any{
			map[string]any{"text": "搭建骨架", "status": "done", "id": "a", "stage": float64(1)},
			map[string]any{"text": "写接口", "status": "todo", "id": "b", "stage": float64(2), "dependsOn": []any{"a"}},
			map[string]any{"text": "写前端", "status": "todo", "id": "c", "stage": float64(2), "dependsOn": []any{"a", "missing"}},
		},
	}
	if _, err := updatePlan(ctx, Deps{}, args); err != nil {
		t.Fatalf("updatePlan: %v", err)
	}
	if len(got.Items) != 3 {
		t.Fatalf("期望 3 条，得到 %d", len(got.Items))
	}
	if got.Items[0].ID != "a" || got.Items[0].Stage != 1 {
		t.Fatalf("第 1 条字段不对: %+v", got.Items[0])
	}
	if got.Items[1].Stage != 2 || len(got.Items[1].DependsOn) != 1 || got.Items[1].DependsOn[0] != "a" {
		t.Fatalf("第 2 条依赖不对: %+v", got.Items[1])
	}
	// 不存在的 id 应被剔除，但不能丢掉这一条。
	if len(got.Items[2].DependsOn) != 1 || got.Items[2].DependsOn[0] != "a" {
		t.Fatalf("第 3 条应只保留有效依赖: %+v", got.Items[2])
	}
}

func TestPlanDAGSelfDepRejected(t *testing.T) {
	var got PlanUpdate
	ctx := WithPlanHook(context.Background(), func(u PlanUpdate) { got = u })
	args := map[string]any{
		"items": []any{
			map[string]any{"text": "自循环", "status": "todo", "id": "x", "dependsOn": []any{"x"}},
		},
	}
	if _, err := updatePlan(ctx, Deps{}, args); err != nil {
		t.Fatalf("updatePlan: %v", err)
	}
	if len(got.Items[0].DependsOn) != 0 {
		t.Fatalf("自依赖应被剔除: %+v", got.Items[0])
	}
}

func TestNormalizeDAGHelpers(t *testing.T) {
	if got := normalizePlanID("../bad:id"); got != "badid" {
		t.Fatalf("normalizePlanID = %q", got)
	}
	if got := normalizePlanStage(float64(150)); got != 0 {
		t.Fatalf("超范围 stage 应归 0，得到 %d", got)
	}
	if got := normalizePlanStage("3"); got != 3 {
		t.Fatalf("字符串 stage 应解析，得到 %d", got)
	}
}
