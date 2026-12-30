package db

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 邮件中心缓存记录。JSON tag 供 Wails 绑定透传到前端。
type MailFolder struct {
	ID          string `json:"id"`
	AccountID   string `json:"accountId"`
	Name        string `json:"name"`
	Delimiter   string `json:"delimiter"`
	Flags       string `json:"flags"`
	UIDValidity int64  `json:"uidValidity"`
	UIDNext     int64  `json:"uidNext"`
	Unseen      int    `json:"unseen"`
	SyncedAt    int64  `json:"syncedAt"`
	Offline     bool   `json:"offline"`
}

type MailMessage struct {
	ID          string `json:"id"`
	AccountID   string `json:"accountId"`
	FolderName  string `json:"folderName"`
	UID         uint32 `json:"uid"`
	Subject     string `json:"subject"`
	FromName    string `json:"fromName"`
	FromAddr    string `json:"fromAddr"`
	DateMs      int64  `json:"dateMs"`
	Flags       string `json:"flags"`
	Size        int64  `json:"size"`
	BodyPreview string `json:"bodyPreview"`
	BodyText    string `json:"bodyText"`
	BodyHTML    string `json:"bodyHtml"`
	EMLPath     string `json:"emlPath"`
	BodyFetched bool   `json:"bodyFetched"`
	MessageID   string `json:"messageId"`
	InReplyTo   string `json:"inReplyTo"`
	References  string `json:"references"`
	CreatedAt   int64  `json:"createdAt"`
}

type MailAttachment struct {
	ID          string `json:"id"`
	MessageID   string `json:"messageId"`
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Path        string `json:"path"`
}

type MailSync struct {
	AccountID  string `json:"accountId"`
	FolderName string `json:"folderName"`
	LastUID    uint32 `json:"lastUid"`
	LastSyncAt int64  `json:"lastSyncAt"`
	Status     string `json:"status"`
	LastErr    string `json:"lastErr"`
}

