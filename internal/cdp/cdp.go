package cdp

// Chrome DevTools Protocol 的最小客户端。
//
// 为什么不用 chromedp：那会拖进几十个间接依赖，而这里只需要「开页面 / 截图 /
// 执行 JS / 读内容」四个动作。coder/websocket 已在依赖图里（Wails 自带），
// 加上一个几百行的薄客户端就够了——多一个重型依赖换不来额外的能力。
//
// 协议形态：一条 WebSocket，消息是 JSON。请求带自增 id，响应带同 id；
// 不带 id 的是事件（Page.loadEventFired 之类），按 method 分发给监听者。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// CallTimeout 单条 CDP 命令的默认超时。
const CallTimeout = 20 * time.Second

// Conn 一条到浏览器调试端口的连接。
type Conn struct {
	ws      *websocket.Conn
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan cdpMsg
	evMu    sync.Mutex
	events  map[string][]chan cdpMsg
	closed  chan struct{}
	once    sync.Once
}

type cdpMsg struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpError       `json:"error,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Dial 连接调试 WebSocket（ws://127.0.0.1:port/devtools/page/...）。
func Dial(ctx context.Context, wsURL string) (*Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(dctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("连接浏览器调试端口失败：%w", err)
	}
	ws.SetReadLimit(64 << 20) // 截图 base64 能到十几 MB，默认 32KB 的读上限会直接断连
	c := &Conn{
		ws:      ws,
		pending: map[int64]chan cdpMsg{},
		events:  map[string][]chan cdpMsg{},
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// readLoop 收消息：带 id 的回给等待者，其余按事件分发。
func (c *Conn) readLoop() {
	defer c.closeAll()
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			return
		}
		var m cdpMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch, ok := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ok {
				ch <- m
			}
			continue
		}
		if m.Method != "" {
			c.evMu.Lock()
			subs := make([]chan cdpMsg, len(c.events[m.Method]))
			copy(subs, c.events[m.Method])
			c.evMu.Unlock()
			for _, ch := range subs {
				select {
				case ch <- m:
				default: // 订阅者不收就丢弃：事件是通知语义，堵住读循环才是灾难
				}
			}
		}
	}
}

// Call 发一条命令并等响应。
func (c *Conn) Call(ctx context.Context, method string, params map[string]any, result any) error {
	dctx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		dctx, cancel = context.WithTimeout(ctx, CallTimeout)
		defer cancel()
	}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan cdpMsg, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	req, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	// 写串行化：CDP 允许并发请求，但 websocket 写端并发会报并发写错误。
	c.mu.Lock()
	err = c.ws.Write(dctx, websocket.MessageText, req)
	c.mu.Unlock()
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("发送 %s 失败：%w", method, err)
	}

	select {
	case m := <-ch:
		if m.Error != nil {
			return fmt.Errorf("%s 被浏览器拒绝：%s", method, m.Error.Message)
		}
		if result != nil && len(m.Result) > 0 {
			if uerr := json.Unmarshal(m.Result, result); uerr != nil {
				return fmt.Errorf("%s 响应解析失败：%w", method, uerr)
			}
		}
		return nil
	case <-dctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		if errors.Is(dctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s 超时（%s）", method, CallTimeout)
		}
		return dctx.Err()
	case <-c.closed:
		return errors.New("浏览器连接已断开")
	}
}

// WaitEvent 等一个指定 method 的事件。
//
// 订阅放在等待之前——loadEventFired 可能在 navigate 的响应返回前就到。
func (c *Conn) WaitEvent(ctx context.Context, method string, timeout time.Duration) (json.RawMessage, bool) {
	ch := make(chan cdpMsg, 4)
	c.evMu.Lock()
	c.events[method] = append(c.events[method], ch)
	c.evMu.Unlock()
	defer func() {
		c.evMu.Lock()
		list := c.events[method]
		for i, sub := range list {
			if sub == ch {
				c.events[method] = append(list[:i], list[i+1:]...)
				break
			}
		}
		c.evMu.Unlock()
	}()

	wctx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		wctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	select {
	case m := <-ch:
		return m.Params, true
	case <-wctx.Done():
		return nil, false
	case <-c.closed:
		return nil, false
	}
}

// Close 断开连接（浏览器进程由启动方负责杀）。
func (c *Conn) Close() {
	c.once.Do(func() { close(c.closed) })
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

func (c *Conn) closeAll() {
	c.once.Do(func() { close(c.closed) })
	c.mu.Lock()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
}
