package editor

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// ---- 内容搜索 ----

// mustMatcher 测试里构造匹配器。默认「字面量 + 大小写不敏感」。
func mustMatcher(t *testing.T, q string, opts editorSearchOptions) *textMatcher {
	t.Helper()
	m, err := newTextMatcher(q, opts)
	if err != nil {
		t.Fatalf("编译匹配器失败: %v", err)
	}
	return m
}

func TestMatchLinesHandlesCRLFAndRunes(t *testing.T) {
	text := "alpha\r\n中文 needle 尾巴\r\nNEEDLE 大写"
	hits := matchLines(text, mustMatcher(t, "needle", editorSearchOptions{}))
	if len(hits) != 2 {
		t.Fatalf("期望 2 条命中，实际 %d: %+v", len(hits), hits)
	}
	if hits[0].Line != 2 {
		t.Fatalf("首条命中应在第 2 行，实际 %d", hits[0].Line)
	}
	// 「中文 」= 3 个 rune + 1 = 第 4 列。按字节算会得到 7，跳过去光标就落到词尾后面。
	if hits[0].Col != 4 {
		t.Fatalf("列应按 rune 计为 4，实际 %d", hits[0].Col)
	}
	if strings.Contains(hits[0].Text, "\r") {
		t.Fatalf("preview 不应带 CR: %q", hits[0].Text)
	}
	if hits[1].Line != 3 {
		t.Fatalf("第二条命中应在第 3 行，实际 %d", hits[1].Line)
	}

	// 大小写敏感时只剩第 3 行
	cs := matchLines(text, mustMatcher(t, "NEEDLE", editorSearchOptions{CaseSensitive: true}))
	if len(cs) != 1 || cs[0].Line != 3 {
		t.Fatalf("大小写敏感命中不对: %+v", cs)
	}
}

func TestMatchLinesTruncatesLongPreview(t *testing.T) {
	long := strings.Repeat("字", maxPreviewRune+50)
	hits := matchLines(long, mustMatcher(t, "字", editorSearchOptions{CaseSensitive: true}))
	if len(hits) != 1 {
		t.Fatalf("期望 1 条命中，实际 %d", len(hits))
	}
	if !strings.HasSuffix(hits[0].Text, "…") {
		t.Fatalf("超长行应截断并加省略号")
	}
}

// 整词：`foo` 不该命中 `foobar`；`中文foo` 会命中（汉字按非词字符算，左侧有边界）。
func TestMatchLinesWholeWord(t *testing.T) {
	text := "foo\nfoobar\nx.foo(1)\n中文foo"
	hits := matchLines(text, mustMatcher(t, "foo", editorSearchOptions{WholeWord: true}))
	if len(hits) != 3 {
		t.Fatalf("整词应命中 3 行（foobar 不算），实际 %+v", hits)
	}
	if hits[0].Line != 1 || hits[1].Line != 3 || hits[2].Line != 4 {
		t.Fatalf("命中行不对: %+v", hits)
	}
	// 纯中文之间没有 ASCII 词边界：整词对中文搜索不生效，这是 \b 的既定语义
	if cn := matchLines("这是一个词", mustMatcher(t, "一个", editorSearchOptions{WholeWord: true})); len(cn) != 0 {
		t.Fatalf("纯中文整词不应命中，实际 %+v", cn)
	}
}

// 正则模式一行记多次命中：只记第一次的话，界面上少一个可点的跳转目标。
func TestMatchLinesRegexMultiplePerLine(t *testing.T) {
	text := "a.b and c.d"
	re := matchLines(text, mustMatcher(t, `\w\.\w`, editorSearchOptions{Regex: true}))
	if len(re) != 2 {
		t.Fatalf("正则模式应一行记 2 条命中，实际 %+v", re)
	}
	if re[0].Col != 1 || re[1].Col != 9 {
		t.Fatalf("列偏移不对: %+v", re)
	}
	// 字面量模式仍然只记第一次：同一行重复四五条只会让用户自己挑
	lit := matchLines("x.x.x", mustMatcher(t, "x", editorSearchOptions{CaseSensitive: true}))
	if len(lit) != 1 {
		t.Fatalf("字面量模式应只记第一次，实际 %+v", lit)
	}
	// 空匹配（`a*`）不占结果：否则每行每个位置都算一条
	empty := matchLines("bbb", mustMatcher(t, "a*", editorSearchOptions{Regex: true}))
	if len(empty) != 0 {
		t.Fatalf("空匹配不应计入: %+v", empty)
	}
}

func TestRegexInvalidRejected(t *testing.T) {
	if _, err := newTextMatcher("a(b", editorSearchOptions{Regex: true}); err == nil {
		t.Fatal("非法正则应报错")
	}
}

