package mcp

// file_read 的多模态分支：图片 / PDF / Office 文档。
//
// 以前 file_read 对这几类一律以「含 NUL 字节 = 二进制」拒绝，agent 看不到截图、
// 扫描件和 Word 文档——而它们恰恰是「帮我看看这个文件」类请求的主角。
//
// 分支策略（能便宜就便宜，不引重依赖）：
//   - 图片：不读进上下文，返回元数据 + _image_ref 引用；宿主的 image_ref 通道
//     （见 services/ai/ai_imageref.go）把图展开进下一轮请求——模型直接看图。
//     引用用 "abs:<绝对路径>" 前缀：图片不在数据目录的 ai/images 里，
//     但路径已在 file_read 入口过了 fsguard 读范围闸门，引用只是复述那个结果。
//   - PDF：自写的极简文本层抽取（zlib 解压内容流 + 括号字符串），
//     覆盖文字版 PDF；抽不出文字（扫描件/图片型/CID 乱码）时再用内建
//     OCR 识别页面内嵌图像（见 ocrPDFFallback），仍然失败才报错。
//   - docx / pptx / xlsx：它们都是 zip 容器（标准库可解），抽正文/共享字符串，
//     不还原样式。全程在内存读，不解压到磁盘——zip slip 无从发生。
//
// 大小上限：图片 10MB（与 AI 会话图片同口径），Office/PDF 容器单文件与
// 输出字符各有上限，超限明确报错而不是喂给模型一屏乱码。

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"

	ikb "quickdock/internal/kb"
)

// newZipReader 打开内存里的 zip 容器。
func newZipReader(data []byte) (*zip.Reader, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%s 不是有效的 Office 文档（zip 容器打不开：%v）", "文件", err)
	}
	return zr, nil
}

const (
	// binaryReadMaxImage 图片字节上限（与 aiMaxImageBytes 同口径）。
	binaryReadMaxImage = 10 << 20
	// binaryReadMaxContainer Office/PDF 容器字节上限。
	binaryReadMaxContainer = 32 << 20
	// binaryReadMaxEntry zip 内单个条目的读取上限（防 zip 炸弹）。
	binaryReadMaxEntry = 8 << 20
	// binaryReadMaxChars 抽出的文本返回给模型的字符上限（对齐 webFetchMaxChars）。
	binaryReadMaxChars = 30000
)

// imageExts 按扩展名识别图片；再按 magic bytes 复核，防「改名的 .exe」。
var imageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

// detectImageFormat 按 magic bytes 识别图片格式，无法识别返回 ""。
func detectImageFormat(b []byte) string {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpeg"
	case len(b) >= 8 && b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G':
		return "png"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "webp"
	}
	return ""
}

