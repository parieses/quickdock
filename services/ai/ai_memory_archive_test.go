package ai

// 记忆自动归档的回归测试（2026-12-01）：全局 MEMORY.md 曾膨胀到 14KB——
// 日期流水账小节混进常青分区，注入只取前 4000 字，尾部的决策与索引永远看不见。
// 这组测试锁住三条行为：①写入时日期小节整体搬进归档分册；②归档分册进索引；
// ③超过 30 天的每日日志归档后删除原文件、内容不丢。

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

func TestArchiveOldDailyMemory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "memory"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldDay := time.Now().AddDate(0, 0, -(memoryDailyArchiveDays + 10)).Format("2006-01-02")
	today := time.Now().Format("2006-01-02")
	if err := os.WriteFile(filepath.Join(root, "memory", oldDay+".md"), []byte("# "+oldDay+" · 工作重点\n- 老任务一条"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "memory", today+".md"), []byte("# "+today+" · 工作重点\n- 新任务一条"), 0o644); err != nil {
		t.Fatal(err)
	}
	archiveOldDailyMemory(root)
	if _, err := os.Stat(filepath.Join(root, "memory", oldDay+".md")); !os.IsNotExist(err) {
		t.Fatal("过期日志应被归档并移除原文件")
	}
	if _, err := os.Stat(filepath.Join(root, "memory", today+".md")); err != nil {
		t.Fatal("当天日志不应被动")
	}
	arc, err := os.ReadFile(filepath.Join(distillDir(root), memoryArchiveFile))
	if err != nil {
		t.Fatalf("归档分册应存在: %v", err)
	}
	if !strings.Contains(string(arc), "老任务一条") || !strings.Contains(string(arc), oldDay) {
		t.Fatal("归档分册应完整保留内容与日期")
	}
}
