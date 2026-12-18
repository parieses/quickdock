package editor

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"quickdock/services"
)

// editorSearchOptions 搜索参数。做成一个结构而不是七八个位置参数：
// 参数会继续长（替换、按文件类型过滤…），位置参数每加一个都要动绑定和所有调用点。
type editorSearchOptions struct {
	Query            string `json:"query"`
	CaseSensitive    bool   `json:"caseSensitive"`
	WholeWord        bool   `json:"wholeWord"`
	Regex            bool   `json:"regex"`
	Include          string `json:"include"`
	Exclude          string `json:"exclude"`
	RespectGitignore bool   `json:"respectGitignore"`
}

// editorSearchHit 一条命中。Col 是 1 基的 rune 列号。
type editorSearchHit struct {
	Line int    `json:"line"`
	Col  int    `json:"col"`
	Text string `json:"text"`
}

type editorSearchFile struct {
	Path    string            `json:"path"`
	Rel     string            `json:"rel"`
	Matches []editorSearchHit `json:"matches"`
}

type editorSearchResult struct {
	Root      string             `json:"root"`
	Query     string             `json:"query"`
	Files     []editorSearchFile `json:"files"`
	Total     int                `json:"total"`
	Scanned   int                `json:"scanned"`
	Truncated bool               `json:"truncated"`
}

// textMatcher 编译好的行匹配器。
//
// 大小写不敏感一律走 `(?i)` 前缀，**不要 ToLower**：ToLower 会改变字符串长度
// （土耳其 İ、德文 ß 等），拿它算出来的字节偏移去切原文，列号会偏，跳过去光标
// 落在词尾后面——中文行里这个错误尤其明显。
type textMatcher struct {
	re *regexp.Regexp
	// 普通的区分大小写字面搜索走 strings.Index，避免把整份文件拆行并为每行调用 regexp。
	literal     string
	fastLiteral bool
	// multiPerLine 正则模式下同一行的多次命中都要记：`(\w+)\.` 在一行里出现两次时
	// 只记第一条，界面上就少一个可点的跳转目标，而用户会以为搜索漏了。
	multiPerLine bool
}

func newTextMatcher(q string, opts editorSearchOptions) (*textMatcher, error) {
	fastLiteral := !opts.Regex && opts.CaseSensitive && !opts.WholeWord
	var re *regexp.Regexp
	if !fastLiteral {
		var err error
		re, err = compileText(q, opts, false)
		if err != nil {
			return nil, err
		}
	}
	return &textMatcher{
		re:           re,
		literal:      q,
		fastLiteral:  fastLiteral,
		multiPerLine: opts.Regex,
	}, nil
}

// compileText 组装最终正则。
//
// multiline 只给跨文件替换用：那边是在整篇文本上替换，`^` / `$` 若不带上 m 标志
// 就只匹配文件头尾，而搜索面板是按行匹配的——两处语义不一致时，用户看到的预览
// 和实际被改的位置会错开。
func compileText(q string, opts editorSearchOptions, multiline bool) (*regexp.Regexp, error) {
	pat := q
	if !opts.Regex {
		pat = regexp.QuoteMeta(q)
	}
	if opts.WholeWord {
		// \b 是 ASCII 词边界：非 ASCII 一律当「非词字符」，所以 `中文foo` 里 foo
		// 左侧仍算边界，而 `这是一个词` 里搜 `一个` 配整词永远不命中（两侧都是汉字的
		// 情况没有边界）。这是 Go regexp 的既定语义，与「整词」想保护的场景一致：
		// 它守的是代码标识符，不是自然语言分词。
		pat = `\b(?:` + pat + `)\b`
	}
	flags := ""
	if !opts.CaseSensitive {
		flags += "i"
	}
	if multiline {
		flags += "m"
	}
	if flags != "" {
		pat = "(?" + flags + ")" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, newErr(CodeInvalidInput, "正则表达式无效："+err.Error())
	}
	return re, nil
}

