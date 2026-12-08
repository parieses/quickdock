package env

import (
	"os"
	"strings"
	"testing"
)

// 配置文件还不存在时，ReadConfig 应该让实现了 configInitializer 的适配器落一份模板，
// 而不是直接报「读取配置文件失败」。
//
// 这条链路的价值全在「点了编辑配置要能开出弹框」：修之前 frpc 的 frpc.toml 只在
// 安装/启动时创建，老版本装出来的目录里没有这个文件，用户点「编辑配置」得到的是
// 一句错误提示而不是编辑器。
func TestReadConfigCreatesMissingConfig(t *testing.T) {
	f := &FrpcRuntime{baseDir: t.TempDir()}
	if _, err := os.Stat(f.ConfigPath("")); err == nil {
		t.Fatal("前置条件不成立：临时目录里不该已经有配置文件")
	}

	cfg, err := ReadConfig(f, "")
	if err != nil {
		t.Fatalf("配置文件缺失时应自动生成模板，却返回错误: %v", err)
	}
	if !strings.Contains(cfg.Raw, "serverAddr") {
		t.Fatalf("模板内容不像 frpc.toml: %q", cfg.Raw)
	}
	if _, err := os.Stat(cfg.Path); err != nil {
		t.Fatalf("模板没有真的落盘: %v", err)
	}
}

// 第二次读必须原样返回用户内容：模板生成必须幂等，否则「编辑 → 保存 → 再打开」
// 会看到自己的配置被一份默认模板覆盖。
func TestReadConfigKeepsExistingConfig(t *testing.T) {
	f := &FrpcRuntime{baseDir: t.TempDir()}
	want := "serverAddr = \"10.0.0.9\"\n"
	if err := os.WriteFile(f.ConfigPath(""), []byte(want), 0o644); err != nil {
		t.Fatalf("准备配置文件失败: %v", err)
	}

	cfg, err := ReadConfig(f, "")
	if err != nil {
		t.Fatalf("读取已存在的配置失败: %v", err)
	}
	if cfg.Raw != want {
		t.Fatalf("读回的内容被改写了:\n得到 %q\n期望 %q", cfg.Raw, want)
	}
}
