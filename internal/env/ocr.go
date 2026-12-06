package env

// OCRRuntime 把内建 OCR 能力挂进环境管理页：单版本语义（两个引擎不是一个「版本」），
// 无下载源、无 PATH 注册、无服务启停——详情页的全部操作走 EnvironmentService 的
// EnvOCR* 方法，这里只负责让它在侧栏/列表里占一个位置并复用通用的「删除」入口。
import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"quickdock/internal/ocr"
	"quickdock/internal/platform"
)

const ocrDisplayVersion = "1"

// OCRRuntime 实现 RuntimeAdapter。刻意不实现 ServiceController / ConfigProvider：
// OCR 没有进程与配置文件，硬套只会让通用面板出现点了没反应的按钮。
type OCRRuntime struct {
	baseDir string
}

func NewOCRRuntime() *OCRRuntime {
	return &OCRRuntime{baseDir: filepath.Join(platform.DefaultDataDir(), "runtime", "ocr")}
}

func (o *OCRRuntime) Kind() Runtime        { return RuntimeOCR }
func (o *OCRRuntime) DisplayName() string  { return DisplayName(RuntimeOCR) }
func (o *OCRRuntime) ExeFor(string) string { return "" }
func (o *OCRRuntime) SupportedPlatforms() []string {
	return []string{"windows", "darwin", "linux"}
}
func (o *OCRRuntime) Recommended() []string { return nil }
func (o *OCRRuntime) DetectArgs() []string  { return nil }

func (o *OCRRuntime) ParseVersion(string) (string, error) {
	return "", fmt.Errorf("%s 为内建能力，不支持版本探测导入", DisplayName(RuntimeOCR))
}

// InstalledVersions 只在 Paddle 模型真正落盘后才记一条安装记录；系统原生引擎随主程序
// 分发，不下载、不算「已安装」。否则用户还没准备模型就显示「已安装版本 1」是误导。
func (o *OCRRuntime) InstalledVersions() []Install {
	if !ocr.ModelsReady() {
		return nil
	}
	return []Install{{Version: ocrDisplayVersion, Scope: "system", Path: ocr.ModelDir(), Active: true}}
}

// Install 触发 PaddleOCR 模型下载（异步，进度由门面推事件）。
func (o *OCRRuntime) Install(context.Context, string, InstallCallback) error {
	if !ocr.Default.Prepare() {
		return errors.New("模型正在下载中，请稍候")
	}
	return nil
}

// DeleteVersion 清理模型目录；引擎本身随主程序，删不掉也不需要删。
func (o *OCRRuntime) DeleteVersion(string) error {
	return ocr.Default.DeleteModels()
}
