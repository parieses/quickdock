package docgen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/gpdf-dev/gpdf/document"
	"github.com/gpdf-dev/gpdf/pdf"
	pdffont "github.com/gpdf-dev/gpdf/pdf/font"
	"github.com/gpdf-dev/gpdf/template"
)

// ErrNoCJKFont 未找到可用中文字体。此时宁可报错，也不生成全是豆腐块的 PDF。
var ErrNoCJKFont = errors.New("未找到可用的中文字体（.ttf/.otf）")

// writePDF 生成 PDF。中文需要 TrueType 字体：优先用 Doc.FontPath，
// 否则按平台探测常见中文字体（系统自带 Noto / 黑体 / 宋体）。
func writePDF(d *Doc, path string) (int64, error) {
	fontPath := strings.TrimSpace(d.FontPath)
	fontName := "QuickDockCJK"
	var fontData []byte
	if fontPath != "" {
		data, err := os.ReadFile(fontPath)
		if err != nil {
			return 0, fmt.Errorf("读取字体 %q 失败: %w", fontPath, err)
		}
		// gpdf 注册字体时解析失败会静默忽略，生成出来全是豆腐块。
		// 这里先自己解析一次，失败就明确报错。
		if _, err := pdffont.ParseTrueType(data); err != nil {
			return 0, fmt.Errorf("字体 %q 不是可用的 TrueType 文件: %w", fontPath, err)
		}
		fontData = data
	} else {
		// 系统候选里可能有可变字体（如 NotoSansSC-VF.ttf）解析不了，
		// 逐个试到能解析为止，不能光看文件存在。
		for _, p := range detectCJKFonts() {
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			if _, err := pdffont.ParseTrueType(data); err != nil {
				continue
			}
			fontData = data
			break
		}
	}
	if len(fontData) == 0 {
		return 0, fmt.Errorf("%w；请在描述里传 font_path 指向 .ttf 文件", ErrNoCJKFont)
	}

	opts := []template.Option{
		template.WithPageSize(document.A4),
		template.WithFont(fontName, fontData),
		template.WithDefaultFont(fontName, 11),
	}
	if d.Title != "" {
		opts = append(opts, template.WithMetadata(document.DocumentMetadata{
			Title: d.Title, Author: d.Author, Subject: d.Subject,
		}))
	}
	doc := template.New(opts...)
	var primaryColor, accentColor pdf.Color
	hasPrimary, hasAccent := false, false
	if d.Theme != nil {
		primaryColor, hasPrimary = hexToPDFColor(d.Theme.Primary)
		accentColor, hasAccent = hexToPDFColor(d.Theme.Accent)
	}

	// 标题单独成段。
	if t := strings.TrimSpace(d.Title); t != "" {
		page := doc.AddPage()
		page.AutoRow(func(r *template.RowBuilder) {
			r.Col(12, func(c *template.ColBuilder) {
				if hasPrimary {
					c.Text(t, template.FontSize(20), template.Bold(), template.TextColor(primaryColor))
				} else {
					c.Text(t, template.FontSize(20), template.Bold())
				}
			})
		})
	}
	if d.Subject != "" || d.Author != "" {
		page := doc.AddPage()
		page.AutoRow(func(r *template.RowBuilder) {
			r.Col(12, func(c *template.ColBuilder) {
				if d.Author != "" {
					c.Text("作者：" + d.Author)
				}
				if d.Subject != "" {
					c.Text("主题：" + d.Subject)
				}
			})
		})
	}

	blocks := d.Blocks
	if len(blocks) == 0 && len(d.Sheets) > 0 {
		blocks = blocksFromSheets(d.Sheets)
	}
	if len(blocks) == 0 {
		blocks = []Block{{Type: "p", Text: ""}}
	}

	page := doc.AddPage()
	ordered := 0
	for _, b := range blocks {
		t := strings.ToLower(strings.TrimSpace(b.Type))
		switch t {
		case "pagebreak":
			page = doc.AddPage()
			ordered = 0
		case "table":
			if len(b.Header) == 0 && len(b.Rows) == 0 {
				continue
			}
			cur := page
			cur.AutoRow(func(r *template.RowBuilder) {
				r.Col(12, func(c *template.ColBuilder) {
					c.Table(b.Header, b.Rows)
				})
			})
			ordered = 0
		case "ul", "list", "ordered":
			for _, it := range b.Items {
				line := "• " + it
				if t == "ordered" {
					ordered++
					line = fmt.Sprintf("%d. %s", ordered, it)
				}
				cur := page
				cur.AutoRow(func(r *template.RowBuilder) {
					r.Col(12, func(c *template.ColBuilder) { c.Text(line) })
				})
			}
			if t != "ordered" {
				ordered = 0
			}
		default:
			size := 11.0
			bold := false
			switch t {
			case "h1":
				size, bold = 18, true
			case "h2":
				size, bold = 15, true
			case "h3", "heading":
				size, bold = 13, true
			case "quote":
				size = 10
			case "code":
				size = 9
			}
			text := b.Text
			if t == "quote" {
				text = "「" + text + "」"
			}
			cur := page
			cur.AutoRow(func(r *template.RowBuilder) {
				r.Col(12, func(c *template.ColBuilder) {
					opts := []template.TextOption{template.FontSize(size)}
					if bold {
						opts = append(opts, template.Bold())
						if hasAccent {
							opts = append(opts, template.TextColor(accentColor))
						} else if hasPrimary {
							opts = append(opts, template.TextColor(primaryColor))
						}
					}
					c.Text(text, opts...)
				})
			})
			ordered = 0
		}
	}

	data, err := doc.Generate()
	if err != nil {
		return 0, fmt.Errorf("生成 PDF 失败: %w", err)
	}
	if int64(len(data)) > MaxOutputBytes {
		return 0, fmt.Errorf("生成的 PDF 超过 %d 字节上限", MaxOutputBytes)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return 0, err
	}
	return int64(len(data)), nil
}

func hexToPDFColor(s string) (pdf.Color, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if s == "" {
		return pdf.Color{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return pdf.Color{}, false
	}
	return pdf.RGBHex(uint32(v)), true
}

// detectCJKFonts 按平台返回常见中文字体候选路径（存在性检查后按优先级排列）。
func detectCJKFonts() []string {
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		win := os.Getenv("WINDIR")
		if win == "" {
			win = `C:\Windows`
		}
		for _, n := range []string{
			"simhei.ttf", "simsun.ttf", "simfang.ttf", "simkai.ttf",
			"NotoSansCJKsc-Regular.otf", "NotoSansSC-VF.ttf",
		} {
			candidates = append(candidates, filepath.Join(win, "Fonts", n))
		}
	case "darwin":
		candidates = []string{
			"/System/Library/Fonts/PingFang.ttc",
			"/Library/Fonts/Arial Unicode.ttf",
			"/System/Library/Fonts/Supplemental/Songti.ttc",
		}
	default:
		candidates = []string{
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
		}
	}
	out := make([]string, 0, len(candidates))
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			out = append(out, p)
		}
	}
	return out
}

func blocksFromSheets(sheets []Sheet) []Block {
	out := make([]Block, 0, len(sheets))
	for _, s := range sheets {
		out = append(out, Block{Type: "h2", Text: s.Name})
		out = append(out, Block{Type: "table", Header: s.Header, Rows: s.Rows})
	}
	return out
}
