// Package deeplink 解析 quickdock:// 深链，翻译成统一动作目录里的 (id, params)。
//
// 只做解析与白名单，不执行、不碰数据库：执行交给 action.Catalog。这样
// 深链、MCP dispatch 走的是同一批动作，参数校验只有一份实现。
//
// 语法（刻意保持小，不开放「任意路径 + 任意命令」）：
//
//	quickdock://open/<page>?id=<id>        打开某页并定位某条
//	quickdock://new/todo?title=&due=&note= 新建待办
//	quickdock://new/note?title=            新建笔记
//	quickdock://script/run/<scriptId>?args= 运行脚本
//	quickdock://ai/ask?q=                  打开 AI 并预填问题
//	quickdock://editor/open?path=<abs>     用内置编辑器打开本地文件
//
// 安全边界：页面 id 走白名单（与前端 pages/registry.ts 对齐），脚本只认 id，
// 参数长度与字符由 action.validate 统一收口。协议注册在 HKCU（见
// internal/platform/urlprotocol_windows.go），所以「谁都能构造 URL」是事实，
// 白名单就是这条通道的全部防线——不要为了「顺手支持一下」放开任意页面。
package deeplink

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

// Scheme 协议名。改这里必须同步 platform 的注册表写入与 README/官网文档，
// 否则用户手里的历史链接会全部失效。
const Scheme = "quickdock"

// Request 解析结果。
type Request struct {
	Action string
	Params map[string]string
	// Raw 原始 URL，仅用于日志与错误提示。
	Raw string
}

// allowedPages 允许深链跳转的页面 id。
//
// 与 frontend/src/pages/registry.ts 的 NavEntry.id 一一对应。**不动导航表的
// 前提下**，这里只做「已知页面」校验：拼错一个字母不该让应用弹一个空白页。
// 新增页面时两边必须同改，否则深链到新页面会被拒绝（宁可拒绝，也别静默失败）。
var allowedPages = map[string]bool{
	"dashboard": true, "today": true, "workspace": true, "notes": true,
	"todo": true, "schedule": true, "script": true, "monitor": true,
	// network 已从一级导航迁到「设置 → 网络活动」，但深链仍要能到，
	// 与侧栏的 defaultHidden 是两件事：默认不显示 ≠ 不可达。
	"network":   true,
	"clipboard": true, "filesearch": true, "knowledge": true, "bookmarks": true,
	// feed 已并进 bookmarks（页内第二个 tab）：前端 PAGE_REDIRECTS 会把老 id
	// 翻译成 bookmarks + 订阅 tab。这里保留它，旧链接才不会突然报「页面不存在」。
	"feed": true, "environments": true, "download": true, "netdisk": true,
	"git": true, "credentials": true, "ssh": true, "ai": true,
	"plugins": true, "dsh": true,
}

// IsDeepLink 判断一个命令行参数是不是本应用的深链。
//
// 大小写不敏感：浏览器/系统在少数场景会按原样传出注册表里的写法，而用户手写
// 时常常写成 QuickDock://。统一转小写再比，避免「看起来一样的链接有时不生效」。
func IsDeepLink(s string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), Scheme+"://")
}

// Extract 从命令行参数里挑出第一个深链。没有则返回空串。
//
// 只看参数、不看 argv[0]：二次启动时 Wails 传来的是完整命令行，
// 首个元素是 exe 路径（可能恰好包含 quickdock 字样）。
func Extract(args []string) string {
	for _, a := range args {
		if IsDeepLink(a) {
			return strings.TrimSpace(a)
		}
	}
	return ""
}

// Parse 把 URL 解析成动作调用。
func Parse(raw string) (*Request, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("深链格式无法解析: %w", err)
	}
	if !strings.EqualFold(u.Scheme, Scheme) {
		return nil, fmt.Errorf("不是 %s:// 链接", Scheme)
	}
	// quickdock://open/notes 里 open 在 Host，notes 在 Path。手工拼的链接有时写成
	// quickdock:///open/notes（Host 为空、全在 Path），两种都接受，省得用户踩。
	host := strings.ToLower(u.Host)
	segs := splitPath(u.Path)
	if host == "" && len(segs) > 0 {
		host, segs = strings.ToLower(segs[0]), segs[1:]
	}
	q := u.Query()

	switch host {
	case "open":
		page := ""
		if len(segs) > 0 {
			page = strings.ToLower(segs[0])
		} else {
			page = strings.ToLower(q.Get("page"))
		}
		if !allowedPages[page] {
			return nil, fmt.Errorf("未知页面：%q", page)
		}
		return &Request{
			Action: "open",
			Params: map[string]string{"page": page, "id": q.Get("id")},
			Raw:    raw,
		}, nil

	case "new":
		if len(segs) == 0 {
			return nil, fmt.Errorf("缺少新建类型，例如 quickdock://new/todo")
		}
		switch strings.ToLower(segs[0]) {
		case "todo":
			return &Request{
				Action: "create_todo",
				Params: map[string]string{
					"title": q.Get("title"),
					"due":   q.Get("due"),
					"note":  q.Get("note"),
				},
				Raw: raw,
			}, nil
		case "note":
			return &Request{
				Action: "create_note",
				Params: map[string]string{"title": q.Get("title")},
				Raw:    raw,
			}, nil
		}
		return nil, fmt.Errorf("不支持的新建类型：%q", segs[0])

	case "script":
		// script/run/<id>
		if len(segs) < 2 || !strings.EqualFold(segs[0], "run") {
			return nil, fmt.Errorf("脚本深链格式应为 quickdock://script/run/<脚本ID>")
		}
		id := strings.TrimSpace(segs[1])
		if id == "" || strings.ContainsAny(id, `/\`) {
			return nil, fmt.Errorf("脚本 id 非法")
		}
		return &Request{
			Action: "run_script",
			Params: map[string]string{"id": id, "args": q.Get("args")},
			Raw:    raw,
		}, nil

	case "ai":
		if len(segs) > 0 && !strings.EqualFold(segs[0], "ask") {
			return nil, fmt.Errorf("AI 深链格式应为 quickdock://ai/ask?q=...")
		}
		text := q.Get("q")
		if strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("缺少问题内容 q")
		}
		return &Request{
			Action: "ask_ai",
			Params: map[string]string{"q": text},
			Raw:    raw,
		}, nil

	case "editor":
		if len(segs) > 0 && !strings.EqualFold(segs[0], "open") {
			return nil, fmt.Errorf("编辑器深链格式应为 quickdock://editor/open?path=...")
		}
		path, perr := cleanDeepLinkPath(q.Get("path"))
		if perr != nil {
			return nil, perr
		}
		return &Request{
			Action: "open_editor",
			Params: map[string]string{"path": path},
			Raw:    raw,
		}, nil
	}
	return nil, fmt.Errorf("未知深链类型：%q", host)
}

// cleanDeepLinkPath 校验并规范化编辑器深链里的 path。
//
// 深链来自地址栏/外部程序，路径必须满足两点才放行：绝对路径（相对路径的含义
// 取决于进程 cwd，同一个链接在不同安装方式下会打开不同文件）且不含显式的
// `..` 段（filepath.Clean 会把它化简掉，先判后 Clean 才拦得住）。
func cleanDeepLinkPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("缺少文件路径 path")
	}
	if len(raw) > 4096 {
		return "", fmt.Errorf("文件路径过长")
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("文件路径非法")
	}
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", fmt.Errorf("文件路径不允许包含 ..")
		}
	}
	clean := filepath.Clean(raw)
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("编辑器深链的 path 必须是绝对路径")
	}
	return clean, nil
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}
