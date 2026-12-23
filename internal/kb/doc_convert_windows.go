//go:build windows

package kb

// Windows：借 Word 或 WPS 的 COM 自动化把老格式另存为 .docx。
//
// 优先级 Word.Application → KWPS.Application（WPS 个人版）→ WPS.Application
// （旧版兼容 ProgID）。WPS 的 COM 接口完全模仿 Word 的对象模型
//（Documents.Open / SaveAs2），一套脚本两个引擎通吃。
//
// 密码保护文档要防「弹窗挂死」：Open 的 PasswordDocument 参数塞一个
// 随机串——无密码文档会忽略它，有密码文档则直接报错退出而不是等用户
// 在看不见的窗口里输密码。
//
// 脚本纯 ASCII（powershell.exe 5.1 按 ANSI 读无 BOM 的 .ps1，混 UTF-8
// 中文注释必炸），路径经参数传入不经字符串拼接，无注入面。

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quickdock/internal/sysutil"
)

const docConvertPS = `
param(
    [string]$SrcPath,
    [string]$DstPath
)
$ErrorActionPreference = 'Stop'

$app = $null
foreach ($id in @('Word.Application', 'KWPS.Application', 'WPS.Application')) {
    try { $app = New-Object -ComObject $id; break } catch { }
}
if ($null -eq $app) {
    Write-Output 'NOENGINE'
    exit 0
}

$ok = $false
try {
    $app.Visible = $false
    try { $app.DisplayAlerts = 0 } catch { }
    $doc = $app.Documents.Open($SrcPath, $false, $true, $false, 'QDR4nd0mPwd')
    try {
        $doc.SaveAs2($DstPath, 16)
        $ok = $true
    } catch {
        $doc.SaveAs($DstPath, 16)
        $ok = $true
    }
    try { $doc.Close($false) } catch { }
} finally {
    try { $app.Quit() } catch { }
}

if ($ok) { Write-Output 'OK' } else { throw 'conversion failed' }
`

// docConvertTimeout 单次转换的墙钟上限。Word 冷启动 1~3 秒、大文档打开
// 十几秒，90 秒只防 COM 弹窗挂死这类异常。
const docConvertTimeout = 90 * time.Second

// convertLegacyWord 把 path（.doc/.wps）转成 .docx，返回 docx 路径。
// 产物与脚本放在同一个临时目录，调用方（parseLegacyWord）负责删除。
func convertLegacyWord(path string) (string, error) {
	dir, err := os.MkdirTemp("", "quickdock-docconv-")
	if err != nil {
		return "", err
	}
	dst := filepath.Join(dir, "converted.docx")

	ps1, err := os.CreateTemp(dir, "conv-*.ps1")
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	script := ps1.Name()
	if _, err := ps1.WriteString(docConvertPS); err != nil {
		ps1.Close()
		os.RemoveAll(dir)
		return "", err
	}
	ps1.Close()

	ctx, cancel := context.WithTimeout(context.Background(), docConvertTimeout)
	defer cancel()
	cmd := sysutil.CommandContext(ctx, "powershell",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		"-SrcPath", path, "-DstPath", dst,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	out := strings.TrimSpace(stdout.String())
	switch {
	case runErr == nil && strings.HasPrefix(out, "NOENGINE"):
		os.RemoveAll(dir)
		return "", errNoWordEngine
	case runErr != nil || !strings.HasPrefix(out, "OK"):
		os.RemoveAll(dir)
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "转换未完成"
		}
		// 随机密码命中文档真密码的概率为零，命中说明文档加密了。
		if strings.Contains(msg, "password") || strings.Contains(msg, "密码") {
			return "", fmt.Errorf("文档有密码保护，请先解除")
		}
		return "", fmt.Errorf("%s", msg)
	}
	if _, err := os.Stat(dst); err != nil {
		os.RemoveAll(dir)
		return "", fmt.Errorf("转换产物未生成")
	}
	return dst, nil
}
