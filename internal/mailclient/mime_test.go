package mailclient

import (
	"encoding/base64"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestParseMessageMultipartAndAttachment(t *testing.T) {
	att := base64.StdEncoding.EncodeToString([]byte("hello attachment"))
	raw := "From: Alice <alice@example.com>\r\n" +
		"Subject: 测试邮件\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"BOUND\"\r\n\r\n" +
		"--BOUND\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"正文第一行\r\n" +
		"--BOUND\r\n" +
		"Content-Type: application/octet-stream; name=\"note.txt\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: attachment; filename=\"note.txt\"\r\n\r\n" +
		att + "\r\n" +
		"--BOUND--\r\n"
	p, err := parseMessage([]byte(raw), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Text, "正文第一行") {
		t.Fatalf("正文丢失: %q", p.Text)
	}
	if len(p.Attachments) != 1 || p.Attachments[0].Filename != "note.txt" {
		t.Fatalf("附件解析错误: %+v", p.Attachments)
	}
	if p.Attachments[0].Size != int64(len("hello attachment")) {
		t.Fatalf("附件大小错误: %d", p.Attachments[0].Size)
	}
	if p.Attachments[0].SHA256 == "" || p.Attachments[0].Path == "" {
		t.Fatalf("附件落盘元信息缺失: %+v", p.Attachments[0])
	}
}

func TestDecodeCharsetGBK(t *testing.T) {
	gbk, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("中文正文"))
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeCharset("gbk", gbk); got != "中文正文" {
		t.Fatalf("GBK 解码错误: %q", got)
	}
}

func TestPreviewOf(t *testing.T) {
	if got := previewOf("  a   b\nc ", 20); got != "a b c" {
		t.Fatalf("空白折叠错误: %q", got)
	}
}
