package mcp

import (
	"strings"
	"testing"

	mcpsrv "quickdock/internal/mcp"
)

func TestBatchHealthCheckRegistered(t *testing.T) {
	registerAllTools()
	sf := mcpsrv.Resolve(mcpsrv.ToolScope{
		Caller: mcpsrv.CallerAI,
		Policy: mcpsrv.NewPolicy(mcpsrv.LevelRead, nil), // 只读档也必须能批量核对
		Scene:  mcpsrv.SceneReadOnly,
	})
	if !sf.Has("batch_health_check") {
		t.Fatal("只读档缺少 batch_health_check：检查注册行、等级与所属域")
	}
}

func TestBatchHealthCheckPartialFailure(t *testing.T) {
	s := &MCPService{}
	mon := batchMonitorIssues(s)
	if _, ok := mon["error"]; !ok {
		t.Fatalf("监控未初始化时应返回 error，得到 %v", mon)
	}
	env := batchEnvIssues(s)
	if _, ok := env["error"]; !ok {
		t.Fatalf("环境未初始化时应返回 error，得到 %v", env)
	}
}

func TestParseBatchDomains(t *testing.T) {
	cases := []struct {
		raw  any
		want string
		err  bool
	}{
		{nil, "env,monitor", false},
		{"monitor", "monitor", false},
		{[]any{"env", "monitor", "env"}, "env,monitor", false},
		{"monitor, env", "env,monitor", false},
		{"unknown", "", true},
		{123, "", true},
	}
	for _, c := range cases {
		got, err := parseBatchDomains(c.raw)
		if (err != nil) != c.err {
			t.Errorf("parseBatchDomains(%v) err=%v wantErr=%v", c.raw, err, c.err)
			continue
		}
		if err == nil {
			if s := strings.Join(batchDomainList(got), ","); s != c.want {
				t.Errorf("parseBatchDomains(%v) = %q，期望 %q", c.raw, s, c.want)
			}
		}
	}
	if got := batchDomainSet([]string{"monitor", "bad"}); !got["monitor"] || got["env"] {
		t.Fatalf("模板含未知域时应只保留合法域，得到 %v", got)
	}
}
