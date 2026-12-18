//go:build !windows

package platform

import "fmt"

// RegisterContextMenu 非 Windows 平台不支持注册资源管理器右键菜单。
func RegisterContextMenu(exePath string) error {
	return fmt.Errorf("当前平台不支持注册资源管理器右键菜单")
}

// UnregisterContextMenu 非 Windows 平台无需注销。
func UnregisterContextMenu() error { return nil }

// ContextMenuRegistered 非 Windows 平台恒为未注册。
func ContextMenuRegistered(exePath string) bool { return false }
