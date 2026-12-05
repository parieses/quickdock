package plugin

import (
	"encoding/json"
	"os"
	"testing"
)

func TestShellPermAllowsTarget(t *testing.T) {
	cases := []struct {
		name   string
		perm   ShellPerm
		target string
		want   bool
	}{
		{"全放行", ShellPerm{All: true}, "https://anything", true},
		{"未授权", ShellPerm{}, "https://github.com", false},
		{"精确 URL 命中", ShellPerm{Targets: []string{"https://github.com"}}, "https://github.com", true},
		{"前缀命中子页", ShellPerm{Targets: []string{"https://github.com"}}, "https://github.com/parieses", true},
		{"其它域名拒绝", ShellPerm{Targets: []string{"https://github.com"}}, "https://evil.com", false},
		{"文件前缀命中", ShellPerm{Targets: []string{"file:///C:/Users/me"}}, "file:///C:/Users/me/docs/a.txt", true},
		{"文件越界拒绝", ShellPerm{Targets: []string{"file:///C:/Users/me"}}, "file:///C:/Windows", false},
		{"子域命中", ShellPerm{Targets: []string{"https://example.com"}}, "https://api.example.com/x", true},
		{"点号后缀伪装拒绝", ShellPerm{Targets: []string{"https://github.com"}}, "https://github.com.evil.com", false},
		{"域名前缀伪装拒绝", ShellPerm{Targets: []string{"https://github.com"}}, "https://evilgithub.com", false},
		{"scheme 不一致拒绝", ShellPerm{Targets: []string{"https://github.com"}}, "http://github.com/x", false},
		{"URL 路径子页命中", ShellPerm{Targets: []string{"https://example.com/docs"}}, "https://example.com/docs/a", true},
		{"URL 路径边界拒绝", ShellPerm{Targets: []string{"https://example.com/docs"}}, "https://example.com/docshack", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.perm.AllowsTarget(c.target); got != c.want {
				t.Errorf("AllowsTarget(%q) = %v, want %v", c.target, got, c.want)
			}
		})
	}
}

// 本地路径按目录边界比对：相邻目录名共享前缀不能算命中。
func TestShellPermLocalPathBoundary(t *testing.T) {
	base := t.TempDir()
	allowed := base + string(os.PathSeparator) + "work"
	sibling := base + string(os.PathSeparator) + "work2"
	p := ShellPerm{Targets: []string{allowed}}
	if !p.AllowsTarget(allowed + string(os.PathSeparator) + "a.txt") {
		t.Fatal("允许目录内的文件应放行")
	}
	if p.AllowsTarget(sibling + string(os.PathSeparator) + "a.txt") {
		t.Fatal("相邻目录不应被前缀命中")
	}
}

func TestShellPermUnmarshal(t *testing.T) {
	var p Permissions
	if err := json.Unmarshal([]byte(`{"shell":true}`), &p); err != nil {
		t.Fatal(err)
	}
	if !p.Shell.All {
		t.Error("shell:true 应解析为 All=true")
	}
	if err := json.Unmarshal([]byte(`{"shell":["https://github.com","file:///C:/Users/me"]}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.Shell.All || len(p.Shell.Targets) != 2 {
		t.Errorf("数组未正确解析: %+v", p.Shell)
	}
	if err := json.Unmarshal([]byte(`{"shell":123}`), &p); err == nil {
		t.Error("shell:123 应报错")
	}
}
