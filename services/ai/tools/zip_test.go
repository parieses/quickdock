package aitools

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func zipWriteTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func zipOpenNames(t *testing.T, path string) []string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

func TestZipPackCreatesArchiveAndSkipsSecrets(t *testing.T) {
	root := t.TempDir()
	zipWriteTestFile(t, filepath.Join(root, "src", "a.txt"), "hello")
	zipWriteTestFile(t, filepath.Join(root, "src", "sub", "b.txt"), "world")
	zipWriteTestFile(t, filepath.Join(root, "src", ".env"), "SECRET=1")

	res, err := zipPack(context.Background(), Deps{}, map[string]any{
		"sources": []string{"src"},
		"output":  "out.zip",
		"_cwd":    root,
		"_scope":  root,
	})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("结果类型不对：%T", res)
	}
	if m["files"] != 2 {
		t.Fatalf("期望 2 个文件，得到 %v", m["files"])
	}
	skipped, _ := m["skipped"].(zipSkipCounts)
	if skipped.Secrets != 1 {
		t.Fatalf("期望跳过 1 个凭据文件，得到 %+v", skipped)
	}
	names := zipOpenNames(t, filepath.Join(root, "out.zip"))
	joined := strings.Join(names, "|")
	if !strings.Contains(joined, "src/a.txt") || !strings.Contains(joined, "src/sub/b.txt") {
		t.Fatalf("zip 条目不对：%v", names)
	}
	if strings.Contains(joined, ".env") {
		t.Fatalf("凭据文件不该进包：%v", names)
	}
}

func TestZipPackExcludeAndOutputAreSkipped(t *testing.T) {
	root := t.TempDir()
	zipWriteTestFile(t, filepath.Join(root, "src", "keep.txt"), "keep")
	zipWriteTestFile(t, filepath.Join(root, "src", "drop.log"), "drop")
	zipWriteTestFile(t, filepath.Join(root, "src", "dist", "bundle.js"), "bundle")
	// 输出放在来源目录里：不能被自己打进包。
	zipWriteTestFile(t, filepath.Join(root, "src", "out.zip"), "old")

	res, err := zipPack(context.Background(), Deps{}, map[string]any{
		"sources":   []string{"src"},
		"output":    "src/out.zip",
		"overwrite": true,
		"exclude":   []string{"*.log", "dist/**"},
		"_cwd":      root,
		"_scope":    root,
	})
	if err != nil {
		t.Fatal(err)
	}
	names := zipOpenNames(t, filepath.Join(root, "src", "out.zip"))
	if len(names) != 1 || names[0] != "src/keep.txt" {
		t.Fatalf("exclude / 输出自排除没生效：%v", names)
	}
	m := res.(map[string]any)
	skipped := m["skipped"].(zipSkipCounts)
	if skipped.Excluded != 2 || skipped.Output != 1 {
		t.Fatalf("跳过计数不对：%+v", skipped)
	}
}

func TestZipPackOverwriteGuard(t *testing.T) {
	root := t.TempDir()
	zipWriteTestFile(t, filepath.Join(root, "a.txt"), "a")
	out := filepath.Join(root, "out.zip")
	zipWriteTestFile(t, out, "old")

	_, err := zipPack(context.Background(), Deps{}, map[string]any{
		"sources": []string{"a.txt"},
		"output":  "out.zip",
		"_cwd":    root,
		"_scope":  root,
	})
	if err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("未覆盖时应报错，得到 %v", err)
	}
	if _, err := zipPack(context.Background(), Deps{}, map[string]any{
		"sources":   []string{"a.txt"},
		"output":    "out.zip",
		"overwrite": true,
		"_cwd":      root,
		"_scope":    root,
	}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(out); err != nil || string(data) == "old" {
		t.Fatalf("overwrite=true 没有替换旧包：%q %v", data, err)
	}
}

func TestZipPackRejectsSourceOutsideScope(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	zipWriteTestFile(t, filepath.Join(outside, "secret.txt"), "outside")

	_, err := zipPack(context.Background(), Deps{}, map[string]any{
		"sources": []string{filepath.Join(outside, "secret.txt")},
		"output":  "out.zip",
		"_cwd":    root,
		"_scope":  root,
	})
	if err == nil || !strings.Contains(err.Error(), "不在本次对话的工作目录") {
		t.Fatalf("工作目录外的来源应被拒绝，得到 %v", err)
	}
}

func TestZipExcluded(t *testing.T) {
	cases := []struct {
		pattern string
		name    string
		want    bool
	}{
		{"*.log", "src/app.log", true},
		{"*.log", "src/app.txt", false},
		{"node_modules", "src/node_modules/a.js", true},
		{"dist/**", "dist", true},
		{"dist/**", "dist/a/b.js", true},
		{"dist/**", "district/a.js", false},
		{"build/out.txt", "build/out.txt", true},
		{"build/out.txt", "build/out.txt.bak", false},
	}
	for _, c := range cases {
		if got := zipExcluded([]string{c.pattern}, c.name); got != c.want {
			t.Errorf("zipExcluded(%q, %q) = %v，期望 %v", c.pattern, c.name, got, c.want)
		}
	}
}
