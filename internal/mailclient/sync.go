package mailclient

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/platform"
)

// MessageID 生成稳定的邮件主键（与 db.mailMessageID 同口径）。
func MessageID(accountID, folder string, uid uint32) string {
	return fmt.Sprintf("%s|%s|%d", accountID, folder, uid)
}

// SyncFolder 头部增量同步一个文件夹：不拉正文、不标 \Seen、不改任何 flag。
// since 非零时只取该日期之后的邮件；limit 默认 500。
func SyncFolder(d *db.Database, cfg Config, accountID, folder string, since time.Time, limit int) error {
	headers, err := FetchHeaders(cfg, folder, since, limit)
	now := time.Now().UnixMilli()
	sync := db.MailSync{AccountID: accountID, FolderName: folder, LastSyncAt: now}
	if err != nil {
		sync.Status, sync.LastErr = "error", err.Error()
		_ = d.SetMailSync(sync)
		return err
	}
	msgs := make([]db.MailMessage, 0, len(headers))
	var maxUID uint32
	for _, h := range headers {
		if h.UID > maxUID {
			maxUID = h.UID
		}
		msgs = append(msgs, db.MailMessage{
			ID:          MessageID(accountID, folder, h.UID),
			AccountID:   accountID,
			FolderName:  folder,
			UID:         h.UID,
			Subject:     decodeHeader(h.Subject),
			FromName:    decodeHeader(h.FromName),
			FromAddr:    h.FromAddr,
			DateMs:      h.DateMs,
			Flags:       h.Flags,
			Size:        h.Size,
			BodyPreview: h.BodyPreview,
			MessageID:   h.MessageID,
			InReplyTo:   h.InReplyTo,
			References:  h.References,
			CreatedAt:   now,
		})
	}
	if err := d.UpsertMailMessages(msgs); err != nil {
		sync.Status, sync.LastErr = "error", err.Error()
		_ = d.SetMailSync(sync)
		return err
	}
	sync.LastUID, sync.Status = maxUID, "ok"
	return d.SetMailSync(sync)
}

// SyncFolders 发现文件夹并同步头部。返回文件夹清单供前端渲染。
func SyncFolders(d *db.Database, cfg Config, accountID string, since time.Time, limit int) ([]db.MailFolder, error) {
	infos, err := ListFolders(cfg)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	folders := make([]db.MailFolder, 0, len(infos))
	for _, f := range infos {
		folders = append(folders, db.MailFolder{
			ID:          accountID + "|" + f.Name,
			AccountID:   accountID,
			Name:        f.Name,
			Delimiter:   f.Delimiter,
			Flags:       f.Flags,
			UIDValidity: f.UIDValidity,
			UIDNext:     f.UIDNext,
			Unseen:      f.Unseen,
			SyncedAt:    now,
		})
	}
	if err := d.UpsertMailFolders(accountID, folders); err != nil {
		return nil, err
	}
	return folders, nil
}

// EnsureBody 按需拉取单封正文与附件，落盘并回写缓存；已缓存则直接返回。
// 全程 SELECT READ-ONLY + BODY.PEEK，服务端 \Seen 不变。
func EnsureBody(d *db.Database, cfg Config, m *db.MailMessage) error {
	if m.BodyFetched {
		return nil
	}
	raw, err := FetchRaw(cfg, m.FolderName, m.UID)
	if err != nil {
		return err
	}
	parsed, err := ParseMessage(raw)
	if err != nil {
		return err
	}
	emlPath := platform.MailEMLPath(m.AccountID, m.FolderName, strconv.FormatUint(uint64(m.UID), 10))
	if err := os.MkdirAll(filepath.Dir(emlPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(emlPath, raw, 0o644); err != nil {
		return err
	}
	atts := make([]db.MailAttachment, 0, len(parsed.Attachments))
	for _, a := range parsed.Attachments {
		atts = append(atts, db.MailAttachment{
			ID:          a.ID,
			MessageID:   m.ID,
			Filename:    a.Filename,
			ContentType: a.ContentType,
			Size:        a.Size,
			SHA256:      a.SHA256,
			Path:        a.Path,
		})
	}
	if err := d.SetMailBody(m.ID, parsed.Text, parsed.HTML, emlPath, atts); err != nil {
		return err
	}
	m.BodyText, m.BodyHTML, m.EMLPath = parsed.Text, parsed.HTML, emlPath
	m.BodyPreview = parsed.Preview
	m.BodyFetched = true
	logger.I("[mailclient] 正文已缓存 account=%s folder=%s uid=%d 附件=%d", m.AccountID, m.FolderName, m.UID, len(atts))
	return nil
}

// SyncOfflineBodies 为已开离线正文的文件夹预拉最近 limit 封邮件正文（只读 BODY.PEEK）。
// 单封失败只记日志，不影响其余邮件。
func SyncOfflineBodies(d *db.Database, cfg Config, accountID, folder string, limit int) error {
	msgs, _, err := d.ListMailMessages(accountID, folder, "", 0, limit)
	if err != nil {
		return err
	}
	for i := range msgs {
		if msgs[i].BodyFetched {
			continue
		}
		if e := EnsureBody(d, cfg, &msgs[i]); e != nil {
			logger.W("[mailclient] 离线正文拉取失败 account=%s folder=%s uid=%d: %v", accountID, folder, msgs[i].UID, e)
		}
	}
	return nil
}
