package mcp

// code_symbols：代码符号理解（定义 + 引用 + 用法 + 大纲）。
//
// 与 file_grep 的区别：grep 回答「哪些行包含这段文本」，本工具回答「这个
// 标识符在哪定义、长什么样、哪里被真正调用」。Go 文件用 go/parser 真 AST
// 判定定义并给出签名/文档/用法，注释与字符串里的 func 字样不再误报；
// 其它语言按扩展名套定义模式（TS 的 function/class/interface、Python 的
// def/class……）。这不是完整 LSP：不接 gopls/tsserver，不提供补全与跳转，
// 换来的是零依赖、全语言可用、离线可跑。Go 文件语法不完整时回退正则。
//
// 一次调用可以查多个符号（symbols[]）共享一次目录遍历；file 参数把范围
// 收窄到一个文件；outline 模式列文件全部顶层符号；renameTo 只产出编辑
// 预览，不落盘、不绕过 file_edit 的审批。
//
// 只读（LevelRead），范围策略与 file_read/file_grep 完全一致：
// 内置 AI 受对话工作目录约束（_scope），外部 MCP 客户端走读白名单。

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"quickdock/internal/fsguard"
	"quickdock/internal/logger"
	mcpsrv "quickdock/internal/mcp"
)

const (
	symDefLimit     = 60              // 每个符号的定义最多返回条数
	symRefLimit     = 150             // 每个符号的引用最多返回条数
	symMaxFileBytes = 1 << 20         // 单文件超过 1MB 不扫
	symMaxFiles     = 4000            // 单次最多打开的文件数（所有符号共享）
	symBudget       = 6 * time.Second // 总体时间预算（所有符号共享）
	symLineMaxRune  = 300             // 单行截断长度
)

// symbolExts 算源码的扩展名集合：不在集合里的文件直接跳过（配置、日志、
// 打包产物里命中一个标识符对「符号理解」没有意义，还烧预算）。
func symbolExts() map[string]bool {
	m := map[string]bool{}
	for _, ext := range []string{
		".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte",
		".py", ".php", ".rs", ".java", ".kt", ".kts", ".swift", ".dart",
		".c", ".h", ".cpp", ".hpp", ".cc", ".hh", ".cs", ".rb", ".scala", ".zig",
	} {
		m[ext] = true
	}
	return m
}

// symbolDefPatterns 按扩展名编译「定义」判定正则。未知扩展名返回 nil——
// 那类文件仍参与引用统计（匹配到了算引用），只是不判定义。
func symbolDefPatterns(ext, sym string) []*regexp.Regexp {
	q := regexp.QuoteMeta(sym)
	var exprs []string
	switch ext {
	case ".go":
		exprs = []string{
			"func\\s+(\\([^)]*\\)\\s*)?" + q + "\\s*\\(", // 函数与方法（含指针接收者）
			"type\\s+" + q + "\\b",                       // 类型 / struct / interface
			"const\\s+" + q + "\\b",
			"var\\s+" + q + "\\s*=",
		}
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte":
		exprs = []string{
			"function\\s+" + q + "\\s*\\(",
			"class\\s+" + q + "\\b",
			"interface\\s+" + q + "\\b",
			"enum\\s+" + q + "\\b",
			"type\\s+" + q + "\\s*[=;]",
			"(const|let|var)\\s+" + q + "\\s*[:=]",
		}
	case ".py":
		exprs = []string{"def\\s+" + q + "\\s*\\(", "class\\s+" + q + "\\b"}
	case ".php":
		exprs = []string{
			"function\\s+" + q + "\\s*\\(",
			"(class|interface|trait)\\s+" + q + "\\b",
			"const\\s+" + q + "\\s*=",
		}
	case ".rs":
		exprs = []string{
			"fn\\s+" + q + "\\b",
			"(struct|enum|trait)\\s+" + q + "\\b",
			"type\\s+" + q + "\\s*=",
			"const\\s+" + q + "\\s*:",
		}
	case ".java", ".kt", ".kts", ".cs", ".scala", ".swift", ".dart":
		exprs = []string{
			"(class|interface|enum)\\s+" + q + "\\b",
			"(public|private|protected|static|final)\\s[^;{]*\\b" + q + "\\s*\\(",
			"(val|var|let|const)\\s+" + q + "\\s*[:=]",
		}
	case ".c", ".h", ".cpp", ".hpp", ".cc", ".hh":
		exprs = []string{
			"(class|struct|enum|union)\\s+" + q + "\\b",
			"typedef[^;{]*\\b" + q + "\\b",
			"\\b" + q + "\\s*\\([^;)]*\\)\\s*\\{", // 函数定义：名字(参数) 后面直接跟 {
		}
	default:
		return nil
	}
	out := make([]*regexp.Regexp, 0, len(exprs))
	for _, e := range exprs {
		if re, err := regexp.Compile(e); err == nil {
			out = append(out, re)
		}
	}
	return out
}

