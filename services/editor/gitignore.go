package editor

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// 目录过滤：.gitignore + 用户自己填的包含/排除 glob。
//
// 为什么放在 editor 包而不是 fsguard：fsguard 是安全边界（「这个路径能不能碰」），
// 这里过滤的是「这次搜索想不想看」。两者混在一起之后，任何一次「上次加了条规则
// 导致打不开文件」都会被误判成授权 bug。
//
// 只读根目录那一份 .gitignore，不递归子目录：真实仓库里子目录 .gitignore 很常见，
// 但逐层加载会让「搜一次」变成「读几十个文件 + 解析」，而漏掉的通常只是几个
// 编辑产物目录。这条限制写在这里，也写进文档，避免下次有人以为它是完整实现。

// ignoreRule 一条 .gitignore 规则。
type ignoreRule struct {
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
	// nameOnly：模式里不含 /，按「任意层级上的这一段」匹配（git 的同款语义）
	nameOnly bool
}

// ignoreMatcher 一组规则。最后一条命中的规则说了算（与 git 一致）。
type ignoreMatcher struct {
	rules []ignoreRule
}

// loadGitignore 读根目录的 .gitignore。文件不存在或全是注释时返回 nil，
// 调用方据此跳过整层过滤（nil 表示「没有规则」，不是「什么都忽略」）。
func loadGitignore(root string) *ignoreMatcher {
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		return nil
	}
	rules := parseGitignore(string(data))
	if len(rules) == 0 {
		return nil
	}
	return &ignoreMatcher{rules: rules}
}

func parseGitignore(text string) []ignoreRule {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]ignoreRule, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		// 空行与注释（git 认 # 开头；不接受行尾注释，那在 git 里也不是注释）
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := ignoreRule{}
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		}
		if strings.HasPrefix(line, `\`) {
			// \# 与 \! 是转义后的字面字符，去掉反斜杠再当普通模式
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		// 前导 / 表示「从根锚定」：`/build` 只命中根下的 build，不命中 `src/build`。
		// 不带 / 的模式才是「任意层级」。
		anchored := strings.HasPrefix(line, "/")
		line = strings.TrimPrefix(line, "/")
		if line == "" {
			continue
		}
		r.nameOnly = !anchored && !strings.Contains(line, "/")
		re, err := globToRegexp(line)
		if err != nil {
			continue
		}
		r.re = re
		out = append(out, r)
	}
	return out
}

// ignored 判断一个相对路径是否被忽略。isDir 必须是「这条路径本身是不是目录」：
// 目录规则（尾 /）只命中目录，不命中同名文件。
func (m *ignoreMatcher) ignored(rel string, isDir bool) bool {
	if m == nil || len(m.rules) == 0 {
		return false
	}
	rel = toSlashRel(rel)
	if rel == "" || rel == "." {
		return false
	}
	got := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		target := rel
		if r.nameOnly {
			target = path.Base(rel)
		}
		if !r.re.MatchString(target) {
			continue
		}
		got = !r.negate
	}
	return got
}

// nameGlob 用户显式填的包含/排除模式。不带 / 的模式只比对文件名
// （`*.ts` 能命中 `src/a.ts`），带 / 的从根算起锚定 —— 与 .gitignore 同一套直觉。
type nameGlob struct {
	re       *regexp.Regexp
	nameOnly bool
}

func (g nameGlob) match(rel string) bool {
	rel = toSlashRel(rel)
	if g.nameOnly {
		return g.re.MatchString(path.Base(rel))
	}
	return g.re.MatchString(rel)
}

// treeFilter 遍历时的过滤条件。nil 表示不过滤 —— walkTree 对 nil 的行为与
// 加这个参数之前完全一致，现有调用点语义不变。
type treeFilter struct {
	ignore  *ignoreMatcher
	include []nameGlob
	exclude []nameGlob
}

// newTreeFilter 组装过滤条件。include/exclude 是逗号/空白分隔的模式串。
func newTreeFilter(root, include, exclude string, respectGitignore bool) *treeFilter {
	f := &treeFilter{}
	if respectGitignore {
		f.ignore = loadGitignore(root)
	}
	f.include = compileGlobs(splitPatterns(include))
	f.exclude = compileGlobs(splitPatterns(exclude))
	if f.ignore == nil && len(f.include) == 0 && len(f.exclude) == 0 {
		return nil
	}
	return f
}

// skipDir 目录是否需要整棵剪掉。
//
// 不在这里应用 include：一个目录「不符合 include」不等于它里面的文件都不符合
// （include 通常写的是文件名模式），剪掉会漏掉命中。
func (f *treeFilter) skipDir(rel string) bool {
	if f == nil {
		return false
	}
	if f.ignore.ignored(rel, true) {
		return true
	}
	for _, g := range f.exclude {
		if g.match(rel) {
			return true
		}
	}
	return false
}

func (f *treeFilter) skipFile(rel string) bool {
	if f == nil {
		return false
	}
	if f.ignore.ignored(rel, false) {
		return true
	}
	for _, g := range f.exclude {
		if g.match(rel) {
			return true
		}
	}
	if len(f.include) == 0 {
		return false
	}
	for _, g := range f.include {
		if g.match(rel) {
			return false
		}
	}
	return true
}

func compileGlobs(patterns []string) []nameGlob {
	out := make([]nameGlob, 0, len(patterns))
	for _, p := range patterns {
		nameOnly := !strings.Contains(strings.TrimPrefix(p, "/"), "/")
		re, err := globToRegexp(strings.TrimPrefix(p, "/"))
		if err != nil {
			continue
		}
		out = append(out, nameGlob{re: re, nameOnly: nameOnly})
	}
	return out
}

// splitPatterns 逗号或空白分隔。用户从别处粘一条 `src/*.go, !test` 是很常见的输入。
func splitPatterns(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// globToRegexp 把 shell 风格的模式翻成正则。
//
// 不用 path.Match：它不支持 `**`，而 `src/**/*.go` 是用户第一个会写的模式。
// `*` / `?` 不跨 /（与 shell 和 git 一致），只有 `**` 能跨。
func globToRegexp(pat string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pat); i++ {
		c := pat[i]
		switch c {
		case '*':
			if i+1 < len(pat) && pat[i+1] == '*' {
				i++
				// `**/` 允许零层：`src/**/*.go` 要能命中 `src/a.go`
				if i+1 < len(pat) && pat[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			j := i + 1
			for j < len(pat) && pat[j] != ']' {
				j++
			}
			if j < len(pat) {
				b.WriteString(pat[i : j+1])
				i = j
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

func toSlashRel(rel string) string {
	if strings.Contains(rel, `\`) {
		return filepath.ToSlash(rel)
	}
	return rel
}
