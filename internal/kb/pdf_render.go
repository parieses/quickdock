package kb

// 无文本层 PDF 的最后一级兜底：把页面**整页渲染**成 PNG 再 OCR。
//
// pdf_ocr.go 那条路抽的是 PDF 里内嵌的整页图像（DCTDecode 的 JPEG、Flate 的
// PNG 位图），但扫描件常用 CCITT 传真、JBIG2、JPX(JPEG2000) 这类编码存图，
// 纯 Go 的 pdfcpu 抽不出来——结果就是「OCR 引擎明明可用，却报抽不出文字」：
// 引擎没问题，是 PDF→图片 这一步断了。
//
// 这里补上「渲染」这一级：不管页面里的图用什么编码存的，按显示效果整页
// 栅格化成 PNG，交给同一个 OCR 引擎识别。渲染来源按可用性择优：
//  1. pdftoppm（poppler）：质量与速度最好，探测到就用（与 pdftotext 同族）；
//  2. Windows 自带的 WinRT Windows.Data.Pdf（Win10+，零依赖）：
//     见 pdf_render_windows.go。
//
// 渲染出的文件放在调用方负责删除的临时目录里（返回 dir 一起交出去）。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"quickdock/internal/sysutil"
)

// pdfRenderDPI 渲染分辨率：A4 在 150dpi 下约 1240x1754，OCR 引擎在这个
// 尺度上识别质量与速度都平衡；再高只会成倍变慢，正确率收益很小。
const pdfRenderDPI = 150

// renderPDFPagesToPNG 把 PDF 前 maxPages 页渲染成 PNG。
// 成功时返回临时目录与按页码排序的 PNG 路径（页码即文件名里的数字），
// 调用方用完后 os.RemoveAll(dir)；失败时目录已清理，返回错误。
func renderPDFPagesToPNG(ctx context.Context, path string, maxPages int) (string, []string, error) {
	dir, err := os.MkdirTemp("", "quickdock-pdfrender-")
	if err != nil {
		return "", nil, err
	}
	fail := func(err error) (string, []string, error) {
		os.RemoveAll(dir)
		return "", nil, err
	}

	// 路线 1：pdftoppm。探测不到或跑失败都静默落到路线 2——
	// 装没装 poppler 不该改变「能不能读」的结论。
	if bin, lookErr := exec.LookPath("pdftoppm"); lookErr == nil {
		paths, rerr := renderViaPdftoppm(ctx, bin, path, dir, maxPages)
		if rerr == nil && len(paths) > 0 {
			return dir, paths, nil
		}
	}

	// 路线 2：平台自带渲染器（Windows = WinRT Windows.Data.Pdf）。
	paths, rerr := renderPDFPagesLocal(ctx, path, dir, maxPages)
	if rerr != nil || len(paths) == 0 {
		if rerr == nil {
			rerr = ErrNoText
		}
		return fail(rerr)
	}
	return dir, paths, nil
}

// renderViaPdftoppm 用 poppler 渲染。输出名是 <prefix>-<页号>.png，页号
// 按文档总页数补零，天然字典序即页码序；仍统一走自然排序兜着。
func renderViaPdftoppm(ctx context.Context, bin, path, dir string, maxPages int) ([]string, error) {
	args := []string{
		"-png", "-r", strconv.Itoa(pdfRenderDPI),
		"-f", "1", "-l", strconv.Itoa(maxPages),
		path, filepath.Join(dir, "page"),
	}
	cmd := sysutil.CommandContext(ctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("pdftoppm: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return sortedPagePNGs(dir, maxPages)
}

// sortedPagePNGs 收集目录里的 PNG 并按文件名里的页码数字排序。
// WinRT 路线我们自己命名（page-001.png），pdftoppm 的补零名也能被同一套
// 数字比较兜住——不依赖任何一方的命名细节。
func sortedPagePNGs(dir string, limit int) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "*.png"))
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, ErrNoText
	}
	sort.Slice(matches, func(i, j int) bool {
		return pngPageNum(matches[i]) < pngPageNum(matches[j])
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return matches, nil
}

// pngPageNum 从渲染输出文件名里取页码数字（文件名末段连续数字）；
// 取不到按 0 沉底。
func pngPageNum(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	num, found := 0, false
	for i := 0; i < len(base); i++ {
		if base[i] >= '0' && base[i] <= '9' {
			found = true
			num = num*10 + int(base[i]-'0')
		}
	}
	if !found {
		return 0
	}
	return num
}

// renderLocalErrWrap 平台渲染器的统一错误包装（各平台文件里调用）。
var errRenderUnavailable = errors.New("本机没有可用的 PDF 渲染器（安装 poppler 可启用）")
