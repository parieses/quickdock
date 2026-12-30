package mailclient

import (
	"reflect"
	"testing"

	"quickdock/internal/db"
)

func TestToggleFlag(t *testing.T) {
	if got := toggleFlag("\\Seen", "\\Seen", true); got != "\\Seen" {
		t.Fatalf("重复添加: %q", got)
	}
	if got := toggleFlag("\\Seen \\Flagged", "\\Seen", false); got != "\\Flagged" {
		t.Fatalf("移除: %q", got)
	}
	if got := toggleFlag("", "\\Flagged", true); got != "\\Flagged" {
		t.Fatalf("新增: %q", got)
	}
}

func TestSplitAddrs(t *testing.T) {
	got := splitAddrs("a@example.com, b@example.com; c@example.com，d@example.com")
	want := []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestFindMailFolder(t *testing.T) {
	folders := []db.MailFolder{
		{Name: "INBOX", Flags: "\\HasNoChildren"},
		{Name: "Sent Messages", Flags: "\\Sent"},
		{Name: "Deleted Messages", Flags: "\\Trash"},
	}
	if got := findMailFolder(folders, "\\Sent", "已发送"); got != "Sent Messages" {
		t.Fatalf("已发送: %q", got)
	}
	if got := findMailFolder(folders, "\\Trash", "已删除"); got != "Deleted Messages" {
		t.Fatalf("已删除: %q", got)
	}
	if got := findMailFolder(folders, "\\Drafts"); got != "" {
		t.Fatalf("不存在: %q", got)
	}
}

func TestPreviewMIME(t *testing.T) {
	if got, ok := previewMIME(&db.MailAttachment{Filename: "a.pdf", ContentType: "application/octet-stream"}); !ok || got != "application/pdf" {
		t.Fatalf("PDF 扩展名兜底: %q %v", got, ok)
	}
	if got, ok := previewMIME(&db.MailAttachment{Filename: "photo", ContentType: "image/JPEG; charset=binary"}); !ok || got != "image/jpeg" {
		t.Fatalf("图片 MIME: %q %v", got, ok)
	}
	if _, ok := previewMIME(&db.MailAttachment{Filename: "a.exe", ContentType: "application/octet-stream"}); ok {
		t.Fatal("可执行文件不应允许预览")
	}
}
