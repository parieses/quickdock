// Package mailclient 是「邮件中心」的只读 IMAP 引擎。
//
// 与 internal/mailbox（验证码卡片）严格隔离：本包服务于独立邮件页，
// 允许把正文/附件落盘到 <数据目录>/mail/，但所有 IMAP 操作仍只用
// SELECT READ-ONLY + BODY.PEEK，绝不 STORE FLAGS / MOVE / 标已读。
// 这样 P1「看邮件」不会污染验证码卡片的只读语义，也不会让服务端 \Seen 变化。
package mailclient

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"quickdock/internal/mailbox"
)

// Config 与验证码卡片共用同一份账号配置结构（含明文授权码，只在内存里）。
type Config = mailbox.Config

// GuessHost 复用现有服务商主机推断表。
var GuessHost = mailbox.GuessHost

const (
	dialTimeout    = 8 * time.Second
	commandTimeout = 45 * time.Second
	// 单封原始邮件拉取上限：P1 不做 IMAP 分段附件下载，超大的先截断，
	// 避免一封 200MB 的附件把内存与 IPC 撑爆。
	maxRawMessageBytes int64 = 20 << 20
)

// FolderInfo 是服务器上的一个文件夹。
type FolderInfo struct {
	Name        string
	Delimiter   string
	Flags       string
	UIDValidity int64
	UIDNext     int64
	Unseen      int
}

// Header 是一封邮件的头部快照（不含正文）。
type Header struct {
	UID         uint32
	Subject     string
	FromName    string
	FromAddr    string
	DateMs      int64
	Flags       string
	Size        int64
	BodyPreview string
	MessageID   string
	InReplyTo   string
	References  string
}

// dial 建立 TLS 连接、等 greeting、登录，并挂上强制断开看门狗。
// 与 mailbox.dialReady 同口径：DialTLS 异步读 greeting，必须先 WaitGreeting
// 再 Login，否则 QQ 邮箱会丢掉抢跑的 LOGIN 命令导致挂死。
func dial(cfg Config) (*imapclient.Client, func(), *atomic.Bool, error) {
	if strings.TrimSpace(cfg.Host) == "" || !strings.Contains(cfg.Email, "@") || cfg.Password == "" {
		return nil, nil, nil, errors.New("邮件账号配置不完整")
	}
	port := cfg.Port
	if port <= 0 || port > 65535 {
		port = 993
	}
	opts := &imapclient.Options{
		Dialer: &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second},
		TLSConfig: &tls.Config{
			ServerName: strings.TrimSpace(cfg.Host),
			MinVersion: tls.VersionTLS12,
		},
	}
	c, err := imapclient.DialTLS(net.JoinHostPort(strings.TrimSpace(cfg.Host), fmt.Sprintf("%d", port)), opts)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("连接 IMAP 服务器失败: %w", err)
	}
	if err := c.WaitGreeting(); err != nil {
		_ = c.Close()
		return nil, nil, nil, fmt.Errorf("读取 IMAP 服务器问候失败: %w", err)
	}
	if err := c.Login(cfg.Email, cfg.Password).Wait(); err != nil {
		_ = c.Close()
		return nil, nil, nil, fmt.Errorf("IMAP 登录失败（请确认用的是授权码而非登录密码）: %w", err)
	}
	done := make(chan struct{})
	var once sync.Once
	hit := &atomic.Bool{}
	go func() {
		select {
		case <-time.After(commandTimeout):
			hit.Store(true)
			_ = c.Close()
		case <-done:
		}
	}()
	stop := func() {
		once.Do(func() {
			close(done)
			_ = c.Close()
		})
	}
	return c, stop, hit, nil
}

