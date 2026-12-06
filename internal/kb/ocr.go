package kb

// 知识库的 OCR 通道：图片文件与无文本层 PDF 共用 internal/ocr 的内建引擎。
//
// 这里不关心当前是系统原生还是 PaddleOCR，也不依赖 ocr-tool 插件——
// 插件随时可能被删除，知识库必须能在主程序内自洽地完成识别。
import (
	"context"
	"errors"
	"fmt"
	"strings"

	"quickdock/internal/ocr"
)

// ErrOCRUnavailable 当前引擎不可用（没语言包 / 没下载模型）。
// service 层单独翻译，避免用户只看到一句「RunOCR failed」。
var ErrOCRUnavailable = errors.New("OCR 引擎不可用")

// imageExts 能直接喂给 OCR 的扩展名。
//
// Paddle 的 imageutil.Open 只注册了 png/jpeg 解码器，所以这里不能把
// webp/bmp/tif 也列进来——那会让文件对话框允许选择，导入时却必定失败。
var imageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true,
}

// IsImage 供前端文件过滤与 AddKBFiles 之外的调用方判断。
func IsImage(ext string) bool { return imageExts[strings.ToLower(ext)] }

// recognize 把 OCR 引擎的错误统一成知识库的错误类型。
func recognize(ctx context.Context, path string) (*ocr.Result, error) {
	res, err := ocr.Default.Recognize(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOCRUnavailable, err)
	}
	return &res, nil
}

// parseImage 把一张图片识别成单页文档。
func parseImage(path string) (*Document, error) {
	res, err := recognize(context.Background(), path)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(res.Text)
	if text == "" {
		return nil, ErrNoText
	}
	doc := &Document{Pages: 1}
	for _, para := range splitParagraphs(text) {
		doc.Blocks = append(doc.Blocks, Block{Text: para, Page: 1})
	}
	return doc, nil
}

// blocksFromOCR 把一页 OCR 文本拆成块，保留页码供检索结果定位。
func blocksFromOCR(text string, page int) []Block {
	blocks := make([]Block, 0, 4)
	for _, para := range splitParagraphs(text) {
		blocks = append(blocks, Block{
			Heading: fmt.Sprintf("第 %d 页（OCR）", page),
			Text:    para,
			Page:    page,
		})
	}
	return blocks
}
