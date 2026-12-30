package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMailStoreFoldersMessagesSearchAndBody(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer d.Close()

	folders := []MailFolder{
		{ID: "mb-1|INBOX", AccountID: "mb-1", Name: "INBOX", UIDValidity: 10, UIDNext: 4, Unseen: 2},
		{ID: "mb-1|Sent", AccountID: "mb-1", Name: "Sent", UIDValidity: 11, UIDNext: 1},
	}
	if err := d.UpsertMailFolders("mb-1", folders); err != nil {
		t.Fatal(err)
	}
	gotFolders, err := d.ListMailFolders("mb-1")
	if err != nil || len(gotFolders) != 2 {
		t.Fatalf("文件夹清单错误: %v %+v", err, gotFolders)
	}

	msgs := []MailMessage{
		{ID: "mb-1|INBOX|1", AccountID: "mb-1", FolderName: "INBOX", UID: 1, Subject: "验证码通知", FromAddr: "a@example.com", DateMs: 300},
		{ID: "mb-1|INBOX|2", AccountID: "mb-1", FolderName: "INBOX", UID: 2, Subject: "数据库优化周报", FromAddr: "b@example.com", DateMs: 200},
		{ID: "mb-1|INBOX|3", AccountID: "mb-1", FolderName: "INBOX", UID: 3, Subject: "版本发布", FromAddr: "c@example.com", DateMs: 100},
	}
	if err := d.UpsertMailMessages(msgs); err != nil {
		t.Fatal(err)
	}
	all, total, err := d.ListMailMessages("mb-1", "INBOX", "", 0, 2)
	if err != nil || total != 3 || len(all) != 2 || all[0].UID != 1 {
		t.Fatalf("分页错误: total=%d len=%d err=%v", total, len(all), err)
	}
	found, total, err := d.ListMailMessages("mb-1", "INBOX", "数据库", 0, 10)
	if err != nil || total != 1 || found[0].UID != 2 {
		t.Fatalf("FTS 中文检索错误: total=%d err=%v found=%+v", total, err, found)
	}
	short, total, err := d.ListMailMessages("mb-1", "INBOX", "发布", 0, 10)
	if err != nil || total != 1 || short[0].UID != 3 {
		t.Fatalf("短词 LIKE 回退错误: total=%d err=%v", total, err)
	}

	if err := d.SetMailBody("mb-1|INBOX|2", "完整正文", "<p>完整正文</p>", "/tmp/2.eml", []MailAttachment{
		{ID: "att-1", MessageID: "mb-1|INBOX|2", Filename: "a.pdf", Size: 12, SHA256: "abc", Path: "/tmp/abc"},
	}); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMailMessage("mb-1|INBOX|2")
	if err != nil || !m.BodyFetched || m.BodyText != "完整正文" {
		t.Fatalf("正文回写错误: %+v err=%v", m, err)
	}
	atts, err := d.ListMailAttachments(m.ID)
	if err != nil || len(atts) != 1 || atts[0].Filename != "a.pdf" {
		t.Fatalf("附件清单错误: %+v err=%v", atts, err)
	}
	if err := d.SetMailSync(MailSync{AccountID: "mb-1", FolderName: "INBOX", LastUID: 3, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	s, err := d.GetMailSync("mb-1", "INBOX")
	if err != nil || s.LastUID != 3 || s.Status != "ok" {
		t.Fatalf("同步位点错误: %+v err=%v", s, err)
	}
}

func TestMailStoreP2WriteOps(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	if err := d.UpsertMailFolders("mb-1", []MailFolder{
		{ID: "mb-1|INBOX", AccountID: "mb-1", Name: "INBOX", Unseen: 2},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMailMessages([]MailMessage{
		{ID: "mb-1|INBOX|1", AccountID: "mb-1", FolderName: "INBOX", UID: 1, Subject: "周报", FromAddr: "a@example.com", DateMs: 300},
		{ID: "mb-1|INBOX|2", AccountID: "mb-1", FolderName: "INBOX", UID: 2, Subject: "账单", FromAddr: "b@example.com", DateMs: 200},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateMailFlags([]string{"mb-1|INBOX|1"}, "\\Seen \\Flagged"); err != nil {
		t.Fatal(err)
	}
	m, err := d.GetMailMessage("mb-1|INBOX|1")
	if err != nil || m.Flags != "\\Seen \\Flagged" {
		t.Fatalf("flags 更新错误: %+v err=%v", m, err)
	}
	folders, err := d.ListMailFolders("mb-1")
	if err != nil || len(folders) != 1 || folders[0].Unseen != 1 {
		t.Fatalf("未读数重算错误: %+v err=%v", folders, err)
	}
	if err := d.DeleteMailMessages([]string{"mb-1|INBOX|2"}); err != nil {
		t.Fatal(err)
	}
	_, total, err := d.ListMailMessages("mb-1", "INBOX", "账单", 0, 10)
	if err != nil || total != 0 {
		t.Fatalf("删除后 FTS 未同步: total=%d err=%v", total, err)
	}
	if err := d.UpsertSentMail(MailMessage{
		ID: "mb-1|Sent Messages|1", AccountID: "mb-1", FolderName: "Sent Messages", UID: 1,
		Subject: "回复", FromAddr: "me@qq.com", DateMs: 400, BodyText: "已回复", BodyFetched: true,
	}); err != nil {
		t.Fatal(err)
	}
	sent, err := d.GetMailMessage("mb-1|Sent Messages|1")
	if err != nil || !sent.BodyFetched || sent.BodyText != "已回复" {
		t.Fatalf("已发送缓存错误: %+v err=%v", sent, err)
	}
	if err := d.SaveMailDraft(MailDraft{ID: "mb-1|draft", AccountID: "mb-1", ToAddrs: "a@example.com", Body: "草稿内容"}); err != nil {
		t.Fatal(err)
	}
	draft, err := d.GetMailDraft("mb-1")
	if err != nil || draft.ToAddrs != "a@example.com" || draft.Body != "草稿内容" {
		t.Fatalf("草稿读取错误: %+v err=%v", draft, err)
	}
	if err := d.DeleteMailDraft("mb-1|draft"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetMailDraft("mb-1"); err == nil {
		t.Fatal("草稿删除后仍可读")
	}
}

func TestMailStoreP3UnifiedQueryAndOffline(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	if err := d.UpsertMailFolders("mb-1", []MailFolder{
		{ID: "mb-1|INBOX", AccountID: "mb-1", Name: "INBOX", Flags: `\Inbox`},
		{ID: "mb-1|Sent", AccountID: "mb-1", Name: "Sent"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMailFolders("mb-2", []MailFolder{
		{ID: "mb-2|INBOX", AccountID: "mb-2", Name: "INBOX", Flags: `\Inbox`},
	}); err != nil {
		t.Fatal(err)
	}
	// 重新发现文件夹不能清掉用户的离线开关。
	if err := d.SetMailFolderOffline("mb-2|INBOX", true); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMailFolders("mb-2", []MailFolder{
		{ID: "mb-2|INBOX", AccountID: "mb-2", Name: "INBOX", Flags: `\Inbox`},
	}); err != nil {
		t.Fatal(err)
	}
	folders, err := d.ListMailFolders("mb-2")
	if err != nil || len(folders) != 1 || !folders[0].Offline {
		t.Fatalf("离线开关未保留: %+v err=%v", folders, err)
	}

	if err := d.UpsertMailMessages([]MailMessage{
		{ID: "mb-1|INBOX|1", AccountID: "mb-1", FolderName: "INBOX", UID: 1, Subject: "周报", FromAddr: "boss@corp.com", DateMs: 300},
		{ID: "mb-2|INBOX|1", AccountID: "mb-2", FolderName: "INBOX", UID: 1, Subject: "账单", FromAddr: "bill@bank.com", DateMs: 200, Flags: `\Seen`},
		{ID: "mb-1|Sent|1", AccountID: "mb-1", FolderName: "Sent", UID: 1, Subject: "回执", FromAddr: "me@corp.com", DateMs: 400},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetMailBody("mb-1|INBOX|1", "正文", "<p>正文</p>", "", []MailAttachment{
		{ID: "att-1", MessageID: "mb-1|INBOX|1", Filename: "report.pdf", Size: 10},
	}); err != nil {
		t.Fatal(err)
	}
	all, total, err := d.ListMailMessages("", UnifiedInboxFolder, "", 0, 50)
	if err != nil || total != 2 || len(all) != 2 {
		t.Fatalf("统一收件箱错误: total=%d len=%d err=%v", total, len(all), err)
	}
	unread, total, err := d.ListMailMessages("", UnifiedInboxFolder, "is:unread", 0, 50)
	if err != nil || total != 1 || unread[0].ID != "mb-1|INBOX|1" {
		t.Fatalf("is:unread 错误: total=%d err=%v", total, err)
	}
	_, total, err = d.ListMailMessages("", UnifiedInboxFolder, "is:starred", 0, 50)
	if err != nil || total != 0 {
		t.Fatalf("is:starred 错误: total=%d err=%v", total, err)
	}
	att, total, err := d.ListMailMessages("", UnifiedInboxFolder, "has:attachment", 0, 50)
	if err != nil || total != 1 || att[0].ID != "mb-1|INBOX|1" {
		t.Fatalf("has:attachment 错误: total=%d err=%v", total, err)
	}
	combo, total, err := d.ListMailMessages("", UnifiedInboxFolder, "from:corp.com is:unread has:attachment", 0, 50)
	if err != nil || total != 1 || combo[0].ID != "mb-1|INBOX|1" {
		t.Fatalf("组合条件错误: total=%d err=%v", total, err)
	}
}

func TestMailContacts(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	msgs := []MailMessage{
		{ID: "mb-1|INBOX|1", AccountID: "mb-1", FolderName: "INBOX", UID: 1, FromName: "Alice", FromAddr: "Alice@Example.com"},
		{ID: "mb-1|INBOX|2", AccountID: "mb-1", FolderName: "INBOX", UID: 2, FromName: "Alice", FromAddr: "alice@example.com"},
		{ID: "mb-1|INBOX|3", AccountID: "mb-1", FolderName: "INBOX", UID: 3, FromName: "Bob", FromAddr: "bob@example.com"},
	}
	if err := d.UpsertMailMessages(msgs); err != nil {
		t.Fatal(err)
	}
	if err := d.SaveMailDraft(MailDraft{
		ID: "mb-1|draft", AccountID: "mb-1", ToAddrs: "carol@example.com, alice@example.com",
	}); err != nil {
		t.Fatal(err)
	}
	cs, err := d.ListMailContacts(100)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 || cs[0].Email != "alice@example.com" || cs[0].Name != "Alice" || cs[2].Email != "carol@example.com" {
		t.Fatalf("联系人去重/排序错误: %+v", cs)
	}
}

func TestMailVirtualViewsAndAfter(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Now().UnixMilli()
	old := time.Now().AddDate(0, 0, -60).UnixMilli()
	msgs := []MailMessage{
		{ID: "mb-1|INBOX|1", AccountID: "mb-1", FolderName: "INBOX", UID: 1, Flags: `\Flagged`, DateMs: now},
		{ID: "mb-2|Archive|2", AccountID: "mb-2", FolderName: "Archive", UID: 2, Flags: `\Seen`, DateMs: now},
		{ID: "mb-1|INBOX|3", AccountID: "mb-1", FolderName: "INBOX", UID: 3, Flags: "", DateMs: old},
	}
	if err := d.UpsertMailMessages(msgs); err != nil {
		t.Fatal(err)
	}
	if err := d.SetMailBody("mb-1|INBOX|1", "text", "", "/tmp/1.eml", []MailAttachment{
		{ID: "att-1", MessageID: "mb-1|INBOX|1", Filename: "a.pdf"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		folder string
		want   int
	}{
		{UnreadViewFolder, 2},
		{StarredViewFolder, 1},
		{AttachmentViewFolder, 1},
	} {
		_, n, err := d.ListMailMessages("", tc.folder, "", 0, 50)
		if err != nil || n != tc.want {
			t.Fatalf("虚拟视图 %s: got %d err=%v want %d", tc.folder, n, err, tc.want)
		}
	}
	_, n, err := d.ListMailMessages("", UnreadViewFolder, "after:7d", 0, 50)
	if err != nil || n != 1 {
		t.Fatalf("after:7d 过滤: got %d err=%v want 1", n, err)
	}
}
