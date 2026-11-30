//go:build !windows

package cdp

import "os/exec"

// findBrowserExe 非 Windows：试常见可执行名。QuickDock 只发 Windows，
// 这条路径主要让代码在开发机上能编译、单测能跑通语义。
func findBrowserExe() (string, error) {
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "microsoft-edge"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", errNoBrowser()
}
