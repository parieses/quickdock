package aitools

// 浏览器自动化工具组（browser use）：无头浏览器导航 / 截图 / 执行 JS / 读内容。
//
// 归属与边界（与 computer_* 同一套）：注册进 mcpsrv.Agent、域 computer——
// 不在任何 agentRoleSpecs.categories 里，派活子 agent 拿不到。无人值守的
// 子 agent 驱动浏览器（登录、提交表单）是不可接受的边界。
//
// 实现走双后端，按扩展在线状态自动路由：
//
//  1. 协作模式（扩展已连接）：通过 internal/extbridge 的 WebSocket 通道驱动
//     用户**真实浏览器**里的 QuickDock 扩展——带登录态、看得见过程。命令
//     （navigate/read/eval/screenshot/close_tab）由扩展的 service worker 分发、
//     content script 执行。结果统一带 mode:"live"。
//  2. 无头模式（扩展不在线）：起一个系统 Edge/Chrome 的无头子进程
//     （独立临时 user-data-dir，绝不碰用户自己的浏览器会话），走 CDP
//     （internal/cdp，最小客户端）。整个生命周期由 browserCtl 单例管理：
//     10 分钟空闲自动回收，进程崩了下次调用自动重拉。结果统一带 mode:"headless"。
//
// 两种模式的语义对齐得越平，模型越不用关心后端差异：入参一致，返回的
// url/title/value 一致，只有 mode 与「能不能碰登录态」不同。
//
// 安全模型：
//   - browser_screenshot / browser_content / browser_close 只读（LevelRead）；
//   - browser_open（导航）/ browser_eval（执行 JS）是 LevelWrite + 审批卡 +
//     固定 GrantKey "browser:control"：点一次「本次会话允许」后不再逐次弹卡；
//   - Ready 判 Windows：非 Windows 下工具不进装配。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"quickdock/internal/cdp"
	"quickdock/internal/extbridge"
	mcpsrv "quickdock/internal/mcp"
)

// browserIdleClose 空闲回收阈值：模型跑完一轮后浏览器可能还要复用
// （连着截几个页面），10 分钟没动静才杀。
const browserIdleClose = 10 * time.Minute

// browserContentMaxRune browser_content 返回正文的上限。20k 字 ≈ 一万汉字，
// 再长模型也读不完，先给前 20k 并在结果里说明可以配合 eval 分段取。
const browserContentMaxRune = 20000

// browserGrantKey 审批「记住」的固定 key：整个浏览器控制一个粒度。
func browserGrantKey(map[string]any) (string, bool) { return "browser:control", true }

// liveOn 扩展协作通道是否在线。在线即优先走真实浏览器：用户装了扩展
// 还开了浏览器集成，说明他期望 AI 碰的就是他正开着的浏览器。
func liveOn() bool { return extbridge.Global.Connected() }

// browserCtl 全局单例：浏览器是进程级资源，跨会话复用一份。
var browserCtl = &browserManager{}

type browserManager struct {
	mu sync.Mutex
	b  *cdp.Browser
}

// get 取当前实例；没有或已崩就重拉。首启的进程成本（几百 ms～几 s）
// 由这一次调用承担，后续调用直接复用。
func (m *browserManager) get(ctx context.Context) (*cdp.Browser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.b != nil {
		if !m.b.IsClosed() {
			return m.b, nil
		}
		// 进程自己崩了：清掉残骸重新拉。
		m.b.Close()
		m.b = nil
	}
	b, err := cdp.Launch(ctx)
	if err != nil {
		return nil, err
	}
	m.b = b
	// 空闲回收：只回收「还是我认管的这个实例」，被 Close/重拉替换后就退出。
	go func() {
		for {
			time.Sleep(time.Minute)
			m.mu.Lock()
			cur := m.b
			m.mu.Unlock()
			if cur != b {
				return
			}
			if b.IsClosed() {
				return
			}
			if b.IdleSince() > browserIdleClose {
				m.mu.Lock()
				if m.b == b {
					m.b = nil
				}
				m.mu.Unlock()
				b.Close()
				return
			}
		}
	}()
	return b, nil
}

