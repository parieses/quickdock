package services

import (
	"strings"

	"quickdock/internal/db"
	"quickdock/internal/logger"
)

// ===== 命令面板 =====

// SearchAll 跨全部工作空间搜索项目（使用 FTS5）
//
// workspace 与 MCP 已迁到 SearchPalette，本方法仅为兼容外部插件保留。
func (a *AppService) SearchAll(query string) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	items, err := a.DB.SearchAllItems(query)
	return wrap(items, err)
}

// PaletteSearchResult 命令面板后端检索的合并载荷。
//
// 三个字段一律给空切片而不是 nil：前端直接把结果塞进 ref，序列化成 null
// 会让模板在 `.length` 上炸；这里兜住比让每个调用点各写一次 `|| []` 省心。
type PaletteSearchResult struct {
	Items []db.CollectionItem `json:"items"`
	Notes []db.Note           `json:"notes"`
	Todos []db.Todo           `json:"todos"`
	// Clipboard / KbHits 统一检索层新增的两路（2026-12-09）。剪贴板只搜文本
	// （LIKE 天然过滤掉 image/file 条目——它们的 text_content 为空），知识库只走
	// FTS 关键词路、不走向量：向量召回要调 embedding，单次几百毫秒，进逐键
	// 检索会把整条 IPC 拖垮。
	Clipboard []db.ClipboardEntry `json:"clipboard"`
	KbHits    []db.KBHit          `json:"kbHits"`
}

// SearchPalette 命令面板一次性检索项目 / 笔记 / 待办。
//
// 合并三路只为省掉「面板每敲一个字发 3 次 IPC、各查一遍库」——三条查询仍
// 各自独立执行：命令面板把后端检索当成本地匹配的补充，缺一段只是少几条
// 补充结果，远好过一段 SQL 出错把另外两段一起判废。失败的那段留空并记警告，
// 便于从日志判断「某类怎么总搜不到」。
//
// 空查询返回三个空切片：笔记页的 SearchNotesTree("") 语义是「列全量」，
// 那是它自己的用法，面板不该因为清空输入就拉一整棵树回来。
func (a *AppService) SearchPalette(query string) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	out := PaletteSearchResult{
		Items:     []db.CollectionItem{},
		Notes:     []db.Note{},
		Todos:     []db.Todo{},
		Clipboard: []db.ClipboardEntry{},
		KbHits:    []db.KBHit{},
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return Ok(out)
	}
	// 项目类别被整体排除时连查询都不必发：命令面板前端池已经过滤过一遍，
	// 这条补充检索（FTS5，覆盖全量池 5000 上限之外）必须用同一口径，否则
	// 「设置里关掉了项目」仍会从补充结果里冒出几条。
	if !a.DB.GetSearchExclusions().Items || a.DB.GetSearchShowHidden() {
		if v, err := a.DB.SearchAllItems(q); err != nil {
			logger.W("[palette-search] 项目检索失败: %v", err)
		} else if v != nil {
			if a.DB.GetSearchShowHidden() {
				out.Items = v
			} else {
				out.Items = excludeNoSearchItems(v)
			}
		}
	}
	if v, err := a.DB.SearchNotes(q); err != nil {
		logger.W("[palette-search] 笔记检索失败: %v", err)
	} else if v != nil {
		out.Notes = v
	}
	// 20 条与 SearchTodos 原有上限保持一致：面板每个分组只展示前几条，
	// 拉多了纯属浪费序列化。
	// 50 条：面板按统一分只展示头部若干条。待办集合远小于剪贴板，50 足以
	// 覆盖「查看全部」展开后的完整清单；原来的 20 是硬截断，展开按钮形同虚设。
	if v, err := a.DB.SearchTodos(q, 50); err != nil {
		logger.W("[palette-search] 待办检索失败: %v", err)
	} else if v != nil {
		out.Todos = v
	}
	// 50 条：面板按统一分只展示头部若干条，50 已远超展示所需；剪贴板表可达
	// 数万行，LIKE 全表扫的成本随 limit 线性放大，这里刻意从紧。
	if v, err := a.DB.SearchClipboardEntries(50, q, "", ""); err != nil {
		logger.W("[palette-search] 剪贴板检索失败: %v", err)
	} else if v != nil {
		out.Clipboard = v
	}
	// 知识库关键词路 topN 10：命中块是「段落」不是文档，10 条足够面板给出
	// 「库里有相关内容」的信号，精确检索仍应回到知识库页（结果行带跳转）。
	if v, err := a.DB.SearchChunksFTS(q, 10, "", ""); err != nil {
		logger.W("[palette-search] 知识库检索失败: %v", err)
	} else if v != nil {
		out.KbHits = v
	}
	return Ok(out)
}

// excludeNoSearchItems 丢掉标了 no_search 的项目（Ctrl+K 单条排除）。
//
// 只用在命令面板这条路上：ListAllItems / ListScenes 还被资源树、MCP、AI 工具
// 使用，那些地方要全量数据。
func excludeNoSearchItems(items []db.CollectionItem) []db.CollectionItem {
	if len(items) == 0 {
		return items
	}
	out := items[:0:0]
	for _, it := range items {
		if it.NoSearch != 0 {
			continue
		}
		out = append(out, it)
	}
	return out
}

// GetMostUsedItems 返回最常使用的项目（命令面板「最近使用」）
func (a *AppService) GetMostUsedItems(limit int) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	items, err := a.DB.GetMostUsedItems(limit)
	return wrap(items, err)
}

// ListAllItems 返回全部项目（命令面板前端拼音/子串匹配的全量池）
func (a *AppService) ListAllItems() *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	items, err := a.DB.ListAllItems()
	return wrap(items, err)
}

