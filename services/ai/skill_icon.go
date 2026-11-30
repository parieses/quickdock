package ai

// 技能卡片图标：优先 skill.json 的 icon 字段（data URL / http(s) / 相对路径），
// 其次目录里的 icon.* / logo.*。本地图片读成 data URL，前端不必再开文件接口。
// 没有图标时前端用技能名首字做方块占位——这里保持一致返回空串。

import (
	"encoding/base64"
	"fmt"
	"mime"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"quickdock/internal/fsutil"
)

// 专家包头像实测 1.1MB，放宽到 2MB；更大的图别人也不该塞进技能目录。
const skillIconMaxBytes = 2 << 20

// scanSkills 在构建系统提示时也会跑，图标不能每次都读盘编码一遍。
// key 带 mtime+size，图标或 skill.json 改了自然失效。
var skillIconCache sync.Map

type skillIconConfig struct {
	Icon string `json:"icon"`
}

func skillIconDataURL(file string, data []byte) string {
	if len(data) == 0 || len(data) > skillIconMaxBytes {
		return ""
	}
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(file)))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	if !strings.HasPrefix(mimeType, "image/") {
		return ""
	}
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func skillIconCacheKey(dir string) string {
	key := dir
	paths := []string{filepath.Join(dir, "skill.json"), filepath.Join(dir, "SKILL.md")}
	for _, n := range []string{"icon.svg", "icon.png", "icon.jpg", "icon.jpeg", "icon.webp", "logo.svg", "logo.png"} {
		paths = append(paths, filepath.Join(dir, n))
	}
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			key += fmt.Sprintf("|%s:%d:%d", p, st.ModTime().UnixNano(), st.Size())
		}
	}
	return key
}

func skillIconOf(dir string) string {
	key := skillIconCacheKey(dir)
	if hit, ok := skillIconCache.Load(key); ok {
		return hit.(string)
	}
	icon := skillIconOfUncached(dir)
	skillIconCache.Store(key, icon)
	return icon
}

func skillIconOfUncached(dir string) string {
	cfg, ok := fsutil.TryReadJSON[skillIconConfig](filepath.Join(dir, "skill.json"))
	if ok {
		icon := strings.TrimSpace(cfg.Icon)
		switch {
		case icon == "":
		case strings.HasPrefix(icon, "data:image/"), strings.HasPrefix(icon, "http://"), strings.HasPrefix(icon, "https://"):
			return icon
		default:
			// 相对路径只在技能目录里找，别让 skill.json 指到任意文件。
			rel := strings.ReplaceAll(icon, `\`, "/")
			if !strings.HasPrefix(rel, "/") && rel != ".." && !strings.HasPrefix(rel, "../") && path.Clean(rel) == rel {
				if data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
					if u := skillIconDataURL(rel, data); u != "" {
						return u
					}
				}
			}
		}
	}
	for _, name := range []string{"icon.svg", "icon.png", "icon.jpg", "icon.jpeg", "icon.webp", "logo.svg", "logo.png"} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			if u := skillIconDataURL(name, data); u != "" {
				return u
			}
		}
	}
	return ""
}