// drop 关闭并清空当前实例（browser_close 用）。
func (m *browserManager) drop() {
	m.mu.Lock()
	b := m.b
	m.b = nil
	m.mu.Unlock()
	if b != nil {
		b.Close()
	}
}

// ---- 工具实现 ----

// normalizeURL 补协议：模型给的 "example.com" 直接导航会被当相对路径处理。
func normalizeURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return u
	}
	low := strings.ToLower(u)
	if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "file://") {
		u = "https://" + u
	}
	return u
}

// evalOnce 执行一段 JS 并取回值（returnByValue + awaitPromise）。
type evalResult struct {
	Result struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	} `json:"result"`
	ExceptionDetails *struct {
		Text      string `json:"text"`
		Exception struct {
			Description string `json:"description"`
		} `json:"exception"`
	} `json:"exceptionDetails"`
}

func evalOnce(ctx context.Context, b *cdp.Browser, expr string) (*evalResult, error) {
	var r evalResult
	err := b.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &r)
	if err != nil {
		return nil, err
	}
	if r.ExceptionDetails != nil {
		msg := r.ExceptionDetails.Exception.Description
		if msg == "" {
			msg = r.ExceptionDetails.Text
		}
		return nil, fmt.Errorf("页面脚本执行失败：%s", msg)
	}
	return &r, nil
}

// pageMeta 取当前页标题与 URL（读 location 是无副作用的）。
func pageMeta(ctx context.Context, b *cdp.Browser) (title, url string) {
	r, err := evalOnce(ctx, b, "({t: document.title || '', u: location.href || ''})")
	if err != nil {
		return "", ""
	}
	var m struct {
		T string `json:"t"`
		U string `json:"u"`
	}
	if json.Unmarshal(r.Result.Value, &m) == nil {
		return m.T, m.U
	}
	return "", ""
}

