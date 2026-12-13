package editor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quickdock/services"
)

// ---- 跨文件替换 ----

func replaceTypes(t *testing.T, res *services.ApiResult) editorReplaceResult {
	t.Helper()
	out, ok := res.Data.(editorReplaceResult)
	if !ok {
		t.Fatalf("返回类型不对: %T", res.Data)
	}
	return out
}

func TestReplaceDryRunThenApply(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	writeFile(t, a, []byte("foo\nbar\nfoo\n"))
	writeFile(t, b, []byte("nothing here\n"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}

	// 预览：只数不改盘
	res := s.EditorReplaceInFiles(dir, editorReplaceOptions{Query: "foo", Replacement: "baz", DryRun: true})
	if res.Code != 0 {
		t.Fatalf("预览失败: %s", res.Msg)
	}
	dry := replaceTypes(t, res)
	if dry.Changed != 1 || dry.Hits != 2 || len(dry.Files) != 1 {
		t.Fatalf("预览数字不对: %+v", dry)
	}
	if dry.Files[0].Status != replaceWouldChange {
		t.Fatalf("预览状态应为 would-change: %+v", dry.Files[0])
	}
	if raw, _ := os.ReadFile(a); string(raw) != "foo\nbar\nfoo\n" {
		t.Fatalf("预览不应改盘: %q", raw)
	}

	// 真替换
	res = s.EditorReplaceInFiles(dir, editorReplaceOptions{Query: "foo", Replacement: "baz"})
	if res.Code != 0 {
		t.Fatalf("替换失败: %s", res.Msg)
	}
	got := replaceTypes(t, res)
	if got.Changed != 1 || got.Hits != 2 || got.Failed != 0 {
		t.Fatalf("替换结果不对: %+v", got)
	}
	if raw, _ := os.ReadFile(a); string(raw) != "baz\nbar\nbaz\n" {
		t.Fatalf("a.txt 内容 = %q", raw)
	}
	if raw, _ := os.ReadFile(b); string(raw) != "nothing here\n" {
		t.Fatalf("未命中的文件不应改动: %q", raw)
	}
}

// 有未保存改动的标签一律不动：用户正在写的内容优先。
func TestReplaceSkipsDirtyFiles(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	dirty := filepath.Join(dir, "dirty.txt")
	clean := filepath.Join(dir, "clean.txt")
	writeFile(t, dirty, []byte("foo\n"))
	writeFile(t, clean, []byte("foo\n"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}

	res := s.EditorReplaceInFiles(dir, editorReplaceOptions{
		Query: "foo", Replacement: "baz", Skip: []string{dirty},
	})
	got := replaceTypes(t, res)
	if got.Skipped != 1 || got.Changed != 1 {
		t.Fatalf("应跳过 1 个、改 1 个，实际 %+v", got)
	}
	if raw, _ := os.ReadFile(dirty); string(raw) != "foo\n" {
		t.Fatalf("跳过文件的磁盘内容不应变化: %q", raw)
	}
	if raw, _ := os.ReadFile(clean); string(raw) != "baz\n" {
		t.Fatalf("其它文件应被替换: %q", raw)
	}
}

// 替换写回必须保持原编码与原换行：GBK+CRLF 的文件替换后还得是 GBK+CRLF。
func TestReplaceKeepsEncodingAndEOL(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "gbk.txt")
	writeFile(t, path, gbkBytes(t, "第一行 foo\r\n第二行 foo\r\n"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}

	res := s.EditorReplaceInFiles(dir, editorReplaceOptions{Query: "foo", Replacement: "中文"})
	if got := replaceTypes(t, res); got.Changed != 1 || got.Hits != 2 {
		t.Fatalf("替换结果不对: %+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := gbkBytes(t, "第一行 中文\r\n第二行 中文\r\n")
	if string(raw) != string(want) {
		t.Fatalf("写回不是 GBK+CRLF: %q", raw)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".qd-edit-") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

// 正则替换的模板差异：Go 里 `$&` 没有特殊含义，必须转成 `$0`；
// 字面量模式里的 `$` 必须转义，否则会被当成变量前缀吃掉。
func TestReplaceTemplateSemantics(t *testing.T) {
	if got := replacementTemplate("$&x", true); got != "$0x" {
		t.Fatalf("$& 应转成 $0，实际 %q", got)
	}
	if got := replacementTemplate("a$b", false); got != "a$$b" {
		t.Fatalf("字面量模式的 $ 应转义，实际 %q", got)
	}

	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "n.txt")
	writeFile(t, path, []byte("year 2024\n"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}
	// 捕获组 $1 + 整段 $&
	res := s.EditorReplaceInFiles(dir, editorReplaceOptions{
		Query: `(\d{4})`, Replacement: "[$1/$&]", Regex: true,
	})
	if got := replaceTypes(t, res); got.Changed != 1 {
		t.Fatalf("正则替换失败: %+v", got)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "year [2024/2024]\n" {
		t.Fatalf("正则替换结果 = %q", raw)
	}

	// 字面量模式下的 $ 原样保留
	writeFile(t, path, []byte("price $5\n"))
	res = s.EditorReplaceInFiles(dir, editorReplaceOptions{Query: "$5", Replacement: "$6"})
	if got := replaceTypes(t, res); got.Changed != 1 {
		t.Fatalf("字面量替换失败: %+v", got)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "price $6\n" {
		t.Fatalf("字面量替换结果 = %q", raw)
	}
}

func TestReplaceRejectsUngrantedAndEmpty(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), []byte("foo"))
	if res := s.EditorReplaceInFiles(dir, editorReplaceOptions{Query: "foo", Replacement: "x"}); res.Code == 0 {
		t.Fatal("未授权目录应被拒绝")
	}
	if res := s.EditorSearch(dir, editorSearchOptions{Query: ""}); res.Code == 0 {
		t.Fatal("空查询应被拒绝")
	}
}
