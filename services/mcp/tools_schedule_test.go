package mcp

import (
	"testing"

	"quickdock/internal/db"
	mcpsrv "quickdock/internal/mcp"
)

// schedule_update 的增量语义与全动作白名单回归。
func TestApplyScheduleFieldsIncremental(t *testing.T) {
	cur := db.ScheduledTask{
		ID:           "t-1",
		Name:         "巡检",
		Action:       "ai",
		Target:       "查一下 CPU",
		ScheduleKind: "interval",
		IntervalSec:  3600,
		Enabled:      true,
		AIMode:       "agent",
		WorkingDir:   `D:\work`,
	}
	want := cur
	want.Enabled = false
	want.IntervalSec = 1800

	if err := applyScheduleFields(map[string]any{"enabled": false, "intervalSec": 1800}, &cur); err != nil {
		t.Fatal(err)
	}
	if cur != want {
		t.Errorf("只改了 enabled/intervalSec，其余字段必须保留：\n got=%+v\nwant=%+v", cur, want)
	}
}

func TestApplyScheduleFieldsActions(t *testing.T) {
	for _, a := range []string{"app", "dir", "url", "command", "http", "ai"} {
		task := db.ScheduledTask{}
		if err := applyScheduleFields(map[string]any{"action": a, "target": "x"}, &task); err != nil {
			t.Errorf("action=%s 应被支持，报错：%v", a, err)
			continue
		}
		if task.Action != a || task.Target != "x" {
			t.Errorf("action=%s 落地不对：%+v", a, task)
		}
	}
	if err := applyScheduleFields(map[string]any{"action": "todo"}, &db.ScheduledTask{}); err == nil {
		t.Error("todo 是内部动作，不应通过 MCP 写入")
	}
	// prompt 与 target 同时传时以 target 为准。
	task := db.ScheduledTask{}
	if err := applyScheduleFields(map[string]any{"prompt": "a", "target": "b"}, &task); err != nil {
		t.Fatal(err)
	}
	if task.Target != "b" {
		t.Errorf("target 应优先于 prompt，实际 %q", task.Target)
	}
}

func TestScheduleWriteToolsGuarded(t *testing.T) {
	registerAllTools()
	for _, name := range []string{"schedule_create", "schedule_update"} {
		if !mcpsrv.RequiresToken(name) {
			t.Errorf("%s 必须强制要求访问令牌", name)
		}
		tl, ok := mcpsrv.ToolByName(name)
		if !ok {
			t.Errorf("%s 未注册", name)
			continue
		}
		if tl.Level != mcpsrv.LevelWrite {
			t.Errorf("%s 等级应为 LevelWrite，实际 %d", name, tl.Level)
		}
		if tl.GrantKey == nil {
			t.Errorf("%s 必须声明细粒度授权，不能按工具名记忆", name)
		}
	}
	tl, _ := mcpsrv.ToolByName("schedule_update")
	if key, ok := tl.GrantKey(map[string]any{"taskId": "t-1", "name": "巡检"}); !ok || key != "schedule_update:t-1:巡检" {
		t.Errorf("schedule_update 授权键应按任务 ID + 名称：%q, %v", key, ok)
	}
}