type MailDraft struct {
	ID        string `json:"id"`
	AccountID string `json:"accountId"`
	ToAddrs   string `json:"toAddrs"`
	CcAddrs   string `json:"ccAddrs"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	UpdatedAt int64  `json:"updatedAt"`
}

// 虚拟视图标记（不落库，跨账号/跨文件夹聚合查询）。
const (
	UnifiedInboxFolder   = "__inbox__"
	UnreadViewFolder     = "__unread__"
	StarredViewFolder    = "__starred__"
	AttachmentViewFolder = "__attachment__"
)

const (
	mailFolderCols     = `id, account_id, name, delimiter, flags, uidvalidity, uidnext, unseen, synced_at, offline`
	mailMessageCols    = `id, account_id, folder_name, uid, subject, from_name, from_addr, date_ms, flags, size, body_preview, body_text, body_html, eml_path, body_fetched, message_id, in_reply_to, refs, created_at`
	mailAttachmentCols = `id, message_id, filename, content_type, size, sha256, path`
	mailDraftCols      = `id, account_id, to_addrs, cc_addrs, subject, body, updated_at`
)

func mapToMailFolder(m map[string]interface{}) MailFolder {
	return MailFolder{
		ID:          str(m["id"]),
		AccountID:   str(m["account_id"]),
		Name:        str(m["name"]),
		Delimiter:   str(m["delimiter"]),
		Flags:       str(m["flags"]),
		UIDValidity: int64(integer(m["uidvalidity"])),
		UIDNext:     int64(integer(m["uidnext"])),
		Unseen:      integer(m["unseen"]),
		SyncedAt:    int64(integer(m["synced_at"])),
		Offline:     integer(m["offline"]) != 0,
	}
}

func mapToMailMessage(m map[string]interface{}) MailMessage {
	return MailMessage{
		ID:          str(m["id"]),
		AccountID:   str(m["account_id"]),
		FolderName:  str(m["folder_name"]),
		UID:         uint32(integer(m["uid"])),
		Subject:     str(m["subject"]),
		FromName:    str(m["from_name"]),
		FromAddr:    str(m["from_addr"]),
		DateMs:      int64(integer(m["date_ms"])),
		Flags:       str(m["flags"]),
		Size:        int64(integer(m["size"])),
		BodyPreview: str(m["body_preview"]),
		BodyText:    str(m["body_text"]),
		BodyHTML:    str(m["body_html"]),
		EMLPath:     str(m["eml_path"]),
		BodyFetched: integer(m["body_fetched"]) != 0,
		MessageID:   str(m["message_id"]),
		InReplyTo:   str(m["in_reply_to"]),
		References:  str(m["refs"]),
		CreatedAt:   int64(integer(m["created_at"])),
	}
}

func mapToMailAttachment(m map[string]interface{}) MailAttachment {
	return MailAttachment{
		ID:          str(m["id"]),
		MessageID:   str(m["message_id"]),
		Filename:    str(m["filename"]),
		ContentType: str(m["content_type"]),
		Size:        int64(integer(m["size"])),
		SHA256:      str(m["sha256"]),
		Path:        str(m["path"]),
	}
}

// UpsertMailFolders 写入一次同步发现的文件夹清单，并清理该账号已不存在的文件夹。
// 用户的离线正文开关按文件夹名保留，不被重新发现覆盖。
func (d *Database) UpsertMailFolders(accountID string, folders []MailFolder) error {
	oldOffline := map[string]bool{}
	if rows, err := d.Query(`SELECT name, offline FROM mail_folders WHERE account_id = ?`, accountID); err == nil {
		for _, r := range rows {
			oldOffline[str(r["name"])] = integer(r["offline"]) != 0
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 同事务内先清本账号旧文件夹再灌入新清单；邮件行保留（切文件夹不会凭空消失）。
	if _, err := tx.Exec(`DELETE FROM mail_folders WHERE account_id = ?`, accountID); err != nil {
		return err
	}
	stmt := `INSERT INTO mail_folders(` + mailFolderCols + `) VALUES (?,?,?,?,?,?,?,?,?,?)`
	for _, f := range folders {
		off := 0
		if oldOffline[f.Name] {
			off = 1
		}
		if _, err := tx.Exec(stmt, f.ID, accountID, f.Name, f.Delimiter, f.Flags,
			f.UIDValidity, f.UIDNext, f.Unseen, f.SyncedAt, off); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetMailFolderOffline 切换指定文件夹的离线正文缓存开关。
func (d *Database) SetMailFolderOffline(id string, enabled bool) error {
	off := 0
	if enabled {
		off = 1
	}
	return d.ExecuteParams(`UPDATE mail_folders SET offline = ? WHERE id = ?`, []interface{}{off, id})
}

// UpsertMailMessages 批量写入头部快照，并同步 FTS5 索引。
func (d *Database) UpsertMailMessages(msgs []MailMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt := `INSERT INTO mail_messages(` + mailMessageCols + `) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(account_id, folder_name, uid) DO UPDATE SET
			subject=excluded.subject, from_name=excluded.from_name, from_addr=excluded.from_addr,
			date_ms=excluded.date_ms, flags=excluded.flags, size=excluded.size,
			body_preview=excluded.body_preview, message_id=excluded.message_id,
			in_reply_to=excluded.in_reply_to, refs=excluded.refs`
	for _, m := range msgs {
		if _, err := tx.Exec(stmt, m.ID, m.AccountID, m.FolderName, m.UID, m.Subject,
			m.FromName, m.FromAddr, m.DateMs, m.Flags, m.Size, m.BodyPreview,
			"", "", "", 0, m.MessageID, m.InReplyTo, m.References, m.CreatedAt); err != nil {
			return err
		}
	}
	if err := syncMailFTS(tx, msgs); err != nil {
		return err
	}
	return tx.Commit()
}

// syncMailFTS 按 rowid 增量维护 mail_fts（调用方持 d.mu 写锁）。
func syncMailFTS(tx *sql.Tx, msgs []MailMessage) error {
	del := `DELETE FROM mail_fts WHERE rowid IN (SELECT rowid FROM mail_messages WHERE id = ?)`
	ins := `INSERT INTO mail_fts(rowid, subject, from_addr, body_preview)
		SELECT rowid, subject, from_addr, body_preview FROM mail_messages WHERE id = ?`
	for _, m := range msgs {
		if _, err := tx.Exec(del, m.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ins, m.ID); err != nil {
			return err
		}
	}
	return nil
}

// SetMailBody 正文按需拉取后回写缓存与全文索引。
func (d *Database) SetMailBody(id, text, html, emlPath string, atts []MailAttachment) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE mail_messages SET body_text=?, body_html=?, eml_path=?, body_fetched=1 WHERE id=?`,
		text, html, emlPath, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM mail_fts WHERE rowid IN (SELECT rowid FROM mail_messages WHERE id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO mail_fts(rowid, subject, from_addr, body_preview)
		SELECT rowid, subject, from_addr, substr(body_text, 1, 100000) FROM mail_messages WHERE id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM mail_attachments WHERE message_id = ?`, id); err != nil {
		return err
	}
	for _, a := range atts {
		if _, err := tx.Exec(`INSERT INTO mail_attachments(`+mailAttachmentCols+`) VALUES (?,?,?,?,?,?,?)`,
			a.ID, id, a.Filename, a.ContentType, a.Size, a.SHA256, a.Path); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *Database) GetMailFolder(id string) (*MailFolder, error) {
	row, err := d.QueryOne(`SELECT `+mailFolderCols+` FROM mail_folders WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	f := mapToMailFolder(row)
	return &f, nil
}

func (d *Database) ListMailFolders(accountID string) ([]MailFolder, error) {
	rows, err := d.Query(`SELECT `+mailFolderCols+` FROM mail_folders WHERE account_id = ? ORDER BY name`, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]MailFolder, 0, len(rows))
	for _, m := range rows {
		out = append(out, mapToMailFolder(m))
	}
	return out, nil
}

