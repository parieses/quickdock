package note

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"quickdock/internal/platform"
	"quickdock/services"
)

// 粘贴图片落盘：正文只存相对路径 `notes/images/<sha256>.<ext>`，
// 不再把 base64 塞进 notes 表与 FTS 索引（一张图几百 KB，导出也不可移植）。
const maxNoteImageBytes = 8 << 20

var noteImageNameRe = regexp.MustCompile(`^[0-9a-f]{64}\.(jpg|png|webp|gif)$`)

var noteImageMIME = map[string]string{
	"jpg":  "image/jpeg",
	"png":  "image/png",
	"webp": "image/webp",
	"gif":  "image/gif",
}

var noteDataURLRe = regexp.MustCompile(`^data:image/(jpeg|png|webp|gif);base64,(.+)$`)

// SaveNoteImage 接收前端压缩后的 dataURL，按内容 sha256 去重落盘，
// 返回供 Markdown 引用的相对路径（统一正斜杠，跨平台可移植）。
func (s *NoteService) SaveNoteImage(dataUrl string) *services.ApiResult {
	m := noteDataURLRe.FindStringSubmatch(strings.TrimSpace(dataUrl))
	if m == nil {
		return services.FailMsg("不支持的图片格式")
	}
	ext := m[1]
	if ext == "jpeg" {
		ext = "jpg"
	}
	raw, err := base64.StdEncoding.DecodeString(m[2])
	if err != nil {
		return services.Fail(fmt.Errorf("图片数据解码失败: %w", err))
	}
	if len(raw) == 0 || len(raw) > maxNoteImageBytes {
		return services.FailMsg("图片为空或超过 8MB")
	}
	sum := sha256.Sum256(raw)
	name := hex.EncodeToString(sum[:]) + "." + ext
	p := platform.NoteImagePath(name)
	if err := os.MkdirAll(platform.NoteImageDir(), 0o755); err != nil {
		return services.Fail(err)
	}
	// 同名即同内容（sha256），不重复写盘。
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			return services.Fail(err)
		}
	} else if err != nil {
		return services.Fail(err)
	}
	return services.Ok("notes/images/" + name)
}

// GetNoteImage 供 Markdown 预览还原图片：只接受 sha256 文件名，杜绝路径穿越。
func (s *NoteService) GetNoteImage(name string) *services.ApiResult {
	if !noteImageNameRe.MatchString(name) {
		return services.FailMsg("图片名不合法")
	}
	raw, err := os.ReadFile(platform.NoteImagePath(name))
	if err != nil {
		return services.Fail(err)
	}
	ext := name[strings.LastIndex(name, ".")+1:]
	return services.Ok("data:" + noteImageMIME[ext] + ";base64," + base64.StdEncoding.EncodeToString(raw))
}
