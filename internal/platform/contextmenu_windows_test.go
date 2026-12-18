//go:build windows

package platform

import (
	"strings"
	"testing"
)

// 右键菜单命令行：exe 与占位符都要带引号；文件用 %1、文件夹空白处用 %V。
// 注意 Go 格式串里写 %%1 是为了输出单个 %，注册表里落地的是 "%1"。
func TestContextMenuCommands(t *testing.T) {
	exe := `C:\Program Files\QuickDock\quickdock.exe`
	fileCmd := contextMenuFileCmd(exe)
	if fileCmd != `"`+exe+`" "%1"` {
		t.Fatalf("文件右键命令行不对: %q", fileCmd)
	}
	if strings.Contains(fileCmd, "%%1") {
		t.Fatalf("注册表命令行不应残留双百分号: %q", fileCmd)
	}
	dirCmd := contextMenuDirCmd(exe)
	if dirCmd != `"`+exe+`" "%V"` {
		t.Fatalf("目录背景命令行不对: %q", dirCmd)
	}
}

func TestContextMenuCmdMatchesExeExactly(t *testing.T) {
	exe := `C:\Program Files\QuickDock\quickdock.exe`
	if !contextMenuCmdMatchesExe(contextMenuFileCmd(exe), exe) {
		t.Fatal("同路径（大小写不同也算）应判为匹配")
	}
	if !contextMenuCmdMatchesExe(contextMenuFileCmd(strings.ToUpper(exe)), exe) {
		t.Fatal("Windows 路径比较应忽略大小写")
	}
	// 目录名互为前缀：旧实现用 Contains 会把 QuickDock2 误判成 QuickDock。
	other := `C:\Program Files\QuickDock2\quickdock.exe`
	if contextMenuCmdMatchesExe(contextMenuFileCmd(other), exe) {
		t.Fatal("exe 路径互为前缀时不应误判为匹配")
	}
	if contextMenuCmdMatchesExe(`"`+exe+`" "%1" extra`, `C:\Program Files\QuickDock\quickdock.ex`) {
		t.Fatal("前缀截断的路径不应匹配")
	}
}

func TestContextMenuExeFromCmd(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{`"C:\Apps\QuickDock\quickdock.exe" "%1"`, `C:\Apps\QuickDock\quickdock.exe`},
		{`"C:\Apps\QuickDock\quickdock.exe" "%V"`, `C:\Apps\QuickDock\quickdock.exe`},
		{`C:\Apps\QuickDock\quickdock.exe %1`, `C:\Apps\QuickDock\quickdock.exe`},
		{`"" "%1"`, ``},
		{`   `, ``},
	}
	for _, c := range cases {
		if got := contextMenuExeFromCmd(c.cmd); got != c.want {
			t.Errorf("contextMenuExeFromCmd(%q) = %q, want %q", c.cmd, got, c.want)
		}
	}
}
