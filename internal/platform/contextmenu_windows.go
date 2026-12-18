//go:build windows

package platform

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// 资源管理器右键菜单的注册表位置（HKCU，用户态免管理员，与 quickdock:// 协议同一口径）。
//
// 两处：
//   - `Software\Classes\*\shell\QuickDockEditor`：任意文件右键 → 用 QuickDock 编辑器打开；
//   - `Software\Classes\Directory\Background\shell\QuickDockEditor`：文件夹空白处右键
//     → 用 QuickDock 编辑器打开当前文件夹（%V 是资源管理器传入的当前目录）。
//
// 命令行把选中路径作为唯一参数传给主程序，由 internal/cli 翻译成编辑器深链；
// 参数与 exe 路径都加引号，避免路径里的空格 / & 被 cmd 拆开。
const (
	contextMenuLabel   = "使用 QuickDock 编辑器打开"
	contextMenuFileKey = `Software\Classes\*\shell\QuickDockEditor`
	contextMenuDirKey  = `Software\Classes\Directory\Background\shell\QuickDockEditor`
)

func contextMenuKeys() []string {
	return []string{contextMenuFileKey, contextMenuDirKey}
}

// contextMenuFileCmd 文件选中项的命令行。Go 的 fmt 格式串里 %%1 输出为 %1，
// 即资源管理器替换为「选中文件的完整路径」的占位符。
func contextMenuFileCmd(exePath string) string {
	return fmt.Sprintf(`"%s" "%%1"`, exePath)
}

// contextMenuDirCmd 目录空白处的命令行。%V 是资源管理器传入的当前目录路径。
func contextMenuDirCmd(exePath string) string {
	return fmt.Sprintf(`"%s" "%%V"`, exePath)
}

func writeContextMenuEntry(keyPath, exePath, cmd string) (err error) {
	// 任一步失败都把这次写过的键清掉，避免留下「有菜单名没命令」或半注册状态。
	defer func() {
		if err != nil {
			deleteContextMenuEntry(keyPath)
		}
	}()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.WRITE)
	if err != nil {
		return fmt.Errorf("创建右键菜单注册表项失败: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue("", contextMenuLabel); err != nil {
		return fmt.Errorf("写入右键菜单名称失败: %w", err)
	}
	// 菜单项带应用图标，和系统里其它程序注册的右键项视觉一致。
	if err := k.SetStringValue("Icon", strings.TrimSpace(exePath)+",0"); err != nil {
		return fmt.Errorf("写入右键菜单图标失败: %w", err)
	}
	cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath+`\command`, registry.WRITE)
	if err != nil {
		return fmt.Errorf("创建右键菜单命令行注册表项失败: %w", err)
	}
	defer cmdKey.Close()
	if err := cmdKey.SetStringValue("", cmd); err != nil {
		return fmt.Errorf("写入右键菜单命令行失败: %w", err)
	}
	return nil
}

// deleteContextMenuEntry 删除一项（先删 command 子键再删父键，DeleteKey 只删空键）。
func deleteContextMenuEntry(keyPath string) {
	for _, p := range []string{keyPath + `\command`, keyPath} {
		_ = registry.DeleteKey(registry.CURRENT_USER, p)
	}
}

// RegisterContextMenu 注册资源管理器右键菜单（文件 + 文件夹空白处）。
func RegisterContextMenu(exePath string) error {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return fmt.Errorf("可执行文件路径为空")
	}
	if err := writeContextMenuEntry(contextMenuFileKey, exePath, contextMenuFileCmd(exePath)); err != nil {
		return err
	}
	if err := writeContextMenuEntry(contextMenuDirKey, exePath, contextMenuDirCmd(exePath)); err != nil {
		// 第二项失败时把第一项也撤掉，不能只留半个右键菜单。
		deleteContextMenuEntry(contextMenuFileKey)
		return err
	}
	notifyShellAssocChanged()
	return nil
}

// UnregisterContextMenu 删除右键菜单注册（从最深层往上删：DeleteKey 只删空键）。
func UnregisterContextMenu() error {
	for _, base := range contextMenuKeys() {
		for _, p := range []string{base + `\command`, base} {
			if err := registry.DeleteKey(registry.CURRENT_USER, p); err != nil && err != registry.ErrNotExist {
				return fmt.Errorf("删除注册表项 %s 失败: %w", p, err)
			}
		}
	}
	notifyShellAssocChanged()
	return nil
}

// contextMenuExeFromCmd 从注册表命令行里取出可执行文件路径（我们写入的格式一定是
// `"exe" "%1"` / `"exe" "%V"`；兼容没加引号的旧值，取第一个空白前的 token）。
func contextMenuExeFromCmd(cmd string) string {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return ""
	}
	if s[0] == '"' {
		if i := strings.IndexByte(s[1:], '"'); i >= 0 {
			return s[1 : 1+i]
		}
		return strings.Trim(s, `"`)
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i]
	}
	return s
}

// contextMenuCmdMatchesExe 精确比对命令行里的 exe，避免目录名互为前缀时误判
// （例如 QuickDock 与 QuickDock2 用 Contains 会互相命中）。
func contextMenuCmdMatchesExe(cmd, exePath string) bool {
	exe := strings.TrimSpace(exePath)
	if exe == "" {
		return true
	}
	got := contextMenuExeFromCmd(cmd)
	return got != "" && strings.EqualFold(got, exe)
}

// ContextMenuRegistered 当前是否已注册，且命令指向给定 exe。
//
// 与 URLProtocolRegistered 同口径：比对 exe 而不是只看键存在，应用升级换目录后
// 旧注册指向不存在的文件时设置页不能显示「已开启」。
func ContextMenuRegistered(exePath string) bool {
	exePath = strings.TrimSpace(exePath)
	for _, base := range contextMenuKeys() {
		k, err := registry.OpenKey(registry.CURRENT_USER, base+`\command`, registry.QUERY_VALUE)
		if err != nil {
			return false
		}
		cmd, _, err := k.GetStringValue("")
		k.Close()
		if err != nil {
			return false
		}
		if !contextMenuCmdMatchesExe(cmd, exePath) {
			return false
		}
	}
	return true
}
