package docgen

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gomutex/godocx"
	"github.com/ledongthuc/pdf"
	"github.com/xuri/excelize/v2"
)

func TestParseAndValidate(t *testing.T) {
	good := []byte(`{"title":"报告","blocks":[{"type":"h1","text":"标题"},{"type":"p","text":"正文"}],"sheets":[{"name":"表1","header":["A","B"],"rows":[["1","2"]]}],"slides":[{"title":"S1","bullets":["a"]}],"mind":{"title":"根","children":[{"title":"子"}]}}`)
	d, err := Parse(good)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(d.Blocks) != 2 || len(d.Sheets) != 1 || len(d.Slides) != 1 || d.Mind == nil {
		t.Fatalf("解析字段不完整: %+v", d)
	}

	bad := []byte(`{"title":"` + strings.Repeat("字", MaxTitleRunes+1) + `"}`)
	if _, err := Parse(bad); err == nil {
		t.Fatal("超长 title 应报错")
	}
	if _, err := Parse([]byte(`not json`)); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

func TestGenerateAllFormats(t *testing.T) {
	dir := t.TempDir()
	doc := &Doc{
		Title:  "测试报告",
		Author: "QuickDock",
		Blocks: []Block{
			{Type: "h1", Text: "一、概述"},
			{Type: "p", Text: "中文正文内容"},
			{Type: "ul", Items: []string{"项目 A", "项目 B"}},
			{Type: "table", Header: []string{"列1", "列2"}, Rows: [][]string{{"a", "b"}}},
		},
		Sheets: []Sheet{{Name: "数据", Header: []string{"名称", "值"}, Rows: [][]string{{"甲", "1"}}, Freeze: true}},
		Slides: []Slide{{Title: "第一页", Bullets: []string{"要点一", "要点二"}}},
		Mind:   &MindNode{Title: "主题", Children: []*MindNode{{Title: "分支一"}, {Title: "分支二"}}},
	}
	cases := []struct {
		ext   string
		check func(t *testing.T, path string, size int64)
	}{
		{".xlsx", func(t *testing.T, path string, size int64) {
			f, err := excelize.OpenFile(path)
			if err != nil {
				t.Fatalf("打开 xlsx: %v", err)
			}
			defer f.Close()
			if sheets := f.GetSheetList(); len(sheets) != 1 || sheets[0] != "数据" {
				t.Fatalf("工作表名不对: %v", sheets)
			}
			v, err := f.GetCellValue("数据", "A1")
			if err != nil || v != "名称" {
				t.Fatalf("表头不对: %q err=%v", v, err)
			}
		}},
		{".docx", func(t *testing.T, path string, size int64) {
			d, err := godocx.OpenDocument(path)
			if err != nil {
				t.Fatalf("打开 docx: %v", err)
			}
			d.Close()
		}},
		{".pptx", func(t *testing.T, path string, size int64) {
			// pptx 用 zip 结构校验（go-pptx 未提供轻量读 API）。
			r, err := zip.OpenReader(path)
			if err != nil {
				t.Fatalf("打开 pptx: %v", err)
			}
			defer r.Close()
			found := false
			for _, f := range r.File {
				if strings.HasPrefix(f.Name, "ppt/slides/slide") {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("pptx 里没有 slide part")
			}
		}},
		{".pdf", func(t *testing.T, path string, size int64) {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(b, []byte("%PDF-")) {
				t.Fatal("不是 PDF 文件")
			}
			// 回读中文：字体没嵌好时提取出来是空白或乱码，这里能挡住豆腐块 PDF。
			text, err := extractPDFText(path)
			if err != nil {
				t.Fatalf("回读 PDF 失败: %v", err)
			}
			if !strings.Contains(text, "中文正文内容") {
				t.Fatalf("PDF 里提取不到中文（字体可能没嵌好）: %q", text)
			}
		}},
		{".xmind", func(t *testing.T, path string, size int64) {
			r, err := zip.OpenReader(path)
			if err != nil {
				t.Fatalf("打开 xmind: %v", err)
			}
			defer r.Close()
			if len(r.File) != 3 || r.File[0].Name != "manifest.json" {
				t.Fatalf("xmind 条目顺序错误: %v", r.File)
			}
			for _, f := range r.File {
				if f.Name == "content.json" {
					rc, _ := f.Open()
					defer rc.Close()
					var content []map[string]any
					if err := json.NewDecoder(rc).Decode(&content); err != nil {
						t.Fatalf("解析 content.json: %v", err)
					}
					if len(content) != 1 || content[0]["class"] != "sheet" {
						t.Fatalf("content.json 结构错误: %v", content)
					}
					return
				}
			}
			t.Fatal("缺少 content.json")
		}},
	}
	for _, c := range cases {
		t.Run(c.ext, func(t *testing.T) {
			path := filepath.Join(dir, "out"+c.ext)
			size, err := Generate(doc, path)
			if err != nil {
				t.Fatalf("Generate %s: %v", c.ext, err)
			}
			if size <= 0 {
				t.Fatal("生成文件为空")
			}
			c.check(t, path, size)
		})
	}
}

// extractPDFText 拼接所有页的文本片段。gpdf 生成时会写 ToUnicode CMap，
// 字体没嵌好时这里拿不到中文——正好用来守「不生成豆腐块 PDF」这条底线。
func extractPDFText(path string) (string, error) {
	f, r, err := pdf.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var b strings.Builder
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		text, err := p.GetPlainText(nil)
		if err != nil {
			continue
		}
		b.WriteString(text)
	}
	return b.String(), nil
}

func TestXLSXChartsAndTheme(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "charts.xlsx")
	doc := &Doc{
		Title: "图表测试",
		Theme: &Theme{Primary: "#1F4E79", Accent: "#C00000", Font: "微软雅黑"},
		Sheets: []Sheet{{
			Name: "数据", Header: []string{"月份", "销售额", "成本"},
			Rows: [][]string{{"1月", "120", "80"}, {"2月", "150", "90"}, {"3月", "180", "95"}},
		}},
		Charts: []ChartSpec{
			{Type: "column", Title: "月度销售", CategoryCol: 0, ValueCols: []int{1, 2}},
			{Type: "line", Sheet: "数据", ValueCols: []int{1}, Anchor: "H20"},
		},
	}
	if _, err := Generate(doc, path); err != nil {
		t.Fatalf("生成带图表的 xlsx: %v", err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	charts := 0
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "xl/charts/chart") && strings.HasSuffix(f.Name, ".xml") {
			charts++
		}
	}
	if charts != 2 {
		t.Fatalf("期望 2 个图表，实际 %d", charts)
	}
}

