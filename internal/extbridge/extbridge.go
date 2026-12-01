// Package extbridge QuickDock ↔ 浏览器扩展的实时桥（协作模式的通道）。
//
// 与 /vault/* 的「请求-响应」不同，浏览器控制是一条**长连接**：
// AI 工具随时可能要往用户正开着的标签页发命令（点这个、读那个、截个图），
// HTTP 轮询延迟大、还要扩展端养一个闹钟；WebSocket 一条连接双向推，
// 「扩展在不在线」也由连接状态直接得出，不用探测。
//
// 协议（JSON 文本帧）：
//
//	宿主 → 扩展  {"type":"cmd","id":1,"name":"navigate","args":{"url":"..."}}
//	宿主 → 扩展  {"type":"ping"}                       （20s 一次，兼作存活探测）
//	扩展 → 宿主  {"type":"pong"}
//	扩展 → 宿主  {"type":"result","id":1,"ok":true,"data":{...},"error":""}
//	扩展 → 宿主  {"type":"hello","version":1,"ua":"Chrome/…"}
//
// 为什么放 internal 而不是 services/credentials：
// services/ai/tools 要直接驱动它，而那个包反向 import services 会成环
// （services 已经 import 了 ai/tools，credentials 又 import services）。
// 放 internal 成叶子包，credentials 负责鉴权后把连接交给这里，ai/tools
// 直接读状态、发命令，三方都不互相牵扯。
package extbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// 命令超时：navigate 要等页面 load 完给 30s，其余 15s 足够本地往返
// （超时的多半是页面卡死或 content script 没注入）。
const (
	cmdTimeoutDefault = 15 * time.Second
	cmdTimeoutNav     = 30 * time.Second
)

// Bridge 一条扩展连接的全生命周期管理。全局单例（Global）：
// 用户同时开着的浏览器就一份，没有多实例的语义。
type Bridge struct {
	mu        sync.Mutex
	conn      *websocket.Conn
	ver       int    // 扩展上报的协议版本
	ua        string // 扩展上报的浏览器 UA
	nextID    int64
	pending   map[int64]chan cmdResult
	lastTab   int64 // 最近一次被 AI 命令碰过的标签页（工具的默认目标）
	openedTab int64 // AI 自己新开的标签页（browser_close 只关自己开的）
}

// Global 全局桥实例。
var Global = &Bridge{pending: map[int64]chan cmdResult{}}

type cmdResult struct {
	data  json.RawMessage
	err   string
	valid bool
}

// Connected 扩展是否在线（WS 还连着）。
func (b *Bridge) Connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil
}

// Status 给设置页/日志看的连接信息。
func (b *Bridge) Status() (connected bool, ua string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil, b.ua
}

// HandleWS 接管一条已通过鉴权的升级请求。
//
// 鉴权（Origin 白名单 + token）由调用方做——这里只管连接本身：
// 读循环、ping 保活、断连清理。宿主的 http.Server 带 15s 读写超时，
// 劫持后必须显式清掉，否则空闲 15 秒就被掐。
func (b *Bridge) HandleWS(ctx context.Context, conn *websocket.Conn) {
	// server 的 15s 读写超时不用手动清：本包所有读写都带自己的 ctx
	// deadline（ping 10s / read 65s），coder/websocket 会按 ctx 覆设。

	b.mu.Lock()
	// 单连接语义：新连接顶掉旧的（扩展 reload / 浏览器重启都会重连）。
	if old := b.conn; old != nil {
		_ = old.Close(websocket.StatusNormalClosure, "replaced")
	}
	b.conn = conn
	b.pending = map[int64]chan cmdResult{}
	b.mu.Unlock()

	// 保活：20s 一拍。一来探活（60s 没回 pong 判掉线），二来 MV3 的
	// service worker 靠入站流量重置休眠计时器——没有这个 ping，
	// 扩展侧 30 秒就睡，睡一次掉一次线。
	go b.pingLoop(ctx)

	b.readLoop(ctx)

	b.mu.Lock()
	b.conn = nil
	// 断连时所有等结果的调用方一起失败，别吊死。
	for id, ch := range b.pending {
		ch <- cmdResult{err: "浏览器扩展连接已断开", valid: true}
		delete(b.pending, id)
	}
	b.lastTab, b.openedTab = 0, 0
	b.mu.Unlock()
}

func (b *Bridge) pingLoop(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			b.mu.Lock()
			conn := b.conn
			b.mu.Unlock()
			if conn == nil {
				return
			}
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			werr := conn.Write(pctx, websocket.MessageText, []byte(`{"type":"ping"}`))
			cancel()
			if werr != nil {
				return // 写失败即掉线，读循环会收尾
			}
		}
	}
}

