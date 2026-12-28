package services

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestSanitizeToastText(t *testing.T) {
	// 复现 issue：AI 回答预览里的 4 字节 emoji 会让 Windows Toast 的
	// HSTRING 少算 UTF-16 码元，尾部 </toast> 被截断并报 0xC00CE55F。
	title := "AI 回答已完成：给我代码 修复 emoji 编码问题（GBK 不…(truncated)"
	body := "以下是需要替换的部分（共 6 处 emoji 符号）：\n```diff\n- print(\"💾 磁盘空间\")\n+ print(\"[Disk Space]\")\n- print(\"🧹 临时文件清理\")\n+ print(\"[Temp Clean]\")\n💡 提示"

	gotTitle := sanitizeToastText(title)
	gotBody := sanitizeToastText(body)
	if gotTitle != title {
		t.Fatalf("纯 BMP 标题不应被改动: %q", gotTitle)
	}
	if strings.Contains(gotBody, "💾") || strings.Contains(gotBody, "🧹") || strings.Contains(gotBody, "💡") {
		t.Fatalf("补充平面 emoji 未剔除: %q", gotBody)
	}
	if !strings.Contains(gotBody, "磁盘空间") || !strings.Contains(gotBody, "```diff") {
		t.Fatalf("正文中文与代码块被误删: %q", gotBody)
	}
	// go-ole NewHString 以 rune 数作 UTF-16 长度：清洗后两者必须相等。
	if n, u := len([]rune(gotBody)), len(utf16.Encode([]rune(gotBody))); n != u {
		t.Fatalf("UTF-16 码元数与 rune 数不一致: rune=%d utf16=%d", n, u)
	}
}

func TestSanitizeToastTextKeepsXMLSpecialCharsAndBMP(t *testing.T) {
	in := "🔴 监控告警：a & b < c > d\n⚠️ 注意\t\x00\x0b\x1f\ufffe"
	want := " 监控告警：a & b < c > d\n⚠️ 注意\t"
	if got := sanitizeToastText(in); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
