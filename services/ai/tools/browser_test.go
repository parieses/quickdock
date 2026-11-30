package aitools

import (
	"runtime"
	"testing"

	mcpsrv "quickdock/internal/mcp"
)

// TestBrowserToolsRegistered 5 个浏览器工具都注册进了 agent 注册表，
// 域、等级与平台门正确（非 Windows 全部隐藏）。
func TestBrowserToolsRegistered(t *testing.T) {
	Register(Deps{}) // 空依赖注册：只验证清单与元数据，不执行 handler
	names := []string{"browser_open", "browser_screenshot", "browser_eval", "browser_content", "browser_close"}
	for _, n := range names {
		tool, ok := mcpsrv.ToolByName(n)
		if !ok {
			t.Fatalf("工具 %s 未注册", n)
		}
		if tool.Domain != mcpsrv.CategoryComputer {
			t.Errorf("%s 域 = %s，期望 computer", n, tool.Domain)
		}
		if tool.Ready == nil {
			t.Fatalf("%s 缺 Ready 门", n)
		}
		if got := tool.Ready(); got != (runtime.GOOS == "windows") {
			t.Errorf("%s Ready=%v，期望 GOOS 判定（GOOS=%s）", n, got, runtime.GOOS)
		}
	}
	// 等级：导航与执行 JS 是写类（会真实发起网络请求 / 改动页面），其余只读。
	for _, n := range []string{"browser_open", "browser_eval"} {
		if lv := mcpsrv.ToolLevel(n); lv != mcpsrv.LevelWrite {
			t.Errorf("%s 等级 = %d，期望 LevelWrite", n, lv)
		}
	}
	for _, n := range []string{"browser_screenshot", "browser_content", "browser_close"} {
		if lv := mcpsrv.ToolLevel(n); lv != mcpsrv.LevelRead {
			t.Errorf("%s 等级 = %d，期望 LevelRead", n, lv)
		}
	}
}

// TestNormalizeURL 地址补协议：裸域名补 https，带协议的原样保留。
func TestNormalizeURL(t *testing.T) {
	if got := normalizeURL("example.com"); got != "https://example.com" {
		t.Fatalf("裸域名应补 https://: %s", got)
	}
	if got := normalizeURL("http://a.b/c"); got != "http://a.b/c" {
		t.Fatalf("带协议原样保留: %s", got)
	}
	if got := normalizeURL("FILE:///D:/x.html"); got != "FILE:///D:/x.html" {
		t.Fatalf("file:// 大小写不敏感保留: %s", got)
	}
}