// argStrList 读字符串数组参数。模型偶尔会把数组写成逗号分隔的字符串，
// 两种都收；元素去空白、去空串，由调用方去重。
func argStrList(args map[string]any, key string) []string {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return strings.Split(v, ",")
	}
	return nil
}

func registerSymbolTool(s *MCPService, r *toolRegistrar) {
	r.add(func(args map[string]any) (any, error) {
		syms := argStrList(args, "symbols")
		if one := strings.TrimSpace(mcpsrv.Arg(args, "symbol")); one != "" {
			syms = append([]string{one}, syms...)
		}
		seen := map[string]bool{}
		uniq := make([]string, 0, len(syms))
		for _, raw := range syms {
			sym := strings.TrimSpace(raw)
			if sym == "" || seen[sym] {
				continue
			}
			if n := len([]rune(sym)); n > 128 {
				return nil, errors.New("符号名过长（上限 128 字符）——要按片段搜请用 file_grep")
			}
			seen[sym] = true
			uniq = append(uniq, sym)
		}
		outline := mcpsrv.ArgBool(args, "outline")
		if outline && len(uniq) > 0 {
			return nil, errors.New("outline 模式会列出文件里全部符号，不要再传 symbol/symbols")
		}
		if outline && strings.TrimSpace(mcpsrv.Arg(args, "file")) == "" {
			return nil, errors.New("outline 模式需配合 file 指定一个 Go 文件（避免整库大纲冲爆预算）")
		}
		if !outline && len(uniq) == 0 {
			return nil, errors.New("缺少参数 symbol 或 symbols（要查的标识符名）")
		}
		kind := strings.TrimSpace(mcpsrv.Arg(args, "kind"))
		switch kind {
		case "", "definitions", "references", "callers", "both":
		default:
			kind = "both"
		}

		fileArg := strings.TrimSpace(mcpsrv.Arg(args, "file"))
		singleFile := fileArg != ""
		pathKey := "path"
		if singleFile {
			pathKey = "file"
		}
		root, err := fsguard.ResolveReadScopedExtra(dbOf(s), mcpsrv.PathArg(args, pathKey),
			mcpsrv.Scope(args), mcpsrv.Allowed(args), singleFile)
		if err != nil {
			return nil, err
		}
		return symbolScanMulti(root, uniq, kind, scanOpts{
			singleFile: singleFile,
			outline:    outline,
			renameTo:   strings.TrimSpace(mcpsrv.Arg(args, "renameTo")),
		})
	}, mcpsrv.LevelRead, "code_symbols",
		"查代码标识符（函数/类/结构体/变量）的定义与引用，返回 path:line、命中行、定义项的 symbolType（func/method/type/const/var）、"+
			"签名与文档注释，以及引用项的 usage（call/assign/type/other）。"+
			"Go 文件用真 AST 解析（go/parser），能精确区分注释里的假定义和真正的调用；"+
			"其它语言按定义模式（TS 的 function/class/interface、Python 的 def/class、PHP/Rust/Java/C 系都有）识别。"+
			"顶层的 kind 是查询范围（definitions/references/callers/both），不是符号类型，别混用；"+
			"symbols[] 可一次查多个符号（共享一次扫描）；file 精确到一个文件；"+
			"outline=true 不传符号时列文件全部顶层符号；renameTo 只产出编辑预览、不修改文件。"+
			"自动跳过 .git/node_modules/dist 等目录，只扫源码扩展名，有文件数/时间预算（触发上限会在 truncatedNote 说明）。"+
			"想知道「改这个函数会影响哪里」「这个类型在哪声明的」时用它；不知道符号叫什么、想按内容模糊找时用 file_grep",
		nil,
		map[string]any{
			"symbol":   mcpsrv.Str("可选。单个标识符名（如 readFileText、AgentRunReq）。精确名字匹配，不是子串搜索；批量请用 symbols"),
			"symbols":  mcpsrv.StrArr("可选。一次查多个标识符，共享一次目录遍历；与 symbol 可同时给，会合并去重"),
			"kind":     mcpsrv.Str("可选。查询范围：definitions=只要定义；references=只要引用；callers=只要真正调用的行；both=都要（默认）。结果顶层同名字段回显此值；命中项的类型看 symbolType"),
			"path":     mcpsrv.Str("可选。从哪个目录开始扫：绝对路径或相对当前工作目录。默认当前工作目录"),
			"file":     mcpsrv.Str("可选。精确指定一个源码文件（绝对路径或相对当前工作目录）。给了就只扫这个文件，忽略 path"),
			"outline":  mcpsrv.Bool("可选。true=不查符号，列出 file 里所有顶层符号（含类型/方法/签名/文档）。需配合 file，不要传 symbol"),
			"renameTo": mcpsrv.Str("可选。新名字。给出后返回 {path,line,old,new} 编辑预览清单；不会修改任何文件，用 file_edit 应用时走原有审批"),
		})
}

