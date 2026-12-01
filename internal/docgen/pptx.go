package docgen

import (
	"context"
	"fmt"
	"os"
	"strings"

	pptx "github.com/F31/go-pptx"
)

// EMU 单位：1 英寸 = 914400。16:9 画布 = 13.333 × 7.5 in。
const (
	emuPerInch = 914400
	slideW     = 13*emuPerInch + 320000 // 13.333 in
	slideH     = 7500000                // 7.5 in
)

// writePPTX 生成演示文稿。优先用 Slides[]；没有则从 Blocks 里的标题/列表推导。
// 版面固定为「标题 + 项目符号」两栏文本框，属于模板化填内容，不追求复杂设计。
func writePPTX(d *Doc, path string) (int64, error) {
	slides := d.Slides
	if len(slides) == 0 {
		slides = slidesFromBlocks(d.Blocks)
	}
	if len(slides) == 0 {
		slides = []Slide{{Title: strings.TrimSpace(d.Title)}}
	}

	p, err := pptx.New()
	if err != nil {
		return 0, fmt.Errorf("创建 pptx 失败: %w", err)
	}
	defer p.Close()

	layouts, err := p.Layouts()
	if err != nil {
		return 0, fmt.Errorf("读取 pptx 版式失败: %w", err)
	}
	if len(layouts) == 0 {
		return 0, fmt.Errorf("pptx 模板没有可用版式")
	}

	// 优先选标题+内容版式，找不到就用第一个（通常是 Title Slide）。
	layout := layouts[0]
	for _, l := range layouts {
		name := strings.ToLower(l.Name())
		if strings.Contains(name, "title and content") || strings.Contains(name, "标题和内容") ||
			strings.Contains(name, "object") {
			layout = l
			break
		}
	}

	for i, s := range slides {
		slide, err := p.AddSlide(layout)
		if err != nil {
			return 0, fmt.Errorf("新增第 %d 页失败: %w", i+1, err)
		}
		title := strings.TrimSpace(s.Title)
		if title == "" && i == 0 {
			title = strings.TrimSpace(d.Title)
		}
		if title != "" {
			shape, err := slide.AddTextBox(pptx.TextBoxSpec{
				X: emuPerInch / 2, Y: emuPerInch / 3,
				Width: slideW - emuPerInch, Height: emuPerInch,
				Name: fmt.Sprintf("Title %d", i+1),
				Text: title,
			})
			if err != nil {
				return 0, fmt.Errorf("第 %d 页写标题失败: %w", i+1, err)
			}
			applyPPTTheme(shape, d.Theme, true)
		}
		if len(s.Bullets) > 0 {
			lines := make([]string, 0, len(s.Bullets))
			for _, b := range s.Bullets {
				lines = append(lines, "• "+b)
			}
			if _, err := slide.AddTextBox(pptx.TextBoxSpec{
				X: emuPerInch / 2, Y: emuPerInch * 3 / 2,
				Width: slideW - emuPerInch, Height: slideH - emuPerInch*2,
				Name: fmt.Sprintf("Bullets %d", i+1),
				Text: strings.Join(lines, "\n"),
			}); err != nil {
				return 0, fmt.Errorf("第 %d 页写正文失败: %w", i+1, err)
			}
		}
	}

	if _, err := p.Save(context.Background(), path); err != nil {
		return 0, fmt.Errorf("保存 pptx 失败: %w", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if st.Size() > MaxOutputBytes {
		return 0, fmt.Errorf("生成的 pptx 超过 %d 字节上限", MaxOutputBytes)
	}
	return st.Size(), nil
}

// applyPPTTheme 给文本框里的每个 run 应用主题色 / 字体。
// 库只在显式 SetFont 时改本地样式，读不到主题就跳过，不臆测。
func applyPPTTheme(shape *pptx.TextShape, theme *Theme, isTitle bool) {
	if theme == nil || (theme.Primary == "" && theme.Font == "") {
		return
	}
	tf, err := shape.TextFrame()
	if err != nil {
		return
	}
	paras, err := tf.Paragraphs()
	if err != nil {
		return
	}
	for _, p := range paras {
		runs, err := p.Runs()
		if err != nil {
			continue
		}
		for _, r := range runs {
			st := pptx.FontStyle{}
			if isTitle && theme.Primary != "" {
				st.Color = pptx.NewOptional(pptx.ColorSpec{RGB: strings.TrimPrefix(theme.Primary, "#")})
			}
			if theme.Font != "" {
				st.Latin = pptx.NewOptional(theme.Font)
				st.EastAsian = pptx.NewOptional(theme.Font)
			}
			_ = r.SetFont(st)
		}
	}
}

// slidesFromBlocks 把 Blocks 折成幻灯片：h1/h2 开新页，其余块塞进当前页的 bullets。
func slidesFromBlocks(blocks []Block) []Slide {
	slides := make([]Slide, 0)
	var cur *Slide
	flush := func() {
		if cur != nil {
			slides = append(slides, *cur)
			cur = nil
		}
	}
	for _, b := range blocks {
		t := strings.ToLower(strings.TrimSpace(b.Type))
		if t == "h1" || t == "h2" || t == "heading" {
			flush()
			cur = &Slide{Title: b.Text}
			continue
		}
		if cur == nil {
			cur = &Slide{}
		}
		switch t {
		case "ul", "ol", "list", "ordered":
			cur.Bullets = append(cur.Bullets, b.Items...)
		case "p", "paragraph", "quote", "code", "":
			cur.Bullets = append(cur.Bullets, b.Text)
		case "table":
			if len(b.Header) > 0 {
				cur.Bullets = append(cur.Bullets, strings.Join(b.Header, " | "))
			}
			for _, row := range b.Rows {
				cur.Bullets = append(cur.Bullets, strings.Join(row, " | "))
			}
		}
	}
	flush()
	return slides
}