// ListFolders 发现全部可选中的文件夹，并逐个取 STATUS（失败则忽略该文件夹的计数）。
func ListFolders(cfg Config) ([]FolderInfo, error) {
	c, stop, hit, err := dial(cfg)
	if err != nil {
		return nil, err
	}
	defer stop()
	// 只用 IMAP4rev1 基础 LIST：QQ/腾讯系服务器不支持 LIST-EXTENDED 的
	// RETURN (SPECIAL-USE)，会回 BAD [CLIENTBUG] LIST parameters。
	// 本页按文件夹名展示，不需要 special-use 属性。
	list, err := c.List("", "*", nil).Collect()
	if err != nil {
		return nil, wrapTimeout(hit, "列出文件夹失败", err)
	}
	out := make([]FolderInfo, 0, len(list))
	for _, ld := range list {
		noSelect := false
		var flags []string
		for _, a := range ld.Attrs {
			if a == imap.MailboxAttrNoSelect {
				noSelect = true
			}
			flags = append(flags, string(a))
		}
		if noSelect || ld.Mailbox == "" {
			continue
		}
		f := FolderInfo{
			Name:      ld.Mailbox,
			Delimiter: string(ld.Delim),
			Flags:     strings.Join(flags, " "),
		}
		if st, serr := c.Status(ld.Mailbox, &imap.StatusOptions{
			UIDValidity: true, UIDNext: true, NumUnseen: true,
		}).Wait(); serr == nil && st != nil {
			f.UIDValidity = int64(st.UIDValidity)
			f.UIDNext = int64(st.UIDNext)
			if st.NumUnseen != nil {
				f.Unseen = int(*st.NumUnseen)
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// FetchHeaders 只读拉取某个文件夹最近 limit 封邮件的头部（按时间倒序返回）。
// since 非零时只取该日期之后的邮件；limit<=0 时用 500。
func FetchHeaders(cfg Config, folder string, since time.Time, limit int) ([]Header, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	c, stop, hit, err := dial(cfg)
	if err != nil {
		return nil, err
	}
	defer stop()
	if _, err := c.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return nil, wrapTimeout(hit, "打开文件夹失败", err)
	}
	criteria := &imap.SearchCriteria{}
	if !since.IsZero() {
		criteria.Since = since
	}
	search, err := c.UIDSearch(criteria, nil).Wait()
	if err != nil {
		return nil, wrapTimeout(hit, "检索邮件失败", err)
	}
	uids := search.AllUIDs()
	if len(uids) > limit {
		uids = uids[len(uids)-limit:]
	}
	if len(uids) == 0 {
		return nil, nil
	}
	base := &imap.FetchOptions{
		UID: true, Envelope: true, InternalDate: true, Flags: true, RFC822Size: true,
	}
	// 线程头只取三个字段；老服务器不支持 HEADER.FIELDS 时退回基础头部，同步不中断。
	threadOpts := *base
	threadOpts.BodySection = []*imap.FetchItemBodySection{{
		Peek: true, Specifier: imap.PartSpecifierHeader,
		HeaderFields: []string{"Message-ID", "In-Reply-To", "References"},
	}}
	bufs, err := c.Fetch(imap.UIDSetNum(uids...), &threadOpts).Collect()
	if err != nil {
		bufs, err = c.Fetch(imap.UIDSetNum(uids...), base).Collect()
	}
	if err != nil {
		return nil, wrapTimeout(hit, "读取邮件头失败", err)
	}
	out := make([]Header, 0, len(bufs))
	for _, b := range bufs {
		h := Header{UID: uint32(b.UID), Size: b.RFC822Size}
		if len(b.BodySection) > 0 {
			if msg, e := mail.ReadMessage(bytes.NewReader(b.BodySection[0].Bytes)); e == nil {
				h.MessageID = strings.TrimSpace(msg.Header.Get("Message-Id"))
				h.InReplyTo = strings.TrimSpace(msg.Header.Get("In-Reply-To"))
				h.References = strings.TrimSpace(msg.Header.Get("References"))
			}
		}
		if b.Envelope != nil {
			h.Subject = b.Envelope.Subject
			if len(b.Envelope.From) > 0 {
				h.FromName = b.Envelope.From[0].Name
				h.FromAddr = b.Envelope.From[0].Addr()
			}
		}
		if !b.InternalDate.IsZero() {
			h.DateMs = b.InternalDate.UnixMilli()
		}
		var fl []string
		for _, f := range b.Flags {
			fl = append(fl, string(f))
		}
		h.Flags = strings.Join(fl, " ")
		out = append(out, h)
	}
	return out, nil
}

// FetchRaw 只读拉取单封完整原始邮件（BODY.PEEK[]），返回含头的原始字节。
func FetchRaw(cfg Config, folder string, uid uint32) ([]byte, error) {
	c, stop, hit, err := dial(cfg)
	if err != nil {
		return nil, err
	}
	defer stop()
	if _, err := c.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return nil, wrapTimeout(hit, "打开文件夹失败", err)
	}
	bufs, err := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{
		UID: true,
		BodySection: []*imap.FetchItemBodySection{{
			Peek:    true,
			Partial: &imap.SectionPartial{Offset: 0, Size: maxRawMessageBytes},
		}},
	}).Collect()
	if err != nil {
		return nil, wrapTimeout(hit, "读取邮件正文失败", err)
	}
	if len(bufs) == 0 || len(bufs[0].BodySection) == 0 {
		return nil, errors.New("服务器未返回邮件正文")
	}
	return bufs[0].BodySection[0].Bytes, nil
}

func wrapTimeout(hit *atomic.Bool, prefix string, err error) error {
	if hit != nil && hit.Load() {
		return fmt.Errorf("%s超时（%s）: %w", prefix, commandTimeout, err)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
