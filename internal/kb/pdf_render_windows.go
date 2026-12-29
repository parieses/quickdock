//go:build windows

package kb

// Windows 的整页渲染：WinRT 的 Windows.Data.Pdf（Win10+ 系统自带）。
//
// 不引 cgo（MuPDF/pdfium 都会把跨平台分发搞复杂），改用 PowerShell 驱动
// WinRT 投影：PdfDocument.LoadFromFileAsync → 逐页 RenderToStream 出 PNG。
// 这是微软自家的 PDF 渲染管线（Edge 浏览器同款），对 CCITT/JBIG2/JPX
// 这些 pdfcpu 抽不动的编码全部按显示效果正确栅格化。
//
// 实现细节的坑（都在本机 PowerShell 5.1 实测过）：
//   - WinRT 的 IAsyncOperation 要经 WindowsRuntimeSystemExtensions 的 AsTask 转
//     Task 再 Wait；泛型参数名 IAsyncOperation`1 带反引号，用 [char]96 拼。
//   - 不能把 WinRT 异步对象传进 PowerShell 函数参数：PS 5.1 的参数绑定会把
//     它包成 PSObject，随后 MakeGenericMethod/Invoke 报「无法转换为 System.Type」。
//     所以每个异步调用都内联 AsTask，不走 Await 辅助函数。
//   - PdfPageRenderOptions 没有 Dpi 属性，分辨率靠 DestinationWidth/Height
//     按 Size(in pt) * Dpi / 72 算；渲染方法是 RenderToStreamAsync 返回 IAsyncAction。
//   - 渲染目标必须经 StorageFolder.CreateFileAsync 拿流。
//
// 脚本整体纯 ASCII：go 侧写到临时 .ps1，powershell.exe 5.1 按 ANSI 读
// 无 BOM 文件，混入 UTF-8 中文注释必炸，所以一个中文都不留。

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"

	"quickdock/internal/sysutil"
)

const pdfRenderPS = `
param(
    [string]$PdfPath,
    [string]$OutDir,
    [int]$MaxPages = 20,
    [int]$Dpi = 150
)
$ErrorActionPreference = 'Stop'

Add-Type -AssemblyName System.Runtime.WindowsRuntime

$null = [Windows.Data.Pdf.PdfDocument,Windows.Data.Pdf,ContentType=WindowsRuntime]
$null = [Windows.Storage.StorageFile,Windows.Storage,ContentType=WindowsRuntime]
$null = [Windows.Storage.StorageFolder,Windows.Storage,ContentType=WindowsRuntime]
$null = [Windows.Storage.Streams.IRandomAccessStream,Windows.Storage.Streams,ContentType=WindowsRuntime]

$asTask = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and
    $_.GetParameters()[0].ParameterType.Name -eq ('IAsyncOperation' + [char]96 + '1')
} | Select-Object -First 1
$asAction = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and
    $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncAction'
} | Select-Object -First 1
if ($null -eq $asTask -or $null -eq $asAction) { throw 'AsTask projection not found (need Windows PowerShell 5.1)' }

$gFile = $asTask.MakeGenericMethod([Windows.Storage.StorageFile])
$tFile = $gFile.Invoke($null, [object[]]@([Windows.Storage.StorageFile]::GetFileFromPathAsync($PdfPath)))
$null = $tFile.Wait(-1)
$file = $tFile.Result

$gPdf = $asTask.MakeGenericMethod([Windows.Data.Pdf.PdfDocument])
$tPdf = $gPdf.Invoke($null, [object[]]@([Windows.Data.Pdf.PdfDocument]::LoadFromFileAsync($file)))
$null = $tPdf.Wait(-1)
$pdf = $tPdf.Result

$gFolder = $asTask.MakeGenericMethod([Windows.Storage.StorageFolder])
$tFolder = $gFolder.Invoke($null, [object[]]@([Windows.Storage.StorageFolder]::GetFolderFromPathAsync($OutDir)))
$null = $tFolder.Wait(-1)
$folder = $tFolder.Result

$gStream = $asTask.MakeGenericMethod([Windows.Storage.Streams.IRandomAccessStream])
$count = $pdf.PageCount
if ($count -gt $MaxPages) { $count = $MaxPages }
for ($i = 0; $i -lt $count; $i++) {
    $page = $pdf.GetPage([uint32]$i)
    $name = 'page-{0:d3}.png' -f ($i + 1)
    $tCreate = $gFile.Invoke($null, [object[]]@($folder.CreateFileAsync($name, [Windows.Storage.CreationCollisionOption]::ReplaceExisting)))
    $null = $tCreate.Wait(-1)
    $outFile = $tCreate.Result
    $tOpen = $gStream.Invoke($null, [object[]]@($outFile.OpenAsync([Windows.Storage.FileAccessMode]::ReadWrite)))
    $null = $tOpen.Wait(-1)
    $stream = $tOpen.Result
    $opts = New-Object Windows.Data.Pdf.PdfPageRenderOptions
    $sz = $page.Size
    $opts.DestinationWidth = [uint32][math]::Round($sz.Width * $Dpi / 72.0)
    $opts.DestinationHeight = [uint32][math]::Round($sz.Height * $Dpi / 72.0)
    $tRender = $asAction.Invoke($null, [object[]]@($page.RenderToStreamAsync($stream, $opts)))
    $null = $tRender.Wait(-1)
    $stream.Dispose()
    $page.Dispose()
}
Write-Output ('DONE ' + $count)
`

// renderPDFPagesLocal 用 WinRT 渲染前 maxPages 页到 dir，返回按页码排序的 PNG。
func renderPDFPagesLocal(ctx context.Context, path, dir string, maxPages int) ([]string, error) {
	ps1, err := os.CreateTemp(dir, "render-*.ps1")
	if err != nil {
		return nil, err
	}
	script := ps1.Name()
	if _, err := ps1.WriteString(pdfRenderPS); err != nil {
		ps1.Close()
		return nil, err
	}
	ps1.Close()

	cmd := sysutil.CommandContext(ctx, "powershell",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		"-PdfPath", path, "-OutDir", dir,
		"-MaxPages", fmt.Sprintf("%d", maxPages), "-Dpi", fmt.Sprintf("%d", pdfRenderDPI),
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		// Win10 1809 之前的 LTSC / Server 缺 Windows.Data.Pdf 投影时，
		// 报错里会出现类型名：统一说人话，别把脚本原文怼给用户。
		if strings.Contains(msg, "Windows.Data.Pdf") || strings.Contains(msg, "AsTask projection") {
			return nil, errRenderUnavailable
		}
		return nil, fmt.Errorf("Windows 渲染 PDF 失败: %s", msg)
	}
	if !strings.HasPrefix(strings.TrimSpace(stdout.String()), "DONE") {
		return nil, fmt.Errorf("Windows 渲染 PDF 失败: 脚本未报告完成状态")
	}
	return sortedPagePNGs(dir, maxPages)
}