// mailQuerySpec 是搜索框里的结构化条件，支持组合：
// from:xx、has:attachment、is:unread、is:starred，其余词走全文检索。
type mailQuerySpec struct {
	From          string
	HasAttachment bool
	Unread        bool
	Starred       bool
	AfterMs       int64
	Text          string
}

func parseMailQuery(raw string) mailQuerySpec {
	var spec mailQuerySpec
	var text []string
	for _, tok := range strings.Fields(raw) {
		lower := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(lower, "from:") && len(tok) > 5:
			spec.From = tok[5:]
		case lower == "has:attachment":
			spec.HasAttachment = true
		case lower == "is:unread":
			spec.Unread = true
		case lower == "is:starred":
			spec.Starred = true
		case strings.HasPrefix(lower, "after:"):
			if ms, ok := parseMailAfter(tok[6:]); ok {
				spec.AfterMs = ms
			}
		default:
			text = append(text, tok)
		}
	}
	spec.Text = strings.Join(text, " ")
	return spec
}

// parseMailAfter 支持 after:7d / after:30d / after:2026-01-01。
func parseMailAfter(v string) (int64, bool) {
	if days, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil && days > 0 && days <= 3650 && strings.HasSuffix(v, "d") {
		return time.Now().AddDate(0, 0, -days).UnixMilli(), true
	}
	if d, err := time.ParseInLocation("2006-01-02", v, time.Local); err == nil {
		return d.UnixMilli(), true
	}
	return 0, false
}

func mailLike(s string) string {
	return "%" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "%", `\%`) + "%"
}

// ListMailMessages 分页列出邮件。
// accountID 为空不限账号，folder 为 UnifiedInboxFolder 时聚合各账号收件箱。
func (d *Database) ListMailMessages(accountID, folder, rawQuery string, offset, limit int) ([]MailMessage, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	where := `1=1`
	args := []interface{}{}
	if accountID != "" {
		where += ` AND m.account_id = ?`
		args = append(args, accountID)
	}
	switch folder {
	case "", "*":
	case UnifiedInboxFolder:
		where += ` AND EXISTS (SELECT 1 FROM mail_folders f WHERE f.account_id = m.account_id
			AND f.name = m.folder_name AND (lower(f.flags) LIKE '%\inbox%' OR f.name = 'INBOX'))`
	case UnreadViewFolder:
		where += ` AND instr(lower(m.flags), '\seen') = 0`
	case StarredViewFolder:
		where += ` AND instr(lower(m.flags), '\flagged') > 0`
	case AttachmentViewFolder:
		where += ` AND EXISTS (SELECT 1 FROM mail_attachments a WHERE a.message_id = m.id)`
	default:
		where += ` AND m.folder_name = ?`
		args = append(args, folder)
	}
	q := parseMailQuery(rawQuery)
	if q.AfterMs > 0 {
		where += ` AND m.date_ms >= ?`
		args = append(args, q.AfterMs)
	}
	if q.From != "" {
		like := mailLike(q.From)
		where += ` AND (m.from_addr LIKE ? ESCAPE '\' OR m.from_name LIKE ? ESCAPE '\')`
		args = append(args, like, like)
	}
	if q.HasAttachment {
		where += ` AND EXISTS (SELECT 1 FROM mail_attachments a WHERE a.message_id = m.id)`
	}
	if q.Unread {
		where += ` AND instr(lower(m.flags), '\seen') = 0`
	}
	if q.Starred {
		where += ` AND instr(lower(m.flags), '\flagged') > 0`
	}
	if q.Text != "" {
		if match := noteFTSWord(q.Text); match != "" {
			where += ` AND m.rowid IN (SELECT rowid FROM mail_fts WHERE mail_fts MATCH ?)`
			args = append(args, match)
		} else {
			// 短于 3 字 trigram 无法索引，回退 LIKE 子串。
			like := mailLike(q.Text)
			where += ` AND (m.subject LIKE ? ESCAPE '\' OR m.from_addr LIKE ? ESCAPE '\' OR m.body_preview LIKE ? ESCAPE '\')`
			args = append(args, like, like, like)
		}
	}
	from := ` FROM mail_messages m WHERE ` + where
	var total int
	if row, err := d.QueryOne(`SELECT COUNT(*) AS n`+from, args...); err == nil {
		total = integer(row["n"])
	}
	rows, err := d.Query(`SELECT `+mailMessageCols+from+` ORDER BY m.date_ms DESC, m.uid DESC LIMIT ? OFFSET ?`,
		append(append([]interface{}{}, args...), limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]MailMessage, 0, len(rows))
	for _, m := range rows {
		out = append(out, mapToMailMessage(m))
	}
	return out, total, nil
}

