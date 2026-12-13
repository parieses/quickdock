package editor

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"quickdock/internal/lock"
	"quickdock/services"
)

// 跨文件替换。
//
// 这是整个编辑器里唯一会「一次改很多文件」的动作，所以口径与单文件保存必须一致：
// 逐文件原子写、按原编码与原换行写回、跳过读不懂的文件、跳过有未保存改动的文件。
//
// 明确不做全局回滚：拿一份备份目录做回滚，要么在别处留一堆副本让用户自己清理，
// 要么回滚本身也会失败（同一个磁盘、同一批权限），最后变成「改了一半、还不知道
// 哪一半」。可恢复性交给逐文件原子写 + git（这一步本来就会有 diff）+ 明确的失败
// 清单，比一个会半路失败的撤销更诚实。

// editorReplaceOptions 替换参数。前三项与 editorSearchOptions 同义，
// 前端一次请求里两边共用同一份开关。
type editorReplaceOptions struct {
	Query            string `json:"query"`
	Replacement      string `json:"replacement"`
	CaseSensitive    bool   `json:"caseSensitive"`
	WholeWord        bool   `json:"wholeWord"`
	Regex            bool   `json:"regex"`
	Include          string `json:"include"`
	Exclude          string `json:"exclude"`
	RespectGitignore bool   `json:"respectGitignore"`
	DryRun           bool   `json:"dryRun"`
	// Skip 有未保存改动的标签路径。它们一律不动：用户正在写的内容优先，
	// 而且替换完会连带刷新那些标签，覆盖未保存内容是不可接受的。
	Skip []string `json:"skip"`
}

// 单文件状态。前端按 status 决定列表里怎么标色，不要去匹配 message 文本。
const (
	replaceChanged     = "changed"
	replaceWouldChange = "would-change"
	replaceSkipDirty   = "skip-dirty"
	replaceFailed      = "failed"
)

