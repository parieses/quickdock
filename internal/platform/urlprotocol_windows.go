//go:build windows

package platform

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// quickdock:// 协议的注册表位置。
//
// 写在 HKCU 而不是 HKLM：注册协议只需要「当前用户能打开」，写 HKLM 要管理员，
// 而这个应用刻意不做提权安装——一个效率工具为了点个链接弹一次 UAC 不值得。
// 代价是「换用户要重新注册」，可接受（设置页的开关就在那里）。
const (
	urlProtocolScheme = "quickdock"
	urlProtocolKey    = `Software\Classes\` + urlProtocolScheme
)

// modShell32 与图标提取共用同一个句柄声明（见 icon_windows.go），这里只补过程地址。
var procSHChangeNotify = modShell32.NewProc("SHChangeNotify")

// notifyShellAssocChanged 通知资源管理器「文件关联/协议变了」。
//
// 不通知的话新写进去的协议可能要到下次登录才生效，用户会以为开关没起作用。
func notifyShellAssocChanged() {
	const (
		shcneAssocChanged = 0x08000000
		shcnfIDList       = 0x0000
	)
	_, _, _ = procSHChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
}

// RegisterURLProtocol 把 quickdock:// 指向给定 exe（用户态，免管理员）。
func RegisterURLProtocol(exePath string) error {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return fmt.Errorf("可执行文件路径为空")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, urlProtocolKey, registry.WRITE)
	if err != nil {
		return fmt.Errorf("创建协议注册表项失败: %w", err)
	}
	defer k.Close()
	// 默认值是这个协议的可读名（资源管理器「打开方式」里显示它）。
	if err := k.SetStringValue("", "URL:QuickDock Protocol"); err != nil {
		return fmt.Errorf("写入协议名失败: %w", err)
	}
	// 这个空值就是「我支持 URL 协议」的标记，值和类型都不能少。
	if err := k.SetStringValue("URL Protocol", ""); err != nil {
		return fmt.Errorf("写入协议标记失败: %w", err)
	}

	cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER,
		urlProtocolKey+`\shell\open\command`, registry.WRITE)
	if err != nil {
		return fmt.Errorf("创建命令行注册表项失败: %w", err)
	}
	defer cmdKey.Close()
	// 两段都加引号：exe 路径常带空格（Program Files），URL 里可能带 & 等
	// cmd 会解释的字符。不加引号时 `&` 会被当成命令分隔符——那是一个能通过
	// 深链执行的命令注入点。
	cmd := fmt.Sprintf(`"%s" "%%1"`, exePath)
	if err := cmdKey.SetStringValue("", cmd); err != nil {
		return fmt.Errorf("写入命令行失败: %w", err)
	}

	notifyShellAssocChanged()
	return nil
}

// UnregisterURLProtocol 删除协议注册（从最深层往上删：DeleteKey 只删空键）。
func UnregisterURLProtocol() error {
	for _, p := range []string{
		urlProtocolKey + `\shell\open\command`,
		urlProtocolKey + `\shell\open`,
		urlProtocolKey + `\shell`,
		urlProtocolKey,
	} {
		if err := registry.DeleteKey(registry.CURRENT_USER, p); err != nil && err != registry.ErrNotExist {
			return fmt.Errorf("删除注册表项 %s 失败: %w", p, err)
		}
	}
	notifyShellAssocChanged()
	return nil
}

// URLProtocolRegistered 当前是否已注册，且指向给定 exe。
//
// 比对 exe 而不是只看键存在：应用升级换目录（或 dev 模式换了临时 exe）后，
// 旧注册仍在、但指向一个不存在的文件。只看键存在会让设置页显示「已开启」，
// 用户点链接却什么都没发生。
func URLProtocolRegistered(exePath string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		urlProtocolKey+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	cmd, _, err := k.GetStringValue("")
	if err != nil {
		return false
	}
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return strings.TrimSpace(cmd) != ""
	}
	// 大小写不敏感比对：Windows 路径本身不区分大小写。
	return strings.Contains(strings.ToLower(cmd), strings.ToLower(exePath))
}
