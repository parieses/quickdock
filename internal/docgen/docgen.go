// Package docgen 把一份统一的文档描述（JSON）渲染成 Office / PDF / 脑图文件。
//
// 为什么统一描述：AI 工具侧只暴露 doc_write 一个入口，格式由输出文件后缀决定。
// 模型学一套 DSL 就能生成 xlsx/docx/pptx/pdf/xmind，不必记五套参数。各格式的
// 特有部分（工作表名、幻灯片、表格）通过 DSL 字段表达，用不到的字段忽略。
//
// 叶子包：只依赖第三方生成库与标准库，不 import internal 下其它包、不依赖
// services/logger（R10）。调用方负责路径校验（fsguard）与落盘。
package docgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// 输出格式上限，防止模型生成超大文档把内存打爆。
const (
	MaxNodes       = 500      // 块 / 幻灯片 / 工作表 / 脑图节点总数上限
	MaxTextRunes   = 40000    // 单段文本字数上限
	MaxCellRunes   = 2000     // 单格字数上限
	MaxTitleRunes  = 200      // 标题字数上限
	MaxOutputBytes = 32 << 20 // 单文件输出上限 32MiB
)

// ErrUnsupported 输出后缀不在支持列表里。
var ErrUnsupported = errors.New("不支持的输出格式")

// Doc 统一文档描述。所有字段都可选，空描述也能生成一份合法空文件。
type Doc struct {
	Title   string `json:"title,omitempty"`
	Subject string `json:"subject,omitempty"`
	Author  string `json:"author,omitempty"`

	// FontPath PDF 专用：中文字体 .ttf/.otf 路径。留空时自动探测系统字体。
	FontPath string `json:"font_path,omitempty"`

	// Blocks 用于 docx / pdf：按顺序渲染的块。
	Blocks []Block `json:"blocks,omitempty"`

	// Sheets 用于 xlsx。
	Sheets []Sheet `json:"sheets,omitempty"`

	// Slides 用于 pptx。
	Slides []Slide `json:"slides,omitempty"`

	// Mind 用于 xmind：根节点 + 子节点树。
	Mind *MindNode `json:"mind,omitempty"`

	// Theme 主题配色，对 xlsx/docx/pptx/pdf 生效（xmind 用 XMind 自身主题）。
	Theme *Theme `json:"theme,omitempty"`

	// Charts xlsx 图表，引用 Sheets 里的数据（按列索引）。
	Charts []ChartSpec `json:"charts,omitempty"`
}

// Theme 统一主题。颜色必须是 #RRGGBB，留空的字段用各格式默认值。
type Theme struct {
	Primary string `json:"primary,omitempty"` // 主色：标题、表头
	Accent  string `json:"accent,omitempty"`  // 强调色：正文小标题
	Font    string `json:"font,omitempty"`    // 字体名，如「微软雅黑」
}

// ChartSpec xlsx 图表。列号 0-based，行号 1-based（第 1 行是表头）。
type ChartSpec struct {
	Type        string `json:"type"` // column / bar / line / pie
	Title       string `json:"title,omitempty"`
	Sheet       string `json:"sheet,omitempty"`        // 数据所在工作表，默认第一张
	Anchor      string `json:"anchor,omitempty"`       // 图表左上角单元格，默认 H2
	CategoryCol int    `json:"category_col,omitempty"` // 分类列（通常是第一列）
	ValueCols   []int  `json:"value_cols,omitempty"`   // 数据列，可多列
	RowStart    int    `json:"row_start,omitempty"`    // 数据起始行，默认 2
	RowEnd      int    `json:"row_end,omitempty"`      // 数据结束行，默认最后一行
}

// Block 文档块。type 取值：h1/h2/h3、p、ul、ol、table、quote、code、pagebreak。
type Block struct {
	Type  string   `json:"type"`
	Text  string   `json:"text,omitempty"`
	Items []string `json:"items,omitempty"`
	// Header + Rows 供 table 使用。
	Header []string   `json:"header,omitempty"`
	Rows   [][]string `json:"rows,omitempty"`
}

// Sheet 工作表。Header 省略时首行数据不额外加表头。
type Sheet struct {
	Name   string     `json:"name,omitempty"`
	Header []string   `json:"header,omitempty"`
	Rows   [][]string `json:"rows,omitempty"`
	Widths []int      `json:"widths,omitempty"` // 列宽（字符数，0 = 自动）
	Freeze bool       `json:"freeze,omitempty"` // 冻结首行
}

