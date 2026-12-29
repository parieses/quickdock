package kb

// 无文本层 PDF 的兜底：先抽页面里嵌的整页图像逐页 OCR（快、零依赖）；
// 内嵌图像抽不出来（CCITT/JBIG2/JPX 等编码）或识别为空时，退到
// pdf_render.go 的「整页渲染」——把页面按显示效果栅格化成 PNG 再 OCR。
//
// 不引 poppler / MuPDF：这台机器上 pdftoppm 并不总有，引 cgo 渲染库又会
// 把跨平台分发搞复杂。pdfcpu 是纯 Go，能直接拿到 DCTDecode(整页 JPEG)
// 和 Flate 位图，按面积挑出页面主图即可覆盖相当一部分扫描件；其余
// 编码交给渲染兜底（Windows 用系统自带 WinRT，装了 poppler 的机器优先）。
import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	pdfmodel "github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"quickdock/internal/logger"
)

const (
	// 索引管线是串行的：一本几百页的扫描书 OCR 会阻塞后面所有文件，
	// 60 页已经够覆盖常见合同/报告，超出部分标记 Truncated。
	pdfOCRMaxPages = 60
	pdfOCRTimeout  = 10 * time.Minute
	// 单页图像上限：整页扫描 JPEG 通常 1~5MB，32MB 之外基本是异常资源。
	pdfOCRMaxImageBytes = 32 << 20
)

// ocrPageText 一页的识别结果。
type ocrPageText struct {
	Page int
	Text string
}

// pdfOCRPageTexts 抽出页面主图并逐页识别，是 OCR 扫描件的唯一实现。
// parsePDFWithOCR（知识库索引）与 OCRPDFText（file_read 等其它读通道）
// 都走这里，避免两条通道各写一份提取逻辑后逐渐走偏。
func pdfOCRPageTexts(ctx context.Context, path string, maxPages int) ([]ocrPageText, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	// selectedPages=nil 表示全部页；pdfcpu 对个别不受支持的资源会返回
	// UnsupportedResourceError 但仍给出其它页，所以只在完全没图时才当失败。
	pages, extractErr := api.ExtractImagesRaw(ctx, f, nil, nil)
	if len(pages) == 0 {
		if extractErr != nil {
			return nil, false, extractErr
		}
		return nil, false, ErrNoText
	}

	tmpDir, err := os.MkdirTemp("", "quickdock-ocr-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(tmpDir)

	var out []ocrPageText
	truncated := false
	for pageIdx, images := range pages {
		if maxPages > 0 && len(out) >= maxPages {
			truncated = true
			break
		}
		img := largestPageImage(images)
		if img == nil {
			continue
		}
		page := img.PageNr
		if page <= 0 {
			page = pageIdx + 1
		}
		ext := strings.ToLower(img.FileType)
		if ext == "jpeg" {
			ext = "jpg"
		}
		tmpPath := filepath.Join(tmpDir, fmt.Sprintf("page-%03d.%s", page, ext))
		if err := savePageImage(img.Reader, tmpPath); err != nil {
			continue
		}
		res, err := recognize(ctx, tmpPath)
		if err != nil {
			// 引擎没就绪要让上层说出来，否则用户只会看到「解析失败」，
			// 不知道去环境管理页准备模型。
			if errors.Is(err, ErrOCRUnavailable) {
				return nil, truncated, err
			}
			logger.W("[pdf-ocr] 页面图像识别失败 page=%d: %v", page, err)
			continue
		}
		text := strings.TrimSpace(res.Text)
		if text == "" {
			continue
		}
		out = append(out, ocrPageText{Page: page, Text: text})
	}
	if len(out) == 0 {
		// 内嵌图像一条没收成（CCITT/JBIG2/JPX 等编码 pdfcpu 抽不出，或
		// 抽出的图识别为空）——换「整页渲染」兜底：按显示效果栅格化，
		// 不再依赖页面图像的编码方式。渲染器缺失/失败则维持原错误。
		rdir, rpages, rerr := renderPDFPagesToPNG(ctx, path, maxPages)
		if rerr != nil {
			logger.W("[pdf-ocr] 整页渲染失败，放弃 OCR: %v", rerr)
		}
		if rerr == nil {
			defer os.RemoveAll(rdir)
			for _, img := range rpages {
				if maxPages > 0 && len(out) >= maxPages {
					truncated = true
					break
				}
				res, oerr := recognize(ctx, img)
				if oerr != nil {
					// 引擎没就绪要让上层说出来，否则用户只会看到「解析失败」，
					// 不知道去环境管理页准备模型。
					if errors.Is(oerr, ErrOCRUnavailable) {
						return nil, truncated, oerr
					}
					continue
				}
				text := strings.TrimSpace(res.Text)
				if text == "" {
					continue
				}
				out = append(out, ocrPageText{Page: pngPageNum(img), Text: text})
			}
			if len(out) > 0 {
				return out, truncated, nil
			}
		}
		return nil, truncated, ErrNoText
	}
	return out, truncated, nil
}

// parsePDFWithOCR 尝试从 PDF 内嵌图像恢复文本。
// 调用方只在「文本层抽取失败」时进入这里，正常 PDF 不会付这份开销。
func parsePDFWithOCR(path string, base *Document) (*Document, error) {
	ctx, cancel := context.WithTimeout(context.Background(), pdfOCRTimeout)
	defer cancel()

	pages, truncated, err := pdfOCRPageTexts(ctx, path, pdfOCRMaxPages)
	if err != nil {
		return nil, err
	}
	doc := &Document{Pages: base.Pages, Truncated: base.Truncated || truncated}
	for _, p := range pages {
		doc.Blocks = append(doc.Blocks, blocksFromOCR(p.Text, p.Page)...)
	}
	return doc, nil
}

// OCRPDFText 供知识库之外的只读通道复用（services/mcp 的 file_read）。
//
// 返回按页标注的纯文本、识别到的页数、是否因 maxPages 截断。
// 与索引管线不同，这里通常处在一次工具调用的时间预算内，所以 maxPages
// 由调用方决定，而不是一律按索引的 60 页跑满。
func OCRPDFText(ctx context.Context, path string, maxPages int) (string, int, bool, error) {
	pages, truncated, err := pdfOCRPageTexts(ctx, path, maxPages)
	if err != nil {
		return "", 0, truncated, err
	}
	var b strings.Builder
	for i, p := range pages {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "【第 %d 页】\n%s", p.Page, p.Text)
	}
	return b.String(), len(pages), truncated, nil
}

// largestPageImage 按面积挑该页的主图，跳过缩略图与透明蒙版。
func largestPageImage(images map[int]pdfmodel.Image) *pdfmodel.Image {
	var best *pdfmodel.Image
	var bestArea int64
	for i := range images {
		img := images[i]
		if img.Thumb || img.IsImgMask || img.Width <= 0 || img.Height <= 0 || img.Reader == nil {
			continue
		}
		switch strings.ToLower(img.FileType) {
		case "jpg", "jpeg", "png":
		default:
			continue
		}
		area := int64(img.Width) * int64(img.Height)
		if area > bestArea {
			candidate := images[i]
			best, bestArea = &candidate, area
		}
	}
	return best
}

// savePageImage 限制单页图像大小，避免异常资源把临时目录撑爆。
func savePageImage(r io.Reader, path string) error {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(r, pdfOCRMaxImageBytes+1))
	if err != nil {
		return err
	}
	if n > pdfOCRMaxImageBytes {
		return fmt.Errorf("页面图像超过 %dMB", pdfOCRMaxImageBytes>>20)
	}
	return nil
}