// EditorSearch 在目录内按文本搜索，返回按文件分组的命中行。
//
// 搜索在 Go 侧做有两个原因：一是只把命中的那几行送回前端，不必把整个目录的
// 内容搬进 WebView；二是遍历 + 解码在绑定方法里天然不阻塞界面。
func (s *EditorService) EditorSearch(root string, opts editorSearchOptions) *services.ApiResult {
	q := strings.TrimSpace(opts.Query)
	if q == "" {
		return fail(CodeInvalidInput, "搜索内容不能为空")
	}
	matcher, err := newTextMatcher(q, opts)
	if err != nil {
		return failErr(err)
	}
	norm, err := s.prepareRoot(root)
	if err != nil {
		return failErr(err)
	}
	filter := newTreeFilter(norm, opts.Include, opts.Exclude, opts.RespectGitignore)

	// 这一趟的代号。下一次 EditorSearch 会把它顶掉，下面回调里据此提前收手。
	myGen := s.searchGen.Add(1)

	res := editorSearchResult{Root: norm, Query: q, Files: []editorSearchFile{}}
	_ = walkTree(norm, false, filter, func(p string, d fs.DirEntry) bool {
		// 已经有更新的搜索在跑：别再读完剩下的目录了。返回 false 让 WalkDir
		// 尽快退出（它只会在下一个条目上再回调一次）。
		if s.searchGen.Load() != myGen {
			res.Truncated = true
			return false
		}
		if res.Scanned >= maxSearchFiles {
			res.Truncated = true
			return false
		}
		res.Scanned++
		info, ierr := d.Info()
		if ierr != nil || info.Size() == 0 || info.Size() > maxScanBytes {
			return true
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			return true
		}
		// 二进制与解不出的编码一律跳过：搜出来的乱码行没有意义，
		// 而「读不懂就跳过」正是 EditorRead 拒绝打开的同一条口径。
		if looksBinary(raw) {
			return true
		}
		text, _, derr := decodeText(raw)
		if derr != nil {
			return true
		}
		matches := matchLines(text, matcher)
		if len(matches) == 0 {
			return true
		}
		rel, rerr := filepath.Rel(norm, p)
		if rerr != nil {
			rel = p
		}
		res.Files = append(res.Files, editorSearchFile{
			Path:    p,
			Rel:     filepath.ToSlash(rel),
			Matches: matches,
		})
		res.Total += len(matches)
		if res.Total >= maxSearchHits {
			res.Truncated = true
			return false
		}
		return true
	})
	sort.Slice(res.Files, func(i, j int) bool {
		return strings.ToLower(res.Files[i].Rel) < strings.ToLower(res.Files[j].Rel)
	})
	return services.Ok(res)
}

// matchLines 逐行找命中（每文件上限 maxFileHits）。
//
// 字面量模式一行只记第一次出现：搜索结果里同一行重复四五条，用户还得自己挑，
// 而跳转目标其实完全一样。正则模式例外，见 multiPerLine 的注释。
func matchLines(text string, m *textMatcher) []editorSearchHit {
	out := make([]editorSearchHit, 0, 4)
	lineNo, start := 1, 0
	for start <= len(text) {
		next := strings.IndexByte(text[start:], '\n')
		end := len(text)
		if next >= 0 {
			end = start + next
		}
		line := text[start:end]
		// 先统一 CRLF：不解的话行尾会带一个 \r，preview 里看不出但复制出去有。
		if strings.HasSuffix(line, "\r") {
			line = line[:len(line)-1]
		}
		if m.fastLiteral {
			if at := strings.Index(line, m.literal); at >= 0 {
				out = appendLineHit(out, line, lineNo, at)
			}
		} else if m.multiPerLine {
			for _, loc := range m.re.FindAllStringIndex(line, -1) {
				// 空匹配会在每行每个位置出现，跳过没有内容的命中。
				if loc[0] != loc[1] {
					out = appendLineHit(out, line, lineNo, loc[0])
					if len(out) >= maxFileHits {
						return out
					}
				}
			}
		} else if loc := m.re.FindStringIndex(line); loc != nil && loc[0] != loc[1] {
			// 搜索模式每行只保留一个命中；FindStringIndex 不创建命中切片。
			out = appendLineHit(out, line, lineNo, loc[0])
		}
		if len(out) >= maxFileHits {
			return out
		}
		if next < 0 {
			break
		}
		start = end + 1
		lineNo++
	}
	return out
}

func appendLineHit(out []editorSearchHit, line string, lineNo, byteCol int) []editorSearchHit {
	return append(out, editorSearchHit{
		Line: lineNo,
		Col:  utf8.RuneCountInString(line[:byteCol]) + 1,
		Text: previewLine(line),
	})
}

// previewLine 去掉缩进与行尾，过长的行截断并加省略号。
func previewLine(line string) string {
	s := strings.TrimSpace(line)
	if s == "" {
		return s
	}
	if utf8.RuneCountInString(s) <= maxPreviewRune {
		return s
	}
	r := []rune(s)
	return string(r[:maxPreviewRune]) + "…"
}