// ---- 文件名索引 / 内容搜索（走服务，覆盖授权与跳过目录）----

func TestListFilesSkipsHeavyAndHidden(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.go"), []byte("package a"))
	writeFile(t, filepath.Join(dir, "sub", "b.go"), []byte("package b"))
	writeFile(t, filepath.Join(dir, "node_modules", "x.js"), []byte("x"))
	writeFile(t, filepath.Join(dir, ".hidden.go"), []byte("x"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatalf("写授权失败: %v", err)
	}

	res := s.EditorListFiles(dir)
	if res.Code != 0 {
		t.Fatalf("列文件失败: %s", res.Msg)
	}
	idx, ok := res.Data.(editorFileIndex)
	if !ok {
		t.Fatalf("返回类型不对: %T", res.Data)
	}
	got := strings.Join(idx.Files, "|")
	if got != "a.go|sub/b.go" {
		t.Fatalf("期望 a.go|sub/b.go，实际 %q", got)
	}
}

func TestSearchFindsLinesAndSkipsVendor(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), []byte("first\nneedle here\nlast\n"))
	writeFile(t, filepath.Join(dir, "sub", "b.txt"), []byte("NEEDLE upper\n"))
	writeFile(t, filepath.Join(dir, "node_modules", "c.txt"), []byte("needle hidden\n"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatalf("写授权失败: %v", err)
	}

	res := s.EditorSearch(dir, editorSearchOptions{Query: "needle"})
	if res.Code != 0 {
		t.Fatalf("搜索失败: %s", res.Msg)
	}
	out, ok := res.Data.(editorSearchResult)
	if !ok {
		t.Fatalf("返回类型不对: %T", res.Data)
	}
	if out.Total != 2 || len(out.Files) != 2 {
		t.Fatalf("期望 2 文件 2 命中，实际 %+v", out)
	}
	if out.Files[0].Rel != "a.txt" || out.Files[0].Matches[0].Line != 2 {
		t.Fatalf("a.txt 命中位置不对: %+v", out.Files[0])
	}

	// 空查询直接拒绝，避免把整个目录当命中返回
	if r := s.EditorSearch(dir, editorSearchOptions{Query: "  "}); r.Code == 0 {
		t.Fatalf("空查询应被拒绝")
	}
}

// ---- 会话清洗 ----

func TestSanitizeSessionDropsUnavailableEntries(t *testing.T) {
	dir := t.TempDir()
	okFile := filepath.Join(dir, "ok.txt")
	writeFile(t, okFile, []byte("x"))

	otherDir := t.TempDir()
	otherFile := filepath.Join(otherDir, "other.txt")
	writeFile(t, otherFile, []byte("y"))

	raw, err := json.Marshal(editorSession{
		Tabs: []editorSessionTab{
			{Path: okFile, Line: 3, Col: 2},
			{Path: otherFile},                         // 未授权（不在 grants 里）
			{Path: filepath.Join(dir, "missing.txt")}, // 不存在
			{Path: okFile, Line: 9},                   // 重复
			{Path: "relative/path"},                   // 非绝对路径
		},
		Active: 4,
		Roots:  []string{dir, otherDir, dir},
	})
	if err != nil {
		t.Fatal(err)
	}

	ses := sanitizeSession(string(raw), []string{dir})
	if len(ses.Tabs) != 1 {
		t.Fatalf("应只保留 1 个标签，实际 %+v", ses.Tabs)
	}
	if !samePath(ses.Tabs[0].Path, okFile) || ses.Tabs[0].Line != 3 || ses.Tabs[0].Col != 2 {
		t.Fatalf("保留的标签不对: %+v", ses.Tabs[0])
	}
	if ses.Active != 0 {
		t.Fatalf("active 越界后应归 0，实际 %d", ses.Active)
	}
	if len(ses.Roots) != 1 || !samePath(ses.Roots[0], dir) {
		t.Fatalf("根应只剩已授权的目录且去重，实际 %+v", ses.Roots)
	}

	// 坏 JSON 当空会话：宁可这次不恢复，也不能让编辑器窗口打不开
	if got := sanitizeSession("{not json", []string{dir}); len(got.Tabs) != 0 || len(got.Roots) != 0 {
		t.Fatalf("坏 JSON 应返回空会话: %+v", got)
	}

	// 光标 0 / 负数统一归 1
	only := sanitizeSession(`{"tabs":[{"path":`+quote(okFile)+`,"line":0,"col":-5}],"roots":[]}`, []string{dir})
	if len(only.Tabs) != 1 || only.Tabs[0].Line != 1 || only.Tabs[0].Col != 1 {
		t.Fatalf("光标应归 1: %+v", only.Tabs)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