// SaveUrlAsItem 将剪贴板中的 URL 保存为网页项目（命令面板智能路由用）
func (a *AppService) SaveUrlAsItem(rawURL string) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	item, err := a.DB.SaveUrlAsItem(rawURL)
	if err != nil {
		return Fail(err)
	}
	return Ok(item)
}

// GetLastCopiedText 返回最近一次复制的文本
func (a *AppService) GetLastCopiedText() *ApiResult {
	return Ok(getLastClipboardText())
}

// HidePaletteWindow 隐藏命令面板窗口
func (a *AppService) HidePaletteWindow() {
	a.Flags.Palette.Store(false)
	if fn := a.GetPaletteWindow; fn != nil {
		if win := fn(); win != nil {
			win.Hide()
		}
	}
}

// handOffToMainWindow 命令面板把一件事交给主窗口处理：隐藏面板 → 显示并聚焦
// 主窗口 → 广播带负载的事件。
//
// 必须经后端中转：面板浮窗与主窗口是两个 WebView，JS 状态互不可见；此前在面板内
// 直接 navigateTo 会把完整主界面渲染进面板小窗（样式错乱）。
func (a *AppService) handOffToMainWindow(event, payload string) {
	a.HidePaletteWindow()
	if a.MainWindow != nil {
		a.MainWindow.Show()
		a.MainWindow.Focus()
	}
	a.app.Event.Emit(event, payload)
}

// PaletteOpenSettings 命令面板选中设置项：交给主窗口打开对应设置页。
//
// 走与托盘「打开设置」同一条链路（handOffToMainWindow）：面板与主窗口是两个
// WebView，面板里直接 Events.Emit 只在面板内自说自话，主窗口隐藏到托盘时不会
// 被唤起，设置界面自然打不开。
func (a *AppService) PaletteOpenSettings(page string) *ApiResult {
	page = strings.TrimSpace(page)
	if page == "" {
		return FailMsg("设置页为空")
	}
	if a.app == nil {
		return FailMsg("应用未就绪")
	}
	a.handOffToMainWindow("app:open-settings", page)
	return Ok(nil)
}

// OpenNoteFromPalette 命令面板选中笔记：交给主窗口打开对应文档。
func (a *AppService) OpenNoteFromPalette(noteId string) *ApiResult {
	noteId = strings.TrimSpace(noteId)
	if noteId == "" {
		return FailMsg("笔记 ID 为空")
	}
	if a.app == nil {
		return FailMsg("应用未就绪")
	}
	a.handOffToMainWindow("note:open-request", noteId)
	return Ok(nil)
}

// OpenTodoFromPalette 命令面板选中待办：交给主窗口切到待办页并定位该条。
// 与笔记走同一条链路（事件名不同），主窗口不再额外拉一条 duplicated 实现。
func (a *AppService) OpenTodoFromPalette(todoId string) *ApiResult {
	todoId = strings.TrimSpace(todoId)
	if todoId == "" {
		return FailMsg("待办 ID 为空")
	}
	if a.app == nil {
		return FailMsg("应用未就绪")
	}
	a.handOffToMainWindow("todo:open-request", todoId)
	return Ok(nil)
}

// navigablePages 命令面板「快速导航」允许跳转的页面 id。
//
// 必须白名单：这个方法会被前端任意字符串调用，直接广播等于让面板可以
// 把主窗口切到不存在的页面（内容区会空白）。
//
// 与前端 pages/registry 里「带 component 的内容页」一一对应。**新增页面时
// 两边都要改**——前端 registry 加一条、这里漏一项，表现是「能搜到、回车没反应」
// （后端返回「未知的导航页面」，面板只把它吃掉）。bookmarks / download / netdisk /
// credentials 就是这么漏了两轮才发现的。
//
// ssh / dsh 是独立窗口入口（registry 里只有 activate、没有 component）：
// 主窗口收到 nav:goto 后走 setPage，setPage 看到 activate 就执行它而不是切页，
// 所以这里放开白名单不会把内容区切空白。面板侧仍只对「能搜到」的条目发请求，
// 两个入口的 labelKey 已存在，搜索结果自然出现。
var navigablePages = map[string]bool{
	"dashboard": true,
	"today":     true,
	"workspace": true,
	"notes":     true,
	"todo":      true,
	"schedule":  true,
	"script":    true,
	"monitor":   true,
	// network 已迁进设置，但它仍有内容页（侧栏默认隐藏），Ctrl+K 命中的是这个页面 id。
	"network":    true,
	"clipboard":  true,
	"filesearch": true,
	"knowledge":  true,
	"mail":       true,
	"bookmarks":  true,
	// feed 已并进 bookmarks，命令面板仍会产出这个 id（页内第二个 tab 要直达），
	// 由前端 PAGE_REDIRECTS 翻译成 bookmarks + 订阅 tab。
	"feed":         true,
	"environments": true,
	"download":     true,
	"netdisk":      true,
	"git":          true,
	"credentials":  true,
	"ai":           true,
	"plugins":      true,
	// 独立窗口入口：由主窗口 setPage 的 activate 分发执行，面板只负责唤起主窗口
	// 并广播 id。之前漏在这里，表现是「Ctrl+K 搜 ssh/dsh 搜不到」。
	"ssh": true,
	"dsh": true,
}

// NavigateMainWindow 命令面板选中「快速导航」项：交给主窗口切到对应页面。
// 与笔记/待办同一条链路（handOffToMainWindow），只是负载换成页面 id。
func (a *AppService) NavigateMainWindow(page string) *ApiResult {
	page = strings.TrimSpace(page)
	if !navigablePages[page] {
		return FailMsg("未知的导航页面: " + page)
	}
	if a.app == nil {
		return FailMsg("应用未就绪")
	}
	a.handOffToMainWindow("nav:goto", page)
	return Ok(nil)
}
