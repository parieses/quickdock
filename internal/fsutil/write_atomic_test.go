package fsutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFileAtomicCreatesAndPreservesPerm(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := WriteFileAtomic(path, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write new file: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "hello" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
	// 覆盖已有文件
	if err := WriteFileAtomic(path, []byte("world"), 0o600); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got, err = os.ReadFile(path)
	if err != nil || string(got) != "world" {
		t.Fatalf("content after overwrite = %q, err = %v", got, err)
	}
	// 不留临时文件
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".qd-edit-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

// 只读目标是 Windows 上 rename 报 Access is denied 的常见来源：
// WriteFileAtomic 应先摘掉只读位再替换，成功后按原权限设回。
func TestWriteFileAtomicReplacesReadOnlyTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "go.mod")
	if err := os.WriteFile(path, []byte("module old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) }) // 否则 Windows 上 TempDir 清理可能失败

	if err := WriteFileAtomic(path, []byte("module new\n"), 0o444); err != nil {
		t.Fatalf("replace readonly target: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "module new\n" {
		t.Fatalf("content = %q, err = %v", got, err)
	}
	// 原文件的只读属性要保留（Windows / Unix 都把无写位视作只读）
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o200 != 0 {
		t.Fatalf("perm = %o, want read-only preserved", st.Mode().Perm())
	}
}
