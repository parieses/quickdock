//go:build windows

package ocr

// Windows 系统原生 OCR：Windows.Media.Ocr（WinRT），经 PowerShell 调用，不引任何 Go 依赖。
//
// 两个必须注意的坑：
//  1. 图片路径绝不拼进脚本，用环境变量 QD_OCR_PATH 传——文件名里的单引号会打断脚本；
//  2. PowerShell 5.1 默认输出不是 UTF-8，脚本首行必须设 OutputEncoding，否则中文全变问号。
import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"quickdock/internal/sysutil"
)

// winRT 公共引导：把 WinRT 的 IAsyncOperation 转成 PowerShell 可 Wait 的 Task。
const winRTBootstrap = `
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$asTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
  $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and
  $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation' + [char]96 + '1' })[0]
function Await($task, $type) {
  $t = $asTask.MakeGenericMethod($type).Invoke($null, @($task))
  $t.Wait(-1) | Out-Null
  $t.Result
}
[Windows.Storage.StorageFile,Windows.Storage,ContentType=WindowsRuntime] | Out-Null
[Windows.Graphics.Imaging.BitmapDecoder,Windows.Graphics.Imaging,ContentType=WindowsRuntime] | Out-Null
[Windows.Media.Ocr.OcrEngine,Windows.Media.Ocr,ContentType=WindowsRuntime] | Out-Null
`

const nativeRecognizeScript = winRTBootstrap + `
$file = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync($env:QD_OCR_PATH)) ([Windows.Storage.StorageFile])
$stream = Await ($file.OpenAsync(0)) ([Windows.Storage.Streams.IRandomAccessStream])
$decoder = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
$bitmap = Await ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
$engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
if ($null -eq $engine) { throw 'NO_LANGUAGE_PACK' }
(Await ($engine.RecognizeAsync($bitmap)) ([Windows.Media.Ocr.OcrResult])).Text
`

const nativeCheckScript = winRTBootstrap + `
$engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
if ($null -eq $engine) { 'NO_LANGUAGE_PACK' } else { 'OK' }
`

var (
	nativeCheckMu     sync.Mutex
	nativeCheckAt     time.Time
	nativeCheckOK     bool
	nativeCheckDetail string
)

// nativeAvailable 探测系统 OCR 语言包。PowerShell 启动不便宜，缓存 30 秒。
func nativeAvailable() (bool, string) {
	nativeCheckMu.Lock()
	defer nativeCheckMu.Unlock()
	if !nativeCheckAt.IsZero() && time.Since(nativeCheckAt) < 30*time.Second {
		return nativeCheckOK, nativeCheckDetail
	}
	nativeCheckOK = false
	nativeCheckDetail = "未能探测到系统 OCR 引擎"
	if _, err := exec.LookPath("powershell"); err != nil {
		nativeCheckDetail = "未找到 powershell，无法使用系统 OCR"
		nativeCheckAt = time.Now()
		return false, nativeCheckDetail
	}
	cmd := sysutil.CommandContext(context.Background(), "powershell", "-NoProfile", "-NonInteractive", "-Command", nativeCheckScript)
	out, err := cmd.CombinedOutput()
	nativeCheckAt = time.Now()
	if err != nil {
		nativeCheckDetail = "系统 OCR 探测失败：" + strings.TrimSpace(string(out))
		return false, nativeCheckDetail
	}
	if strings.Contains(string(out), "NO_LANGUAGE_PACK") {
		nativeCheckDetail = "系统未安装对应 OCR 语言包，请到「设置 → 时间和语言 → 语言」添加"
		return false, nativeCheckDetail
	}
	nativeCheckOK = true
	nativeCheckDetail = "系统自带，免下载；随系统语言包提供"
	return nativeCheckOK, nativeCheckDetail
}

func nativeRecognize(ctx context.Context, imgPath string) (Result, error) {
	if _, err := exec.LookPath("powershell"); err != nil {
		return Result{}, errors.New("未找到 powershell，无法使用系统 OCR")
	}
	cmd := sysutil.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", nativeRecognizeScript)
	// 路径只走环境变量，绝不拼进脚本字符串。
	cmd.Env = append(os.Environ(), "QD_OCR_PATH="+imgPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "NO_LANGUAGE_PACK") {
			return Result{}, errors.New("系统未安装 OCR 语言包，请在系统语言设置中添加，或切换到 PaddleOCR 引擎")
		}
		return Result{}, fmt.Errorf("系统 OCR 识别失败: %v: %s", err, msg)
	}
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	lines := make([]Line, 0, 16)
	for _, s := range strings.Split(text, "\n") {
		s = strings.TrimSpace(s)
		if s != "" {
			lines = append(lines, Line{Text: s, Score: 1})
		}
	}
	return Result{Text: strings.Join(func() []string {
		out := make([]string, 0, len(lines))
		for _, l := range lines {
			out = append(out, l.Text)
		}
		return out
	}(), "\n"), Lines: lines, Note: "系统原生引擎不返回坐标框与置信度"}, nil
}
