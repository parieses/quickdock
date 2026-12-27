package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quickdock/internal/mcp"
)

// TestMCPRequireTokenDefault 区分「新装库」「历史配置缺字段」「显式关闭」「损坏配置」：
// 新装库默认开启令牌校验，已配好的老客户端不因升级被突然拒绝。
func TestMCPRequireTokenDefault(t *testing.T) {
	// 新装库：ConfigPath 首次落盘应写入 requireToken=true。
	fresh := &MCPRuntime{baseDir: t.TempDir()}
	if !mcpRequireToken(fresh.loadConfig()) {
		t.Fatal("新装库默认应要求令牌")
	}
	_ = fresh.ConfigPath("")
	raw, err := os.ReadFile(fresh.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"requireToken": true`) {
		t.Fatalf("首次落盘配置应显式写入 requireToken=true: %s", raw)
	}
	state := fresh.TokenState()
	if !state.RequireToken || state.Token == "" {
		t.Fatalf("首次访问应开启校验并生成令牌: %+v", state)
	}
	if !mcpRequireToken(fresh.loadConfig()) {
		t.Fatal("校验开关应已落盘")
	}

	// 历史配置缺 requireToken 字段：按 false 兼容老客户端。
	legacy := &MCPRuntime{baseDir: t.TempDir()}
	if err := os.WriteFile(legacy.configPath(), []byte(`{"port": 12345, "maxLevel": 2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if mcpRequireToken(legacy.loadConfig()) || legacy.TokenState().RequireToken {
		t.Fatal("历史配置缺字段应保持不校验（兼容老客户端）")
	}

	// 用户明确关闭过：保持 false，不被默认值覆盖。
	off := &MCPRuntime{baseDir: t.TempDir()}
	if err := os.WriteFile(off.configPath(), []byte(`{"requireToken": false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if mcpRequireToken(off.loadConfig()) {
		t.Fatal("显式关闭应被尊重")
	}

	// 配置损坏：回退安全默认（开启），而不是悄悄放行。
	broken := &MCPRuntime{baseDir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(broken.baseDir, "config.json"), []byte(`{bad`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !mcpRequireToken(broken.loadConfig()) {
		t.Fatal("损坏配置应回退到安全默认（开启校验）")
	}
}

// TestMCPRequireTokenToggle 面板开关与令牌轮换后配置语义保持一致。
func TestMCPRequireTokenToggle(t *testing.T) {
	defer mcp.Default.SetAuth("", false)
	rt := &MCPRuntime{baseDir: t.TempDir()}
	if st := rt.SetRequireToken(false); st.RequireToken || st.Token == "" {
		t.Fatalf("关闭校验应生成令牌并返回 false: %+v", st)
	}
	if mcpRequireToken(rt.loadConfig()) {
		t.Fatal("关闭状态应已落盘")
	}
	if st := rt.RotateToken(); st.RequireToken || st.Token == "" {
		t.Fatalf("轮换令牌不应改变校验开关: %+v", st)
	}
	if st := rt.SetRequireToken(true); !st.RequireToken {
		t.Fatalf("重新开启校验失败: %+v", st)
	}
}
