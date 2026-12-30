package mailclient

import (
	"strings"
	"testing"
	"time"
)

func TestSMTPEndpointFor(t *testing.T) {
	cases := []struct {
		imapHost string
		host     string
		port     int
		tls      bool
	}{
		{"imap.qq.com", "smtp.qq.com", 465, true},
		{"imap.exmail.qq.com", "smtp.exmail.qq.com", 465, true},
		{"imap.163.com", "smtp.163.com", 465, true},
		{"imap.mail.me.com", "smtp.mail.me.com", 587, false},
		{"outlook.office365.com", "smtp.office365.com", 587, false},
		{"imap.gmail.com", "smtp.gmail.com", 465, true},
	}
	for _, c := range cases {
		ep := smtpEndpointFor(c.imapHost)
		if ep.host != c.host || ep.port != c.port || ep.implicitTLS != c.tls {
			t.Errorf("smtpEndpointFor(%q) = %+v, want %s:%d tls=%v", c.imapHost, ep, c.host, c.port, c.tls)
		}
	}
}

func TestBuildRawMail(t *testing.T) {
	raw, err := buildRawMail(
		"me@qq.com",
		[]string{"a@example.com"},
		[]string{"b@example.com"},
		"中文主题 测试",
		"第一行\n第二行中文",
		time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{
		"From: <me@qq.com>", "To: a@example.com", "Cc: b@example.com",
		"Subject: =?UTF-8?q?", "Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: quoted-printable",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("raw mail missing %q:\n%s", want, s)
		}
	}
	if !strings.Contains(s, "\r\n\r\n") {
		t.Errorf("missing header/body separator")
	}
}

func TestBuildRawMailRoundTrip(t *testing.T) {
	bodies := []string{
		"你好",
		"第一行\n第二行中文",
		strings.Repeat("中文正文测试行，包含很长的内容用于触发 quoted-printable 软换行。\n", 20),
	}
	attsList := [][]MailAttachment{
		nil,
		{{Name: "报告 2026.txt", ContentType: "application/octet-stream", Data: []byte("hello attachment")}},
	}
	for _, body := range bodies {
		for _, atts := range attsList {
			raw, err := buildRawMail("me@qq.com", []string{"a@example.com"}, nil, "中文主题", body, time.Now(), atts)
			if err != nil {
				t.Fatal(err)
			}
			p, err := parseMessage(raw, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			got := strings.ReplaceAll(p.Text, "\r\n", "\n")
			if got != body {
				t.Errorf("round trip body mismatch (atts=%d): got %q, want %q", len(atts), got, body)
			}
		}
	}
}

func TestBuildRawMailWithAttachment(t *testing.T) {
	raw, err := buildRawMail(
		"me@qq.com", []string{"a@example.com"}, nil, "带附件",
		"正文", time.Now(),
		[]MailAttachment{{Name: "报告 2026.txt", ContentType: "text/plain", Data: []byte("hello attachment")}},
	)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{
		"multipart/mixed", "Content-Disposition: attachment", "filename*=utf-8''",
		"aGVsbG8gYXR0YWNobWVudA==",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("raw mail missing %q:\n%s", want, s)
		}
	}
}