// readStructuredFile 尝试按结构化文件读入。handled=false 表示不是本模块
// 负责的类型，调用方继续走文本路径。
func readStructuredFile(path string, size int64) (res any, handled bool, err error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case imageExts[ext]:
		if size > binaryReadMaxImage {
			return nil, true, fmt.Errorf("%s 有 %dMB，超过 %dMB 图片上限；请压缩或裁剪后再读",
				filepath.Base(path), size>>20, binaryReadMaxImage>>20)
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, true, fmt.Errorf("读取图片失败：%v", rerr)
		}
		format := detectImageFormat(data)
		if format == "" {
			return nil, true, fmt.Errorf("%s 不是有效的图片文件（PNG/JPEG/GIF/WebP）", filepath.Base(path))
		}
		// _image_ref 用 abs: 前缀：宿主展开时直读这个路径。
		// 路径合法性已由 file_read 入口的 fsguard 闸门把关，这里只是引用它。
		return map[string]any{
			"path":       path,
			"type":       "image",
			"format":     format,
			"sizeBytes":  size,
			"note":       "图片已注入下一轮请求（画面直接可见）；text 字段不存在是正常的，不要要求图片的文字内容",
			"_image_ref": "abs:" + path,
		}, true, nil

	case ext == ".pdf":
		if size > binaryReadMaxContainer {
			return nil, true, fmt.Errorf("%s 有 %dMB，超过 %dMB 上限；请先拆分",
				filepath.Base(path), size>>20, binaryReadMaxContainer>>20)
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, true, fmt.Errorf("读取 PDF 失败：%v", rerr)
		}
		text, pages, perr := extractPDFText(data, binaryReadMaxChars)
		if perr != nil {
			// 文字层抽不出来：扫描件 / 图片型 PDF / 字体编码乱码，交给内建 OCR。
			res, oerr := ocrPDFFallback(path, pages, perr)
			return res, true, oerr
		}
		out := map[string]any{
			"path":    path,
			"type":    "pdf",
			"pages":   pages,
			"chars":   len([]rune(text)),
			"content": text,
		}
		if len([]rune(text)) >= binaryReadMaxChars {
			out["truncated"] = true
			out["truncatedNote"] = fmt.Sprintf("文本超过 %d 字已截断；完整内容建议转存为文本文件后再读", binaryReadMaxChars)
		}
		return out, true, nil

	case ext == ".doc" || ext == ".wps":
		// 老版 Word：本机没有可靠的纯 Go 抽取路径，借 kb 的本地转换链
		//（Windows 走 Word/WPS COM，非 Windows 走 LibreOffice）转成 docx
		// 再抽正文。没装转换工具时报错信息会说明原因并建议另存。
		if size > binaryReadMaxContainer {
			return nil, true, fmt.Errorf("%s 有 %dMB，超过 %dMB 上限", filepath.Base(path), size>>20, binaryReadMaxContainer>>20)
		}
		doc, perr := ikb.ParseFile(path)
		if perr != nil {
			return nil, true, fmt.Errorf("读取 %s 失败：%v", ext, perr)
		}
		var b strings.Builder
		for _, blk := range doc.Blocks {
			if strings.TrimSpace(blk.Heading) != "" {
				b.WriteString(blk.Heading + "\n")
			}
			if strings.TrimSpace(blk.Text) != "" {
				b.WriteString(blk.Text + "\n")
			}
		}
		text := strings.TrimSpace(b.String())
		if text == "" {
			return nil, true, fmt.Errorf("%s 里没有抽到文本内容（可能是空文档或纯图片排版）", filepath.Base(path))
		}
		if len([]rune(text)) > binaryReadMaxChars {
			text = string([]rune(text)[:binaryReadMaxChars])
		}
		out := map[string]any{
			"path":    path,
			"type":    "doc",
			"chars":   len([]rune(text)),
			"content": text,
		}
		if len([]rune(text)) >= binaryReadMaxChars {
			out["truncated"] = true
			out["truncatedNote"] = fmt.Sprintf("文本超过 %d 字已截断", binaryReadMaxChars)
		}
		return out, true, nil

	case ext == ".docx" || ext == ".pptx" || ext == ".xlsx":
		if size > binaryReadMaxContainer {
			return nil, true, fmt.Errorf("%s 有 %dMB，超过 %dMB 上限", filepath.Base(path), size>>20, binaryReadMaxContainer>>20)
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, true, fmt.Errorf("读取文档失败：%v", rerr)
		}
		var text string
		var terr error
		switch ext {
		case ".docx":
			text, terr = extractDocxText(data, binaryReadMaxChars)
		case ".pptx":
			text, terr = extractPptxText(data, binaryReadMaxChars)
		case ".xlsx":
			text, terr = extractXlsxText(data, binaryReadMaxChars)
		}
		if terr != nil {
			return nil, true, terr
		}
		if strings.TrimSpace(text) == "" {
			return nil, true, fmt.Errorf("%s 里没有抽到文本内容（可能是空文档或纯图片排版）", filepath.Base(path))
		}
		out := map[string]any{
			"path":    path,
			"type":    strings.TrimPrefix(ext, "."),
			"chars":   len([]rune(text)),
			"content": text,
		}
		if len([]rune(text)) >= binaryReadMaxChars {
			out["truncated"] = true
			out["truncatedNote"] = fmt.Sprintf("文本超过 %d 字已截断", binaryReadMaxChars)
		}
		return out, true, nil
	}
	return nil, false, nil
}

