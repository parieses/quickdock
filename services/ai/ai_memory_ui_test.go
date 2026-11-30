package ai

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGlobalMemoryDocReadWrite(t *testing.T) {
	root := t.TempDir()
	if got, err := readGlobalMemoryDoc(root); err != nil || got != "" {
		t.Fatalf("空目录应返回空串，实际 %q / %v", got, err)
	}

	text := "# 长期记忆\n\n## 用户偏好\n- 中文回复\r\n- 不擅自提交\n"
	if err := writeGlobalMemoryDoc(root, text); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	got, err := readGlobalMemoryDoc(root)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if strings.Contains(got, "\r") {
		t.Errorf("应统一为 LF，实际 %q", got)
	}
	if !strings.Contains(got, "- 不擅自提交") {
		t.Errorf("内容丢失: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "MEMORY.md")); err != nil {
		t.Errorf("记忆文件未落盘: %v", err)
	}
}
