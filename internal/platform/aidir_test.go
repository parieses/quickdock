package platform

import (
	"os"
	"path/filepath"
	"testing"
)

// MigrateAILayout 是「一次性但每次启动都跑」的迁移：必须幂等，
// 且两边都在时只能保留新位置——误合并会把用户的历史文件搅成一锅。
func TestMigrateAILayout(t *testing.T) {
	dir := t.TempDir()
	mk := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join("ai_checkpoints", "c1", "1"), "snap")
	mk(filepath.Join("ai_jobs", "j1.log"), "log")
	mk(filepath.Join("ai_memory", "MEMORY.md"), "mem")
	mk(filepath.Join("ai_tasks", "abcd1234", "a.txt"), "task")
	mk(filepath.Join("ai_tool_results", "c1", "r-1.json"), "res")
	mk(filepath.Join("ai-images", "shot-1.png"), "png")
	mk(filepath.Join("skills", "demo", "SKILL.md"), "skill")
	mk("skills.json", `{"demo":true}`)

	migrateAILayoutIn(dir)

	expect := map[string]string{
		filepath.Join("ai", "checkpoints", "c1", "1"):         "snap",
		filepath.Join("ai", "jobs", "j1.log"):                 "log",
		filepath.Join("ai", "memory", "MEMORY.md"):            "mem",
		filepath.Join("ai", "tasks", "abcd1234", "a.txt"):     "task",
		filepath.Join("ai", "tool-results", "c1", "r-1.json"): "res",
		filepath.Join("ai", "images", "shot-1.png"):           "png",
		filepath.Join("ai", "skills", "demo", "SKILL.md"):     "skill",
		filepath.Join("ai", "skills.json"):                    `{"demo":true}`,
	}
	for rel, want := range expect {
		b, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("%s 未搬到新位置: %v", rel, err)
		}
		if string(b) != want {
			t.Fatalf("%s 内容不符: %q", rel, b)
		}
	}
	// 旧位置必须消失：两个位置同时留着会让下次启动误判「已迁移」而漏搬后继文件。
	for _, rel := range []string{"ai_checkpoints", "ai_jobs", "ai_memory", "ai_tasks", "ai_tool_results", "ai-images", "skills", "skills.json"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err == nil {
			t.Fatalf("旧位置 %s 仍存在", rel)
		}
	}
}

// 新位置已存在时是逐条目合并：用户自己装的技能不能因为内置技能先建了目录就丢掉
// （真实踩过：ai/skills 先被建成只有内置技能，旧 skills/ 里 4 个用户技能全留在了旧路径）。
func TestMigrateAILayoutMergesIntoExistingDir(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join("skills", "builtin", "SKILL.md"), "builtin-old")
	write(filepath.Join("skills", "user-a", "SKILL.md"), "ua")
	write(filepath.Join("ai", "skills", "builtin", "SKILL.md"), "builtin-new")

	migrateAILayoutIn(dir)

	if b, _ := os.ReadFile(filepath.Join(dir, "ai", "skills", "builtin", "SKILL.md")); string(b) != "builtin-new" {
		t.Fatalf("同名条目被旧版本覆盖了: %q", b)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "ai", "skills", "user-a", "SKILL.md")); err != nil || string(b) != "ua" {
		t.Fatalf("用户技能没并进来: %q %v", b, err)
	}
	// 只剩同名冲突时旧目录保留（里面有东西，不替用户决定），但不能再搬第二遍。
	migrateAILayoutIn(dir)
	if b, _ := os.ReadFile(filepath.Join(dir, "ai", "skills", "user-a", "SKILL.md")); string(b) != "ua" {
		t.Fatal("重复迁移破坏了已合并的条目")
	}
}

// 旧目录里全是新位置没有的条目时，合并完应当把空壳删掉。
func TestMigrateAILayoutRemovesEmptiedOldDir(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{"ai_jobs/old.log", "ai/jobs/new.log"} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	migrateAILayoutIn(dir)

	if _, err := os.Stat(filepath.Join(dir, "ai", "jobs", "old.log")); err != nil {
		t.Fatalf("旧日志没并进新目录: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ai_jobs")); err == nil {
		t.Fatal("旧目录已清空却仍留着空壳")
	}
}

// 同名冲突的判定：一致（内置技能被重新释放到新位置）才能把旧副本清掉，
// 不一致就保留旧副本等用户判断。这里只测判定本身，不测进回收站那一步
// （那会真的往系统回收站写东西）。
func TestSameTree(t *testing.T) {
	dir := t.TempDir()
	mk := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("a/SKILL.md", "same")
	mk("a/sub/extra.txt", "same")
	mk("b/SKILL.md", "same")
	mk("b/sub/extra.txt", "same")
	mk("c/SKILL.md", "different")
	mk("c/sub/extra.txt", "same")
	mk("d/SKILL.md", "same") // 少一个文件

	if !sameTree(filepath.Join(dir, "a"), filepath.Join(dir, "b")) {
		t.Fatal("内容一致却判为不同")
	}
	if sameTree(filepath.Join(dir, "a"), filepath.Join(dir, "c")) {
		t.Fatal("内容不同却判为一致")
	}
	if sameTree(filepath.Join(dir, "a"), filepath.Join(dir, "d")) {
		t.Fatal("文件数不同却判为一致")
	}
}

// 没有任何旧目录时不能凭空造出 ai/（空目录会让人以为功能在用）。
func TestMigrateAILayoutNoopWhenNothingToMove(t *testing.T) {
	dir := t.TempDir()
	migrateAILayoutIn(dir)
	if _, err := os.Stat(filepath.Join(dir, "ai")); err == nil {
		t.Fatal("无旧目录时不应创建 ai/")
	}
}