// ---- PDF 极简文本层抽取 ----

// pdfPagesRe 粗数页数：/Type /Page（非 /Pages）。
var pdfPagesRe = regexp.MustCompile(`/Type\s*/Page[^s]`)

// pdfShowOpRe 文本显示操作符：括号串后面跟着它们时才算正文。
// Td/TD/T* 换行（定位新行），Tj/TJ/'/" 行内输出。
var pdfShowOpRe = regexp.MustCompile(`(Td|TD|T\*|Tj|TJ|'|")`)

// pdfStringRe 内容流里的括号字符串（含转义）。
var pdfStringRe = regexp.MustCompile(`\((?:\\.|[^\\()])*\)`)

// extractPDFText 抽 PDF 的文字层。
//
// 策略：扫描全部 stream 段，FlateDecode 的先 zlib 解压，然后在内容流里
// 抽括号字符串；遇到定位操作符（Td/TD/T*）换行。这是一台「够用的拖拉机」：
// 覆盖常见的文字版 PDF（LaTeX/Word 导出、大部分报告），不覆盖：
//   - 加密 PDF（内容流读不出来 → 报错）；
//   - 六进制字符串 <...> 与复杂编码（CID 字体的 ToUnicode 缺失时会乱码，
//     此时抽出的文本明显不像话，调用方按字符量与可读性兜底）；
//   - 扫描件（没有文字层 → 报错引导走图片通道）。
func extractPDFText(data []byte, maxChars int) (string, int, error) {
	pages := len(pdfPagesRe.FindAll(data, -1))
	if pages == 0 {
		// 有些生成器省略 /Type /Page 的写法；至少确认这是个 PDF。
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return "", 0, errors.New("不是 PDF 文件")
		}
		pages = 1
	}

	var out strings.Builder
	remaining := maxChars
	for _, seg := range pdfContentStreams(data) {
		if remaining <= 0 {
			break
		}
		piece := pdfExtractTextFromStream(seg, remaining)
		if piece == "" {
			continue
		}
		if len([]rune(piece)) > remaining {
			piece = string([]rune(piece)[:remaining])
		}
		out.WriteString(piece)
		remaining -= len([]rune(piece))
	}

	text := strings.TrimSpace(out.String())
	// 明显不是人类可读文本（CID 乱码）时按失败处理，别把一堆 (cid:123) 喂给模型。
	if text == "" {
		return "", pages, errors.New("没有抽到文字层")
	}
	if strings.Count(text, "(cid:") > len([]rune(text))/4 {
		return "", pages, errors.New("该 PDF 使用了本工具不支持的字体编码（抽取结果为乱码）")
	}
	return text, pages, nil
}

// 扫描件 OCR 兜底的时间/页数上限。
//
// file_read 处在一次工具调用的预算内（5 分钟），而识别单页要 1~3 秒，
// 所以不能照索引管线的 60 页跑满：12 页既够看清「这份合同讲了什么」，
// 又不至于让模型干等好几分钟。超出部分如实标 truncated，别让模型以为读完了。
const (
	pdfReadOCRMaxPages = 12
	pdfReadOCRTimeout  = 2 * time.Minute
)

