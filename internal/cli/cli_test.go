package cli

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseTranslatesCommands(t *testing.T) {
	absPath := filepath.Join(t.TempDir(), "note file.txt")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"open with id", []string{"open", "todo", "t-1"}, "quickdock://open/todo?id=t-1"},
		{"open without id", []string{"open", "notes"}, "quickdock://open/notes"},
		{"editor", []string{"editor", absPath}, "quickdock://editor/open?" + url.Values{"path": {absPath}}.Encode()},
		{
			"new todo",
			[]string{"new", "todo", "--title", "写总结", "--due", "2026-12-31", "--note", "备注"},
			"quickdock://new/todo?" + url.Values{
				"title": {"写总结"}, "due": {"2026-12-31"}, "note": {"备注"},
			}.Encode(),
		},
		{
			"new note",
			[]string{"new", "note", "--title=读笔记"},
			"quickdock://new/note?" + url.Values{"title": {"读笔记"}}.Encode(),
		},
		{
			"ai",
			[]string{"ai", "解释这段代码"},
			"quickdock://ai/ask?" + url.Values{"q": {"解释这段代码"}}.Encode(),
		},
		{
			"ai with ask subcommand",
			[]string{"ai", "ask", "hi"},
			"quickdock://ai/ask?q=hi",
		},
		{
			"script run",
			[]string{"script", "run", "sync-1", "--args", `["--days","7"]`},
			"quickdock://script/run/sync-1?" + url.Values{"args": {`["--days","7"]`}}.Encode(),
		},
		{"script run without args", []string{"script", "run", "sync-1"}, "quickdock://script/run/sync-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse(tc.args); got != tc.want {
				t.Fatalf("Parse(%v) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseEditorResolvesAgainstWorkingDir(t *testing.T) {
	wd := t.TempDir()
	got := ParseInDir([]string{"editor", "sub/demo.txt"}, wd)
	want := "quickdock://editor/open?" + url.Values{
		"path": {filepath.Join(wd, "sub", "demo.txt")},
	}.Encode()
	if got != want {
		t.Fatalf("ParseInDir = %q, want %q", got, want)
	}
}

func TestParseRejectsInvalidInput(t *testing.T) {
	absDir := t.TempDir()
	traversal := absDir + string(filepath.Separator) + ".." + string(filepath.Separator) + "secret.txt"
	cases := [][]string{
		nil,
		{"unknown"},
		{"open"},
		{"open", "todo/../x"},
		{"editor"},
		{"editor", traversal},
		{"new", "todo"},
		{"new", "todo", "--title", "x", "--unknown", "1"},
		{"new", "todo", "--title"},
		{"new", "note", "--title", "  "},
		{"ai"},
		{"ai", "   "},
		{"script", "run"},
		{"script", "run", "a/b"},
		{"script", "run", "sync-1", "--args"},
	}
	for _, args := range cases {
		if got := Parse(args); got != "" {
			t.Errorf("Parse(%v) = %q, want empty", args, got)
		}
	}
	if !strings.Contains(traversal, "..") {
		t.Fatal("test setup: traversal path should contain ..")
	}
}

// 资源管理器右键菜单以绝对路径作为唯一参数调用本程序：没有子命令也要
// 翻译成编辑器打开深链；相对路径/选项形态不认。
func TestParseBareAbsolutePath(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "demo.txt")
	got := Parse([]string{abs})
	want := "quickdock://editor/open?" + url.Values{"path": {abs}}.Encode()
	if got != want {
		t.Fatalf("Parse([%q]) = %q, want %q", abs, got, want)
	}
	if got := Parse([]string{"relative/demo.txt"}); got != "" {
		t.Fatalf("相对路径不应被当成裸路径打开，got %q", got)
	}
	if got := Parse([]string{"-flag"}); got != "" {
		t.Fatalf("选项形态不应被当成路径打开，got %q", got)
	}
}
