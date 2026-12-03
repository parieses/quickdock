package plugin

import (
	"testing"
)

// 撤销闸门必须对所有带权限的方法生效——categoryOfMethod 漏一个就是 fail-open：
// 用户在界面上点了「撤销」，插件却还能从别的 API 拿到同类能力。
func TestCategoryOfMethodCoversAllPermissionedMethods(t *testing.T) {
	cases := map[string]string{
		"http.get":             PermNetwork,
		"http.post":            PermNetwork,
		"host.clipboard.read":  PermClipboard,
		"host.clipboard.write": PermClipboard,
		"host.dialog.open":     PermFilesystem,
		"host.dialog.save":     PermFilesystem,
		"host.fs.read":         PermFilesystem,
		"host.fs.write":        PermFilesystem,
		"host.fs.move":         PermFilesystem,
		"host.shell.open":      PermShell,
		"host.process.exec":    PermProcess,
		"host.process.kill":    PermProcessKill,
		"host.mcp.call":        PermMCP,
		"host.notify":          "", // 无需权限
		"db.set":               "",
		"host.ping":            "",
	}
	for method, want := range cases {
		if got := categoryOfMethod(method); got != want {
			t.Errorf("%s → %q，期望 %q", method, got, want)
		}
	}
}

// allPerms 给测试插件一份「全能力」清单，便于逐类撤销。
func allPerms() Permissions {
	return Permissions{
		Network:     NetworkPerm{All: true},
		Filesystem:  FilesystemPerm{Dialog: true, Read: []string{"*"}, Write: []string{"*"}},
		Clipboard:   true,
		Shell:       ShellPerm{All: true},
		Process:     ProcessPerm{All: true},
		ProcessKill: ProcessKillPerm{All: true},
		MCP:         MCPPerm{All: true},
	}
}

// 与 host.go checkPermission 的 switch 对照：新增带权限方法时若只改了
// checkPermission、忘了映射类别，这条测试会抓住（否则只会静默放行）。
func TestRevokeDeniesEveryPermissionedMethod(t *testing.T) {
	const pid = "test.revoke"
	m := newTestManager()
	addTestPlugin(m, pid, allPerms())

	for cat, method := range map[string]string{
		PermNetwork:     "http.get",
		PermClipboard:   "host.clipboard.read",
		PermFilesystem:  "host.fs.read",
		PermShell:       "host.shell.open",
		PermProcess:     "host.process.exec",
		PermProcessKill: "host.process.kill",
		PermMCP:         "host.mcp.call",
	} {
		if err := m.SetPermRevoked(pid, cat, true); err != nil {
			t.Fatalf("撤销 %s 失败: %v", cat, err)
		}
		if err := m.checkPermission(pid, method, nil); err == nil {
			t.Errorf("撤销 %s 后 %s 仍被放行", cat, method)
		}
		if err := m.SetPermRevoked(pid, cat, false); err != nil {
			t.Fatalf("恢复 %s 失败: %v", cat, err)
		}
	}
}

// 未声明的能力不能撤销（不能靠这个接口扩权）；非法类别也必须拒绝；
// 恢复未声明的能力是幂等 no-op（启动恢复可能遇到清单已改过的插件）。
func TestSetPermRevokedRejectsUndeclared(t *testing.T) {
	const pid = "test.no.perm"
	m := newTestManager()
	addTestPlugin(m, pid, Permissions{})

	if err := m.SetPermRevoked(pid, PermNetwork, true); err == nil {
		t.Fatal("未声明 network 却撤销成功")
	}
	if err := m.SetPermRevoked(pid, "bogus", true); err == nil {
		t.Fatal("非法类别却撤销成功")
	}
	if err := m.SetPermRevoked(pid, PermNetwork, false); err != nil {
		t.Fatalf("恢复未声明能力应幂等成功: %v", err)
	}
	if err := m.SetPermRevoked("no.such.plugin", PermNetwork, true); err == nil {
		t.Fatal("不存在的插件却撤销成功")
	}
}

// 启动恢复整表灌入后，撤销应立刻生效；非法类别在恢复路径上被静默丢弃，
// 不能让一份脏的持久化数据打开任意字符串通路。
func TestApplyRevokedPerms(t *testing.T) {
	const pid = "test.apply"
	m := newTestManager()
	addTestPlugin(m, pid, allPerms())

	m.ApplyRevokedPerms(map[string][]string{
		pid: {PermNetwork, "bogus"},
	})
	if err := m.checkPermission(pid, "http.get", nil); err == nil {
		t.Error("恢复撤销表后 http.get 仍被放行")
	}
	if err := m.checkPermission(pid, "host.clipboard.read", nil); err != nil {
		t.Errorf("未撤销的 clipboard 不应被拦: %v", err)
	}
	if got := m.RevokedPerms(pid); len(got) != 1 || got[0] != PermNetwork {
		t.Errorf("RevokedPerms = %v，期望仅 [%s]", got, PermNetwork)
	}
}
