package mailclient

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MailAttachment 是发信附件的内存表示（由门面从已选文件读入）。
type MailAttachment struct {
	Name        string
	ContentType string
	Data        []byte
}

// smtpEndpoint 是由 IMAP 主机推断出的 SMTP 入口。
type smtpEndpoint struct {
	host        string
	port        int
	implicitTLS bool
}

// smtpEndpointFor 按常见服务商把 IMAP 主机映射到 SMTP 主机与端口。
// 账号配置里只有 IMAP 主机/授权码，不额外要求用户填 SMTP。
func smtpEndpointFor(imapHost string) smtpEndpoint {
	h := strings.ToLower(strings.TrimSpace(imapHost))
	base := strings.TrimPrefix(h, "imap.")
	if base == "" {
		base = h
	}
	switch {
	case strings.Contains(h, "mail.me.com"), strings.Contains(h, "icloud.com"):
		return smtpEndpoint{host: "smtp.mail.me.com", port: 587}
	case strings.Contains(h, "office365.com"), strings.Contains(h, "outlook.com"), strings.Contains(h, "hotmail.com"), strings.Contains(h, "live.com"):
		return smtpEndpoint{host: "smtp.office365.com", port: 587}
	case strings.Contains(h, "gmail.com"):
		return smtpEndpoint{host: "smtp.gmail.com", port: 465, implicitTLS: true}
	default:
		return smtpEndpoint{host: "smtp." + base, port: 465, implicitTLS: true}
	}
}

// sendEndpoint 尝试连接并投递，认证失败直接返回（避免反复试密码触发限流）。
func sendEndpoint(cfg Config, ep smtpEndpoint, recipients []string, raw []byte) error {
	auth := smtp.PlainAuth("", cfg.Email, cfg.Password, ep.host)
	addr := net.JoinHostPort(ep.host, strconv.Itoa(ep.port))
	tlsCfg := &tls.Config{ServerName: ep.host, MinVersion: tls.VersionTLS12}
	var c *smtp.Client
	if ep.implicitTLS {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: dialTimeout}, "tcp", addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("连接 SMTP 服务器失败: %w", err)
		}
		c, err = smtp.NewClient(conn, ep.host)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("SMTP 握手失败: %w", err)
		}
	} else {
		var err error
		c, err = smtp.Dial(addr)
		if err != nil {
			return fmt.Errorf("连接 SMTP 服务器失败: %w", err)
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			_ = c.Close()
			return fmt.Errorf("SMTP STARTTLS 失败: %w", err)
		}
	}
	defer c.Close()
	if err := c.Auth(auth); err != nil {
		return fmt.Errorf("SMTP 认证失败（请确认用的是授权码而非登录密码）: %w", err)
	}
	if err := c.Mail(cfg.Email); err != nil {
		return fmt.Errorf("SMTP 发件人被拒绝: %w", err)
	}
	for _, rcpt := range recipients {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("SMTP 收件人被拒绝 (%s): %w", rcpt, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("SMTP 进入数据阶段失败: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return fmt.Errorf("SMTP 写入邮件失败: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP 提交邮件失败: %w", err)
	}
	_ = c.Quit()
	return nil
}

// SendMail 发送纯文本邮件（可带附件），并返回同一份 RFC5322 原始字节供 APPEND 到「已发送」。
func SendMail(cfg Config, to, cc []string, subject, body string, atts []MailAttachment) ([]byte, error) {
	recipients := append(append([]string{}, to...), cc...)
	if len(recipients) == 0 {
		return nil, errors.New("收件人不能为空")
	}
	for _, addr := range recipients {
		if !strings.Contains(addr, "@") {
			return nil, fmt.Errorf("收件人地址无效: %s", addr)
		}
	}
	raw, err := buildRawMail(cfg.Email, to, cc, subject, body, time.Now(), atts)
	if err != nil {
		return nil, err
	}
	ep := smtpEndpointFor(cfg.Host)
	if err := sendEndpoint(cfg, ep, recipients, raw); err != nil {
		// 465 与 587 的服务商口径偶有变化：仅连接/握手失败时切备用端口，认证失败不重试。
		if strings.Contains(err.Error(), "认证失败") {
			return nil, err
		}
		alt := ep
		alt.port = 587
		alt.implicitTLS = false
		if ep.port == 587 {
			alt.port = 465
			alt.implicitTLS = true
		}
		if altErr := sendEndpoint(cfg, alt, recipients, raw); altErr != nil {
			if strings.Contains(altErr.Error(), "认证失败") {
				return nil, altErr
			}
			return nil, err
		}
	}
	return raw, nil
}

// buildRawMail 构造 UTF-8 MIME 邮件（主题走 RFC2047，正文走 QP）；
// 有附件时包成 multipart/mixed，附件统一 base64 编码。
func buildRawMail(from string, to, cc []string, subject, body string, date time.Time, atts []MailAttachment) ([]byte, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: <%s>\r\n", strings.TrimSpace(from))
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	if len(cc) > 0 {
		fmt.Fprintf(&b, "Cc: %s\r\n", strings.Join(cc, ", "))
	}
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("UTF-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", date.Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	if len(atts) == 0 {
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
		b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		qp := quotedprintable.NewWriter(&b)
		if _, err := qp.Write([]byte(body)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
	mw := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%s\r\n\r\n", mw.Boundary())
	textPart, err := mw.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"text/plain; charset=UTF-8"},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return nil, err
	}
	qp := quotedprintable.NewWriter(textPart)
	if _, err := qp.Write([]byte(body)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	for _, a := range atts {
		ct := strings.TrimSpace(a.ContentType)
		if ct == "" {
			ct = "application/octet-stream"
		}
		name := filepath.Base(strings.ReplaceAll(a.Name, "\\", "/"))
		if name == "." || name == ".." || name == string(filepath.Separator) {
			name = "attachment"
		}
		part, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {mime.FormatMediaType(ct, map[string]string{"name": name})},
			"Content-Transfer-Encoding": {"base64"},
			"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": name})},
		})
		if err != nil {
			return nil, err
		}
		if err := writeBase64Lines(part, a.Data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeBase64Lines(w io.Writer, data []byte) error {
	s := base64.StdEncoding.EncodeToString(data)
	for len(s) > 76 {
		if _, err := io.WriteString(w, s[:76]+"\r\n"); err != nil {
			return err
		}
		s = s[76:]
	}
	_, err := io.WriteString(w, s+"\r\n")
	return err
}
