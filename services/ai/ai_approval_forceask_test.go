package ai

// A2: 越界读取的 forceAsk（mustAsk）不能被「省一次弹窗」的快通道短路。
//
// 探针手法：用已取消的 ctx。若 await 在顶部被 fullAccess / 计划 / 会话记住 /
// 沉淀规则任一快通道短路，会直接 return true；若真正往下走到弹卡阶段，会先
// 撞 ctx.Err() 检查而返回 false。于是「返回 false」就等价于「这次真的要问人」。

import (
	"context"
	"testing"

	mcpsrv "quickdock/internal/mcp"
)

func newShortcutGate() *approvalGate {
	return &approvalGate{
		pending:   map[string]*pendingApproval{},
		granted:   map[string]bool{},
		planFiles: map[string]bool{},
		planCmds:  map[string]bool{},
	}
}

// 四条快通道逐条验证：forceAsk 下都不放行。
func TestForceAskOverridesShortcuts(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name string
		gate *approvalGate
	}{
		{
			name: "fullAccess",
			gate: func() *approvalGate {
				g := newShortcutGate()
				g.fullAccess = true
				return g
			}(),
		},
		{
			name: "sessionGrant",
			gate: func() *approvalGate {
				g := newShortcutGate()
				g.granted["file_read"] = true // 本会话已记住 file_read
				return g
			}(),
		},
		{
			name: "planApproved",
			gate: func() *approvalGate {
				g := newShortcutGate()
				g.planFiles["/outside/secret.txt"] = true // 计划里批准过这个路径
				return g
			}(),
		},
		{
			name: "persistedGrant",
			gate: func() *approvalGate {
				g := newShortcutGate()
				g.grants = []aiApprovalGrant{{
					Tool: "file_read", Kind: grantKindPath, Value: "/outside", Scope: grantScopeGlobal,
				}}
				return g
			}(),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			allow, _ := c.gate.await(cancelled, "call-1", "file_read", mcpsrv.LevelRead,
				map[string]any{"path": "/outside/secret.txt"}, true, "越界读取")
			if allow {
				t.Fatal("forceAsk 时不应被快通道短路放行")
			}
		})
	}
}

// 对照：没有 forceAsk 时，完全访问照旧省掉确认（这条本来就是它的语义）。
func TestNoForceAskFullAccessStillBypasses(t *testing.T) {
	g := newShortcutGate()
	g.fullAccess = true
	allow, _ := g.await(context.Background(), "call-1", "file_read", mcpsrv.LevelRead,
		map[string]any{"path": "a.txt"}, false, "")
	if !allow {
		t.Fatal("完全访问档下普通调用应直接放行")
	}
}

// 显式 deny 优先于 forceAsk：用户禁用的工具不因越界读取而重新开放。
func TestForceAskDoesNotOverrideDeny(t *testing.T) {
	g := newShortcutGate()
	g.rules = map[string]approvalMode{"file_read": approvalDeny}
	allow, note := g.await(context.Background(), "call-1", "file_read", mcpsrv.LevelRead,
		map[string]any{"path": "/outside"}, true, "越界读取")
	if allow {
		t.Fatal("设为 deny 的工具即使用 forceAsk 也应拒绝")
	}
	if note == "" {
		t.Error("拒绝要带原因给模型，否则它会原地重试")
	}
}
