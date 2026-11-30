package extbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// resetTest 单例全局态在测试间要归零，否则上一条用例的连接/lastTab 会串味。
func resetTest(t *testing.T) {
	t.Helper()
	Global.mu.Lock()
	if Global.conn != nil {
		Global.conn.CloseNow()
	}
	Global.conn = nil
	Global.pending = map[int64]chan cmdResult{}
	Global.nextID = 0
	Global.lastTab, Global.openedTab = 0, 0
	Global.mu.Unlock()
}

// fakeExt 一个最小假扩展：httptest 服务端把升级连接交给 Global.HandleWS
// （与 credentials.extWS 鉴权通过后的路径一致）；客户端 goroutine 模拟
// 扩展侧读循环——收到 cmd 回 result、收到 ping 回 pong。
type fakeExt struct {
	srv      *httptest.Server
	lastCmd  chan string // 最近一条命令名（断言宿主发了什么）
	lastArgs chan map[string]any
}

func startFakeExt(t *testing.T) *fakeExt {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeExt{
		lastCmd:  make(chan string, 4),
		lastArgs: make(chan map[string]any, 4),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		go Global.HandleWS(ctx, conn)
	}))
	t.Cleanup(func() {
		srv.Close()
		cancel()
		resetTest(t)
	})
	f.srv = srv
	return f
}

// dial 假扩展连上来，并开始响应宿主命令（replyer 决定回什么）。
func (f *fakeExt) dial(t *testing.T, replyer func(name string, args map[string]any) (any, string)) {
	t.Helper()
	wsURL := "ws" + f.srv.URL[len("http"):]
	conn, _, err := websocket.Dial(context.Background(), wsURL, nil)
	if err != nil {
		t.Fatalf("假扩展连接失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "test done") })
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var m struct {
				Type string         `json:"type"`
				ID   int64          `json:"id"`
				Name string         `json:"name"`
				Args map[string]any `json:"args"`
			}
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.Type {
			case "ping":
				_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"pong"}`))
			case "cmd":
				f.lastCmd <- m.Name
				f.lastArgs <- m.Args
				payload, errMsg := replyer(m.Name, m.Args)
				out := map[string]any{"type": "result", "id": m.ID, "ok": errMsg == ""}
				if errMsg != "" {
					out["error"] = errMsg
				} else {
					out["data"] = payload
				}
				b, _ := json.Marshal(out)
				_ = conn.Write(context.Background(), websocket.MessageText, b)
			}
		}
	}()
	// 给连接一点时间落到 Global（HandleWS 在服务端 goroutine 里跑）。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if Global.Connected() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("宿主没有记录到扩展连接")
}

func TestCommandRoundTrip(t *testing.T) {
	resetTest(t)
	f := startFakeExt(t)
	f.dial(t, func(name string, args map[string]any) (any, string) {
		return map[string]any{"type": "string", "value": `"2"`, "tabId": 42}, ""
	})
	if !Global.Connected() {
		t.Fatal("扩展应显示已连接")
	}
	data, err := Global.Command(context.Background(), "eval", map[string]any{"expression": "1+1"})
	if err != nil {
		t.Fatalf("Command 失败: %v", err)
	}
	var r struct {
		TabID int64  `json:"tabId"`
		Value string `json:"value"`
	}
	if json.Unmarshal(data, &r) != nil || r.Value != `"2"` || r.TabID != 42 {
		t.Fatalf("回包内容不对: %s", data)
	}
}

func TestCommandCarriesLastTab(t *testing.T) {
	resetTest(t)
	f := startFakeExt(t)
	f.dial(t, func(name string, args map[string]any) (any, string) {
		return map[string]any{"tabId": 7}, ""
	})
	// 第一次 navigate：没记过 tab，args 不带 tabId；回包记下 7。
	if _, err := Global.Command(context.Background(), "navigate", map[string]any{"url": "https://x.com"}); err != nil {
		t.Fatalf("navigate 失败: %v", err)
	}
	select {
	case a := <-f.lastArgs:
		if _, has := a["tabId"]; has {
			t.Fatalf("首次导航不应带 tabId: %v", a)
		}
		if a["url"] != "https://x.com" {
			t.Fatalf("首次导航应带 url: %v", a)
		}
	case <-time.After(time.Second):
		t.Fatal("没收到命令")
	}
	// 第二次 read：应自动带上 7。
	if _, err := Global.Command(context.Background(), "read", nil); err != nil {
		t.Fatalf("read 失败: %v", err)
	}
	select {
	case a := <-f.lastArgs:
		if a["tabId"] != float64(7) {
			t.Fatalf("第二次命令应自动带 lastTab=7: %v", a)
		}
	case <-time.After(time.Second):
		t.Fatal("没收到第二次命令")
	}
}

func TestCommandFailsWhenDisconnected(t *testing.T) {
	resetTest(t)
	if Global.Connected() {
		t.Fatal("初始不应有连接")
	}
	_, err := Global.Command(context.Background(), "read", nil)
	if err == nil {
		t.Fatal("未连接时 Command 应报错")
	}
}

func TestRememberAndForgetTab(t *testing.T) {
	resetTest(t)
	Global.RememberTab(9, 9)
	if Global.OpenedTab() != 9 {
		t.Fatalf("OpenedTab 应为 9，得 %d", Global.OpenedTab())
	}
	Global.ForgetTab()
	if Global.OpenedTab() != 0 {
		t.Fatal("ForgetTab 后 OpenedTab 应为 0")
	}
}
