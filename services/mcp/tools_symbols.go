package mcp

// code_symbols：代码符号理解（定义 + 引用）。
//
// 与 file_grep 的区别：grep 回答「哪些行包含这段文本」，本工具回答「这个
// 标识符在哪定义、哪里被引用」。实现按扩展名套定义模式（Go 的 func/type、
// TS 的 function/class/interface、Python 的 def/class……），而不是上一套
// 真正的 LSP/AST：那要按语言接 gopls / tsserver，装不上就让工具消失。
// 正则口径在「定义」上有少量误报（注释里的 func 字样、字符串里的 class），
// 但行文本原样返回，模型自己能辨认；换来的是零依赖、全语言可用。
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
	symDefLimit     = 60              // 定义最多返回条数
	symRefLimit     = 150             // 引用最多返回条数
	symMaxFileBytes = 1 << 20         // 单文件超过 1MB 不扫
	symMaxFiles     = 4000            // 单次最多打开的文件数
	symBudget       = 6 * time.Second // 总体时间预算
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

func registerSymbolTool(s *MCPService, r *toolRegistrar) {
	r.add(func(args map[string]any) (any, error) {
		sym := strings.TrimSpace(mcpsrv.Arg(args, "symbol"))
		if sym == "" {
			return nil, errors.New("缺少参数 symbol（要查的标识符名）")
		}
		if len([]rune(sym)) > 128 {
			return nil, errors.New("symbol 过长（上限 128 字符）——要按片段搜请用 file_grep")
		}
		kind := strings.TrimSpace(mcpsrv.Arg(args, "kind"))
		switch kind {
		case "", "definitions", "references", "both":
		default:
			kind = "both"
		}
		root, err := fsguard.ResolveReadScopedExtra(dbOf(s), mcpsrv.PathArg(args, "path"),
			mcpsrv.Scope(args), mcpsrv.Allowed(args), false)
		if err != nil {
			return nil, err
		}
		return symbolScan(root, sym, kind)
	}, mcpsrv.LevelRead, "code_symbols",
		"查一个代码标识符（函数/类/结构体/变量）的**定义位置与引用位置**，返回 path:line 与命中行。"+
			"按语言套定义模式（Go 的 func/type、TS 的 function/class/interface、Python 的 def/class、PHP/Rust/Java/C 系都有）"+
			"区分「定义」与「普通引用」，比 file_grep 纯文本匹配少一大半噪音。"+
			"自动跳过 .git/node_modules/dist 等目录，只扫源码扩展名，有文件数/时间预算（触发上限会在 truncatedNote 说明）。"+
			"想知道「改这个函数会影响哪里」「这个类型在哪声明的」时用它；不知道符号叫什么、想按内容模糊找时用 file_grep",
		[]string{"symbol"},
		map[string]any{
			"symbol": mcpsrv.Str("标识符名（如 readFileText、AgentRunReq）。精确名字匹配，不是子串搜索"),
			"kind":   mcpsrv.Str("可选。definitions=只要定义；references=只要引用；both=都要（默认）"),
			"path":   mcpsrv.Str("可选。从哪个目录开始扫：绝对路径或相对当前工作目录。默认当前工作目录"),
		})
}

// symbolScan 在目录树里扫一个标识符的定义与引用。
func symbolScan(root, sym, kind string) (any, error) {
	wantDefs := kind != "references"
	wantRefs := kind != "definitions"

	refRe, err := regexp.Compile(`\b` + regexp.QuoteMeta(sym) + `\b`)
	if err != nil {
		return nil, fmt.Errorf("symbol 不是可匹配的标识符：%w", err)
	}
	exts := symbolExts()

	deadline := time.Now().Add(symBudget)
	type hit struct {
		path string
		line int
		text string
	}
	var defs, refs []hit
	scanned, stopped := 0, ""
	// defReCache 编译结果按扩展名缓存：同一扩展名在几百个文件上重复编译是纯浪费。
	defCache := map[string][]*regexp.Regexp{}

	addHit := func(list *[]hit, path string, lineNo int, line string, limit int) bool {
		*list = append(*list, hit{path: path, line: lineNo, text: mcpsrv.TruncateRunes(strings.TrimSpace(line), symLineMaxRune)})
		return len(*list) >= limit
	}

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
		if len(defs) >= symDefLimit && len(refs) >= symRefLimit {
			stopped = "定义与引用都已到上限，结果不完整"
			return filepath.SkipAll
		}
		if time.Now().After(deadline) {
			stopped = "已达时间预算（" + fmt.Sprint(int(symBudget.Seconds())) + " 秒），结果不完整；请缩小 path 范围"
			return filepath.SkipAll
		}
		if !exts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() > symMaxFileBytes {
			return nil
		}
		if scanned >= symMaxFiles {
			stopped = "已到文件数上限（" + fmt.Sprint(symMaxFiles) + " 个），结果不完整；请缩小目录范围"
			return filepath.SkipAll
		}
		scanned++
		data, rerr := os.ReadFile(path)
		if rerr != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil // 读不了或二进制：跳过
		}
		ext := strings.ToLower(filepath.Ext(path))
		defRes := defCache[ext]
		if defRes == nil {
			defRes = symbolDefPatterns(ext, sym)
			defCache[ext] = defRes
		}
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimRight(line, "\r")
			if !refRe.MatchString(line) {
				continue
			}
			// 定义判定 = 任一定义模式命中，**与 kind 无关**：kind=references 时
			// 定义行也不该混进引用名单——「2 处定义 + 27 处引用」才分得清哪些
			// 是声明、哪些是使用。
			isDef := false
			if len(defRes) > 0 {
				for _, re := range defRes {
					if re.MatchString(line) {
						isDef = true
						break
					}
				}
			}
			if isDef {
				if len(defs) < symDefLimit {
					if done := addHit(&defs, path, i+1, line, symDefLimit); done && !wantRefs {
						stopped = "已到定义上限（" + fmt.Sprint(symDefLimit) + " 条）"
						return filepath.SkipAll
					}
				}
			} else if wantRefs && len(refs) < symRefLimit {
				if done := addHit(&refs, path, i+1, line, symRefLimit); done && !wantDefs {
					stopped = "已到引用上限（" + fmt.Sprint(symRefLimit) + " 条）"
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, filepath.SkipAll) {
		return nil, fmt.Errorf("遍历目录失败：%w", walkErr)
	}
	// 截断说明补全：只有单边到顶而另一边没到时，别把整次结果标成 truncated。
	if stopped == "" && (len(defs) >= symDefLimit || len(refs) >= symRefLimit) {
		stopped = "定义或引用其一已达上限，另一侧完整"
	}

	toList := func(hits []hit) []map[string]any {
		out := make([]map[string]any, 0, len(hits))
		for _, h := range hits {
			out = append(out, map[string]any{"path": h.path, "line": h.line, "text": h.text})
		}
		return out
	}
	logger.I("[mcp] code_symbols %q in %s（扫 %d 个文件，定义 %d / 引用 %d）", sym, root, scanned, len(defs), len(refs))
	res := map[string]any{
		"symbol":        sym,
		"kind":          kind,
		"path":          root,
		"scannedFiles":  scanned,
		"truncated":     stopped != "",
		"truncatedNote": stopped,
	}
	if wantDefs {
		res["definitions"] = toList(defs)
		res["definitionCount"] = len(defs)
	}
	if wantRefs {
		res["references"] = toList(refs)
		res["referenceCount"] = len(refs)
	}
	return res, nil
}
