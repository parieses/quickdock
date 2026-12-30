package mailbox

import internalmailbox "quickdock/internal/mailbox"

// Credential 是邮件中心复用的账号凭据副本（明文授权码只在内存里，绝不落日志）。
type Credential struct {
	ID     string
	Config internalmailbox.Config
}

// Credentials 返回所有已启用且授权码可用的邮箱账号。
// 解密在 loadConfig 里已完成，这里只返回内存副本，供 services/mailclient 使用，
// 避免两套服务各自读 qd_mailbox_accounts、各自解一遍 DPAPI。
func (s *MailboxService) Credentials() []Credential {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Credential, 0, len(s.accounts))
	for _, a := range s.accounts {
		if !a.cfg.Enabled || a.cfg.Password == "" {
			continue
		}
		out = append(out, Credential{ID: a.id, Config: a.cfg})
	}
	return out
}