// Slide 幻灯片。Title 单独占一行文本框，Bullets 逐行铺在下方。
type Slide struct {
	Title   string   `json:"title,omitempty"`
	Bullets []string `json:"bullets,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// MindNode 脑图节点。Children 为 attached 子节点。
// ID 只在编辑既有脑图时有意义：doc_read 会带回原始节点 id，
// 写回时原样保留；留空则由生成器新分配。
type MindNode struct {
	ID       string      `json:"id,omitempty"`
	Title    string      `json:"title"`
	Children []*MindNode `json:"children,omitempty"`
	Note     string      `json:"note,omitempty"`
}

// SupportedExt 返回支持的后缀（含点，小写）。
func SupportedExt() []string {
	return []string{".xlsx", ".docx", ".pptx", ".pdf", ".xmind"}
}

// IsSupported 判断后缀是否可生成。
func IsSupported(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, e := range SupportedExt() {
		if ext == e {
			return true
		}
	}
	return false
}

// Parse 解析并校验文档描述。超过上限直接报错，不静默截断。
func Parse(data []byte) (*Doc, error) {
	if len(data) == 0 {
		return nil, errors.New("文档描述为空")
	}
	var d Doc
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("文档描述不是合法 JSON: %w", err)
	}
	if err := d.validate(); err != nil {
		return nil, err
	}
	return &d, nil
}

func (d *Doc) validate() error {
	if r := []rune(d.Title); len(r) > MaxTitleRunes {
		return fmt.Errorf("title 超过 %d 字", MaxTitleRunes)
	}
	if r := []rune(d.Subject); len(r) > MaxTitleRunes {
		return fmt.Errorf("subject 超过 %d 字", MaxTitleRunes)
	}
	if r := []rune(d.Author); len(r) > MaxTitleRunes {
		return fmt.Errorf("author 超过 %d 字", MaxTitleRunes)
	}

	if d.Theme != nil {
		for name, c := range map[string]string{"theme.primary": d.Theme.Primary, "theme.accent": d.Theme.Accent} {
			if c != "" && !validHexColor(c) {
				return fmt.Errorf("%s 必须是 #RRGGBB 格式，收到 %q", name, c)
			}
		}
		if r := []rune(d.Theme.Font); len(r) > MaxTitleRunes {
			return fmt.Errorf("theme.font 超过 %d 字", MaxTitleRunes)
		}
	}
	if len(d.Charts) > MaxNodes {
		return fmt.Errorf("图表数量 %d 超过上限 %d", len(d.Charts), MaxNodes)
	}

	nodes := len(d.Blocks) + len(d.Sheets) + len(d.Slides)
	if d.Mind != nil {
		nodes += mindNodeCount(d.Mind)
	}
	if nodes > MaxNodes {
		return fmt.Errorf("节点总数 %d 超过上限 %d", nodes, MaxNodes)
	}

	for i, b := range d.Blocks {
		if err := validateText(fmt.Sprintf("blocks[%d].text", i), b.Text, MaxTextRunes); err != nil {
			return err
		}
		for j, it := range b.Items {
			if err := validateText(fmt.Sprintf("blocks[%d].items[%d]", i, j), it, MaxCellRunes); err != nil {
				return err
			}
		}
		for j, h := range b.Header {
			if err := validateText(fmt.Sprintf("blocks[%d].header[%d]", i, j), h, MaxCellRunes); err != nil {
				return err
			}
		}
		for j, row := range b.Rows {
			for k, cell := range row {
				if err := validateText(fmt.Sprintf("blocks[%d].rows[%d][%d]", i, j, k), cell, MaxCellRunes); err != nil {
					return err
				}
			}
		}
	}
	for i, s := range d.Sheets {
		for j, h := range s.Header {
			if err := validateText(fmt.Sprintf("sheets[%d].header[%d]", i, j), h, MaxCellRunes); err != nil {
				return err
			}
		}
		for j, row := range s.Rows {
			for k, cell := range row {
				if err := validateText(fmt.Sprintf("sheets[%d].rows[%d][%d]", i, j, k), cell, MaxCellRunes); err != nil {
					return err
				}
			}
		}
	}
	for i, s := range d.Slides {
		if err := validateText(fmt.Sprintf("slides[%d].title", i), s.Title, MaxTitleRunes); err != nil {
			return err
		}
		for j, b := range s.Bullets {
			if err := validateText(fmt.Sprintf("slides[%d].bullets[%d]", i, j), b, MaxTextRunes); err != nil {
				return err
			}
		}
	}
	if d.Mind != nil {
		if err := validateMind(d.Mind, "mind"); err != nil {
			return err
		}
	}
	return nil
}

func validHexColor(c string) bool {
	if len(c) != 7 || c[0] != '#' {
		return false
	}
	for _, ch := range c[1:] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func validateText(field, text string, limit int) error {
	if r := []rune(text); len(r) > limit {
		return fmt.Errorf("%s 超过 %d 字", field, limit)
	}
	return nil
}

func validateMind(n *MindNode, path string) error {
	if err := validateText(path+".title", n.Title, MaxTitleRunes); err != nil {
		return err
	}
	if err := validateText(path+".note", n.Note, MaxTextRunes); err != nil {
		return err
	}
	for i, c := range n.Children {
		if c == nil {
			return fmt.Errorf("%s.children[%d] 不能为 null", path, i)
		}
		if err := validateMind(c, fmt.Sprintf("%s.children[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}

func mindNodeCount(n *MindNode) int {
	c := 1
	for _, ch := range n.Children {
		if ch != nil {
			c += mindNodeCount(ch)
		}
	}
	return c
}

// Generate 按 path 后缀选渲染器，输出到 out（调用方已确保 out 父目录存在）。
// 返回实际写入字节数。
func Generate(d *Doc, path string) (int64, error) {
	if !IsSupported(path) {
		return 0, fmt.Errorf("%w: %s（支持 %s）", ErrUnsupported, filepath.Ext(path), strings.Join(SupportedExt(), "/"))
	}
	if d == nil {
		return 0, errors.New("文档描述为空")
	}

	switch strings.ToLower(filepath.Ext(path)) {
	case ".xlsx":
		return writeXLSX(d, path)
	case ".docx":
		return writeDOCX(d, path)
	case ".pptx":
		return writePPTX(d, path)
	case ".pdf":
		return writePDF(d, path)
	case ".xmind":
		return writeXMind(d, path)
	}
	return 0, fmt.Errorf("%w: %s", ErrUnsupported, filepath.Ext(path))
}
