package db

// 邮件中心（P1 只读浏览）的表结构。
//
// 与验证码卡片彻底隔离：验证码卡片仍走 services/mailbox 的内存快照，
// 这里只服务独立邮件页的本地缓存，所以正文/附件允许落盘与索引。
// mail_fts 是 trigram 普通内容表，rowid 对齐 mail_messages.rowid；
// 与 notes_fts / clipboard_fts 同范式，不用 external content + delete 触发器
// （该组合在本构建下会写坏 trigram 虚拟表，报 267），增量同步见 mail_store.go。

const (
	mailFoldersDDL = `CREATE TABLE IF NOT EXISTS mail_folders (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		name TEXT NOT NULL,
		delimiter TEXT NOT NULL DEFAULT '',
		flags TEXT NOT NULL DEFAULT '',
		uidvalidity INTEGER NOT NULL DEFAULT 0,
		uidnext INTEGER NOT NULL DEFAULT 0,
		unseen INTEGER NOT NULL DEFAULT 0,
		synced_at INTEGER NOT NULL DEFAULT 0,
		offline INTEGER NOT NULL DEFAULT 0,
		UNIQUE(account_id, name)
	)`

	mailMessagesDDL = `CREATE TABLE IF NOT EXISTS mail_messages (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		folder_name TEXT NOT NULL,
		uid INTEGER NOT NULL,
		subject TEXT NOT NULL DEFAULT '',
		from_name TEXT NOT NULL DEFAULT '',
		from_addr TEXT NOT NULL DEFAULT '',
		date_ms INTEGER NOT NULL DEFAULT 0,
		flags TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0,
		body_preview TEXT NOT NULL DEFAULT '',
		body_text TEXT NOT NULL DEFAULT '',
		body_html TEXT NOT NULL DEFAULT '',
		eml_path TEXT NOT NULL DEFAULT '',
		body_fetched INTEGER NOT NULL DEFAULT 0,
		message_id TEXT NOT NULL DEFAULT '',
		in_reply_to TEXT NOT NULL DEFAULT '',
		refs TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL DEFAULT 0,
		UNIQUE(account_id, folder_name, uid)
	)`

	mailAttachmentsDDL = `CREATE TABLE IF NOT EXISTS mail_attachments (
		id TEXT PRIMARY KEY,
		message_id TEXT NOT NULL,
		filename TEXT NOT NULL DEFAULT '',
		content_type TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0,
		sha256 TEXT NOT NULL DEFAULT '',
		path TEXT NOT NULL DEFAULT ''
	)`

	mailSyncDDL = `CREATE TABLE IF NOT EXISTS mail_sync (
		account_id TEXT NOT NULL,
		folder_name TEXT NOT NULL,
		last_uid INTEGER NOT NULL DEFAULT 0,
		last_sync_at INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT '',
		last_err TEXT NOT NULL DEFAULT '',
		PRIMARY KEY(account_id, folder_name)
	)`

	mailDraftsDDL = `CREATE TABLE IF NOT EXISTS mail_drafts (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		to_addrs TEXT NOT NULL DEFAULT '',
		cc_addrs TEXT NOT NULL DEFAULT '',
		subject TEXT NOT NULL DEFAULT '',
		body TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL DEFAULT 0
	)`

	mailFtsDDL = `CREATE VIRTUAL TABLE IF NOT EXISTS mail_fts USING fts5(
		subject,
		from_addr,
		body_preview,
		tokenize='trigram'
	)`
)