func (d *Database) GetMailMessage(id string) (*MailMessage, error) {
	row, err := d.QueryOne(`SELECT `+mailMessageCols+` FROM mail_messages WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	m := mapToMailMessage(row)
	return &m, nil
}

func (d *Database) ListMailAttachments(messageID string) ([]MailAttachment, error) {
	rows, err := d.Query(`SELECT `+mailAttachmentCols+` FROM mail_attachments WHERE message_id = ? ORDER BY filename`, messageID)
	if err != nil {
		return nil, err
	}
	out := make([]MailAttachment, 0, len(rows))
	for _, m := range rows {
		out = append(out, mapToMailAttachment(m))
	}
	return out, nil
}

func (d *Database) GetMailAttachment(id string) (*MailAttachment, error) {
	row, err := d.QueryOne(`SELECT `+mailAttachmentCols+` FROM mail_attachments WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	a := mapToMailAttachment(row)
	return &a, nil
}

func (d *Database) GetMailSync(accountID, folder string) (MailSync, error) {
	m, err := d.QueryOne(`SELECT account_id, folder_name, last_uid, last_sync_at, status, last_err FROM mail_sync WHERE account_id = ? AND folder_name = ?`, accountID, folder)
	if err != nil {
		if err == sql.ErrNoRows {
			return MailSync{AccountID: accountID, FolderName: folder}, nil
		}
		return MailSync{}, err
	}
	return MailSync{
		AccountID:  str(m["account_id"]),
		FolderName: str(m["folder_name"]),
		LastUID:    uint32(integer(m["last_uid"])),
		LastSyncAt: int64(integer(m["last_sync_at"])),
		Status:     str(m["status"]),
		LastErr:    str(m["last_err"]),
	}, nil
}

func (d *Database) SetMailSync(s MailSync) error {
	return d.ExecuteParams(`INSERT INTO mail_sync(account_id, folder_name, last_uid, last_sync_at, status, last_err)
		VALUES (?,?,?,?,?,?) ON CONFLICT(account_id, folder_name) DO UPDATE SET
		last_uid=excluded.last_uid, last_sync_at=excluded.last_sync_at,
		status=excluded.status, last_err=excluded.last_err`,
		[]interface{}{s.AccountID, s.FolderName, s.LastUID, s.LastSyncAt, s.Status, s.LastErr})
}

// mailPreview 取正文前 n 个字用于列表摘要与 FTS 索引。
func mailPreview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// mailMessageID 生成稳定的邮件主键（账号 + 文件夹 + UID）。
func mailMessageID(accountID, folder string, uid uint32) string {
	return fmt.Sprintf("%s|%s|%d", accountID, folder, uid)
}

// SaveMailDraft 覆盖当前账号的草稿（每账号一份，写信抽屉自动保存）。
func (d *Database) SaveMailDraft(draft MailDraft) error {
	return d.ExecuteParams(`INSERT INTO mail_drafts(`+mailDraftCols+`) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET to_addrs=excluded.to_addrs, cc_addrs=excluded.cc_addrs,
		subject=excluded.subject, body=excluded.body, updated_at=excluded.updated_at`,
		[]interface{}{draft.ID, draft.AccountID, draft.ToAddrs, draft.CcAddrs,
			draft.Subject, draft.Body, draft.UpdatedAt})
}

func (d *Database) GetMailDraft(accountID string) (*MailDraft, error) {
	row, err := d.QueryOne(`SELECT `+mailDraftCols+` FROM mail_drafts WHERE account_id = ?`, accountID)
	if err != nil {
		return nil, err
	}
	return &MailDraft{
		ID: str(row["id"]), AccountID: str(row["account_id"]),
		ToAddrs: str(row["to_addrs"]), CcAddrs: str(row["cc_addrs"]),
		Subject: str(row["subject"]), Body: str(row["body"]),
		UpdatedAt: int64(integer(row["updated_at"])),
	}, nil
}

func (d *Database) DeleteMailDraft(id string) error {
	return d.ExecuteParams(`DELETE FROM mail_drafts WHERE id = ?`, []interface{}{id})
}

// UpdateMailFlags 同步服务端写操作后的 flags 到本地缓存，并重算文件夹未读数。
func (d *Database) UpdateMailFlags(ids []string, flags string) error {
	if len(ids) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt := `UPDATE mail_messages SET flags = ? WHERE id = ?`
	for _, id := range ids {
		if _, err := tx.Exec(stmt, flags, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE mail_folders SET unseen = (
		SELECT COUNT(*) FROM mail_messages m WHERE m.account_id = mail_folders.account_id
			AND m.folder_name = mail_folders.name
			AND instr(lower(m.flags), '\seen') = 0)`); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteMailMessages 删除本地邮件缓存并同步维护 mail_fts。
func (d *Database) DeleteMailMessages(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`DELETE FROM mail_fts WHERE rowid IN (SELECT rowid FROM mail_messages WHERE id = ?)`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM mail_messages WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertSentMail 发信并 APPEND 到「已发送」后写入本地缓存（含正文与 FTS）。
func (d *Database) UpsertSentMail(m MailMessage) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt := `INSERT INTO mail_messages(` + mailMessageCols + `) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(account_id, folder_name, uid) DO UPDATE SET
			subject=excluded.subject, from_name=excluded.from_name, from_addr=excluded.from_addr,
			date_ms=excluded.date_ms, flags=excluded.flags, size=excluded.size,
			body_preview=excluded.body_preview, body_text=excluded.body_text, body_html=excluded.body_html,
			body_fetched=excluded.body_fetched, message_id=excluded.message_id,
			in_reply_to=excluded.in_reply_to, refs=excluded.refs`
	if _, err := tx.Exec(stmt, m.ID, m.AccountID, m.FolderName, m.UID, m.Subject,
		m.FromName, m.FromAddr, m.DateMs, m.Flags, m.Size, m.BodyPreview,
		m.BodyText, m.BodyHTML, m.EMLPath, 1, m.MessageID, m.InReplyTo, m.References, m.CreatedAt); err != nil {
		return err
	}
	if err := syncMailFTS(tx, []MailMessage{m}); err != nil {
		return err
	}
	return tx.Commit()
}

func mailStr(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return ""
	}
}

// MailContact 是收件人自动补全用的历史联系人。
type MailContact struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// ListMailContacts 从已缓存邮件的发件人与草稿收件人里提取常用地址（按频次降序）。
func (d *Database) ListMailContacts(limit int) ([]MailContact, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := d.Query(`SELECT lower(trim(from_addr)) AS email, MAX(trim(from_name)) AS name, COUNT(*) AS n
		FROM mail_messages WHERE from_addr <> '' GROUP BY lower(trim(from_addr))
		ORDER BY n DESC, email ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	out := make([]MailContact, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		email := strings.TrimSpace(mailStr(r["email"]))
		if email == "" || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, MailContact{Email: email, Name: strings.TrimSpace(mailStr(r["name"]))})
	}
	// 草稿里手打过的收件人同样纳入补全（最多再补 20 个，避免被生僻地址挤掉常用联系人）。
	drafts, err := d.Query(`SELECT to_addrs, cc_addrs FROM mail_drafts`)
	if err == nil {
		added := 0
		for _, r := range drafts {
			for _, raw := range []string{mailStr(r["to_addrs"]), mailStr(r["cc_addrs"])} {
				for _, email := range strings.FieldsFunc(raw, func(c rune) bool {
					return c == ',' || c == ';' || c == '，' || c == '；' || c == ' ' || c == '\n'
				}) {
					email = strings.ToLower(strings.TrimSpace(email))
					if added >= 20 || len(out) >= limit || seen[email] || !strings.Contains(email, "@") {
						continue
					}
					seen[email] = true
					out = append(out, MailContact{Email: email})
					added++
				}
			}
		}
	}
	return out, nil
}
