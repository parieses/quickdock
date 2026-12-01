package aitools

import (
	"errors"
	"runtime"
	"testing"

	mcpsrv "quickdock/internal/mcp"
)

// TestBrowserToolsRegistered 6 个浏览器工具都注册进了 agent 注册表，
// 域、等级与平台门正确（非 Windows 全部隐藏）。
func TestBrowserToolsRegistered(t *testing.T) {
	Register(Deps{}) // 空依赖注册：只验证清单与元数据，不执行 handler
	names := []string{"browser_open", "browser_screenshot", "browser_eval", "browser_content", "browser_close", "browser_tabs"}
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
	for _, n := range []string{"browser_screenshot", "browser_content", "browser_close", "browser_tabs"} {
		if lv := mcpsrv.ToolLevel(n); lv != mcpsrv.LevelRead {
			t.Errorf("%s 等级 = %d，期望 LevelRead", n, lv)
		}
	}
}

// TestIsExtDisconnected 只有通道断开才允许截图兜底到无头；扩展执行失败
// （页面没加载完、权限被拒）兜底过去是答非所问，必须原样报错。
func TestIsExtDisconnected(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"浏览器扩展连接已断开", true},
		{"浏览器扩展未连接：在 QuickDock 密码库页开启", true},
		{"命令发送失败：closed", true},
		{"扩展执行失败：找不到目标标签页", false},
		{"截图数据解析失败：invalid character", false},
		{"", false},
	}
	for _, c := range cases {
		if got := isExtDisconnected(errors.New(c.msg)); got != c.want {
			t.Errorf("isExtDisconnected(%q) = %v, want %v", c.msg, got, c.want)
		}
	}
	if isExtDisconnected(nil) {
		t.Error("nil 不应判为断连")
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
