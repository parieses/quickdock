// Package cli 把终端里敲的 `qd <命令>` 参数翻译成 quickdock:// 深链。
//
// 只做「参数 → URL」这一段纯转换，不执行任何动作：深链解析、参数白名单与
// 授权全部沿用 internal/deeplink + internal/action。因此 CLI 不会成为第二个
// 后门——它支持的命令集合完全由深链解析器认识的动作决定。
//
// 命令形态（引号由用户 shell 处理，os.Args 里拿到的已是拆好的参数）：
//
//	qd open <page> [id]                        quickdock://open/<page>?id=<id>
//	qd editor <file>                           quickdock://editor/open?path=<abs>
//	qd new todo --title t [--due d] [--note]   quickdock://new/todo?title=...
//	qd new note --title t                      quickdock://new/note?title=...
//	qd ai <问题>                               quickdock://ai/ask?q=...
//	qd script run <id> [--args '[...]']        quickdock://script/run/<id>?args=...
package cli

import (
	"net/url"
	"path/filepath"
	"strings"
)

// Parse 把 CLI 参数翻译成深链字符串；无法识别或参数非法时返回空串。
//
// 返回空串也覆盖「本来就不是 CLI 调用」的常规启动（无参数、只带 Wails 自己的
// 参数等），调用方据此决定不走深链通道即可。
func Parse(args []string) string {
	return ParseInDir(args, "")
}

// ParseInDir 与 Parse 相同，但相对路径按 dir 解析（dir 为空时用当前进程 cwd）。
//
// 二次启动时参数是在「已运行实例」里解析的：若直接 filepath.Abs，`qd editor a.txt`
// 会按应用进程自己的 cwd 解析，而不是用户在终端里敲命令时所在目录。Wails 的
// SecondInstanceData 带了 WorkingDir，调用方传进来即可得到与首启一致的结果。
func ParseInDir(args []string, dir string) string {
	if len(args) == 0 {
		return ""
	}
	// 资源管理器右键菜单直接以选中路径作为唯一参数调用本程序（`"exe" "%1"` /
	// `"exe" "%V"`）：没有子命令时把绝对路径翻译成编辑器打开深链。
	// 只认绝对路径——避免把 `qd unknown` 这类拼错的子命令误当成相对文件路径。
	if len(args) == 1 {
		raw := strings.TrimSpace(args[0])
		if raw != "" && filepath.IsAbs(raw) && !strings.HasPrefix(raw, "-") {
			return editorURL(raw, dir)
		}
	}
	switch args[0] {
	case "open":
		return parseOpen(args[1:])
	case "editor":
		return parseEditor(args[1:], dir)
	case "new":
		return parseNew(args[1:])
	case "ai":
		return parseAI(args[1:])
	case "script":
		return parseScript(args[1:])
	}
	return ""
}

func parseOpen(args []string) string {
	if len(args) < 1 || len(args) > 2 {
		return ""
	}
	page := strings.ToLower(strings.TrimSpace(args[0]))
	if !isPlainID(page) {
		return ""
	}
	q := url.Values{}
	if len(args) == 2 {
		if id := strings.TrimSpace(args[1]); id != "" {
			q.Set("id", id)
		}
	}
	return buildURL("quickdock://open/"+url.PathEscape(page), q)
}

func parseEditor(args []string, dir string) string {
	if len(args) != 1 {
		return ""
	}
	return editorURL(args[0], dir)
}

// editorURL 把文件/目录参数翻译成编辑器打开深链（相对路径按 dir 解析）。
func editorURL(rawArg, dir string) string {
	raw := strings.TrimSpace(rawArg)
	if raw == "" || strings.ContainsRune(raw, 0) || hasTraversalSegment(raw) {
		return ""
	}
	clean := filepath.Clean(raw)
	if dir != "" && !filepath.IsAbs(clean) {
		clean = filepath.Clean(filepath.Join(dir, clean))
	}
	abs, err := filepath.Abs(clean)
	if err != nil || abs == "" {
		return ""
	}
	q := url.Values{}
	q.Set("path", abs)
	return buildURL("quickdock://editor/open", q)
}

func parseNew(args []string) string {
	if len(args) < 1 {
		return ""
	}
	kind := strings.ToLower(strings.TrimSpace(args[0]))
	flags, ok := parseFlags(args[1:], map[string]bool{
		"title": true, "due": true, "note": true,
	})
	if !ok {
		return ""
	}
	title := strings.TrimSpace(flags["title"])
	if title == "" {
		return ""
	}
	switch kind {
	case "todo":
		q := url.Values{}
		q.Set("title", title)
		if due := strings.TrimSpace(flags["due"]); due != "" {
			q.Set("due", due)
		}
		if note := strings.TrimSpace(flags["note"]); note != "" {
			q.Set("note", note)
		}
		return buildURL("quickdock://new/todo", q)
	case "note":
		// 笔记深链只认 title，多传 due/note 也不会被 action 收下，直接丢掉。
		q := url.Values{}
		q.Set("title", title)
		return buildURL("quickdock://new/note", q)
	}
	return ""
}

func parseAI(args []string) string {
	if len(args) == 0 {
		return ""
	}
	// 允许 `qd ai ask "问题"` 与模板里的 `qd ai "问题"` 两种写法。
	if strings.EqualFold(args[0], "ask") {
		args = args[1:]
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" {
		return ""
	}
	q := url.Values{}
	q.Set("q", text)
	return buildURL("quickdock://ai/ask", q)
}

func parseScript(args []string) string {
	if len(args) < 2 || !strings.EqualFold(args[0], "run") {
		return ""
	}
	id := strings.TrimSpace(args[1])
	if !isPlainID(id) {
		return ""
	}
	flags, ok := parseFlags(args[2:], map[string]bool{"args": true})
	if !ok {
		return ""
	}
	q := url.Values{}
	if rawArgs := strings.TrimSpace(flags["args"]); rawArgs != "" {
		q.Set("args", rawArgs)
	}
	return buildURL("quickdock://script/run/"+url.PathEscape(id), q)
}

// isPlainID 限制页面/脚本 id 的字符集：只放行字母数字、下划线与连字符。
// 不依赖下游白名单兜底——把 `/`、`?` 拼进路径段会改变 URL 结构，宁可在这里拒绝。
func isPlainID(s string) bool {
	if s == "" || len(s) > 80 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// hasTraversalSegment 拒绝路径里显式写出的 `..` 段（两种分隔符都查）：
// filepath.Clean 会把 `a/../b` 化简掉，若先 Clean 就再也看不出用户想穿越，
// 与「拒绝 .. 穿越」的约束不符。
func hasTraversalSegment(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// parseFlags 解析 `--name value` 与 `--name=value` 形式的选项；未知选项或
// 缺少取值一律判非法（返回 ok=false），避免静默丢弃用户输入。
func parseFlags(args []string, allowed map[string]bool) (map[string]string, bool) {
	out := make(map[string]string, len(args)/2)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			return nil, false
		}
		body := strings.TrimPrefix(arg, "--")
		name, val := body, ""
		if eq := strings.IndexByte(body, '='); eq >= 0 {
			name, val = body[:eq], body[eq+1:]
		} else {
			if i+1 >= len(args) {
				return nil, false
			}
			i++
			val = args[i]
		}
		if !allowed[name] {
			return nil, false
		}
		out[name] = val
	}
	return out, true
}

// buildURL 拼接最终链接：Query 用 Encode 统一转义，中文/引号/方括号都能安全往返。
func buildURL(base string, q url.Values) string {
	if len(q) == 0 {
		return base
	}
	return base + "?" + q.Encode()
}
