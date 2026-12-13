package editor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// statFixture 造一个已授权的临时文件，返回路径与 service。
func statFixture(t *testing.T, name, content string) (string, *EditorService) {
	t.Helper()
	s := newTestService(t)
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	if err := s.grantForOpen([]string{p}); err != nil {
		t.Fatalf("授权失败: %v", err)
	}
	return p, s
}

func statOne(t *testing.T, s *EditorService, q editorStatQuery) editorStatResult {
	t.Helper()
	res := s.EditorStat([]editorStatQuery{q})
	if res.Code != 0 {
		t.Fatalf("stat 失败: %s", res.Msg)
	}
	rows, _ := res.Data.([]editorStatResult)
	if len(rows) != 1 {
		t.Fatalf("应返回 1 行，实际 %d", len(rows))
	}
	return rows[0]
}

// baselineOf 读一次文件，给出前端会带上的那三个基线值。
func baselineOf(t *testing.T, s *EditorService, path string) (modTime string, size int64) {
	t.Helper()
	res := s.EditorRead(path)
	if res.Code != 0 {
		t.Fatalf("读取基线失败: %s", res.Msg)
	}
	f, _ := res.Data.(*editorFile)
	return f.ModTime, f.Size
}

func TestStatUnchanged(t *testing.T) {
	p, s := statFixture(t, "a.txt", "hello\n")
	mod, size := baselineOf(t, s, p)

	got := statOne(t, s, editorStatQuery{Path: p, ModTime: mod, Size: size})
	if !got.Exists {
		t.Fatal("文件存在，exists 应为 true")
	}
	if got.Changed {
		t.Fatal("刚写完没动过，不该判变更")
	}
}

func TestStatDetectsSizeChange(t *testing.T) {
	p, s := statFixture(t, "a.txt", "hello\n")
	mod, size := baselineOf(t, s, p)

	if err := os.WriteFile(p, []byte("hello world\n"), 0o600); err != nil {
		t.Fatalf("改写失败: %v", err)
	}
	got := statOne(t, s, editorStatQuery{Path: p, ModTime: mod, Size: size})
	if !got.Changed {
		t.Fatal("size 变了，应判变更")
	}
	// 返回的新基线要能直接用，否则前端只能再读一次文件
	if got.Size != int64(len("hello world\n")) {
		t.Fatalf("返回的 size 应为新值，实际 %d", got.Size)
	}
}

// 等长改写：size 一模一样，只能靠 mtime 看出来。这条是本功能存在的核心理由之一
// （格式化工具原地改一个字符，长度不变）。
func TestStatDetectsModTimeChange(t *testing.T) {
	p, s := statFixture(t, "a.txt", "hello\n")
	mod, size := baselineOf(t, s, p)

	if err := os.WriteFile(p, []byte("HELLO\n"), 0o600); err != nil {
		t.Fatalf("改写失败: %v", err)
	}
	// 显式把 mtime 推后 10s：文件系统的时间戳精度不可依赖，靠「写完自然会变」来断言
	// 在快速盘上可能同秒，测试会偶发失败。
	later := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatalf("改 mtime 失败: %v", err)
	}
	got := statOne(t, s, editorStatQuery{Path: p, ModTime: mod, Size: size})
	if !got.Changed {
		t.Fatal("mtime 变了（等长改写），应判变更")
	}
}

func TestStatMissingFile(t *testing.T) {
	p, s := statFixture(t, "a.txt", "hello\n")
	mod, size := baselineOf(t, s, p)
	if err := os.Remove(p); err != nil {
		t.Fatalf("删除失败: %v", err)
	}

	got := statOne(t, s, editorStatQuery{Path: p, ModTime: mod, Size: size})
	if got.Exists {
		t.Fatal("文件已删，exists 应为 false")
	}
	if !got.Changed {
		t.Fatal("文件被删也算变更：用户要知道现在保存会重建它")
	}
}

func TestStatUngrantedPath(t *testing.T) {
	_, s := statFixture(t, "a.txt", "hello\n")
	// 另一个目录里的文件，没走 grantForOpen
	p := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}

	got := statOne(t, s, editorStatQuery{Path: p, ModTime: "2020-01-01T00:00:00Z", Size: 1})
	if got.Exists || got.Changed {
		t.Fatalf("未授权路径不该泄露存在性也不该报变更，实际 exists=%v changed=%v", got.Exists, got.Changed)
	}
}

// 基线 modTime 解析不出来（老会话、被手改过的会话文件）：不判变更，
// 把判断让给保存时的摘要校验。
func TestStatBadBaseline(t *testing.T) {
	p, s := statFixture(t, "a.txt", "hello\n")
	got := statOne(t, s, editorStatQuery{Path: p, ModTime: "not-a-time", Size: 6})
	if got.Changed {
		t.Fatal("基线不可解析时不该判变更")
	}
}

// 容差：基线是秒级，磁盘 mtime 有毫秒时不该误报。
func TestStatToleranceWithinSecond(t *testing.T) {
	p, s := statFixture(t, "a.txt", "hello\n")
	mod, size := baselineOf(t, s, p)
	base, err := time.Parse(time.RFC3339, mod)
	if err != nil {
		t.Fatalf("基线时间不可解析: %v", err)
	}
	// 同一秒内往后挪 900ms：真实场景是「秒级截断后的 mtime」对不上原始值
	if err := os.Chtimes(p, base.Add(900*time.Millisecond), base.Add(900*time.Millisecond)); err != nil {
		t.Fatalf("改 mtime 失败: %v", err)
	}
	got := statOne(t, s, editorStatQuery{Path: p, ModTime: mod, Size: size})
	if got.Changed {
		t.Fatal("1s 容差内不该判变更，否则用户每次切标签都看到黄点")
	}
}
