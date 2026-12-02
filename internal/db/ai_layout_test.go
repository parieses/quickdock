package db

import (
	"path/filepath"
	"strings"
	"testing"
)

// RewriteAIPaths 是「搬了目录之后把库里记着的路径跟着改」的那一半。
// 只搬文件不改库 → 历史图片全裂、旧任务日志读不到、任务 cwd 被当成项目目录。
// 这里逐列验证，并验证幂等（每次启动都会跑）。
func TestRewriteAIPaths(t *testing.T) {
	d := openTestDB(t)
	dataDir := filepath.Join("D:", "data", "quickdock")
	sep := string(filepath.Separator)
	abs := func(rel string) string { return filepath.Join(dataDir, rel) }

	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO ai_conversations (id, cwd, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			[]any{"c1", abs("ai_tasks" + sep + "abcd1234"), "2026-12-02 10:00", "2026-12-02 10:00"}},
		{`INSERT INTO ai_messages (id, conv_id, role, content, images, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"m1", "c1", "user", "看图", `[{"kind":"file","path":"ai-images` + sep + `shot-1.png","name":"shot.png"}]`, "2026-12-02 10:00"}},
		{`INSERT INTO ai_jobs (id, command, status, log_path, started_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{"j1", "npm run dev", "running", abs("ai_jobs" + sep + "j1.log"), "2026-12-02 10:00"}},
	}
	for _, s := range stmts {
		if _, err := d.conn.Exec(s.q, s.args...); err != nil {
			t.Fatalf("准备数据失败: %v", err)
		}
	}

	n, err := d.RewriteAIPaths(dataDir)
	if err != nil {
		t.Fatalf("改写失败: %v", err)
	}
	if n != 3 {
		t.Fatalf("应改 3 行，实际 %d", n)
	}

	var cwd, images, logPath string
	if err := d.conn.QueryRow(`SELECT cwd FROM ai_conversations WHERE id='c1'`).Scan(&cwd); err != nil {
		t.Fatal(err)
	}
	if err := d.conn.QueryRow(`SELECT images FROM ai_messages WHERE id='m1'`).Scan(&images); err != nil {
		t.Fatal(err)
	}
	if err := d.conn.QueryRow(`SELECT log_path FROM ai_jobs WHERE id='j1'`).Scan(&logPath); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dataDir, "ai", "tasks", "abcd1234"); cwd != want {
		t.Fatalf("cwd 未改写: %q != %q", cwd, want)
	}
	if !strings.Contains(images, filepath.Join("ai", "images")+sep+"shot-1.png") {
		t.Fatalf("图片相对路径未改写: %q", images)
	}
	if want := filepath.Join(dataDir, "ai", "jobs", "j1.log"); logPath != want {
		t.Fatalf("log_path 未改写: %q != %q", logPath, want)
	}

	// 幂等：第二遍不该再命中任何行（每次启动都会调一次）。
	if n2, err := d.RewriteAIPaths(dataDir); err != nil || n2 != 0 {
		t.Fatalf("重复改写应为 0 行，实际 %d err=%v", n2, err)
	}
}

// 正斜杠写法的历史数据也要能改：早期手工修过库、或从别的平台导入的包。
func TestRewriteAIPathsForwardSlash(t *testing.T) {
	d := openTestDB(t)
	dataDir := "/data/quickdock"
	if _, err := d.conn.Exec(`INSERT INTO ai_conversations (id, created_at, updated_at) VALUES ('c1', '2026-12-02 10:00', '2026-12-02 10:00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.conn.Exec(
		`INSERT INTO ai_messages (id, conv_id, role, content, images, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"m1", "c1", "user", "看图", `[{"kind":"file","path":"ai-images/shot-1.png"}]`, "2026-12-02 10:00",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RewriteAIPaths(dataDir); err != nil {
		t.Fatalf("改写失败: %v", err)
	}
	var images string
	if err := d.conn.QueryRow(`SELECT images FROM ai_messages WHERE id='m1'`).Scan(&images); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(images, "ai/images/shot-1.png") {
		t.Fatalf("正斜杠路径未改写: %q", images)
	}
}