type editorReplaceFile struct {
	Path    string `json:"path"`
	Rel     string `json:"rel"`
	Count   int    `json:"count"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type editorReplaceResult struct {
	Root      string              `json:"root"`
	Query     string              `json:"query"`
	Files     []editorReplaceFile `json:"files"`
	Changed   int                 `json:"changed"`
	Hits      int                 `json:"hits"`
	Skipped   int                 `json:"skipped"`
	Failed    int                 `json:"failed"`
	DryRun    bool                `json:"dryRun"`
	Truncated bool                `json:"truncated"`
}

// EditorReplaceInFiles 在整个目录里替换文本。
//
// dryRun=true 只统计不改盘：界面先拿它做「将修改 N 个文件」的确认，用户在确认框里
// 看到的是真实数字，而不是把「预计」和「实际」做成两个不同的接口各算一遍。
func (s *EditorService) EditorReplaceInFiles(root string, opts editorReplaceOptions) *services.ApiResult {
	q := strings.TrimSpace(opts.Query)
	if q == "" {
		return fail(CodeInvalidInput, "搜索内容不能为空")
	}
	if !opts.DryRun && lock.IsLocked() {
		return fail(CodeLocked, "应用已锁定，不能写文件")
	}
	re, err := compileText(q, editorSearchOptions{
		Query:         q,
		CaseSensitive: opts.CaseSensitive,
		WholeWord:     opts.WholeWord,
		Regex:         opts.Regex,
	}, true)
	if err != nil {
		return failErr(err)
	}
	norm, err := s.prepareRoot(root)
	if err != nil {
		return failErr(err)
	}
	filter := newTreeFilter(norm, opts.Include, opts.Exclude, opts.RespectGitignore)

	skip := make([]string, 0, len(opts.Skip))
	for _, p := range opts.Skip {
		if n, nerr := normalizePath(p); nerr == nil {
			skip = append(skip, n)
		}
	}
	isSkipped := func(p string) bool {
		for _, sk := range skip {
			if samePath(sk, p) {
				return true
			}
		}
		return false
	}

	res := editorReplaceResult{Root: norm, Query: q, Files: []editorReplaceFile{}, DryRun: opts.DryRun}
	scanned := 0
	_ = walkTree(norm, false, filter, func(p string, d fs.DirEntry) bool {
		if scanned >= maxSearchFiles {
			res.Truncated = true
			return false
		}
		scanned++
		info, ierr := d.Info()
		if ierr != nil || info.Size() == 0 || info.Size() > maxScanBytes {
			return true
		}
		rel, _ := filepath.Rel(norm, p)
		relSlash := filepath.ToSlash(rel)
		if isSkipped(p) {
			// 只有真命中的才值得占一行提示，没命中的文件不必出现在清单里
			if countInFile(p, re) > 0 {
				res.Files = append(res.Files, editorReplaceFile{
					Path: p, Rel: relSlash, Status: replaceSkipDirty,
				})
				res.Skipped++
			}
			return true
		}
		f := s.replaceOne(p, relSlash, re, opts)
		if f == nil {
			return true
		}
		res.Files = append(res.Files, *f)
		switch f.Status {
		case replaceChanged, replaceWouldChange:
			res.Changed++
			res.Hits += f.Count
		case replaceFailed:
			res.Failed++
		default:
			res.Skipped++
		}
		return true
	})
	return services.Ok(res)
}

// countInFile 只数命中数，用于「这个被跳过的文件里其实有命中」提示。
// 读不懂的文件返回 0，与真正替换时的跳过条件保持一致。
func countInFile(p string, re *regexp.Regexp) int {
	raw, err := os.ReadFile(p)
	if err != nil || looksBinary(raw) {
		return 0
	}
	text, _, derr := decodeText(raw)
	if derr != nil {
		return 0
	}
	n := 0
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if loc[0] != loc[1] {
			n++
		}
	}
	return n
}

// replaceOne 处理单个文件。返回 nil 表示「没有命中」，不占结果行。
//
// 失败也作为一条结果返回：跨文件操作最怕的是「五个文件失败了但界面只说成功」。
func (s *EditorService) replaceOne(p, rel string, re *regexp.Regexp, opts editorReplaceOptions) *editorReplaceFile {
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	if looksBinary(raw) {
		return nil
	}
	text, enc, derr := decodeText(raw)
	if derr != nil {
		return nil
	}
	count := 0
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if loc[0] != loc[1] {
			count++
		}
	}
	if count == 0 {
		return nil
	}
	if opts.DryRun {
		return &editorReplaceFile{Path: p, Rel: rel, Count: count, Status: replaceWouldChange}
	}

	out := re.ReplaceAllString(text, replacementTemplate(opts.Replacement, opts.Regex))
	if out == text {
		return nil
	}
	body, eerr := encodeText(out, enc)
	if eerr != nil {
		return &editorReplaceFile{
			Path: p, Rel: rel, Count: count, Status: replaceFailed,
			Message: "当前编码无法表示替换后的字符（" + enc + "），请先另存为 UTF-8",
		}
	}
	st, serr := os.Stat(p)
	if serr != nil {
		return &editorReplaceFile{Path: p, Rel: rel, Count: count, Status: replaceFailed, Message: "读取文件状态失败"}
	}
	if werr := atomicWrite(p, body, st.Mode().Perm()); werr != nil {
		return &editorReplaceFile{Path: p, Rel: rel, Count: count, Status: replaceFailed, Message: werr.Error()}
	}
	// 文件在磁盘上已经换了内容，留着的恢复副本只会在下次启动时冒充「未保存改动」
	_ = removeRecovery(p)
	return &editorReplaceFile{Path: p, Rel: rel, Count: count, Status: replaceChanged}
}

// replacementTemplate 把用户输入翻成 Go 的替换模板。
//
// 两处差异必须抹平，否则「预览能搜到、替换就变样」：
//   - 字面量模式：`$` 在 Go 模板里是变量前缀，必须写成 `$$` 才是字面美元；
//   - 正则模式：`$&`（JS 的「整段匹配」）在 Go 里没有这个写法，等价物是 `$0`。
//
// 正则模式下 `$1` / `$0` / `$$` 与 Go 原生语义一致；`\n` 之类的字面反斜杠不会被解释，
// 保持「粘贴什么就替换成什么」。
func replacementTemplate(repl string, isRegex bool) string {
	if !isRegex {
		return strings.ReplaceAll(repl, "$", "$$")
	}
	out := strings.ReplaceAll(repl, "$&", "$0")
	return out
}
