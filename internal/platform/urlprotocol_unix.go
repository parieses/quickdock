//go:build !windows

package platform

// quickdock:// 协议的注册在非 Windows 平台由系统包管理器/desktop 文件负责
// （Linux 走 .desktop 的 MimeType，macOS 走 Info.plist 的 CFBundleURLTypes），
// 两者都不该由应用在运行时偷偷写。这里显式返回「不支持」，让设置页把开关
// 置灰并说明原因，而不是显示一个点了没反应的按钮。
//
// 与文件名后缀同时保留 build tag：只靠后缀在交叉编译/重命名时容易失配，
// 本项目统一要求两者都写（见 AGENTS.md R12）。

import "fmt"

// RegisterURLProtocol 非 Windows 平台不支持运行时注册。
func RegisterURLProtocol(exePath string) error {
	return fmt.Errorf("当前平台不支持自动注册 quickdock:// 协议")
}

// UnregisterURLProtocol 非 Windows 平台无需注销。
func UnregisterURLProtocol() error { return nil }

// URLProtocolRegistered 非 Windows 平台恒为未注册（不读取系统配置，
// 避免给出一个「看着已开启、实际没生效」的状态）。
func URLProtocolRegistered(exePath string) bool { return false }
