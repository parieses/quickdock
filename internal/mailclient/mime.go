package mailclient

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/encoding/simplifiedchinese"

	"quickdock/internal/platform"
)

// Attachment 是解析出的附件元信息，内容按需落盘（sha256 去重）。
type Attachment struct {
	ID          string
	Filename    string
	ContentType string
	Size        int64
	SHA256      string
	Path        string
}

const (
	maxBodyBytes       = 2 << 20  // 正文累计上限 2MB
	maxAttachmentBytes = 20 << 20 // 单附件落盘上限 20MB
)

// ParsedMessage 是一次解析的结果：正文、预览与附件清单。
type ParsedMessage struct {
	Text        string
	HTML        string
	Preview     string
	Attachments []Attachment
}

// ParseMessage 把原始 RFC5322 邮件拆成纯文本、HTML 与附件。
// 附件写入 <数据目录>/mail/attachments/<sha256>（同名复用），绝不把二进制塞进 IPC。
func ParseMessage(raw []byte) (ParsedMessage, error) {
	return parseMessage(raw, platform.MailAttachmentDir())
}

func parseMessage(raw []byte, attachDir string) (ParsedMessage, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ParsedMessage{}, fmt.Errorf("解析邮件头失败: %w", err)
	}
	p := ParsedMessage{}
	if err := walkPart(msg.Body, textproto.MIMEHeader(msg.Header), &p, 0, attachDir); err != nil {
		return p, err
	}
	if p.Text == "" && p.HTML != "" {
		p.Text = stripHTML(p.HTML)
	}
	p.Preview = previewOf(p.Text, 240)
	return p, nil
}

func walkPart(r io.Reader, h textproto.MIMEHeader, out *ParsedMessage, depth int, attachDir string) error {
	if depth > 8 {
		return nil
	}
	hh := mail.Header(h)
	ct, params := parseContentType(hh.Get("Content-Type"))
	enc := strings.ToLower(strings.TrimSpace(hh.Get("Content-Transfer-Encoding")))
	if strings.HasPrefix(ct, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			return nil
		}
		mr := multipart.NewReader(r, boundary)
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			if err := walkPart(part, part.Header, out, depth+1, attachDir); err != nil {
				return err
			}
			if err := part.Close(); err != nil {
				return err
			}
		}
	}
	limit := int64(maxAttachmentBytes)
	if ct == "text/plain" || ct == "text/html" {
		limit = maxBodyBytes
	}
	dec := decodeTransfer(r, enc)
	body, err := io.ReadAll(io.LimitReader(dec, limit))
	if err != nil {
		return err
	}
	switch ct {
	case "text/plain":
		if len(out.Text) < maxBodyBytes {
			out.Text += decodeCharset(params["charset"], body)
		}
	case "text/html":
		if len(out.HTML) < maxBodyBytes {
			out.HTML += decodeCharset(params["charset"], body)
		}
	default:
		// 非文本 part 一律当附件（包括 application/pdf、image/* 等）。
		if err := saveAttachment(body, partFilename(h), ct, attachDir, out); err != nil {
			return err
		}
	}
	return nil
}

func parseContentType(v string) (string, map[string]string) {
	ct, params, err := mime.ParseMediaType(v)
	if err != nil {
		return "text/plain", nil
	}
	return strings.ToLower(ct), params
}

func decodeTransfer(r io.Reader, enc string) io.Reader {
	switch enc {
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	default:
		return r
	}
}

func decodeCharset(charset string, b []byte) string {
	s := string(b)
	if utf8.ValidString(s) {
		return s
	}
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "gbk", "gb2312", "gb18030":
		if out, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b); err == nil {
			return string(out)
		}
	}
	return s
}

func partFilename(h textproto.MIMEHeader) string {
	hh := mail.Header(h)
	_, params := parseContentType(hh.Get("Content-Type"))
	name := params["name"]
	if disp, dp, err := mime.ParseMediaType(hh.Get("Content-Disposition")); err == nil {
		_ = disp
		if f := dp["filename"]; f != "" {
			name = f
		}
	}
	if name == "" {
		return "attachment"
	}
	return decodeHeader(name)
}

func decodeHeader(s string) string {
	if s == "" {
		return ""
	}
	dec := new(mime.WordDecoder)
	if out, err := dec.DecodeHeader(s); err == nil {
		return out
	}
	return s
}

func saveAttachment(body []byte, filename, contentType, attachDir string, out *ParsedMessage) error {
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	p := filepath.Join(attachDir, hash)
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			return err
		}
	}
	out.Attachments = append(out.Attachments, Attachment{
		ID:          uuid.NewString(),
		Filename:    filename,
		ContentType: contentType,
		Size:        int64(len(body)),
		SHA256:      hash,
		Path:        p,
	})
	return nil
}

func stripHTML(s string) string {
	// 简单去标签，只用于列表预览与无 text/plain 时的兜底。
	s = strings.NewReplacer("<br>", " ", "<br/>", " ", "</p>", " ", "</div>", " ", "</tr>", " ").Replace(s)
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func previewOf(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
