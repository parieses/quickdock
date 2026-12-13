package editor

import (
	"path/filepath"
	"testing"
)

// ---- .gitignore 规则 ----

func TestParseGitignoreAndMatch(t *testing.T) {
	rules := parseGitignore(`
# 注释行忽略
node_modules/
*.log
/build
!keep.log
dist
**/tmp
*.tmp/
`)
	m := &ignoreMatcher{rules: rules}

	cases := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"node_modules", true, true},
		{"node_modules/x.js", false, false}, // 目录被剪掉，规则本身只命中目录
		{"a.log", false, true},
		{"sub/deep/a.log", false, true}, // 不含 / 的规则匹配任意层级
		{"keep.log", false, false},      // 后面的 ! 反选说了算
		{"build", true, true},           // 前导 / 锚定根
		{"src/build", true, false},      // 锚定后不再匹配深层同名目录
		{"dist", true, true},
		{"x/tmp", true, true}, // ** 跨目录
		{"cache.tmp", true, true},
		{"cache.tmp", false, false}, // 尾 / 只命中目录
	}
	for _, c := range cases {
		if got := m.ignored(c.rel, c.isDir); got != c.want {
			t.Fatalf("ignored(%q, dir=%v) = %v，期望 %v", c.rel, c.isDir, got, c.want)
		}
	}

	// 没有规则的文件返回 nil，调用方据此跳过整层过滤
	if loadGitignore(t.TempDir()) != nil {
		t.Fatal("没有 .gitignore 时应返回 nil")
	}
	// 根目录自身永不被忽略
	if m.ignored("", true) || m.ignored(".", true) {
		t.Fatal("根目录不应被忽略")
	}
}

func TestGlobToRegexp(t *testing.T) {
	cases := []struct {
		pat, rel string
		want     bool
	}{
		{"*.ts", "a.ts", true},
		{"*.ts", "src/a.ts", false}, // 不含 / 时由 nameOnly 决定，这里测纯正则
		{"src/*.go", "src/a.go", true},
		{"src/*.go", "src/sub/a.go", false}, // 单 * 不跨目录
		{"src/**/*.go", "src/a.go", true},   // **/ 允许零层
		{"src/**/*.go", "src/sub/deep/a.go", true},
		{"a?c", "abc", true},
		{"a?c", "a/c", false},
		{"[ab].txt", "a.txt", true},
		{"[ab].txt", "c.txt", false},
		{"a.b", "a.b", true}, // 点不是正则通配
	}
	for _, c := range cases {
		re, err := globToRegexp(c.pat)
		if err != nil {
			t.Fatalf("%s: 编译失败 %v", c.pat, err)
		}
		if got := re.MatchString(c.rel); got != c.want {
			t.Fatalf("%s 匹配 %q = %v，期望 %v", c.pat, c.rel, got, c.want)
		}
	}
}

func TestTreeFilterIncludeExclude(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".gitignore"), []byte("*.log\ndist/\n"))
	writeFile(t, filepath.Join(root, "keep.txt"), []byte("x"))

	f := newTreeFilter(root, "*.txt, *.go", "test_*", true)
	if f == nil {
		t.Fatal("有 include/exclude 时不应返回 nil")
	}
	if f.skipFile("a.txt") || f.skipFile("src/a.go") {
		t.Fatal("命中 include 的文件不应跳过")
	}
	if !f.skipFile("a.md") {
		t.Fatal("不命中 include 的文件应跳过")
	}
	if !f.skipFile("test_a.txt") {
		t.Fatal("exclude 优先于 include")
	}
	if !f.skipFile("a.log") {
		t.Fatal(".gitignore 的 *.log 应生效")
	}
	if !f.skipDir("dist") {
		t.Fatal(".gitignore 的 dist/ 应剪掉目录")
	}

	// 三项都为空 → nil（遍历行为与加参数之前完全一致）
	if newTreeFilter(root, "", "", false) != nil {
		t.Fatal("没有过滤条件时应返回 nil")
	}
}

// 搜索走完整链路：.gitignore 与 include 同时生效。
func TestSearchRespectsGitignoreAndGlob(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".gitignore"), []byte("*.log\n"))
	writeFile(t, filepath.Join(dir, "a.txt"), []byte("needle\n"))
	writeFile(t, filepath.Join(dir, "noise.log"), []byte("needle\n"))
	writeFile(t, filepath.Join(dir, "sub", "b.md"), []byte("needle\n"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}

	res := s.EditorSearch(dir, editorSearchOptions{Query: "needle", RespectGitignore: true})
	out, ok := res.Data.(editorSearchResult)
	if !ok || res.Code != 0 {
		t.Fatalf("搜索失败: %s", res.Msg)
	}
	if out.Total != 2 {
		t.Fatalf("应命中 a.txt 与 sub/b.md（noise.log 被 gitignore），实际 %+v", out.Files)
	}

	// include 只留 *.txt
	res = s.EditorSearch(dir, editorSearchOptions{
		Query: "needle", RespectGitignore: true, Include: "*.txt",
	})
	out, _ = res.Data.(editorSearchResult)
	if len(out.Files) != 1 || out.Files[0].Rel != "a.txt" {
		t.Fatalf("include 未生效: %+v", out.Files)
	}

	// 关掉 gitignore 后 noise.log 回来
	res = s.EditorSearch(dir, editorSearchOptions{Query: "needle", Include: "*.log"})
	out, _ = res.Data.(editorSearchResult)
	if len(out.Files) != 1 || out.Files[0].Rel != "noise.log" {
		t.Fatalf("关闭 gitignore 后应命中 noise.log: %+v", out.Files)
	}

	// 正则 + 整词
	writeFile(t, filepath.Join(dir, "c.txt"), []byte("needle needle\nneedles\n"))
	res = s.EditorSearch(dir, editorSearchOptions{Query: "needle", WholeWord: true, Include: "c.txt"})
	out, _ = res.Data.(editorSearchResult)
	if out.Total != 1 {
		t.Fatalf("整词应只命中 1 行（needles 不算，同一行也只记一次），实际 %+v", out.Files)
	}
	// 正则一行记多次：两处 needle 都算
	res = s.EditorSearch(dir, editorSearchOptions{Query: "needle", Regex: true, Include: "c.txt"})
	out, _ = res.Data.(editorSearchResult)
	if out.Total != 3 {
		t.Fatalf("正则应记 3 条（needle×2 + needles），实际 %+v", out.Files)
	}
}
