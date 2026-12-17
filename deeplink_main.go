package main

// quickdock:// 深链的装配与投递。
//
// 分工：internal/deeplink 只把 URL 翻译成 (动作 id, 参数)，internal/action 做
// 参数校验，本文件负责把「谁执行」接上（闭包捕获各领域门面，main 是唯一同时
// 持有它们的地方），以及把结果交给前端。
//
// 投递用「槽 + 提醒」而不是单次 Emit：首启时命令行就带链接的话，窗口与前端
// 都还没就绪，Emit 会静默丢。槽里的结果由前端挂载后主动取一次（见
// services/deeplink_service.go 的 ConsumeDeepLink）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"quickdock/internal/action"
	"quickdock/internal/db"
	"quickdock/internal/deeplink"
	"quickdock/internal/logger"
	editorsvc "quickdock/services/editor"
	notesvc "quickdock/services/note"
	scriptsvc "quickdock/services/script"
	todosvc "quickdock/services/todo"
)

// appInstance 主应用实例。深链执行完后要往所有窗口广播「去某页」，
// 而它只能在 application.New 之后存在，故用包级变量延迟赋值。
var appInstance *application.App

// actionCatalog 统一动作目录，main 启动时装配一次。
var actionCatalog *action.Catalog

var (
	pendingDeepLinkMu sync.Mutex
	pendingDeepLink   string
)

// setPendingDeepLink / takePendingDeepLink 单值槽：只保留最新一条。
//
// 连续点两个链接时，用户真正想看的是最后一个；排队反而会连跳两页。
func setPendingDeepLink(payload string) {
	pendingDeepLinkMu.Lock()
	pendingDeepLink = payload
	pendingDeepLinkMu.Unlock()
}

func takePendingDeepLink() string {
	pendingDeepLinkMu.Lock()
	defer pendingDeepLinkMu.Unlock()
	s := pendingDeepLink
	pendingDeepLink = ""
	return s
}

// buildActionCatalog 装配动作目录。
//
// 白名单而不是「按名字反射调用方法」：外部输入（地址栏链接、模型生成的
// JSON）能触达的函数集合必须是编译期就写死的一小份，加一个动作要显式改这里。
func buildActionCatalog(todo *todosvc.TodoService, note *notesvc.NoteService, script *scriptsvc.ScriptService, editor *editorsvc.EditorService) *action.Catalog {
	c := action.New()

	c.Register(action.Action{
		ID:      "open",
		Summary: "打开某个页面（可定位到具体条目）",
		Level:   action.LevelRead,
		// 不开放给 MCP：模型看不到界面，「帮我打开待办页」对它没有任何意义，
		// 暴露只会让它以为自己能替用户点按钮。
		MCP: false,
		Params: []action.Param{
			{Name: "page", Desc: "页面 id（见导航表）", Required: true, MaxLen: 40},
			{Name: "id", Desc: "要定位的条目 id", MaxLen: 80},
		},
		Run: func(_ action.Source, p map[string]string) (any, error) {
			return map[string]string{"page": p["page"], "id": p["id"]}, nil
		},
	})

	c.Register(action.Action{
		ID:      "create_todo",
		Summary: "新建一条待办",
		Level:   action.LevelWrite,
		MCP:     true,
		Params: []action.Param{
			{Name: "title", Desc: "标题", Required: true, MaxLen: 200},
			{Name: "due", Desc: "到期日 YYYY-MM-DD", MaxLen: 20},
			{Name: "note", Desc: "备注", MaxLen: 4000},
		},
		Run: func(_ action.Source, p map[string]string) (any, error) {
			// 到期日只接受 YYYY-MM-DD：这个值会直接进 due_date 并参与排序与提醒，
			// 收下 "明天" 这类自由文本只会在列表里变成一个永远排不对的字符串。
			if due := p["due"]; due != "" {
				if _, err := time.Parse("2006-01-02", due); err != nil {
					return nil, fmt.Errorf("到期日格式应为 YYYY-MM-DD，收到：%s", due)
				}
			}
			res := todo.CreateTodo(p["title"], "", p["due"], p["note"], "", "", "", "", "")
			if res.Code != 0 {
				return nil, errors.New(res.Msg)
			}
			// 返回 id 让前端落到那一条上：建完停在该页顶部，用户还得自己找
			// 「刚才建的在哪儿」——尤其列表按到期日排序时它不一定在最上面。
			id := ""
			if t, ok := res.Data.(*db.Todo); ok && t != nil {
				id = t.ID
			}
			return map[string]string{"page": "todo", "id": id}, nil
		},
	})

	c.Register(action.Action{
		ID:      "create_note",
		Summary: "新建一篇笔记",
		Level:   action.LevelWrite,
		MCP:     true,
		Params: []action.Param{
			{Name: "title", Desc: "标题", Required: true, MaxLen: 200},
		},
		Run: func(_ action.Source, p map[string]string) (any, error) {
			res := note.CreateNoteDoc("", p["title"], "", "markdown")
			if res.Code != 0 {
				return nil, errors.New(res.Msg)
			}
			id := ""
			if n, ok := res.Data.(*db.Note); ok && n != nil {
				id = n.ID
			}
			return map[string]string{"page": "notes", "id": id}, nil
		},
	})

	c.Register(action.Action{
		ID:      "run_script",
		Summary: "运行一个脚本任务",
		Level:   action.LevelExec,
		MCP:     true,
		Params: []action.Param{
			{Name: "id", Desc: "脚本 id", Required: true, MaxLen: 80},
			{Name: "args", Desc: `命令行参数，JSON 数组字符串，如 ["--days","7"]`, MaxLen: 2000},
		},
		Run: func(src action.Source, p map[string]string) (any, error) {
			sc, err := script.App.DB.GetScript(p["id"])
			if err != nil {
				return nil, fmt.Errorf("脚本不存在：%s", p["id"])
			}
			// 授权闸门按入口分开：MCP 看 mcp_allowed，深链看 http_allowed。
			// 两个开关是用户对不同信任域的独立决定（AI 客户端 / 任何能构造 URL
			// 的本地程序），取并集等于「开一个就全开」。
			if src == action.SourceMCP {
				if !sc.MCPAllowed {
					return nil, fmt.Errorf("脚本「%s」未开启 MCP 调用，请在脚本设置里勾选后才能由 AI 触发", sc.Name)
				}
			} else if !sc.HTTPAllowed {
				return nil, fmt.Errorf("脚本「%s」未开启外部触发，请先在脚本设置的触发器面板里打开", sc.Name)
			}
			// args 原样交给 RunScriptWithTrigger：它内部会 json.Unmarshal 成
			// []string 再逐个作为独立 argv 传入，不做 shell 拼接。
			res := script.RunScriptWithTrigger(sc.ID, p["args"], triggerForSource(src))
			if res.Code != 0 {
				return nil, errors.New(res.Msg)
			}
			return map[string]string{"page": "script", "id": sc.ID}, nil
		},
	})

	c.Register(action.Action{
		ID:      "ask_ai",
		Summary: "打开 AI 并预填一个问题",
		Level:   action.LevelWrite,
		MCP:     true,
		Params: []action.Param{
			{Name: "q", Desc: "问题内容", Required: true, MaxLen: 8000},
		},
		Run: func(_ action.Source, p map[string]string) (any, error) {
			// 只预填不自动发送：深链是外部给的文本，自动发出去等于让一个
			// 链接就能替用户向模型提问（可能带上下文/消耗额度）。看一眼再发。
			return map[string]string{"page": "ai", "ask": p["q"]}, nil
		},
	})

	c.Register(action.Action{
		ID:      "open_editor",
		Summary: "用内置编辑器打开一个本地文件",
		Level:   action.LevelRead,
		// 不开放给 MCP：这是「拉起窗口给用户看」，模型拿不到界面反馈；
		// 而且打开动作会顺带写入编辑器授权，只该由用户显式动作触发。
		MCP: false,
		Params: []action.Param{
			{Name: "path", Desc: "文件的绝对路径", Required: true, MaxLen: 4096},
		},
		Run: func(_ action.Source, p map[string]string) (any, error) {
			path := p["path"]
			if !filepath.IsAbs(path) {
				return nil, errors.New("编辑器路径必须是绝对路径")
			}
			for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
				if seg == ".." {
					return nil, errors.New("编辑器路径不允许包含 ..")
				}
			}
			res := editor.EditorOpenWindow([]string{path})
			if res == nil {
				return nil, errors.New("打开编辑器失败")
			}
			if res.Code != 0 {
				return nil, errors.New(res.Msg)
			}
			return map[string]string{"editor": "open", "path": path}, nil
		},
	})

	return c
}

