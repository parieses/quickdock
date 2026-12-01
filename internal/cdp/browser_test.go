package cdp

import (
	"strings"
	"testing"
)

// TestParseDevToolsLine 调试端口就绪行的解析：ws URL 与端口都要拆出来，
// 行尾换行/其它 stderr 噪音行不能误命中。
// TestPickPageTarget browser target 绝不能被当成页面端点：那正是
// "'Page.navigate' wasn't found" 的根因。
func TestPickPageTarget(t *testing.T) {
	targets := []cdpTarget{
		{Type: "browser", URL: "", WebSocketDebuggerURL: "ws://127.0.0.1:9/devtools/browser/x"},
		{Type: "service_worker", URL: "https://example.com/sw.js", WebSocketDebuggerURL: "ws://127.0.0.1:9/devtools/service_worker/y"},
		{Type: "page", URL: "https://example.com/a", WebSocketDebuggerURL: "ws://127.0.0.1:9/devtools/page/a"},
	}
	got, err := pickPageTarget(targets)
	if err != nil || got != "ws://127.0.0.1:9/devtools/page/a" {
		t.Fatalf("应退到普通 page target，得到 %q err=%v", got, err)
	}

	targets = append(targets, cdpTarget{Type: "page", URL: "about:blank", WebSocketDebuggerURL: "ws://127.0.0.1:9/devtools/page/blank"})
	got, err = pickPageTarget(targets)
	if err != nil || got != "ws://127.0.0.1:9/devtools/page/blank" {
		t.Fatalf("应优先 about:blank，得到 %q err=%v", got, err)
	}

	if _, err := pickPageTarget(targets[:2]); err == nil || !strings.Contains(err.Error(), "type=page") {
		t.Fatalf("没有 page target 时应报错并给出线索，得到 %v", err)
	}
}

func TestParseDevToolsLine(t *testing.T) {
	u, p, ok := parseDevToolsLine("[1234:5678:0930/120000.000:INFO:devtools_server.go] DevTools listening on ws://127.0.0.1:54321/devtools/browser/abc-123\r\n")
	if !ok || p != 54321 || u != "ws://127.0.0.1:54321/devtools/browser/abc-123" {
		t.Fatalf("标准行解析不符: ok=%v u=%s p=%d", ok, u, p)
	}
	if _, _, ok := parseDevToolsLine("[INFO] some other startup noise"); ok {
		t.Fatal("噪音行不该被命中")
	}
	if _, _, ok := parseDevToolsLine("DevTools listening on ws://127.0.0.1:notaport/x"); ok {
		t.Fatal("端口非数字不该被命中")
	}
}
