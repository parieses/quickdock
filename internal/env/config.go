package env

import (
	"fmt"
	"os"
)

// ConfigProvider 具备「可编辑配置文件」的 runtime 需实现此接口。
// 实现后即自动获得通用配置读写能力（Manager.ConfigGet/ConfigSet → EnvConfigGet/EnvConfigSet），
// 无需为每个 runtime 单独加一对 API 与前端弹窗——新增支持只需声明配置文件位置。
//
// 注意：PHP 的扩展开关 / 禁用函数等属于结构化能力，不能退化成纯文本编辑，
// 故 PHP 不实现本接口，继续走 Manager.PHPConfigGet/Set 的特化路径。
type ConfigProvider interface {
	// ConfigPath 返回该版本配置文件的绝对路径。
	ConfigPath(version string) string
}

// configInitializer 是 ConfigProvider 的可选增强：配置文件还不存在时，
// 由适配器自己落一份能直接用的模板。
//
// 为什么需要：点「编辑配置」的意思是「我要写配置」，不是「文件必须已经存在」。
// frpc 就是反面例子——它的 frpc.toml 只在安装/启动两条与编辑无关的路径上被创建，
// 老版本装出来的目录里没有这个文件，于是 ConfigGet 直接报「读取配置文件失败」，
// 前端弹框都开不出来，用户看到的就是「点了没反应」。
//
// 刻意不导出：apache / caddy / redis / traefik / frpc 都已经有同名同签名的
// ensureConfig，用包内接口就自动全部具备，不必为了「实现接口」再导出一遍。
// 约定：必须幂等——文件已存在时按各自逻辑处理（caddy 会把未编辑过的默认模板
// 升级到最新），绝不覆盖用户改过的内容。
type configInitializer interface {
	ensureConfig(version string) error
}

// RuntimeConfig 通用配置快照（配置文件路径 + 全文），供前端直接编辑。
type RuntimeConfig struct {
	Path string `json:"path"` // 配置文件绝对路径（前端展示用）
	Raw  string `json:"raw"`  // 配置文件全文
}

// ReadConfig 读取实现了 ConfigProvider 的 runtime 的配置文件。
func ReadConfig(p ConfigProvider, version string) (*RuntimeConfig, error) {
	path := p.ConfigPath(version)
	if path == "" {
		return nil, fmt.Errorf("该运行时未定义配置文件路径")
	}
	// 文件缺失不是「读失败」，是「还没写过」：交给适配器落模板再读。
	// 模板生成失败要如实报出来，不能吞掉后继续去读一个必然不存在的文件。
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
		if ci, ok := p.(configInitializer); ok {
			if err := ci.ensureConfig(version); err != nil {
				return nil, fmt.Errorf("生成默认配置文件失败（%s）: %w", path, err)
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		// 带上路径：这类失败几乎都是「文件不在这」或「没权限」，不给路径用户只能猜。
		return nil, fmt.Errorf("读取配置文件失败（%s）: %w", path, err)
	}
	return &RuntimeConfig{Path: path, Raw: string(data)}, nil
}

// WriteConfig 写回配置文件（整体覆盖）。
// 配置改动需重启服务才生效，由前端提示用户。
func WriteConfig(p ConfigProvider, version, raw string) error {
	path := p.ConfigPath(version)
	if path == "" {
		return fmt.Errorf("该运行时未定义配置文件路径")
	}
	return os.WriteFile(path, []byte(raw), 0644)
}