// triggerForSource 动作来源 → script_runs.trigger_kind。
//
// 分开记而不是统一成一个 "external"：排查「谁在跑我的脚本」时，地址栏链接
// 和 AI 客户端是两种完全不同的来源，合并之后就分不出来了。
func triggerForSource(src action.Source) string {
	if src == action.SourceMCP {
		return scriptsvc.TriggerMCP
	}
	return scriptsvc.TriggerDeepLink
}

// dispatchDeepLink 执行一条深链。
func dispatchDeepLink(raw string) {
	if actionCatalog == nil {
		logger.W("[deeplink] 动作目录未装配，忽略：%s", raw)
		return
	}
	req, err := deeplink.Parse(raw)
	if err != nil {
		logger.W("[deeplink] 解析失败 %q: %v", raw, err)
		notifyDeepLinkError("无法打开链接：" + err.Error())
		return
	}
	data, err := actionCatalog.Dispatch(action.SourceDeepLink, req.Action, req.Params)
	if err != nil {
		logger.W("[deeplink] 执行失败 action=%s: %v", req.Action, err)
		notifyDeepLinkError(err.Error())
		return
	}
	payload, err := json.Marshal(data)
	if err != nil {
		logger.W("[deeplink] 结果序列化失败: %v", err)
		return
	}
	setPendingDeepLink(string(payload))
	// 提醒前端来取。前端未就绪时这条会丢，但槽里的结果还在，
	// 下次挂载调用 ConsumeDeepLink 就能拿到——提醒只是「快一点」的优化。
	if appInstance != nil {
		appInstance.Event.Emit("app:deeplink", nil)
	}
}

// notifyDeepLinkError 把失败原因交给前端弹 toast。
//
// 深链常常由「点了一个链接」触发，用户看不到任何命令行输出；只写日志等于
// 点了没反应。窗口都没起时降级为日志，不额外提示。
func notifyDeepLinkError(msg string) {
	if appInstance != nil {
		appInstance.Event.Emit("app:deeplink-error", msg)
	}
}
