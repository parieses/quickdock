package aitools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quickdock/internal/db"
)

// TestPhaseCommandsAllPhases 六个阶段都能从 HooksInfo 里取到自己的命令列表，
// 未知阶段返回 nil（而不是把 afterEdit 兜底回去——那是「打错档位悄悄跑错钩子」）。
func TestPhaseCommandsAllPhases(t *testing.T) {
	info := HooksInfo{
		AfterEdit:     []string{"a"},
		BeforeCommand: []string{"b"},
		SessionStart:  []string{"s"},
		BeforeTool:    []string{"bt"},
		AfterTool:     []string{"at"},
		Stop:          []string{"x"},
	}
	cases := map[string]string{
		"afterEdit":     "a",
		"beforeCommand": "b",
		"sessionStart":  "s",
		"beforeTool":    "bt",
		"afterTool":     "at",
		"stop":          "x",
	}
	for phase, want := range cases {
		got := phaseCommands(info, phase)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("phase=%s got=%v want=[%s]", phase, got, want)
		}
	}
	if got := phaseCommands(info, "unknown"); got != nil {
		t.Fatalf("未知阶段应返回 nil，got=%v", got)
	}
}

// TestSaveHooksRoundtripAllPhases SaveHooks 写出的文件六个键都能读回来，
// nil 列表落盘成 []（给人看的配置文件不该有 null）。
func TestSaveHooksRoundtripAllPhases(t *testing.T) {
	dir := t.TempDir()
	cfg := HooksConfig{
		AfterEdit:    []string{"gofmt -w ."},
		SessionStart: []string{"go test ./... || true"},
		Stop:         []string{"echo done"},
	}
	if err := SaveHooks(dir, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".quickdock", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var back HooksConfig
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.AfterEdit) != 1 || back.AfterEdit[0] != "gofmt -w ." {
		t.Fatalf("afterEdit 读回不符: %v", back.AfterEdit)
	}
	if len(back.SessionStart) != 1 {
		t.Fatalf("sessionStart 读回不符: %v", back.SessionStart)
	}
	if len(back.Stop) != 1 {
		t.Fatalf("stop 读回不符: %v", back.Stop)
	}
	if back.BeforeTool == nil || len(back.BeforeTool) != 0 {
		t.Fatalf("nil 列表应落盘为空数组: %v", back.BeforeTool)
	}
}

// TestHooksForNewPhases HooksFor 读带新键的配置文件后各阶段字段都有值，
// 且未批准目录的阶段命令照样返回（是否执行另由批准闸门把关）。
func TestHooksForNewPhases(t *testing.T) {
	dir := t.TempDir()
	body := `{"sessionStart":["echo hi"],"beforeTool":["pwd"],"afterTool":["true"],"stop":["echo bye"]}`
	if err := os.MkdirAll(filepath.Join(dir, aiHookDirName), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, aiHookDirName, aiHookFileName), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	info := HooksFor(nil, dir)
	if !info.Found {
		t.Fatal("应识别到 hooks.json")
	}
	if len(info.SessionStart) != 1 || len(info.BeforeTool) != 1 || len(info.AfterTool) != 1 || len(info.Stop) != 1 {
		t.Fatalf("新阶段字段缺失: %+v", info)
	}
}

// 闸门型钩子：退出码 2 阻止，其余按普通通知处理。
func TestRunGateHooksExitTwo(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "hooks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	dir := t.TempDir()
	deps := Deps{DB: d}

	if err := SaveHooks(dir, HooksConfig{BeforeTool: []string{"exit 2"}}); err != nil {
		t.Fatal(err)
	}
	if err := SetHooksApproved(d, dir, true); err != nil {
		t.Fatal(err)
	}
	blocked, note := RunGateHooks(deps, dir, "beforeTool", map[string]string{"tool": "file_read"})
	if !blocked || !strings.Contains(note, "阻止") {
		t.Fatalf("退出码 2 应阻止并给出原因：blocked=%v note=%q", blocked, note)
	}

	if err := SaveHooks(dir, HooksConfig{BeforeTool: []string{"echo ok"}}); err != nil {
		t.Fatal(err)
	}
	if err := SetHooksApproved(d, dir, true); err != nil {
		t.Fatal(err)
	}
	blocked, note = RunGateHooks(deps, dir, "beforeTool", map[string]string{"tool": "file_read"})
	if blocked || !strings.Contains(note, "ok") {
		t.Fatalf("退出码 0 不应阻止：blocked=%v note=%q", blocked, note)
	}
}
