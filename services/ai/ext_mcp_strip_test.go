package ai

// A4: 转发给外部 MCP server 前必须剥掉宿主注入的下划线内部键。
// 这些键（_cwd / _scope / _allow）不在任何工具 schema 里，是宿主单方面注入的；
// _activeForm 虽已补进内置 AI 工具 schema，但同样是宿主内部键，也不能转发给外部 MCP。
// 原样转发等于把工作目录、临时放行目录泄露给第三方进程。

import (
	"reflect"
	"testing"
)

func TestStripHostArgsForExternal(t *testing.T) {
	args := map[string]any{
		"query":                 "hello",
		"count":                 3,
		"_cwd":                  `C:\secret\project`,
		"_scope":                `C:\secret`,
		"_allow":                []string{`/etc`},
		"_activeForm":           "call-xyz",
		"_approval_edited_from": "old",
	}
	got := stripHostArgsForExternal(args)
	want := map[string]any{"query": "hello", "count": 3}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("剥离结果 = %#v，期望 %#v", got, want)
	}
}

func TestStripHostArgsDoesNotMutateOriginal(t *testing.T) {
	// 审批审计、去重键、日志都要看原始 args，剥离只能发生在新 map 上。
	args := map[string]any{"path": "a.txt", "_cwd": "/x"}
	_ = stripHostArgsForExternal(args)
	if _, ok := args["_cwd"]; !ok {
		t.Error("剥离不能改动调用方传入的 args")
	}
}

func TestStripHostArgsEmpty(t *testing.T) {
	if got := stripHostArgsForExternal(nil); len(got) != 0 {
		t.Errorf("nil 输入应得到空 map，实际 %#v", got)
	}
}