func TestThemeColorValidation(t *testing.T) {
	bad := []byte(`{"theme":{"primary":"red"}}`)
	if _, err := Parse(bad); err == nil {
		t.Fatal("非法主题色应报错")
	}
	good := []byte(`{"theme":{"primary":"#1F4E79","accent":"#ffffff","font":"微软雅黑"}}`)
	if _, err := Parse(good); err != nil {
		t.Fatalf("合法主题色被拒: %v", err)
	}
}

func TestXMindEditRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "map.xmind")
	src := &Doc{
		Title: "画布",
		Mind: &MindNode{Title: "中心", Children: []*MindNode{
			{ID: "topic_fixed_1", Title: "分支一", Note: "备注一"},
			{Title: "分支二", Children: []*MindNode{{Title: "孙节点"}}},
		}},
	}
	if _, err := Generate(src, path); err != nil {
		t.Fatalf("生成 xmind: %v", err)
	}

	back, err := Read(path)
	if err != nil {
		t.Fatalf("读取 xmind: %v", err)
	}
	if back.Mind == nil || back.Mind.Title != "中心" || len(back.Mind.Children) != 2 {
		t.Fatalf("回读结构不一致: %+v", back.Mind)
	}
	if back.Mind.Children[0].ID != "topic_fixed_1" || back.Mind.Children[0].Note != "备注一" {
		t.Fatalf("节点 id / 备注丢失: %+v", back.Mind.Children[0])
	}
	if len(back.Mind.Children[1].Children) != 1 || back.Mind.Children[1].Children[0].Title != "孙节点" {
		t.Fatal("深层子节点丢失")
	}

	// 模拟 AI 编辑：改标题 + 加子节点，保留原 id，写回。
	back.Mind.Children[0].Title = "分支一（已改）"
	back.Mind.Children[0].Children = append(back.Mind.Children[0].Children, &MindNode{Title: "新增"})
	edited := filepath.Join(dir, "edited.xmind")
	if _, err := Generate(back, edited); err != nil {
		t.Fatalf("写回 xmind: %v", err)
	}
	final, err := Read(edited)
	if err != nil {
		t.Fatalf("回读写回文件: %v", err)
	}
	if final.Mind.Children[0].ID != "topic_fixed_1" || final.Mind.Children[0].Title != "分支一（已改）" {
		t.Fatalf("编辑未保留 id: %+v", final.Mind.Children[0])
	}
	if len(final.Mind.Children[0].Children) != 1 {
		t.Fatal("新增子节点丢失")
	}
}

func TestReadRejectsOtherFormats(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), "a.docx")); err == nil {
		t.Fatal("doc_read 读 docx 应明确报错")
	}
}

func TestUnsupportedExt(t *testing.T) {
	if _, err := Generate(&Doc{}, "out.txt"); !errorsIs(err, ErrUnsupported) {
		t.Fatalf("期望 ErrUnsupported，得到 %v", err)
	}
}

func errorsIs(err, target error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), target.Error())
}