// ocrPDFFallback 扫描件兜底：抽出页面内嵌图像逐页 OCR。
// cause 是文本层抽取失败的原因，OCR 也失败时要一并交代，否则用户只看到一句
// 「读不了」，不知道到底是文件坏了还是引擎没准备。
func ocrPDFFallback(path string, pages int, cause error) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), pdfReadOCRTimeout)
	defer cancel()

	text, ocrPages, truncated, err := ikb.OCRPDFText(ctx, path, pdfReadOCRMaxPages)
	if err != nil {
		switch {
		case errors.Is(err, ikb.ErrOCRUnavailable):
			return nil, fmt.Errorf("这份 PDF 没有文字层（大概率是扫描件），需要用 OCR 识别：%v。"+
				"先到「环境管理 → OCR 文字识别」确认引擎可用（Windows 用系统原生免下载，其它平台先准备 PaddleOCR 模型）再重试",
				err)
		case errors.Is(err, ikb.ErrNoText):
			return nil, fmt.Errorf("PDF 文本抽取失败：%v；页面里也没有可识别的图像，"+
				"可以逐页截图后作为图片发给模型", cause)
		default:
			return nil, fmt.Errorf("PDF 文本抽取失败：%v；OCR 兜底也失败：%v", cause, err)
		}
	}

	if len([]rune(text)) > binaryReadMaxChars {
		text = string([]rune(text)[:binaryReadMaxChars])
		truncated = true
	}
	out := map[string]any{
		"path":     path,
		"type":     "pdf",
		"ocr":      true,
		"pages":    pages,
		"ocrPages": ocrPages,
		"chars":    len([]rune(text)),
		"content":  text,
		"note": "这份 PDF 没有文字层，内容由内建 OCR 从页面图像识别得到：" +
			"表格与排版会丢失，数字/专有名词可能有识别误差，引用前请对照原图核对",
	}
	if truncated {
		out["truncated"] = true
		out["truncatedNote"] = fmt.Sprintf("只识别了前 %d 页（或输出已截断），后面的内容未读；"+
			"要读完可以分次索取，或改为导入知识库建立索引", ocrPages)
	}
	return out, nil
}

// pdfContentStreams 找出所有内容流的原始字节（含 FlateDecode 的解压）。
// 返回顺序按文档出现顺序——正文流通常就在其中。
func pdfContentStreams(data []byte) [][]byte {
	const maxStreams = 2000 // 上限防畸形 PDF 把扫描拖成死循环
	var out [][]byte
	for i := 0; i < len(data) && len(out) < maxStreams; {
		start := bytes.Index(data[i:], []byte("stream"))
		if start < 0 {
			break
		}
		start += i
		// "stream" 后紧跟的 EOL（\r\n / \n / \r）不属于流内容。
		p := start + len("stream")
		switch {
		case p+1 < len(data) && data[p] == '\r' && data[p+1] == '\n':
			p += 2
		case p < len(data) && (data[p] == '\n' || data[p] == '\r'):
			p++
		default:
			// "stream" 是某个更长 token（如 "endstream"）的一部分，跳过。
			i = start + len("stream")
			continue
		}
		end := bytes.Index(data[p:], []byte("endstream"))
		if end < 0 {
			break
		}
		raw := data[p : p+end]
		// 去掉流末尾的 EOL（生成器习惯在 endstream 前留一个）。
		raw = bytes.TrimSuffix(raw, []byte("\n"))
		raw = bytes.TrimSuffix(raw, []byte("\r"))

		// 字典里声明 FlateDecode 的先解压；解压失败按原文处理（未压缩流）。
		dictStart := start - 300
		if dictStart < 0 {
			dictStart = 0
		}
		var content []byte
		if bytes.Contains(data[dictStart:start], []byte("FlateDecode")) {
			if zr, zerr := zlib.NewReader(bytes.NewReader(raw)); zerr == nil {
				// 解压上限 16MB：流本身可能几 KB，解压后膨胀（zip 炸弹的 PDF 变体）。
				limited := io.LimitReader(zr, 16<<20)
				if decoded, derr := io.ReadAll(limited); derr == nil {
					content = decoded
				}
				_ = zr.Close()
			}
		}
		if content == nil {
			content = raw
		}
		out = append(out, content)
		i = p + end + len("endstream")
	}
	return out
}

