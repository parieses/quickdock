package cdp

import "testing"

// TestParseDevToolsLine 调试端口就绪行的解析：ws URL 与端口都要拆出来，
// 行尾换行/其它 stderr 噪音行不能误命中。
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
