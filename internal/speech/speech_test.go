package speech

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanForSpeech(t *testing.T) {
	in := "# 标题\n\n```go\nfmt.Println(\"secret\")\n```\n\n见 [文档](https://example.com/a) 和 https://foo.bar\n- **重点**：`code` ~~删除~~"
	got := CleanForSpeech(in)
	for _, bad := range []string{"fmt.Println", "https://", "[文档]", "```", "**", "~~", "`"} {
		if strings.Contains(got, bad) {
			t.Fatalf("CleanForSpeech 仍含 %q: %q", bad, got)
		}
	}
	if !strings.Contains(got, "重点") || !strings.Contains(got, "文档") {
		t.Fatalf("CleanForSpeech 丢了正文: %q", got)
	}
}

func TestCleanForSpeechLimit(t *testing.T) {
	got := CleanForSpeech(strings.Repeat("字", maxSpeakRunes+100))
	if utf8.RuneCountInString(got) != maxSpeakRunes+2 { // 8000 正文 + "……"
		t.Fatalf("length = %d, want %d", utf8.RuneCountInString(got), maxSpeakRunes+2)
	}
}
