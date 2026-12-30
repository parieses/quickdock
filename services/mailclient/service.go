// Package mailclient 是「邮件中心」面向前端的薄门面。
//
// 只做凭据查找、参数校验、调 internal/mailclient 引擎与返回 *services.ApiResult；
// 与 services/mailbox（验证码卡片）共用账号与 DPAPI 凭据，但连接与缓存完全独立。
package mailclient

import (
	"encoding/base64"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	internalmail "quickdock/internal/mailclient"
	"quickdock/internal/platform"
	"quickdock/services"
	mailboxsvc "quickdock/services/mailbox"
)

const (
	syncLookback         = 30 * 24 * time.Hour // 默认同步近 30 天
	syncMaxFolders       = 10                  // 单次同步最多处理的文件夹数
	syncMaxPerFolder     = 500
	offlineBodyLimit     = 100      // 单个离线文件夹预拉正文上限
	previewMaxBytes      = 4 << 20  // 预览走内联 data URL，限制 4MB
	composeAttachMaxSize = 20 << 20 // 单封发信附件总大小上限 20MB
	// AllAccounts 是「同步全部账号」的虚拟账号 ID（统一收件箱模式使用）。
	AllAccounts = "__all__"
)

// AccountView 是不含凭据的账号展示副本。
type AccountView struct {
	ID      string `json:"id"`
	Email   string `json:"email"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Enabled bool   `json:"enabled"`
}

// MessageListResult 是分页列表的返回体。
type MessageListResult struct {
	Items []db.MailMessage `json:"items"`
	Total int              `json:"total"`
}

// MessageDetailResult 是单封邮件与附件元信息（附件内容不进 IPC）。
type MessageDetailResult struct {
	Message     db.MailMessage      `json:"message"`
	Attachments []db.MailAttachment `json:"attachments"`
}

// MailAttachmentInput 是发信附件（base64 传输，避免 Wails 直接绑定二进制切片）。
type MailAttachmentInput struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	DataBase64  string `json:"dataBase64"`
}

// NewMailResult 是定时检查后新增未读邮件数。
type NewMailResult struct {
	Count int `json:"count"`
}

// AttachmentPreview 是白名单小附件的内联预览（data URL，避免落盘路径跨协议被拦）。
type AttachmentPreview struct {
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	URL         string `json:"url"`
}

type Service struct {
	app      *services.AppService
	mailbox  *mailboxsvc.MailboxService
	checking atomic.Bool
}

func NewService(app *services.AppService, mb *mailboxsvc.MailboxService) *Service {
	return &Service{app: app, mailbox: mb}
}

func (s *Service) credential(accountID string) (internalmail.Config, error) {
	if s.mailbox == nil {
		return internalmail.Config{}, fmt.Errorf("邮件账号服务未初始化")
	}
	for _, c := range s.mailbox.Credentials() {
		if c.ID == accountID {
			return c.Config, nil
		}
	}
	return internalmail.Config{}, fmt.Errorf("未找到可用的邮箱账号: %s", accountID)
}

// ListAccounts 返回可用于邮件中心的账号（复用验证码邮箱账号，无需重复配置）。
func (s *Service) ListAccounts() *services.ApiResult {
	if s.mailbox == nil {
		return services.FailMsg("邮件账号服务未初始化")
	}
	creds := s.mailbox.Credentials()
	out := make([]AccountView, 0, len(creds))
	for _, c := range creds {
		out = append(out, AccountView{
			ID: c.ID, Email: c.Config.Email, Host: c.Config.Host,
			Port: c.Config.Port, Enabled: c.Config.Enabled,
		})
	}
	return services.Ok(out)
}

// Sync 发现文件夹并同步近 30 天邮件头部（不拉正文、不标 \Seen）。
// accountID 为 AllAccounts 时依次同步所有账号；已开离线正文的文件夹顺带预拉。
func (s *Service) Sync(accountID string) *services.ApiResult {
	ids := []string{accountID}
	if accountID == AllAccounts && s.mailbox != nil {
		ids = nil
		for _, c := range s.mailbox.Credentials() {
			ids = append(ids, c.ID)
		}
	}
	since := time.Now().Add(-syncLookback)
	folders := make([]db.MailFolder, 0)
	failed := 0
	for _, id := range ids {
		cfg, err := s.credential(id)
		if err != nil {
			failed++
			logger.W("[mailclient] 同步账号失败 account=%s: %v", id, err)
			continue
		}
		if _, err := internalmail.SyncFolders(s.app.DB, cfg, id, since, syncMaxPerFolder); err != nil {
			failed++
			logger.W("[mailclient] 发现文件夹失败 account=%s: %v", id, err)
			continue
		}
		fs, err := s.app.DB.ListMailFolders(id)
		if err != nil {
			failed++
			logger.W("[mailclient] 读取文件夹失败 account=%s: %v", id, err)
			continue
		}
		folders = append(folders, fs...)
		for i, f := range fs {
			if i >= syncMaxFolders {
				break
			}
			if e := internalmail.SyncFolder(s.app.DB, cfg, id, f.Name, since, syncMaxPerFolder); e != nil {
				failed++
				logger.W("[mailclient] 同步文件夹失败 account=%s folder=%s: %v", id, f.Name, e)
			}
			if f.Offline {
				_ = internalmail.SyncOfflineBodies(s.app.DB, cfg, id, f.Name, offlineBodyLimit)
			}
		}
	}
	if failed > 0 {
		return services.OkMsg(folders, fmt.Sprintf("同步完成，%d 个文件夹失败", failed))
	}
	return services.Ok(folders)
}

// ListFolders 返回已缓存的文件夹清单。
func (s *Service) ListFolders(accountID string) *services.ApiResult {
	folders, err := s.app.DB.ListMailFolders(accountID)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(folders)
}

// ListMessages 分页列出邮件；query 非空走 FTS5 全文检索。
func (s *Service) ListMessages(accountID, folder, query string, offset, limit int) *services.ApiResult {
	items, total, err := s.app.DB.ListMailMessages(accountID, folder, query, offset, limit)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(MessageListResult{Items: items, Total: total})
}

// GetMessage 取单封邮件；正文未缓存时按需拉取一次（BODY.PEEK，不改服务端 \Seen）。
func (s *Service) GetMessage(id string) *services.ApiResult {
	m, err := s.app.DB.GetMailMessage(id)
	if err != nil {
		return services.Fail(err)
	}
	if !m.BodyFetched {
		cfg, err := s.credential(m.AccountID)
		if err != nil {
			return services.Fail(err)
		}
		if err := internalmail.EnsureBody(s.app.DB, cfg, m); err != nil {
			return services.Fail(err)
		}
	}
	atts, err := s.app.DB.ListMailAttachments(id)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(MessageDetailResult{Message: *m, Attachments: atts})
}

// DownloadAttachment 把已落盘的附件复制到用户指定目录，返回目标路径。
func (s *Service) DownloadAttachment(id, destDir string) *services.ApiResult {
	destDir = strings.TrimSpace(destDir)
	if destDir == "" {
		return services.FailMsg("请选择保存目录")
	}
	a, err := s.app.DB.GetMailAttachment(id)
	if err != nil {
		return services.Fail(err)
	}
	src, err := filepath.Abs(a.Path)
	if err != nil {
		return services.Fail(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return services.Fail(fmt.Errorf("读取附件失败: %w", err))
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return services.Fail(err)
	}
	name := filepath.Base(strings.ReplaceAll(a.Filename, "\\", "/"))
	if name == "." || name == ".." || name == string(filepath.Separator) {
		name = "attachment"
	}
	dst := filepath.Join(destDir, name)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return services.Fail(err)
	}
	return services.Ok(dst)
}

// ExportEML 把已缓存的原始 .eml 复制到用户指定目录，返回目标路径。
func (s *Service) ExportEML(id, destDir string) *services.ApiResult {
	destDir = strings.TrimSpace(destDir)
	if destDir == "" {
		return services.FailMsg("请选择保存目录")
	}
	m, err := s.app.DB.GetMailMessage(id)
	if err != nil {
		return services.Fail(err)
	}
	if strings.TrimSpace(m.EMLPath) == "" {
		return services.FailMsg("请先打开邮件以缓存原文")
	}
	data, err := os.ReadFile(filepath.Clean(m.EMLPath))
	if err != nil {
		return services.Fail(fmt.Errorf("读取邮件原文失败: %w", err))
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return services.Fail(err)
	}
	name := platform.MailSafeName(m.Subject)
	if name == "_" {
		name = "message"
	}
	dst := filepath.Join(destDir, name+".eml")
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return services.Fail(err)
	}
	return services.Ok(dst)
}

// PreviewAttachment 返回小体积图片/PDF 附件的 data URL，供页内预览；
// 其他类型或超过 4MB 的附件提示下载，绝不把大附件塞进 IPC。
func (s *Service) PreviewAttachment(id string) *services.ApiResult {
	a, err := s.app.DB.GetMailAttachment(id)
	if err != nil {
		return services.Fail(err)
	}
	mime, ok := previewMIME(a)
	if !ok {
		return services.FailMsg("该类型附件不支持预览，请下载后打开")
	}
	if a.Size > previewMaxBytes {
		return services.FailMsg("附件过大，请下载后查看")
	}
	data, err := os.ReadFile(filepath.Clean(a.Path))
	if err != nil {
		return services.Fail(fmt.Errorf("读取附件失败: %w", err))
	}
	if len(data) > previewMaxBytes {
		return services.FailMsg("附件过大，请下载后查看")
	}
	return services.Ok(AttachmentPreview{
		Filename:    a.Filename,
		ContentType: mime,
		URL:         "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data),
	})
}

func previewMIME(a *db.MailAttachment) (string, bool) {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(a.ContentType, ";")[0]))
	switch ct {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "application/pdf":
		return ct, true
	}
	switch strings.ToLower(filepath.Ext(a.Filename)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	case ".bmp":
		return "image/bmp", true
	case ".pdf":
		return "application/pdf", true
	}
	return "", false
}

// SetFolderOffline 切换文件夹离线正文缓存；开启时后台补拉最近 100 封正文。
func (s *Service) SetFolderOffline(id string, enabled bool) *services.ApiResult {
	f, err := s.app.DB.GetMailFolder(id)
	if err != nil {
		return services.Fail(err)
	}
	if err := s.app.DB.SetMailFolderOffline(id, enabled); err != nil {
		return services.Fail(err)
	}
	if enabled {
		cfg, err := s.credential(f.AccountID)
		if err == nil {
			go func() {
				if e := internalmail.SyncFolder(s.app.DB, cfg, f.AccountID, f.Name, time.Time{}, syncMaxPerFolder); e != nil {
					logger.W("[mailclient] 离线文件夹同步失败 folder=%s: %v", f.Name, e)
					return
				}
				_ = internalmail.SyncOfflineBodies(s.app.DB, cfg, f.AccountID, f.Name, offlineBodyLimit)
			}()
		}
	}
	return services.Ok(nil)
}

type messageGroup struct {
	accountID string
	cfg       internalmail.Config
	folder    string
	uids      []uint32
}

// groupMessages 按账号+文件夹聚合邮件 id，保证一次连接只处理同一文件夹的 UID。
func (s *Service) groupMessages(ids []string) ([]messageGroup, []db.MailMessage, error) {
	byKey := map[string]*messageGroup{}
	msgs := make([]db.MailMessage, 0, len(ids))
	for _, id := range ids {
		m, err := s.app.DB.GetMailMessage(id)
		if err != nil {
			return nil, nil, err
		}
		key := m.AccountID + "|" + m.FolderName
		g, ok := byKey[key]
		if !ok {
			cfg, err := s.credential(m.AccountID)
			if err != nil {
				return nil, nil, err
			}
			g = &messageGroup{accountID: m.AccountID, cfg: cfg, folder: m.FolderName}
			byKey[key] = g
		}
		g.uids = append(g.uids, m.UID)
		msgs = append(msgs, *m)
	}
	groups := make([]messageGroup, 0, len(byKey))
	for _, g := range byKey {
		groups = append(groups, *g)
	}
	return groups, msgs, nil
}

func toggleFlag(flags, flag string, add bool) string {
	out := make([]string, 0, len(flags))
	found := false
	for _, f := range strings.Fields(flags) {
		if strings.EqualFold(f, flag) {
			found = true
			if !add {
				continue
			}
		}
		out = append(out, f)
	}
	if add && !found {
		out = append(out, flag)
	}
	return strings.Join(out, " ")
}

// SetFlags 用户主动标记已读/未读/星标，服务端与本地缓存同步更新。
// 读邮件正文仍走 P1 只读路径，不会自动标 \Seen。
func (s *Service) SetFlags(ids []string, flag string, add bool) *services.ApiResult {
	if flag != "\\Seen" && flag != "\\Flagged" {
		return services.FailMsg("不支持的邮件标记")
	}
	groups, msgs, err := s.groupMessages(ids)
	if err != nil {
		return services.Fail(err)
	}
	for _, g := range groups {
		if err := internalmail.SetFlags(g.cfg, g.folder, g.uids, flag, add); err != nil {
			return services.Fail(err)
		}
	}
	// 按新 flags 值分组批量回写，避免逐条写库。
	byFlags := map[string][]string{}
	for _, m := range msgs {
		nf := toggleFlag(m.Flags, flag, add)
		byFlags[nf] = append(byFlags[nf], m.ID)
	}
	for nf, groupIDs := range byFlags {
		if err := s.app.DB.UpdateMailFlags(groupIDs, nf); err != nil {
			return services.Fail(err)
		}
	}
	return services.Ok(nil)
}

// MoveMessages 把邮件移到目标文件夹，并刷新源/目标文件夹本地缓存。
func (s *Service) MoveMessages(ids []string, destFolder string) *services.ApiResult {
	if strings.TrimSpace(destFolder) == "" {
		return services.FailMsg("目标文件夹不能为空")
	}
	groups, msgs, err := s.groupMessages(ids)
	if err != nil {
		return services.Fail(err)
	}
	for _, g := range groups {
		if err := internalmail.MoveMessages(g.cfg, g.folder, g.uids, destFolder); err != nil {
			return services.Fail(err)
		}
	}
	dropIDs := make([]string, 0, len(msgs))
	for _, m := range msgs {
		dropIDs = append(dropIDs, m.ID)
	}
	if err := s.app.DB.DeleteMailMessages(dropIDs); err != nil {
		return services.Fail(err)
	}
	// 刷新源与目标文件夹，让 MOVE 后新 UID 的邮件立即出现在列表里。
	accts := map[string]internalmail.Config{}
	srcKeys := map[string]bool{}
	for _, g := range groups {
		accts[g.accountID] = g.cfg
		key := g.accountID + "|" + g.folder
		if !srcKeys[key] {
			srcKeys[key] = true
			_ = internalmail.SyncFolder(s.app.DB, g.cfg, g.accountID, g.folder, time.Time{}, syncMaxPerFolder)
		}
	}
	for accountID, cfg := range accts {
		_ = internalmail.SyncFolder(s.app.DB, cfg, accountID, destFolder, time.Time{}, syncMaxPerFolder)
	}
	return services.Ok(nil)
}

// DeleteMessages 移动到已删除文件夹（不直接 EXPUNGE，支持撤销）。
func (s *Service) DeleteMessages(ids []string) *services.ApiResult {
	if len(ids) == 0 {
		return services.Ok(nil)
	}
	first, err := s.app.DB.GetMailMessage(ids[0])
	if err != nil {
		return services.Fail(err)
	}
	folders, err := s.app.DB.ListMailFolders(first.AccountID)
	if err != nil {
		return services.Fail(err)
	}
	trash := findMailFolder(folders, "\\Trash", "已删除", "Deleted Messages", "Trash", "Deleted")
	if trash == "" {
		return services.FailMsg("未找到「已删除」文件夹，请先在邮件页点同步邮件")
	}
	return s.MoveMessages(ids, trash)
}

func findMailFolder(folders []db.MailFolder, hints ...string) string {
	for _, hint := range hints {
		for _, f := range folders {
			if strings.Contains(strings.ToLower(f.Flags), strings.ToLower(hint)) {
				return f.Name
			}
		}
	}
	for _, hint := range hints {
		for _, f := range folders {
			if strings.EqualFold(f.Name, hint) {
				return f.Name
			}
		}
	}
	return ""
}

func splitAddrs(s string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '，' || r == '；' || r == ' ' || r == '\n'
	}) {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// GetDraft 读取当前账号的写信草稿。
func (s *Service) GetDraft(accountID string) *services.ApiResult {
	d, err := s.app.DB.GetMailDraft(accountID)
	if err == nil {
		return services.Ok(d)
	}
	return services.Ok(nil)
}

// SaveDraft 自动保存当前账号的草稿；内容全空则清除草稿。
func (s *Service) SaveDraft(accountID, toAddrs, ccAddrs, subject, body string) *services.ApiResult {
	id := accountID + "|draft"
	if strings.TrimSpace(toAddrs+ccAddrs+subject+body) == "" {
		if err := s.app.DB.DeleteMailDraft(id); err != nil {
			return services.Fail(err)
		}
		return services.Ok(nil)
	}
	d := db.MailDraft{
		ID: id, AccountID: accountID, ToAddrs: toAddrs, CcAddrs: ccAddrs,
		Subject: subject, Body: body, UpdatedAt: time.Now().UnixMilli(),
	}
	if err := s.app.DB.SaveMailDraft(d); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// SendMail 通过 SMTP 发信（可带附件），并 APPEND 到服务端「已发送」与本地缓存；成功后清草稿。
func (s *Service) SendMail(accountID, toAddrs, ccAddrs, subject, body string, attachments []MailAttachmentInput) *services.ApiResult {
	cfg, err := s.credential(accountID)
	if err != nil {
		return services.Fail(err)
	}
	atts := make([]internalmail.MailAttachment, 0, len(attachments))
	total := 0
	for _, a := range attachments {
		data, e := base64.StdEncoding.DecodeString(a.DataBase64)
		if e != nil {
			return services.FailMsg("附件数据无效")
		}
		total += len(data)
		if total > composeAttachMaxSize {
			return services.FailMsg("附件总大小不能超过 20MB")
		}
		atts = append(atts, internalmail.MailAttachment{Name: a.Name, ContentType: a.ContentType, Data: data})
	}
	to, cc := splitAddrs(toAddrs), splitAddrs(ccAddrs)
	raw, err := internalmail.SendMail(cfg, to, cc, subject, body, atts)
	if err != nil {
		return services.Fail(err)
	}
	folders, err := s.app.DB.ListMailFolders(accountID)
	if err != nil {
		return services.Fail(err)
	}
	sent := findMailFolder(folders, "\\Sent", "已发送", "Sent Messages", "Sent")
	if sent != "" {
		uid, err := internalmail.AppendSent(cfg, sent, raw)
		if err != nil {
			logger.W("[mailclient] 写入已发送失败 account=%s: %v", accountID, err)
		} else if uid > 0 {
			now := time.Now()
			preview := body
			if len([]rune(preview)) > 120 {
				preview = string([]rune(preview)[:120]) + "…"
			}
			m := db.MailMessage{
				ID:          internalmail.MessageID(accountID, sent, uid),
				AccountID:   accountID,
				FolderName:  sent,
				UID:         uid,
				Subject:     subject,
				FromAddr:    cfg.Email,
				DateMs:      now.UnixMilli(),
				Flags:       "\\Seen",
				Size:        int64(len(raw)),
				BodyPreview: preview,
				BodyText:    body,
				BodyFetched: true,
				CreatedAt:   now.UnixMilli(),
			}
			if err := s.app.DB.UpsertSentMail(m); err != nil {
				logger.W("[mailclient] 缓存已发送失败 account=%s: %v", accountID, err)
			}
		} else {
			_ = internalmail.SyncFolder(s.app.DB, cfg, accountID, sent, time.Time{}, syncMaxPerFolder)
		}
	}
	_ = s.app.DB.DeleteMailDraft(accountID + "|draft")
	return services.Ok(nil)
}

// PickComposeAttachments 打开原生多选文件对话框并读入附件（base64），单次总大小限 20MB。
func (s *Service) PickComposeAttachments() *services.ApiResult {
	app := s.app.App()
	if app == nil {
		return services.FailMsg("应用未初始化")
	}
	paths, err := app.Dialog.OpenFile().
		SetTitle("选择附件").
		AttachToWindow(s.app.MainWindow).
		PromptForMultipleSelection()
	if err != nil || len(paths) == 0 {
		return services.Ok(nil)
	}
	out := make([]MailAttachmentInput, 0, len(paths))
	total := 0
	for _, p := range paths {
		data, e := os.ReadFile(p)
		if e != nil {
			return services.Fail(fmt.Errorf("读取附件失败: %w", e))
		}
		total += len(data)
		if total > composeAttachMaxSize {
			return services.FailMsg("附件总大小不能超过 20MB")
		}
		ct := mime.TypeByExtension(filepath.Ext(p))
		if ct == "" {
			ct = "application/octet-stream"
		}
		out = append(out, MailAttachmentInput{
			Name: filepath.Base(p), ContentType: ct, DataBase64: base64.StdEncoding.EncodeToString(data),
		})
	}
	return services.Ok(out)
}

// Contacts 返回历史联系人，供写信收件人自动补全。
func (s *Service) Contacts() *services.ApiResult {
	cs, err := s.app.DB.ListMailContacts(100)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(cs)
}

// StartBackgroundCheck 常驻每 3 分钟增量检查各账号 INBOX，关页也能收到新邮件通知。
// 与验证码卡片的 IDLE/轮询各自独立连接、不共享锁，但共用宿主的调度退出通道。
func (s *Service) StartBackgroundCheck(quit <-chan struct{}) {
	ticker := time.NewTicker(3 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-quit:
			return
		case <-ticker.C:
			s.CheckNewMail()
		}
	}
}

// CheckNewMail 仅增量同步各账号 INBOX 头部，发现新增未读时发通知；
// 并发调用（前端定时 + 后台常驻）共用一个 in-flight 锁，避免重复通知。
func (s *Service) CheckNewMail() *services.ApiResult {
	if s.mailbox == nil || !s.checking.CompareAndSwap(false, true) {
		return services.Ok(NewMailResult{})
	}
	defer s.checking.Store(false)
	newMails := make([]db.MailMessage, 0)
	for _, c := range s.mailbox.Credentials() {
		before := map[string]bool{}
		if rows, _, err := s.app.DB.ListMailMessages(c.ID, "INBOX", "", 0, 200); err == nil {
			for _, m := range rows {
				before[m.ID] = true
			}
		}
		if err := internalmail.SyncFolder(s.app.DB, c.Config, c.ID, "INBOX", time.Now().Add(-syncLookback), syncMaxPerFolder); err != nil {
			logger.W("[mailclient] 新邮件检查失败 account=%s: %v", c.ID, err)
			continue
		}
		rows, _, err := s.app.DB.ListMailMessages(c.ID, "INBOX", "", 0, 200)
		if err != nil {
			continue
		}
		for _, m := range rows {
			if !before[m.ID] && !strings.Contains(strings.ToLower(m.Flags), `\seen`) {
				newMails = append(newMails, m)
			}
		}
	}
	if len(newMails) > 0 {
		s.notifyNewMails(newMails)
	}
	return services.Ok(NewMailResult{Count: len(newMails)})
}

func (s *Service) notifyNewMails(ms []db.MailMessage) {
	n := len(ms)
	first := ms[0]
	from := first.FromName
	if from == "" {
		from = first.FromAddr
	}
	title := fmt.Sprintf("收到 %d 封新邮件", n)
	body := from + " · " + first.Subject
	loc := services.NotifyI18n{
		Title: []services.NotifyPart{services.NotifyKey("ncMailCenterTitle", map[string]interface{}{"count": n})},
		Body: []services.NotifyPart{services.NotifyKey("ncMailBodyFrom", map[string]interface{}{
			"from": from, "subject": first.Subject,
		})},
	}
	services.PushNotificationI18n(s.app, "mail", "info", title, body, "page:mail", first.ID, loc)
	s.app.NotifyDesktop("mail-new-"+time.Now().Format("20060102150405.000"), title, body)
}