// pdfExtractTextFromStream 从一个（可能解压过的）内容流里抽文字。
// 括号字符串按出现顺序拼接；Td/TD/T* 处换行；十六进制串跳过。
func pdfExtractTextFromStream(content []byte, maxChars int) string {
	var out strings.Builder
	// 先按字符串+操作符的交错顺序扫：直接对所有括号串求值会把 BT/ET 之外的
	// 字符串（如标注内容）也当正文，但对「抽出文字」这个目标可接受。
	matches := pdfStringRe.FindAllIndex(content, -1)
	if len(matches) == 0 {
		return ""
	}
	lastEnd := 0
	for _, m := range matches {
		// 字符串与下一个显示操作符之间夹的操作符决定怎么连接：
		// 查这一段里有没有定位操作符（Td/TD/T*），有则在前面换行。
		between := content[lastEnd:m[0]]
		if pdfShowOpRe.MatchString(string(between)) {
			// 粗判：只在出现 Td/TD/T* 时换行（Tj/TJ 是行内）。
			if bytes.Contains(between, []byte("Td")) || bytes.Contains(between, []byte("TD")) ||
				bytes.Contains(between, []byte("T*")) {
				out.WriteString("\n")
			}
		}
		out.WriteString(pdfUnescapeString(content[m[0]+1 : m[1]-1]))
		lastEnd = m[1]
		if len([]rune(out.String())) > maxChars {
			break
		}
	}
	return out.String()
}

// pdfUnescapeString 还原 PDF 字符串字面量的转义。
func pdfUnescapeString(s []byte) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(s) {
			break
		}
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case '(', ')', '\\':
			b.WriteByte(s[i])
		default:
			// 八进制 \ddd
			if s[i] >= '0' && s[i] <= '7' {
				val := int(s[i] - '0')
				for j := 0; j < 2 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7'; j++ {
					i++
					val = val*8 + int(s[i]-'0')
				}
				b.WriteByte(byte(val))
			}
		}
	}
	return b.String()
}

// ---- Office（zip 容器）抽取 ----

// zipEntryBytes 读取 zip 容器里的一个条目（有大小上限，防 zip 炸弹）。
func zipEntryBytes(data []byte, name string) ([]byte, error) {
	zr, err := newZipReader(data)
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, oerr := f.Open()
		if oerr != nil {
			return nil, fmt.Errorf("打开 %s 内的 %s 失败：%v", filepath.Base(name), f.Name, oerr)
		}
		defer rc.Close()
		b, rerr := io.ReadAll(io.LimitReader(rc, binaryReadMaxEntry+1))
		if rerr != nil {
			return nil, fmt.Errorf("读取 %s 失败：%v", f.Name, rerr)
		}
		if len(b) > binaryReadMaxEntry {
			return nil, fmt.Errorf("%s 内的 %s 超过 %dMB 上限", filepath.Base(name), f.Name, binaryReadMaxEntry>>20)
		}
		return b, nil
	}
	return nil, fmt.Errorf("%s 不是有效的 Office 文档（缺少 %s）", filepath.Base(name), name)
}

// xmlTextRe 抽 XML 元素文本（docx 的 w:t / pptx 的 a:t）。
var xmlTextRe = regexp.MustCompile(`<(?:w|a):t(?:\s[^>]*)?>(.*?)</(?:w|a):t>`)

// xmlParaSplitRe 段落边界：docx 的 <w:p …> / pptx 的 <a:p>。
var xmlParaSplitRe = regexp.MustCompile(`<(?:w:p[ >]|w:p/>|a:p>)`)

// unescapeXML 还原 XML 实体（文本层够用，不引 encoding/xml 的解码器开销）。
func unescapeXML(s string) string {
	return xhtml.UnescapeString(s)
}

