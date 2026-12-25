package ai

// 记忆自动归档的回归测试：全局 MEMORY.md 曾膨胀到 14KB——
// 日期流水账小节混进常青分区，注入只取前 4000 字，尾部的决策与索引永远看不见。
// 这组测试锁住：①写入时日期小节整体搬进归档分册；②归档分册进索引；
// ③超过保留期（7 天）的每日记忆被清理：带 [待提炼] 的条目并入常青记忆，
// 未标记的淡出删除，不再把原文搬运成 91 分册（方案 v1.1 生命周期）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveDatedSectionsOnUpdate(t *testing.T) {
	root := t.TempDir()
	old := "# 长期记忆\n\n## 硬规则\n- 规则甲 ｜ 为什么：乙\n\n## 2025-11-02 09:05 补充事实\n- 旧任务记录一条\n"
	if err := os.WriteFile(overallMemoryPath(root), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := updateOverallMemory(root, []memoryEntry{{Category: sectionRules, Text: "新规则一条 ｜ 为什么：测试"}}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(overallMemoryPath(root))
	if strings.Contains(string(data), "2025-11-02") {
		t.Fatalf("日期小节应被搬出 MEMORY.md，实际仍包含：\n%s", data)
	}
	if !strings.Contains(string(data), "规则甲") {
		t.Fatal("原有常青条目不应丢失")
	}
	arc, err := os.ReadFile(filepath.Join(distillDir(root), memoryArchiveFile))
	if err != nil {
		t.Fatalf("归档分册应被创建: %v", err)
	}
	if !strings.Contains(string(arc), "旧任务记录一条") {
		t.Fatal("归档分册应保留原文")
	}
	if !strings.Contains(string(data), memoryArchiveFile) {
		t.Fatal("分册索引应列出归档文件")
	}
}

func TestCleanupExpiredDailyMemory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "memory"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldDay := time.Now().AddDate(0, 0, -(memoryDailyRetainDays + 3)).Format("2006-01-02")
	today := time.Now().Format("2006-01-02")
	oldContent := "# " + oldDay + " · 工作重点\n" +
		"- 删除文件统一走 platform.MoveToTrash（必须） [待提炼]\n" +
		"- 碰巧路过的一条流水账\n" +
		"- 构建缓存目录被占导致失败 → 教训：清不掉临时文件；根因：句柄未释放；修法：先关再删 [待提炼]\n"
	if err := os.WriteFile(filepath.Join(root, "memory", oldDay+".md"), []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "memory", today+".md"), []byte("# "+today+" · 工作重点\n- 新任务一条"), 0o644); err != nil {
		t.Fatal(err)
	}
	cleanupExpiredDailyMemory(root)
	if _, err := os.Stat(filepath.Join(root, "memory", oldDay+".md")); !os.IsNotExist(err) {
		t.Fatal("过期日志应被清理删除")
	}
	if _, err := os.Stat(filepath.Join(root, "memory", today+".md")); err != nil {
		t.Fatal("当天日志不应被动")
	}
	if _, err := os.Stat(filepath.Join(distillDir(root), memoryArchiveFile)); !os.IsNotExist(err) {
		t.Fatal("不应再把每日原文搬运进 91 分册")
	}
	data, err := os.ReadFile(overallMemoryPath(root))
	if err != nil {
		t.Fatalf("应把 [待提炼] 条目写进 MEMORY.md: %v", err)
	}
	got := string(data)
	if strings.Contains(got, pendingRefineMark) {
		t.Errorf("写进 MEMORY.md 时应去掉 [待提炼] 标记:\n%s", got)
	}
	if !strings.Contains(got, "MoveToTrash") {
		t.Errorf("带 [待提炼] 且像硬规则的条目应归入硬规则:\n%s", got)
	}
	if !strings.Contains(got, "## "+sectionRules) {
		t.Errorf("应归入硬规则分区:\n%s", got)
	}
	if !strings.Contains(got, "## "+sectionPits) || !strings.Contains(got, "教训") {
		t.Errorf("带教训/根因/修法的条目应归入踩过的坑:\n%s", got)
	}
	if strings.Contains(got, "流水账") {
		t.Errorf("未标记的条目应随文件淡出，不应进 MEMORY.md:\n%s", got)
	}
}
