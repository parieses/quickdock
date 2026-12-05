package plugin

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ---- 系统打开权限（host.shell.open 的目标白名单）----
//
// permissions.shell 支持两种写法：
//
//	"shell": true                  全放行（打开任意 URL / 文件 / 目录）
//	"shell": ["https://github.com", "file:///C:/Users/me"]
//	                            仅列表内的目标前缀可打开，其余拒绝
//
// 与 network 的区别：shell 打开的是本地文件/目录/链接，没有重定向二次校验，
// 所以白名单按「目标前缀」匹配（scheme://host 或本地路径前缀），比域名更宽但更可控。
// 文件型目标若用通配，建议写到足够具体的父目录（如 file:///D:/work），避免
// file:/// 直接放行全盘。

// ShellPerm 系统打开权限
type ShellPerm struct {
	All     bool     // 全放行（shell: true）
	Targets []string // 允许打开的目标前缀白名单
}

// UnmarshalJSON 兼容 bool 与数组两种写法。
func (s *ShellPerm) UnmarshalJSON(data []byte) error {
	switch strings.TrimSpace(string(data)) {
	case "", "null", "false":
		*s = ShellPerm{}
		return nil
	case "true":
		*s = ShellPerm{All: true}
		return nil
	}

	var arr []string
	if err := json.Unmarshal(data, &arr); err != nil {
		return fmt.Errorf(`permissions.shell 必须是 true/false 或 ["https://github.com", "file:///C:/Users"]: %w`, err)
	}
	*s = ShellPerm{Targets: arr}
	return nil
}

// MarshalJSON 与输入对称：全放行写回 true。
func (s ShellPerm) MarshalJSON() ([]byte, error) {
	if s.All {
		return json.Marshal(true)
	}
	return json.Marshal(s.Targets)
}

// Granted 是否声明了任何 shell 能力
func (s ShellPerm) Granted() bool {
	return s.All || len(s.Targets) > 0
}

// Validate 清单加载时的形式校验：白名单条目必须非空。
func (s ShellPerm) Validate() error {
	if s.All {
		return nil
	}
	for _, t := range s.Targets {
		if strings.TrimSpace(t) == "" {
			return fmt.Errorf("%w: permissions.shell 存在空条目", ErrInvalidManifest)
		}
	}
	return nil
}

// AllowsTarget 判断目标是否被白名单允许。
//
// 不能用字符串前缀：https://github.com 会把 https://github.com.evil.com 和
// https://evilgithub.com 一起放行，file:///C:/Users 也会放行 C:/Users2。
// URL 目标按 scheme + host（精确或子域）比较，带路径的允许项再按路径段边界比；
// 本地文件/目录目标（含 file://）按 filepath.Rel 判断是否在允许目录内。
func (s ShellPerm) AllowsTarget(target string) bool {
	if s.All {
		return true
	}
	t := strings.TrimSpace(target)
	for _, raw := range s.Targets {
		if allowShellTarget(t, strings.TrimSpace(raw)) {
			return true
		}
	}
	return false
}

func allowShellTarget(target, allowed string) bool {
	if target == "" || allowed == "" {
		return false
	}
	localAllowed := looksLikeLocalTarget(allowed)
	if localAllowed != looksLikeLocalTarget(target) {
		return false
	}
	if localAllowed {
		tp, ok1 := shellLocalPath(target)
		ap, ok2 := shellLocalPath(allowed)
		return ok1 && ok2 && pathWithin(tp, ap)
	}

	tu, err1 := url.Parse(target)
	au, err2 := url.Parse(allowed)
	if err1 != nil || err2 != nil || tu.Scheme == "" || au.Scheme == "" {
		return false
	}
	if !strings.EqualFold(tu.Scheme, au.Scheme) {
		return false
	}
	// url.Parse 的 Host 含端口，这里按字节比较（大小写不敏感），
	// 子域必须带点号边界，避免 evilgithub.com 命中 github.com。
	th, ah := strings.ToLower(tu.Host), strings.ToLower(au.Host)
	if th != ah && !strings.HasSuffix(th, "."+ah) {
		return false
	}
	// 允许项写了路径就还要比路径段：https://x.com/docs 不能放行 /docshack。
	if au.Path != "" && au.Path != "/" {
		base := strings.TrimSuffix(au.EscapedPath(), "/")
		p := tu.EscapedPath()
		if p != base && !strings.HasPrefix(p, base+"/") {
			return false
		}
	}
	return true
}

// looksLikeLocalTarget 区分本地路径（含 file:// URL）与网络 URL。
// 不能先无脑 url.Parse：Windows 盘符 "C:\..." 会被当成 scheme "c"。
func looksLikeLocalTarget(s string) bool {
	return strings.HasPrefix(strings.ToLower(s), "file:") || !strings.Contains(s, "://")
}

func shellLocalPath(s string) (string, bool) {
	var p string
	if strings.HasPrefix(strings.ToLower(s), "file:") {
		u, err := url.Parse(s)
		if err != nil || u.Path == "" {
			return "", false
		}
		p, err = url.PathUnescape(u.Path)
		if err != nil {
			return "", false
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			p = `\\` + u.Host + filepath.FromSlash(p)
		} else if runtime.GOOS == "windows" {
			// file:///C:/Users/me → /C:/Users/me → C:/Users/me
			p = strings.TrimPrefix(p, "/")
		}
		p = filepath.FromSlash(p)
	} else {
		p = s
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", false
	}
	return filepath.Clean(abs), true
}

// pathWithin 用 filepath.Rel 做目录语义比较，避免 C:/Users 放行 C:/Users2。
func pathWithin(p, root string) bool {
	if runtime.GOOS == "windows" {
		p, root = strings.ToLower(p), strings.ToLower(root)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}
