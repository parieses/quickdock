package db

import "testing"

// 回归：条目的 open tool 解析不能回落到 is_default=1 的全局默认工具。
// 用户把「QuickDock 编辑器」设为默认后，tool_id 为空的应用条目（exe）曾被
// 静默改成用编辑器打开，而不是跟随系统运行。
func TestResolveItemToolIgnoresGlobalDefault(t *testing.T) {
	d := openTestDB(t)
	// 宿主启动时调 EnsureDefaultTools 补齐内置工具，测试里同样先补齐
	if err := d.EnsureDefaultTools(); err != nil {
		t.Fatalf("EnsureDefaultTools: %v", err)
	}

	tools, err := d.ListTools()
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var editor, sentinel OpenTool
	for _, tl := range tools {
		switch tl.Name {
		case "QuickDock 编辑器":
			editor = tl
		case "系统默认":
			sentinel = tl
		}
	}
	if editor.ID == "" || sentinel.ID == "" {
		t.Fatalf("内置工具缺失: editor=%q sentinel=%q", editor.ID, sentinel.ID)
	}

	// 把编辑器设为全局默认
	if err := d.UpdateTool(editor.ID, editor.Name, editor.Type, editor.Path, editor.Args, 1); err != nil {
		t.Fatalf("UpdateTool: %v", err)
	}

	// 空 tool_id：仍是系统默认（零值 OpenTool → openWithSystemDefault）
	if got := d.resolveItemTool(""); got.ID != "" || got.Path != "" {
		t.Errorf("empty tool_id 应解析为零值系统默认，得到 %+v", got)
	}
	// 指向已删除工具：同样回落系统默认
	if got := d.resolveItemTool("missing-tool-id"); got.ID != "" || got.Path != "" {
		t.Errorf("不存在的 tool_id 应解析为零值系统默认，得到 %+v", got)
	}
	// 显式选中内置编辑器：按该工具打开
	if got := d.resolveItemTool(editor.ID); got.ID != editor.ID || got.Path != "qd://editor" {
		t.Errorf("editor tool_id 应解析为编辑器工具，得到 %+v", got)
	}
	// 哨兵「系统默认」工具：Path 为空，execOpen 同样按系统默认处理
	if got := d.resolveItemTool(sentinel.ID); got.ID != sentinel.ID || got.Path != "" {
		t.Errorf("sentinel tool_id 应解析为 Path 为空的系统默认工具，得到 %+v", got)
	}
}
