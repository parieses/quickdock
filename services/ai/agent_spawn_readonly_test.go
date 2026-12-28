package ai

import (
	"strings"
	"testing"
)

// 只读角色接动手类任务要在派活前打回：子 agent 的空工具面上跑 48 轮也写不出东西，
// 父 agent 最后只拿到一句「没有产出任何内容」，最可能的反应是原样再派一遍。
func TestReadonlyRoleNeedsWrite(t *testing.T) {
	cases := []struct {
		name string
		role string
		task string
		want bool
	}{
		{"打包", "explore", "把 dist 目录打包成 release.zip 放到项目根目录", true},
		{"改代码", "explore", "帮我改一下 main.go 里的日志格式", true},
		{"新增文件", "review", "新建文件 docs/notes.md，写入这次审阅的结论", true},
		{"跑命令", "auditor", "帮我跑一下 go test ./... 看看有没有挂", true},

		{"排查打包失败", "explore", "排查打包成 zip 时为什么会漏文件，给出原因", false},
		{"找出要改的地方", "explore", "找出需要修改的地方，不要修改任何文件", false},
		{"只读声明", "explore", "分析这个模块的实现并给出结论，只读，不要执行任何命令", false},
		{"讨论改法", "review", "看看能不能改成流式写入，说明取舍即可", false},
		{"纯审阅", "review", "审阅这次改动并指出需要修复的地方", false},

		{"写角色不受限", "code", "把 dist 目录打包成 release.zip", false},
		{"writer 不受限", "writer", "帮我写一个 README", false},
		{"未知角色", "no-such-role", "帮我打包", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cue, got := readonlyRoleNeedsWrite(c.role, c.task)
			if got != c.want {
				t.Fatalf("role=%s task=%q 期望 %v，实际 %v（cue=%q）", c.role, c.task, c.want, got, cue)
			}
			if got && cue == "" {
				t.Fatal("判为写意图时必须给出命中的短语，错误文案要用它")
			}
		})
	}
}

// 诊断必须能区分「工具面不够」「撞预算」「光调工具没落笔」：这三种该采取的动作
// 完全不同，只回一句「没有产出」等于把问题原样退回给父 agent。
func TestEmptyAgentNote(t *testing.T) {
	cases := []struct {
		name string
		res  AgentRunResult
		want []string
	}{
		{
			name: "工具未开放",
			res: AgentRunResult{
				Rounds: 6, ToolCount: 9,
				LastTool: "file_write", LastToolErr: "工具 file_write 本次未开放：当前能力档未开放",
			},
			want: []string{"6 轮", "9 次工具", "file_write", "角色选窄"},
		},
		{
			name: "撞预算",
			res: AgentRunResult{
				Rounds: 48, ToolCount: 60, BudgetClosed: true, LastTool: "file_read",
			},
			want: []string{"48 轮", "预算"},
		},
		{
			name: "最后一次成功",
			res: AgentRunResult{
				Rounds: 3, ToolCount: 4, LastTool: "file_read",
			},
			want: []string{"file_read 是成功的", "只思考"},
		},
		{
			name: "一次工具都没调",
			res:  AgentRunResult{Rounds: 1},
			want: []string{"一次工具都没调"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := emptyAgentNote(c.res, 12345)
			if !strings.Contains(got, "12345 token") {
				t.Fatalf("诊断里应带上用量：%s", got)
			}
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Fatalf("诊断里缺 %q：%s", w, got)
				}
			}
		})
	}
}

func TestToolUnavailableNote(t *testing.T) {
	if !toolUnavailableNote("工具 file_write 本次未开放：当前能力档未开放") {
		t.Fatal("「未开放」应判为工具不可用")
	}
	if toolUnavailableNote("permission denied: C:/x") {
		t.Fatal("普通的执行错误不该被判成工具不可用")
	}
}

// 子 agent 模型档案按 ID 或名称解析，ID 优先。
func TestMatchAIProfile(t *testing.T) {
	profiles := []AIProfile{
		{ID: "p1", Name: "Strata（本地）", Model: "strata"},
		{ID: "p2", Name: "Cheap", Model: "hy4-flash"},
	}
	cases := []struct {
		want string
		id   string
		ok   bool
	}{
		{"p2", "p2", true},
		{" P2 ", "p2", true},
		{"cheap", "p2", true},
		{"Strata（本地）", "p1", true},
		{"no-such", "", false},
	}
	for _, c := range cases {
		p, ok := matchAIProfile(profiles, c.want)
		if ok != c.ok || (ok && p.ID != c.id) {
			t.Errorf("matchAIProfile(%q) = (%q,%v)，期望 (%q,%v)", c.want, p.ID, ok, c.id, c.ok)
		}
	}
	if got := aiProfileNames(profiles); !strings.Contains(got, "Cheap(p2)") {
		t.Fatalf("错误提示应列出可用档案：%s", got)
	}
}
