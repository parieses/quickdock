package ai

// A1: 本轮工作目录归一化到与 fsguard 白名单相同的口径。
// 前端目录选择器返回的串可能含 "." / ".." / 尾斜杠，Windows 下还可能是 8.3 短名
// 或软链。若不归一化，scope 记下来的串与白名单判定用的真实路径不一致，
// 同一目录会「判越界」或「被软链绕过」。

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNormalizeRunCwdCleansPath(t *testing.T) {
	base := t.TempDir()
	nested := filepath.Join(base, "sub", "deep")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	// 含 "." 与尾斜杠的写法应归一化到 Clean 后的真实路径。
	messy := filepath.Join(base, "sub", ".", "deep") + string(os.PathSeparator)
	got := normalizeRunCwd(messy)
	want, err := filepath.EvalSymlinks(nested)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("归一化结果 %q，期望 %q", got, want)
	}
}

func TestNormalizeRunCwdResolvesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 软链需要管理员/开发者模式，跨平台用目录写法覆盖")
	}
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("本环境无法建软链: %v", err)
	}
	got := normalizeRunCwd(link)
	if got != real {
		t.Errorf("软链应解析到真实路径 %q，实际 %q", real, got)
	}
}

func TestNormalizeRunCwdEmpty(t *testing.T) {
	if got := normalizeRunCwd("   "); got != "" {
		t.Errorf("空串应保持空串，实际 %q", got)
	}
}

func TestNormalizeRunCwdKeepsNonexistentTail(t *testing.T) {
	// 还不存在的新建目录：尾段必须保留，不能因为解引用失败就退回原串或清空。
	base := t.TempDir()
	future := filepath.Join(base, "not-yet", "created")
	got := normalizeRunCwd(future)
	if !strings.HasSuffix(got, filepath.Join("not-yet", "created")) {
		t.Errorf("新建目录尾段应保留，实际 %q", got)
	}
}
