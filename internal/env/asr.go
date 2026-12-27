package env

// ASRRuntime 把离线语音转文字（sherpa-onnx + SenseVoice-Small-int8）挂进环境管理页。
// 与 OCRRuntime 同构：单版本语义、无 PATH 注册、无服务启停；运行时与模型的准备、删除、
// 测试识别都走 EnvironmentService 的 EnvASR* 方法，这里只负责侧栏占位与通用删除入口。
import (
	"context"
	"errors"
	"fmt"

	"quickdock/internal/asr"
)

const asrDisplayVersion = "1"

// ASRRuntime 实现 RuntimeAdapter。刻意不实现 ServiceController / ConfigProvider：
// 离线识别是按需调用的子进程，没有常驻进程与配置文件。
type ASRRuntime struct{}

func NewASRRuntime() *ASRRuntime { return &ASRRuntime{} }

func (a *ASRRuntime) Kind() Runtime       { return RuntimeASR }
func (a *ASRRuntime) DisplayName() string { return DisplayName(RuntimeASR) }
func (a *ASRRuntime) ExeFor(string) string {
	return asr.Default.ExePath()
}
func (a *ASRRuntime) SupportedPlatforms() []string { return []string{"windows"} }
func (a *ASRRuntime) Recommended() []string        { return nil }
func (a *ASRRuntime) DetectArgs() []string         { return nil }

func (a *ASRRuntime) ParseVersion(string) (string, error) {
	return "", fmt.Errorf("%s 为内建能力，不支持版本探测导入", DisplayName(RuntimeASR))
}

// InstalledVersions 只在运行时与模型都落盘后才记一条安装记录；
// 否则用户还没点「准备」就显示「已安装版本 1」是误导。
func (a *ASRRuntime) InstalledVersions() []Install {
	if !asr.Default.Ready() {
		return nil
	}
	return []Install{{Version: asrDisplayVersion, Scope: "system", Path: asr.Default.BaseDir(), Active: true}}
}

// Install 触发 sherpa-onnx 运行时与 SenseVoice 模型的异步准备（进度经门面推事件）。
func (a *ASRRuntime) Install(context.Context, string, InstallCallback) error {
	if !asr.Default.Prepare() {
		return errors.New("正在准备离线语音转文字，请稍候")
	}
	return nil
}

// DeleteVersion 清理运行时与模型目录。
func (a *ASRRuntime) DeleteVersion(string) error {
	return asr.Default.DeleteAll()
}