type scanOpts struct {
	singleFile bool
	outline    bool
	renameTo   string
}

// hit 一条命中。symbolType 只在定义项上有；usage 只在引用项上有。
type hit struct {
	path       string
	line       int
	text       string
	symbolType string
	signature  string
	doc        string
	usage      string
}

type symbolResult struct {
	sym  string
	defs []hit
	refs []hit
}

// symbolScan 保留旧签名，供既有调用方与测试用。
func symbolScan(root, sym, kind string) (any, error) {
	return symbolScanMulti(root, []string{sym}, kind, scanOpts{})
}

// symbolScanMulti 在目录树（或单个文件）里扫一批标识符的定义与引用。
// 预算与文件数是全局共享的，符号级上限各自独立——一个符号扫满了不会
// 截断其它符号的结果。
func symbolScanMulti(root string, syms []string, kind string, opts scanOpts) (any, error) {
	wantDefs := kind != "references" && kind != "callers"
	wantRefs := kind != "definitions"
	callersOnly := kind == "callers"

	refRe := make(map[string]*regexp.Regexp, len(syms))
	callRe := make(map[string]*regexp.Regexp, len(syms))
	for _, sym := range syms {
		q := regexp.QuoteMeta(sym)
		ref, err := regexp.Compile(`\b` + q + `\b`)
		if err != nil {
			return nil, fmt.Errorf("符号 %q 不是可匹配的标识符：%w", sym, err)
		}
		call, err := regexp.Compile(`\b` + q + `\s*\(`)
		if err != nil {
			return nil, fmt.Errorf("符号 %q 不是可匹配的标识符：%w", sym, err)
		}
		refRe[sym] = ref
		callRe[sym] = call
	}
	exts := symbolExts()
	deadline := time.Now().Add(symBudget)
	results := make([]symbolResult, len(syms))
	for i, sym := range syms {
		results[i].sym = sym
	}
	var outlines []astOutline
	scanned, stopped := 0, ""

	// 定义模式按「扩展名 + 符号」缓存：几百个文件上重复编译是纯浪费。
	defCache := map[string][]*regexp.Regexp{}
	getDefRes := func(ext, sym string) []*regexp.Regexp {
		cacheKey := ext + "\x00" + sym
		if v, ok := defCache[cacheKey]; ok {
			return v
		}
		v := symbolDefPatterns(ext, sym)
		defCache[cacheKey] = v
		return v
	}

	// process 处理一个文件；返回 false 表示预算耗尽、应终止整次遍历。
	process := func(path string, size int64) bool {
		if time.Now().After(deadline) {
			stopped = "已达时间预算（" + fmt.Sprint(int(symBudget.Seconds())) + " 秒），结果不完整；请缩小范围"
			return false
		}
		ext := strings.ToLower(filepath.Ext(path))
		if !exts[ext] {
			return true
		}
		if scanned >= symMaxFiles {
			stopped = "已到文件数上限（" + fmt.Sprint(symMaxFiles) + " 个），结果不完整；请缩小范围"
			return false
		}
		if size > symMaxFileBytes {
			return true
		}
		scanned++
		data, rerr := os.ReadFile(path)
		if rerr != nil || bytes.IndexByte(data, 0) >= 0 {
			return true // 读不了或二进制：跳过
		}

		var info *astInfo
		if ext == ".go" {
			if ai, ok := parseGoAST(data, syms, opts.outline); ok {
				info = ai
				outlines = append(outlines, ai.outline...)
			}
		}
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimRight(line, "\r")
			for si, sym := range syms {
				if !refRe[sym].MatchString(line) {
					continue
				}
				r := &results[si]
				isDef := false
				h := hit{path: path, line: i + 1,
					text: mcpsrv.TruncateRunes(strings.TrimSpace(line), symLineMaxRune)}
				if info != nil {
					// AST 解析成功：只认 AST 标出的定义行，注释里的
					// "func Foo" 不再被误判成定义。
					if def, ok := info.defs[sym][i+1]; ok {
						isDef = true
						h.symbolType, h.signature, h.doc = def.kind, def.signature, def.doc
					}
					h.usage = info.usage[sym][i+1]
				} else {
					// 非 Go 或语法错误：回退正则。
					for _, dre := range getDefRes(ext, sym) {
						if dre.MatchString(line) {
							isDef = true
							break
						}
					}
					if wantRefs && !isDef && callRe[sym].MatchString(line) {
						h.usage = "call"
					}
				}
				if isDef {
					if wantDefs && len(r.defs) < symDefLimit {
						r.defs = append(r.defs, h)
					}
				} else if wantRefs && len(r.refs) < symRefLimit {
					if callersOnly && h.usage != "call" {
						continue
					}
					r.refs = append(r.refs, h)
				}
			}
		}
		// 单符号时保留原来的「到顶即停」省时间；多符号不能这么做。
		if len(syms) == 1 {
			r := results[0]
			if len(r.defs) >= symDefLimit && !wantRefs {
				stopped = "已到定义上限（" + fmt.Sprint(symDefLimit) + " 条）"
				return false
			}
			if len(r.refs) >= symRefLimit && !wantDefs {
				stopped = "已到引用上限（" + fmt.Sprint(symRefLimit) + " 条）"
				return false
			}
		}
		return true
	}

	if opts.singleFile {
		st, err := os.Stat(root)
		if err != nil || st.IsDir() {
			return nil, fmt.Errorf("file 指向的不是可读文件：%s", root)
		}
		process(root, st.Size())
	} else {
		walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil // 单个目录/文件不可读（权限）时继续
			}
			if d.IsDir() {
				if path != root && fsguard.SkipDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			if !process(path, info.Size()) {
				return filepath.SkipAll
			}
			return nil
		})
		if walkErr != nil && !errors.Is(walkErr, filepath.SkipAll) {
			return nil, fmt.Errorf("遍历目录失败：%w", walkErr)
		}
	}
	if stopped == "" {
		full := false
		for _, r := range results {
			if len(r.defs) >= symDefLimit || len(r.refs) >= symRefLimit {
				full = true
			}
		}
		if full {
			stopped = "定义或引用其一已达上限，另一侧完整"
		}
	}

	toList := func(hits []hit) []map[string]any {
		out := make([]map[string]any, 0, len(hits))
		for _, h := range hits {
			item := map[string]any{"path": h.path, "line": h.line, "text": h.text}
			if h.symbolType != "" {
				// 新字段名 symbolType 才是「符号类型」；顶层 kind 是查询范围。
				// 旧的命中项 kind 作为别名留一版，避免调用方突然拿不到。
				item["symbolType"] = h.symbolType
				item["kind"] = h.symbolType
			}
			if h.signature != "" {
				item["signature"] = h.signature
			}
			if h.doc != "" {
				item["doc"] = h.doc
			}
			if h.usage != "" {
				item["usage"] = h.usage
			}
			out = append(out, item)
		}
		return out
	}

	resultList := make([]map[string]any, 0, len(results))
	for _, r := range results {
		item := map[string]any{"symbol": r.sym}
		if wantDefs {
			item["definitions"] = toList(r.defs)
			item["definitionCount"] = len(r.defs)
		}
		if wantRefs {
			item["references"] = toList(r.refs)
			item["referenceCount"] = len(r.refs)
		}
		resultList = append(resultList, item)
	}
	logger.I("[mcp] code_symbols %v in %s（扫 %d 个文件）", syms, root, scanned)

	res := map[string]any{
		"symbols":       syms,
		"kind":          kind,
		"path":          root,
		"scannedFiles":  scanned,
		"truncated":     stopped != "",
		"truncatedNote": stopped,
		"results":       resultList,
	}
	// 单符号旧结构原样保留：调用方不用改。
	if len(results) == 1 {
		r := results[0]
		res["symbol"] = r.sym
		if wantDefs {
			res["definitions"] = toList(r.defs)
			res["definitionCount"] = len(r.defs)
		}
		if wantRefs {
			res["references"] = toList(r.refs)
			res["referenceCount"] = len(r.refs)
		}
	}
	if opts.outline {
		list := make([]map[string]any, 0, len(outlines))
		for _, o := range outlines {
			item := map[string]any{"name": o.name, "symbolType": o.kind, "line": o.line}
			if o.receiver != "" {
				item["receiver"] = o.receiver
			}
			if o.signature != "" {
				item["signature"] = o.signature
			}
			if o.doc != "" {
				item["doc"] = o.doc
			}
			list = append(list, item)
		}
		res["outline"] = list
		res["outlineCount"] = len(list)
		res["outlineNote"] = "仅 Go 文件产出大纲（go/parser 真 AST）；其它语言请用 symbol/symbols 查询"
	}
	if opts.renameTo != "" {
		list := make([]map[string]any, 0)
		for _, r := range results {
			for _, h := range append(append([]hit{}, r.defs...), r.refs...) {
				list = append(list, map[string]any{
					"path": h.path, "line": h.line, "old": r.sym, "new": opts.renameTo,
				})
			}
		}
		res["renamePreview"] = list
		res["renamePreviewCount"] = len(list)
		res["renameNote"] = "仅生成预览，未修改任何文件；确认后用 file_edit 应用（走原有审批）"
	}
	return res, nil
}