// inbox 扩展→宿主的消息。
type inbox struct {
	Type    string          `json:"type"`
	ID      int64           `json:"id"`
	OK      bool            `json:"ok"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Version int             `json:"version"`
	UA      string          `json:"ua"`
}

func (b *Bridge) readLoop(ctx context.Context) {
	for {
		b.mu.Lock()
		conn := b.conn
		b.mu.Unlock()
		if conn == nil {
			return
		}
		rctx, cancel := context.WithTimeout(ctx, 65*time.Second) // 略大于 ping 间隔×3
		_, data, err := conn.Read(rctx)
		cancel()
		if err != nil {
			_ = conn.Close(websocket.StatusGoingAway, "read error")
			return
		}
		var m inbox
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "pong", "hello":
			// hello 只用来记元信息；pong 即存活。
			b.mu.Lock()
			if m.Type == "hello" {
				b.ver, b.ua = m.Version, m.UA
			}
			b.mu.Unlock()
		case "result":
			b.mu.Lock()
			ch, ok := b.pending[m.ID]
			delete(b.pending, m.ID)
			b.mu.Unlock()
			if ok {
				r := cmdResult{data: m.Data, err: m.Error, valid: true}
				if !m.OK && r.err == "" {
					r.err = "扩展执行失败"
				}
				ch <- r
			}
		}
	}
}

// Command 下发一条命令并等结果。
//
// name 与扩展端 background.js 的 runCommand 分支同名约定：
// navigate / read / dom / screenshot / close_tab / tabs。
// eval 不再使用：扩展 MV3 的 CSP 禁止 eval/Function，见 browser_dom。
func (b *Bridge) Command(ctx context.Context, name string, args map[string]any) (json.RawMessage, error) {
	timeout := cmdTimeoutDefault
	if name == "navigate" {
		timeout = cmdTimeoutNav
	}
	b.mu.Lock()
	conn := b.conn
	if conn == nil {
		b.mu.Unlock()
		return nil, errors.New("浏览器扩展未连接：在 QuickDock 密码库页开启「浏览器集成」并在浏览器里装好扩展后重试")
	}
	b.nextID++
	id := b.nextID
	ch := make(chan cmdResult, 1)
	b.pending[id] = ch
	// 默认目标：AI 最近碰过的标签页；没有（本轮还没碰过）就由扩展端
	// 落到「用户当前激活的标签页」。tabId 不塞进 args 就是这个语义。
	if args == nil {
		args = map[string]any{}
	}
	if _, has := args["tabId"]; !has && b.lastTab > 0 && name != "tabs" {
		args["tabId"] = b.lastTab
	}
	b.mu.Unlock()

	payload, _ := json.Marshal(map[string]any{"type": "cmd", "id": id, "name": name, "args": args})
	wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
	werr := conn.Write(wctx, websocket.MessageText, payload)
	wcancel()
	if werr != nil {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, fmt.Errorf("命令发送失败：%w", werr)
	}

	tctx, tcancel := context.WithTimeout(ctx, timeout)
	defer tcancel()
	select {
	case r := <-ch:
		if r.err != "" {
			return nil, errors.New(r.err)
		}
		// 回包里带 tabId 就记成「最近碰过」：目标追踪内聚在桥里，
		// 工具层不用每次都记得回填（上一版工具层自己记，漏了一处
		// 目标就漂回用户当前页，很难排查）。
		var tab struct {
			TabID int64 `json:"tabId"`
		}
		if json.Unmarshal(r.data, &tab) == nil && tab.TabID > 0 {
			b.mu.Lock()
			b.lastTab = tab.TabID
			b.mu.Unlock()
		}
		return r.data, nil
	case <-tctx.Done():
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("扩展执行 %s 超时（%v）——页面可能没响应", name, timeout)
	}
}

// RememberTab 记录 AI 碰过的标签页（navigate/eval 等返回 tabId 后由工具调用）。
//
// openedByAI > 0 表示这个标签页是 AI 自己新开的（browser_close 只关自己开的，
// 绝不关用户手动开着的页面）。
func (b *Bridge) RememberTab(tabID, openedByAI int64) {
	b.mu.Lock()
	if tabID > 0 {
		b.lastTab = tabID
	}
	if openedByAI > 0 {
		b.openedTab = openedByAI
	}
	b.mu.Unlock()
}

// OpenedTab AI 最近一次自己新开的标签页（browser_close 的目标；0 = 没开过）。
func (b *Bridge) OpenedTab() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.openedTab
}

// ForgetTab browser_close 后忘掉目标（标签页已关/会话结束）。
func (b *Bridge) ForgetTab() {
	b.mu.Lock()
	b.lastTab, b.openedTab = 0, 0
	b.mu.Unlock()
}
