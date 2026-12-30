package platform

import (
	"path/filepath"
	"strings"
	"unicode"
)

// 邮件中心数据目录布局：<数据目录>/mail/...
// 与 AI 目录（aidir.go）同惯例：业务包一律从这里取路径，不自己拼，
// 避免「迁移搬了 A、业务还往 B 写」的分裂。全部每次现算，不缓存，
// 因为数据目录可以在设置里迁移（SetDataDir）。

// MailRoot <数据目录>/mail
func MailRoot() string { return filepath.Join(DefaultDataDir(), "mail") }

// MailEMLPath 单封原始邮件的落盘路径。
func MailEMLPath(account, folder, uid string) string {
	return filepath.Join(MailRoot(), "eml", mailSegment(account), mailSegment(folder), mailSegment(uid)+".eml")
}

// MailAttachmentDir 附件内容目录（按 sha256 去重）。
func MailAttachmentDir() string { return filepath.Join(MailRoot(), "attachments") }

// MailAttachmentPath 单个附件的落盘路径。
func MailAttachmentPath(sha256 string) string {
	return filepath.Join(MailAttachmentDir(), mailSegment(sha256))
}

// MailSafeName 把主题等自由文本清洗成安全的文件名片段（导出 .eml 用）。
func MailSafeName(s string) string { return mailSegment(s) }

// mailSegment 把任意账号/文件夹/UID 清洗成安全的文件名片段：
// 只保留字母、数字、中文与 -_.，其余一律换 _；去掉首尾点以防 .. 与隐藏文件。
func mailSegment(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "_"
	}
	return out
}
