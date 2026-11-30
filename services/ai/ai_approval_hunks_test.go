package ai

import (
	"reflect"
	"testing"
)

// 逐 hunk 审批的核心：hunks 摘要给前端勾选，SkipEdits 传回后从 args 里剔除。
// 剔除必须就地生效——Resolve 拿同一个 map 引用调 handler，工具看到的列表
// 就是剔除后的。
func TestApplySkipEdits(t *testing.T) {
	edits := []any{
		map[string]any{"path": "a.go", "old_string": "one"},
		map[string]any{"path": "b.go", "old_string": "two"},
		map[string]any{"path": "c.go", "old_string": "three"},
	}
	args := map[string]any{"edits": edits}

	// 全部勾掉：没有可执行的内容，返回 ok=false（按拒绝处理），args 不动
	if _, ok := applySkipEdits(args, []int{0, 1, 2}); ok {
		t.Fatal("全部剔除时应返回 ok=false")
	}
	if len(args["edits"].([]any)) != 3 {
		t.Fatal("全部剔除失败时 args 不应被改动")
	}

	// 剔除 0 和 2：剩 1 条（b.go）
	kept, ok := applySkipEdits(args, []int{0, 2})
	if !ok || kept != 1 {
		t.Fatalf("kept=%d ok=%v，要 1/true", kept, ok)
	}
	rest := args["edits"].([]any)
	if len(rest) != 1 {
		t.Fatalf("剔除后剩 %d 条，要 1", len(rest))
	}
	m := rest[0].(map[string]any)
	if m["path"] != "b.go" {
		t.Fatalf("留下的是 %v，要 b.go", m["path"])
	}
}

func TestApplySkipEditsIgnoresBadIndex(t *testing.T) {
	edits := []any{map[string]any{"path": "a.go", "old_string": "x"}}
	args := map[string]any{"edits": edits}
	// 越界 / 负数序号：忽略，不 panic
	kept, ok := applySkipEdits(args, []int{-1, 5})
	if !ok || kept != 1 {
		t.Fatalf("非法序号应被忽略，kept=%d ok=%v", kept, ok)
	}
}

func TestApplySkipEditsNoEdits(t *testing.T) {
	// 没有 edits 数组的工具（如 run_command）：不剔除也不放行失败——
	// skipEdits 对它们本来就没有意义，OK=false 让调用方走拒绝分支，
	// 但事实上前端对这类工具不会渲染勾选区，skipEdits 恒为空。
	if _, ok := applySkipEdits(map[string]any{"command": "ls"}, []int{0}); ok {
		t.Fatal("无 edits 数组应返回 ok=false")
	}
}

func TestApprovalHunksShape(t *testing.T) {
	args := map[string]any{"edits": []any{
		map[string]any{"path": "a.go", "old_string": "old one"},
		map[string]any{"path": "b.go", "old_string": "old two"},
	}}
	h := aiApprovalHunks(args)
	if len(h) != 2 {
		t.Fatalf("hunks=%d，要 2", len(h))
	}
	if h[0]["path"] != "a.go" || h[0]["brief"] != "old one" || h[0]["index"] != 0 {
		t.Fatalf("hunks[0] 形状不对: %v", h[0])
	}
	// 单处编辑不分块
	if aiApprovalHunks(map[string]any{"edits": args["edits"].([]any)[:1]}) != nil {
		t.Fatal("单处编辑不应分块")
	}
	if !reflect.DeepEqual(aiApprovalHunks(map[string]any{}), []map[string]any(nil)) &&
		aiApprovalHunks(map[string]any{}) != nil {
		t.Fatal("无 edits 应返回 nil")
	}
}