// extractXMLParagraphs 按「段落边界切分 → 元素文本拼接」抽 XML 正文。
func extractXMLParagraphs(xmlData []byte, maxChars int) string {
	var out strings.Builder
	parts := xmlParaSplitRe.Split(string(xmlData), -1)
	for _, p := range parts {
		var line strings.Builder
		for _, m := range xmlTextRe.FindAllStringSubmatch(p, -1) {
			line.WriteString(unescapeXML(m[1]))
		}
		if t := strings.TrimSpace(line.String()); t != "" {
			out.WriteString(t)
			out.WriteString("\n")
			if len([]rune(out.String())) > maxChars {
				break
			}
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

// extractDocxText docx：word/document.xml 的段落文本。
func extractDocxText(data []byte, maxChars int) (string, error) {
	xmlData, err := zipEntryBytes(data, "word/document.xml")
	if err != nil {
		return "", err
	}
	text := extractXMLParagraphs(xmlData, maxChars)
	if strings.TrimSpace(text) == "" {
		return "", errors.New("docx 里没有抽到文本")
	}
	return text, nil
}

// extractPptxText pptx：全部幻灯片的 a:t 文本，按页分组。
func extractPptxText(data []byte, maxChars int) (string, error) {
	zr, err := newZipReader(data)
	if err != nil {
		return "", err
	}
	var slideNames []string
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") {
			slideNames = append(slideNames, f.Name)
		}
	}
	if len(slideNames) == 0 {
		return "", errors.New("pptx 里没有幻灯片")
	}
	// 按文件名里的序号排（slide1, slide2, …），否则 zip 顺序不可靠。
	sortSlideNames(slideNames)
	var out strings.Builder
	for _, name := range slideNames {
		xmlData, gerr := zipEntryBytes(data, name)
		if gerr != nil {
			continue
		}
		text := strings.TrimSpace(extractXMLParagraphs(xmlData, maxChars))
		if text != "" {
			out.WriteString("— " + name[strings.LastIndex(name, "/")+1:] + " —\n")
			out.WriteString(text)
			out.WriteString("\n\n")
		}
		if len([]rune(out.String())) > maxChars {
			break
		}
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", errors.New("pptx 里没有抽到文本")
	}
	return text, nil
}

// slideNumRe 从 slide/sheet 文件名里取末尾数字，供 sortSlideNames 排序。
// pptx 是 ppt/slides/slide1.xml，xlsx 是 xl/worksheets/sheet1.xml，两种前缀都要认。
// 原先只匹配 slide，xlsx 的 sheet 全部取到 0 —— 多工作表顺序实际没排。
var slideNumRe = regexp.MustCompile(`(?:slide|sheet)(\d+)\.xml$`)

// sortSlideNames 按文件名末尾数字排序（pptx 幻灯片 / xlsx 工作表同构）。
func sortSlideNames(names []string) {
	getNum := func(name string) int {
		if m := slideNumRe.FindStringSubmatch(name); m != nil {
			n := 0
			for _, c := range m[1] {
				n = n*10 + int(c-'0')
			}
			return n
		}
		return 0
	}
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && getNum(names[j]) < getNum(names[j-1]); j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
}

// xlsxCellRe 工作表里的一个单元格。
var xlsxCellRe = regexp.MustCompile(`<c\s+([^>]*?)/?>(?:<f>.*?</f>)?(?:<v>(.*?)</v>)?(?:<is><t(?:\s[^>]*)?>(.*?)</t></is>)?</c>`)

// xlsxColRe 单元格引用里的列字母（A1 → A）。
var xlsxColRe = regexp.MustCompile(`^([A-Z]+)`)

// xlsxSharedRe 共享字符串表的一个条目。
var xlsxSharedRe = regexp.MustCompile(`<si>(.*?)</si>`)

// xlsxPlainTextRe <si> 里不带 w/a 前缀的纯 <t> 文本（xmlTextRe 的兜底）。
var xlsxPlainTextRe = regexp.MustCompile(`<t(?:\s[^>]*)?>(.*?)</t>`)

// xlsxRowRe 工作表里的一行。
var xlsxRowRe = regexp.MustCompile(`(?s)<row[^>]*>(.*?)</row>`)

// extractXlsxText xlsx：sharedStrings + 各工作表按行转 TSV。
// 只还原「格子里的值」，不还原公式计算结果（缓存值在 <v> 里，直接取）。
func extractXlsxText(data []byte, maxChars int) (string, error) {
	// 共享字符串表：t="s" 的单元格存的是下标，先取真值。
	var shared []string
	if ssData, err := zipEntryBytes(data, "xl/sharedStrings.xml"); err == nil {
		for _, m := range xlsxSharedRe.FindAllStringSubmatch(string(ssData), -1) {
			var texts []string
			for _, t := range xmlTextRe.FindAllStringSubmatch(m[1], -1) {
				texts = append(texts, t[1])
			}
			// 纯 <si><t>…</t></si> 不带 w/a 前缀，上面的正则抓不到，兜底抓 <t>。
			if len(texts) == 0 {
				for _, t := range xlsxPlainTextRe.FindAllStringSubmatch(m[1], -1) {
					texts = append(texts, t[1])
				}
			}
			shared = append(shared, unescapeXML(strings.Join(texts, "")))
		}
	}

	// 工作表列表（按名字排序保证输出稳定）。
	zr, err := newZipReader(data)
	if err != nil {
		return "", err
	}
	var sheets []string
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "xl/worksheets/sheet") && strings.HasSuffix(f.Name, ".xml") {
			sheets = append(sheets, f.Name)
		}
	}
	if len(sheets) == 0 {
		return "", errors.New("xlsx 里没有工作表")
	}
	sortSlideNames(sheets) // 复用 slide<数字> 的排序逻辑（sheet 同构）

	colIndex := func(ref string) int {
		m := xlsxColRe.FindStringSubmatch(ref)
		if m == nil {
			return 0
		}
		n := 0
		for _, c := range m[1] {
			n = n*26 + int(c-'A') + 1
		}
		return n
	}

	var out strings.Builder
	for _, sheet := range sheets {
		xmlData, gerr := zipEntryBytes(data, sheet)
		if gerr != nil {
			continue
		}
		out.WriteString("— " + sheet[strings.LastIndex(sheet, "/")+1:] + " —\n")
		// 逐 <row> 处理：正则切行再切格，避免一个正则吃整表的重回溯。
		for _, rm := range xlsxRowRe.FindAllStringSubmatch(string(xmlData), -1) {
			cells := xlsxCellRe.FindAllStringSubmatch(rm[1], -1)
			if len(cells) == 0 {
				continue
			}
			// 按 A1 引用定位到列，空格子用 tab 占位（保住表格的列语义）。
			row := make([]string, 0, len(cells))
			lastCol := 0
			for _, cm := range cells {
				col := colIndex(cm[1])
				for pad := lastCol; pad < col-1; pad++ {
					row = append(row, "")
				}
				lastCol = col
				v := ""
				switch {
				case strings.Contains(cm[1], `t="s"`) && cm[2] != "":
					idx := 0
					for _, c := range cm[2] {
						if c >= '0' && c <= '9' {
							idx = idx*10 + int(c-'0')
						}
					}
					if idx >= 0 && idx < len(shared) {
						v = shared[idx]
					}
				case cm[3] != "":
					v = unescapeXML(cm[3]) // inlineStr
				default:
					v = unescapeXML(cm[2])
				}
				row = append(row, strings.ReplaceAll(v, "\n", " "))
			}
			line := strings.TrimRight(strings.Join(row, "\t"), "\t")
			if strings.TrimSpace(line) != "" {
				out.WriteString(line + "\n")
			}
			if len([]rune(out.String())) > maxChars {
				break
			}
		}
		if len([]rune(out.String())) > maxChars {
			break
		}
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", errors.New("xlsx 里没有抽到文本")
	}
	return text, nil
}
