package docgen

import (
	"fmt"
	"os"
	"strings"

	"github.com/gomutex/godocx"
	gdocx "github.com/gomutex/godocx/docx"
)

// writeDOCX 用统一块描述生成 Word 文档。块类型映射：
//
//	h1/h2/h3 → AddHeading(level 1/2/3)   p → AddParagraph
//	ul/ol    → 段落 + "• " / 序号前缀（不引入 Numbering 依赖）
//	table    → AddTable（首行作表头样式）
//	quote    → 缩进段落 + 引号前缀
//	code     → 等宽段落（逐行）
//	pagebreak → 空段落（godocx 的 page break API 不稳定，用空段间隔）
func writeDOCX(d *Doc, path string) (int64, error) {
	doc, err := godocx.NewDocument()
	if err != nil {
		return 0, fmt.Errorf("创建 docx 失败: %w", err)
	}
	if t := strings.TrimSpace(d.Title); t != "" {
		if _, err := doc.AddHeading(t, 0); err != nil {
			return 0, fmt.Errorf("写入标题失败: %w", err)
		}
	}
	if d.Subject != "" || d.Author != "" {
		parts := make([]string, 0, 2)
		if d.Author != "" {
			parts = append(parts, "作者："+d.Author)
		}
		if d.Subject != "" {
			parts = append(parts, "主题："+d.Subject)
		}
		doc.AddParagraph(strings.Join(parts, "　"))
	}

	ordered := 0
	for _, b := range d.Blocks {
		if err := appendDocxBlock(doc, b, &ordered, d.Theme); err != nil {
			return 0, err
		}
	}

	if err := doc.SaveTo(path); err != nil {
		return 0, fmt.Errorf("保存 docx 失败: %w", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if st.Size() > MaxOutputBytes {
		return 0, fmt.Errorf("生成的 docx 超过 %d 字节上限", MaxOutputBytes)
	}
	return st.Size(), nil
}

func appendDocxBlock(doc *gdocx.RootDoc, b Block, ordered *int, theme *Theme) error {
	switch strings.ToLower(strings.TrimSpace(b.Type)) {
	case "h1", "h2", "h3", "heading":
		lvl := uint(1)
		switch b.Type {
		case "h1":
			lvl = 1
		case "h3":
			lvl = 3
		}
		if _, err := doc.AddHeading(b.Text, lvl); err != nil {
			return fmt.Errorf("写入标题失败: %w", err)
		}
		*ordered = 0
	case "p", "paragraph", "":
		doc.AddParagraph(b.Text)
		*ordered = 0
	case "ul", "list":
		for _, it := range b.Items {
			doc.AddParagraph("• " + it)
		}
		*ordered = 0
	case "ol", "ordered":
		*ordered++
		for _, it := range b.Items {
			doc.AddParagraph(fmt.Sprintf("%d. %s", *ordered, it))
			*ordered++
		}
		*ordered-- // 下一组 ol 从这里续
	case "table":
		if len(b.Header) == 0 && len(b.Rows) == 0 {
			return nil
		}
		cols := len(b.Header)
		for _, row := range b.Rows {
			if len(row) > cols {
				cols = len(row)
			}
		}
		if cols == 0 {
			return nil
		}
		rows := len(b.Rows)
		if len(b.Header) > 0 {
			rows++
		}
		tbl := doc.AddTable()
		tbl.Style("Table Grid")
		if len(b.Header) > 0 {
			row := tbl.AddRow()
			for _, h := range b.Header {
				run := row.AddCell().AddParagraph("").AddText(h)
				run.Bold(true)
				if theme != nil && theme.Primary != "" {
					run.Color(strings.TrimPrefix(theme.Primary, "#"))
				}
			}
		}
		for _, data := range b.Rows {
			row := tbl.AddRow()
			for _, cell := range data {
				row.AddCell().AddParagraph(cell)
			}
			// 补齐短行，避免表格列数不齐
			for i := len(data); i < cols; i++ {
				row.AddCell().AddParagraph("")
			}
		}
		_ = rows
		*ordered = 0
	case "quote":
		doc.AddParagraph("「" + b.Text + "」")
		*ordered = 0
	case "code":
		for _, line := range strings.Split(b.Text, "\n") {
			doc.AddParagraph(line)
		}
		*ordered = 0
	case "pagebreak":
		doc.AddParagraph("")
		*ordered = 0
	default:
		// 未知块按普通段落处理，不丢内容。
		doc.AddParagraph(b.Text)
		*ordered = 0
	}
	return nil
}