// browserOpen 导航到指定 URL。
func browserOpen(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	url := normalizeURL(mcpsrv.Arg(args, "url"))
	if url == "" {
		return nil, fmt.Errorf("缺少必填参数 url")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if liveOn() {
		return liveOpen(ctx, url)
	}
	return headlessOpen(ctx, url)
}

// liveOpen 协作模式导航：在用户浏览器里开一个新标签页。
//
// 刻意 newTab 而不是复用当前标签页：用户可能正在看别的东西，
// 把他的页面顶掉比多开一个标签页恼火得多。
func liveOpen(ctx context.Context, url string) (any, error) {
	data, err := extbridge.Global.Command(ctx, "navigate", map[string]any{"url": url, "newTab": true})
	if err != nil {
		return nil, err
	}
	var r struct {
		TabID int64  `json:"tabId"`
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal(data, &r)
	if r.TabID > 0 {
		extbridge.Global.RememberTab(r.TabID, r.TabID)
	}
	return map[string]any{
		"ok": true, "mode": "live",
		"url": r.URL, "title": r.Title, "requested": url,
	}, nil
}

// headlessOpen 无头模式导航（原 CDP 实现）。
func headlessOpen(ctx context.Context, url string) (any, error) {
	b, err := browserCtl.get(ctx)
	if err != nil {
		return nil, err
	}
	// 先挂事件等待再发导航：loadEventFired 可能先于 navigate 的响应到达。
	evDone := make(chan struct{}, 1)
	go func() {
		b.WaitEvent(ctx, "Page.loadEventFired", 20*time.Second)
		evDone <- struct{}{}
	}()
	var nav struct {
		FrameID string `json:"frameId"`
		Error   string `json:"errorText"`
	}
	if err := b.Call(ctx, "Page.navigate", map[string]any{"url": url}, &nav); err != nil {
		return nil, err
	}
	if nav.Error != "" {
		return nil, fmt.Errorf("导航失败：%s（检查地址拼写或网络）", nav.Error)
	}
	select {
	case <-evDone:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	title, finalURL := pageMeta(ctx, b)
	return map[string]any{
		"ok": true, "mode": "headless",
		"url":   finalURL,
		"title": title,
		// 重定向后的真实地址与请求的往往不同，一并返回：模型据此判断
		// 有没有被带去登录页/错误页。
		"requested": url,
	}, nil
}

// browserScreenshot 当前页面截图（复用 screen_capture 的落盘与 _image_ref 通道）。
//
// 协作模式截图失败（扩展恰好在命令发出后断线，日志里每十几秒一次的重连很常见）
// 时落到无头浏览器：模型本轮多半也是用 CDP 读的正文，那侧有页面可截。
// 无头侧没有页面（about:blank）时不硬截一张空白图骗人，明确提示先 browser_open。
func browserScreenshot(ctx context.Context, _ Deps, _ map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if liveOn() {
		res, err := liveScreenshot(ctx)
		if err == nil {
			return res, nil
		}
		// 只有「通道断开」才兜底；截图数据本身坏掉（解析/解码失败）说明
		// 扩展还在，再截一次无头页是答非所问，原样报错让模型重试。
		if !isExtDisconnected(err) {
			return nil, err
		}
		return headlessScreenshot(ctx, "扩展连接断开，已改用无头浏览器当前页面")
	}
	return headlessScreenshot(ctx, "")
}

// headlessScreenshot 无头浏览器截图；当前页还是 about:blank 时返回错误。
// note 非空时（live 兜底场景）写进结果，让模型知道截图来源变了。
func headlessScreenshot(ctx context.Context, note string) (any, error) {
	b, err := browserCtl.get(ctx)
	if err != nil {
		return nil, err
	}
	title, url := pageMeta(ctx, b)
	if url == "" || url == "about:blank" {
		return nil, fmt.Errorf("无头浏览器还没有打开页面，先用 browser_open 导航再截图")
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := b.Call(ctx, "Page.captureScreenshot", map[string]any{"format": "png"}, &shot); err != nil {
		return nil, err
	}
	png, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return nil, fmt.Errorf("截图数据解码失败：%w", err)
	}
	res, err := saveBrowserShot(png, "headless", func() (string, string) { return title, url })
	if err != nil || note == "" {
		return res, err
	}
	m := res.(map[string]any)
	m["fallback"] = note
	return m, nil
}

// isExtDisconnected 区分「通道断了」和「扩展执行出错」。前者可以兜底，
// 后者（页面没加载完、权限被拒等）兜底到无头页是错的。
func isExtDisconnected(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "浏览器扩展连接已断开") ||
		strings.Contains(msg, "浏览器扩展未连接") ||
		strings.Contains(msg, "命令发送失败")
}

// liveScreenshot 协作模式截图：captureVisibleTab 只能截可见标签页，
// 所以目标标签页会被短暂激活——扩展端负责切回去之前先截。
func liveScreenshot(ctx context.Context) (any, error) {
	data, err := extbridge.Global.Command(ctx, "screenshot", nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Data  string `json:"data"`
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("截图数据解析失败：%w", err)
	}
	png, err := base64.StdEncoding.DecodeString(r.Data)
	if err != nil {
		return nil, fmt.Errorf("截图数据解码失败：%w", err)
	}
	url, title := r.URL, r.Title
	return saveBrowserShot(png, "live", func() (string, string) { return title, url })
}

// saveBrowserShot 两后端共用的落盘与返回结构。
func saveBrowserShot(png []byte, mode string, meta func() (string, string)) (any, error) {
	rel, err := saveShotPNG(png)
	if err != nil {
		return nil, err
	}
	go cleanupOldShots()
	url, title := meta()
	return map[string]any{
		"path": rel, "_image_ref": rel, "mode": mode,
		"url": url, "title": title,
	}, nil
}

// browserEval 在页面里执行 JS。能做的事和浏览器控制台一样：改 DOM、点按钮、
// 抓数据——所以它是写类，要过审批。
func browserEval(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	expr := strings.TrimSpace(mcpsrv.Arg(args, "expression"))
	if expr == "" {
		return nil, fmt.Errorf("缺少必填参数 expression（要执行的 JS 表达式）")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if liveOn() {
		data, err := extbridge.Global.Command(ctx, "eval", map[string]any{"expression": expr})
		if err != nil {
			return nil, err
		}
		var r struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		}
		_ = json.Unmarshal(data, &r)
		return map[string]any{
			"mode": "live", "type": r.Type,
			"value": mcpsrv.TruncateRunes(r.Value, browserContentMaxRune),
		}, nil
	}
	b, err := browserCtl.get(ctx)
	if err != nil {
		return nil, err
	}
	r, err := evalOnce(ctx, b, expr)
	if err != nil {
		return nil, err
	}
	// 值统一序列化成 JSON 字符串截断返回：对象/数组在 CDP 里是任意 JSON，
	// 直接透传到工具结果既不好对齐 size，也会把超长结果整段塞进上下文。
	val := "null"
	if len(r.Result.Value) > 0 {
		val = string(r.Result.Value)
	}
	return map[string]any{
		"mode": "headless", "type": r.Result.Type,
		"value": mcpsrv.TruncateRunes(val, browserContentMaxRune),
	}, nil
}

// browserContent 读页面正文（innerText）：比截图更适合「把内容拿来读」的场景。
func browserContent(ctx context.Context, _ Deps, _ map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if liveOn() {
		data, err := extbridge.Global.Command(ctx, "read", nil)
		if err != nil {
			return nil, err
		}
		var r struct {
			URL   string `json:"url"`
			Title string `json:"title"`
			Text  string `json:"text"`
		}
		_ = json.Unmarshal(data, &r)
		truncated := false
		if n := len([]rune(r.Text)); n > browserContentMaxRune {
			r.Text = string([]rune(r.Text)[:browserContentMaxRune])
			truncated = true
		}
		return map[string]any{
			"mode": "live", "url": r.URL, "title": r.Title,
			"content": r.Text, "truncated": truncated,
		}, nil
	}
	b, err := browserCtl.get(ctx)
	if err != nil {
		return nil, err
	}
	r, err := evalOnce(ctx, b, `document.body ? document.body.innerText : ''`)
	if err != nil {
		return nil, err
	}
	text := ""
	if len(r.Result.Value) > 0 {
		_ = json.Unmarshal(r.Result.Value, &text)
	}
	truncated := false
	if n := len([]rune(text)); n > browserContentMaxRune {
		text = string([]rune(text)[:browserContentMaxRune])
		truncated = true
	}
	title, url := pageMeta(ctx, b)
	return map[string]any{
		"mode": "headless", "url": url, "title": title,
		"content": text, "truncated": truncated,
	}, nil
}

// browserClose 关掉受管浏览器（下次 browser_open 会重新拉起）。
//
// 协作模式下只关 AI 自己新开的标签页：用户手动开着的页面绝不碰。
func browserClose(ctx context.Context, _ Deps, _ map[string]any) (any, error) {
	if liveOn() {
		if id := extbridge.Global.OpenedTab(); id > 0 {
			_, _ = extbridge.Global.Command(ctx, "close_tab", map[string]any{"tabId": id})
		}
		extbridge.Global.ForgetTab()
		return map[string]any{"ok": true, "mode": "live", "note": "已关闭 AI 打开的标签页；你自己的浏览器不受影响"}, nil
	}
	browserCtl.drop()
	return map[string]any{"ok": true, "mode": "headless", "note": "无头浏览器已关闭；下次导航时会自动重新启动"}, nil
}

// browserTabs 列出用户自己浏览器里的标签页。
//
// 无头模式没有「用户的标签页」这个概念——返回空列表会让模型以为用户没开标签，
// 所以直接报错并给出接通路径。扩展端 case 'tabs' 已过滤掉 chrome:// 等页面。
func browserTabs(ctx context.Context, _ Deps, _ map[string]any) (any, error) {
	if !liveOn() {
		return nil, fmt.Errorf("浏览器扩展未连接：只能列出你自己浏览器里的标签页；" +
			"请在 QuickDock 密码库页开启「浏览器集成」，并在浏览器扩展选项页保存连接密钥后重试")
	}
	data, err := extbridge.Global.Command(ctx, "tabs", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Items []struct {
			ID     int64  `json:"id"`
			Title  string `json:"title"`
			URL    string `json:"url"`
			Active bool   `json:"active"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("解析标签页列表失败：%w", err)
	}
	return map[string]any{
		"ok": true, "mode": "live", "count": len(res.Items), "tabs": res.Items,
	}, nil
}

// ---- 注册 ----

func registerBrowser(_ Deps) {
	ready := func() bool { return runtime.GOOS == "windows" }
	notReady := func() string { return "仅 Windows 支持浏览器自动化" }
	str := mcpsrv.Str

	r := registrar{domain: mcpsrv.CategoryComputer}
	riskBrowser := func(map[string]any) string {
		return "会在浏览器里打开网页：协作模式（已连接扩展）直接操作你正开着的浏览器；" +
			"否则用独立无头浏览器。两种都会真实发起网络请求。"
	}
	riskEval := func(map[string]any) string {
		return "会在页面里执行任意 JavaScript，可能点击按钮、提交表单、修改页面内容。"
	}

	r.addCtx(browserOpen, mcpsrv.LevelWrite, "browser_open",
		"打开一个网页并等它加载完，返回标题与最终地址（重定向后）。"+
			"浏览器扩展已连接时直接在你自己的浏览器里开新标签页（带登录态，可操作已登录站点）；"+
			"否则用宿主管理的无头浏览器。url 不带协议时自动补 https://。"+
			"要看页面截图用 browser_screenshot，要取正文文本用 browser_content，"+
			"要精确操作元素（点击/填表）用 browser_eval",
		[]string{"url"}, map[string]any{
			"url": str("要打开的地址，如 https://example.com 或 example.com（自动补 https://）"),
		},
		withReady(ready), withNotReadyNote(notReady),
		withGrantKey(browserGrantKey), withRiskNote(riskBrowser),
		withArgBrief(func(args map[string]any) string {
			return mcpsrv.TruncateRunes(mcpsrv.Arg(args, "url"), 60)
		}))

	r.addCtx(browserScreenshot, mcpsrv.LevelRead, "browser_screenshot",
		"截取当前页面（视口内），图片会直接给你看。协作模式截的是你浏览器当前激活的标签页。"+
			"刚导航完或 browser_eval 操作后用它确认页面状态",
		nil, map[string]any{},
		withReady(ready), withNotReadyNote(notReady))

	r.addCtx(browserEval, mcpsrv.LevelWrite, "browser_eval",
		"在当前页面执行 JavaScript（等同浏览器控制台），返回值的 JSON 序列化。"+
			"awaitPromise 已开：返回 Promise 会等它 resolve。精确操作元素用它，"+
			"如 document.querySelector('#submit').click() 或填表单后触发提交。"+
			"执行完用 browser_screenshot 确认效果",
		[]string{"expression"}, map[string]any{
			"expression": str("要执行的 JS，如 document.querySelector('a').href"),
		},
		withReady(ready), withNotReadyNote(notReady),
		withGrantKey(browserGrantKey), withRiskNote(riskEval),
		withArgBrief(func(args map[string]any) string {
			return mcpsrv.TruncateRunes(mcpsrv.Arg(args, "expression"), 60)
		}))

	r.addCtx(browserContent, mcpsrv.LevelRead, "browser_content",
		"读取当前页面的正文文本（innerText，不含标签）。适合「打开这个页面并告诉我内容」类请求；"+
			"超长会截断，需要更精确的提取用 browser_eval",
		nil, map[string]any{},
		withReady(ready), withNotReadyNote(notReady))

	r.addCtx(browserClose, mcpsrv.LevelRead, "browser_close",
		"结束浏览器控制：协作模式只关 AI 自己开的标签页；无头模式关掉受管浏览器（不调也会 10 分钟空闲自动关）",
		nil, map[string]any{},
		withReady(ready), withNotReadyNote(notReady))

	r.addCtx(browserTabs, mcpsrv.LevelRead, "browser_tabs",
		"列出你自己浏览器里已打开的标签页（标题、地址、是否当前激活）。"+
			"只在浏览器扩展连接时可用；无扩展时不要用它，改用 browser_open 开独立无头页面",
		nil, map[string]any{},
		withReady(ready), withNotReadyNote(notReady))
}
