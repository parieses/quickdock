package ai

import (
	"reflect"
	"testing"
)

func TestValidateDAGStages(t *testing.T) {
	nodes := []dagNodeSpec{
		{ID: "n1", Role: "explore", Task: "调研 A", Stage: 0},
		{ID: "n2", Role: "review", Task: "调研 B", Stage: 0},
		{ID: "n3", Role: "writer", Task: "汇总", Stage: 1, DependsOn: []string{"n1", "n2"}},
	}
	stages, err := validateDAG(nodes)
	if err != nil {
		t.Fatalf("合法 DAG 被拒: %v", err)
	}
	if len(stages) != 2 || len(stages[0]) != 2 || len(stages[1]) != 1 {
		t.Fatalf("阶段分组错误: %+v", stages)
	}
}

func TestValidateDAGRejectsBadGraph(t *testing.T) {
	cases := []struct {
		name  string
		nodes []dagNodeSpec
	}{
		{"空图", nil},
		{"重复 id", []dagNodeSpec{
			{ID: "n1", Role: "explore", Task: "a", Stage: 0},
			{ID: "n1", Role: "review", Task: "b", Stage: 1},
		}},
		{"未知角色", []dagNodeSpec{{ID: "n1", Role: "nope", Task: "a", Stage: 0}}},
		{"依赖不存在", []dagNodeSpec{{ID: "n1", Role: "explore", Task: "a", Stage: 1, DependsOn: []string{"ghost"}}}},
		{"自依赖", []dagNodeSpec{{ID: "n1", Role: "explore", Task: "a", Stage: 0, DependsOn: []string{"n1"}}}},
		{"同层依赖", []dagNodeSpec{
			{ID: "n1", Role: "explore", Task: "a", Stage: 0},
			{ID: "n2", Role: "review", Task: "b", Stage: 0, DependsOn: []string{"n1"}},
		}},
		{"反向依赖（环）", []dagNodeSpec{
			{ID: "n1", Role: "explore", Task: "a", Stage: 1, DependsOn: []string{"n2"}},
			{ID: "n2", Role: "review", Task: "b", Stage: 0, DependsOn: []string{"n1"}},
		}},
		{"stage 不连续", []dagNodeSpec{
			{ID: "n1", Role: "explore", Task: "a", Stage: 0},
			{ID: "n2", Role: "review", Task: "b", Stage: 2},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateDAG(tc.nodes); err == nil {
				t.Fatal("应当被拒绝")
			}
		})
	}
}

func TestDAGCascadeCancel(t *testing.T) {
	nodes := []dagNodeSpec{
		{ID: "n1", Role: "explore", Task: "a", Stage: 0},
		{ID: "n2", Role: "review", Task: "b", Stage: 0},
		{ID: "n3", Role: "writer", Task: "c", Stage: 1, DependsOn: []string{"n1"}},
		{ID: "n4", Role: "writer", Task: "d", Stage: 2, DependsOn: []string{"n3"}},
		{ID: "n5", Role: "writer", Task: "e", Stage: 1, DependsOn: []string{"n2"}},
	}
	got := dagCascadeCancel(nodes, map[string]bool{"n1": true})
	want := map[string]bool{"n3": true, "n4": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("级联取消错误: got %+v want %+v", got, want)
	}
}
