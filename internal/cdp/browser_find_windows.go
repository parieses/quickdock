//go:build windows

package cdp

import "os"

// findBrowserExe 按「Edge → Chrome → 每用户安装」的顺序找 Chromium 系浏览器。
//
// Windows 上优先 Edge：Win10/11 必装，不存在「没装」的情况；Chrome 是备选。
// 固定安装位逐个 Stat，比查注册表轻且不受权限影响；最后兜底 PATH。
func findBrowserExe() (string, error) {
	candidates := []string{}
	pf := os.Getenv("ProgramFiles")
	pf86 := os.Getenv("ProgramFiles(x86)")
	local := os.Getenv("LocalAppData")
	add := func(parts ...string) {
		if p := joinPath(parts...); p != "" {
			candidates = append(candidates, p)
		}
	}
	add(pf86, "Microsoft", "Edge", "Application", "msedge.exe")
	add(pf, "Microsoft", "Edge", "Application", "msedge.exe")
	add(local, "Microsoft", "Edge", "Application", "msedge.exe")
	add(pf86, "Google", "Chrome", "Application", "chrome.exe")
	add(pf, "Google", "Chrome", "Application", "chrome.exe")
	add(local, "Google", "Chrome", "Application", "chrome.exe")
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	if p, err := lookPath("msedge.exe"); err == nil {
		return p, nil
	}
	if p, err := lookPath("chrome.exe"); err == nil {
		return p, nil
	}
	return "", errNoBrowser()
}

func joinPath(parts ...string) string {
	out := ""
	for _, p := range parts {
		if p == "" {
			return ""
		}
		if out == "" {
			out = p
		} else {
			out += "\\" + p
		}
	}
	return out
}
