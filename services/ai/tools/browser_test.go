package aitools

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	mcpsrv "quickdock/internal/mcp"
)

// TestBrowserToolsRegistered 7 个浏览器工具都注册进了 agent 注册表，
// 域、等级与平台门正确（非 Windows 全部隐藏）。
func TestBrowserToolsRegistered(t *testing.T) {
	Register(Deps{}) // 空依赖注册：只验证清单与元数据，不执行 handler
	names := []string{"browser_open", "browser_screenshot", "browser_eval", "browser_dom", "browser_content", "browser_close", "browser_tabs"}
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
	// 等级：导航与 DOM/JS 操作是写类（会真实发起网络请求 / 改动页面），其余只读。
	for _, n := range []string{"browser_open", "browser_eval", "browser_dom"} {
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

// TestDomExpr 四种动作都生成对应 JS；选择器/定位文本/输入值走 JSON 转义，
// 带引号/反斜杠的值不能把脚本字符串撑破。
func TestDomExpr(t *testing.T) {
	cases := []struct {
		action, selector, text, value, want string
		dy                                  int
	}{
		{"click", "#submit", "", "", "el.click();", 0},
		{"fill", "input[name=email]", "", `a"b\c`, `setNative(el, "a\"b\\c");`, 0},
		{"read", "#user", "", "", "action: 'read'", 0},
		{"scroll", "", "", "", "window.scrollTo(0, 0);", 0},
		{"scroll", "#target", "", "", "el.scrollIntoView({ block: 'center' });", 0},
		{"scroll", "", "", "", "window.scrollBy(0, 300);", 300},
		// 子页签没有 href：省略 selector 时用可见文本定位。
		{"click", "", "Java", "", `label(n) === t`, 0},
		{"click", ".tab", "Node", "", `未找到文本为「`, 0},
		{"scroll", "", "HTML", "", "el.scrollIntoView({ block: 'center' });", 0},
	}
	for _, c := range cases {
		js := domExpr(c.action, c.selector, c.text, c.value, c.dy)
		if !strings.Contains(js, c.want) {
			t.Errorf("%s 生成的 JS 缺 %q:\n%s", c.action, c.want, js)
		}
	}
	js := domExpr("fill", "#x", "", `"; alert(1); //`, 0)
	if !strings.Contains(js, `setNative(el, "\"; alert(1); //");`) {
		t.Fatalf("输入值的引号未转义，可能撑破脚本字符串:\n%s", js)
	}
	// 定位文本也走 JSON 转义，不能靠拼字符串注入脚本。
	js = domExpr("click", "", `"; alert(1); //`, "", 0)
	if !strings.Contains(js, `const txt = "\"; alert(1); //";`) {
		t.Fatalf("定位文本的引号未转义:\n%s", js)
	}
	// 整页滚动既没有选择器也没有文本，不能套「未找到元素」的硬失败。
	if strings.Contains(domExpr("scroll", "", "", "", 0), "if (true && !el)") {
		t.Fatal("整页滚动不应要求选择器或文本")
	}
}

// TestBrowserDomArgs 参数校验在选通道之前完成，缺参直接报具体名字。
func TestBrowserDomArgs(t *testing.T) {
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "action"},
		{map[string]any{"action": "bad"}, "action"},
		{map[string]any{"action": "click"}, "selector"},
		{map[string]any{"action": "read", "text": ""}, "selector"},
		{map[string]any{"action": "fill", "selector": "#x"}, "value"},
	}
	for _, c := range cases {
		_, err := browserDom(context.Background(), Deps{}, c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("args=%v err=%v，期望包含 %q", c.args, err, c.want)
		}
	}
}
