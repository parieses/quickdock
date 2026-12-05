package kb

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

// markdown / txt 纯文本路径：标题要保留，全角 ASCII 要折叠。
func TestParseMarkdownAndPlain(t *testing.T) {
	md := writeTempFile(t, "note.md", "# 安装\n\n项目立项说明\n\n## 排障\n\n端口占用\n")
	doc, err := ParseFile(md)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title == "" || len(doc.Blocks) < 2 {
		t.Fatalf("解析结果异常: %+v", doc)
	}
	if !strings.Contains(doc.Blocks[0].Heading, "安装") {
		t.Fatalf("标题未保留: %+v", doc.Blocks[0])
	}
	txt := writeTempFile(t, "fullwidth.txt", "６０分　项目立项")
	doc, err = ParseFile(txt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Blocks[0].Text, "60分") {
		t.Fatalf("全角未折叠: %q", doc.Blocks[0].Text)
	}
}

func TestParseDocxMinimal(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.docx")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	// 最小 OOXML：一段正文 + 一个域代码（不应进索引）。
	body := `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:body><w:p><w:r><w:t>项目立项</w:t></w:r></w:p>` +
		`<w:p><w:r><w:instrText>PAGE \* MERGEFORMAT</w:instrText></w:r></w:p></w:body></w:document>`
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	doc, err := ParseFile(p)
	if err != nil {
		t.Fatal(err)
	}
	text := doc.Blocks[0].Text
	if !strings.Contains(text, "项目立项") || strings.Contains(text, "MERGEFORMAT") {
		t.Fatalf("docx 正文抽取异常: %q", text)
	}
}

func TestParseXlsxMinimal(t *testing.T) {
	f := excelize.NewFile()
	f.SetSheetName("Sheet1", "数据")
	if err := f.SetCellValue("数据", "A1", "名称"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("数据", "B1", "端口"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("数据", "A2", "api"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("数据", "B2", 8080); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "a.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	f.Close()

	doc, err := ParseFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Blocks) == 0 || !strings.Contains(doc.Blocks[0].Text, "名称") {
		t.Fatalf("xlsx 表头丢失: %+v", doc.Blocks)
	}
}

func TestParseRejectsUnsupportedAndDir(t *testing.T) {
	p := writeTempFile(t, "a.doc", "old binary")
	if _, err := ParseFile(p); err == nil {
		t.Fatal("老 .doc 应报不支持")
	}
	if _, err := ParseFile(filepath.Dir(p)); err == nil {
		t.Fatal("目录不应被当作文档")
	}
}

func TestSplitHeadingBoundaryAndOverlap(t *testing.T) {
	if got := Split(nil); got != nil {
		t.Fatalf("空文档应返回 nil，得到 %+v", got)
	}
	if got := Split(&Document{}); got != nil {
		t.Fatalf("无 Block 应返回 nil，得到 %+v", got)
	}

	doc := &Document{Blocks: []Block{
		{Heading: "安装", Text: strings.Repeat("安", ChunkSize+50)},
		{Heading: "排障", Text: "端口占用"},
	}}
	chunks := Split(doc)
	if len(chunks) < 3 {
		t.Fatalf("超长块 + 标题切换应至少 3 块，实际 %d", len(chunks))
	}
	if chunks[0].Heading != "安装" || chunks[len(chunks)-1].Heading != "排障" {
		t.Fatalf("标题归属错误: %+v", chunks)
	}
	if chunks[1].Ordinal != 2 {
		t.Fatalf("Ordinal 应从 1 递增，得到 %d", chunks[1].Ordinal)
	}
	// 章节边界不重叠：排障那一块不应带回上一节的正文。
	if strings.Contains(chunks[len(chunks)-1].Text, "安") {
		t.Fatalf("跨章节不应重叠: %q", chunks[len(chunks)-1].Text)
	}
}

func TestSplitShortBlocksStaySeparate(t *testing.T) {
	doc := &Document{Blocks: []Block{
		{Heading: "一", Text: strings.Repeat("甲", 20)},
		{Heading: "二", Text: strings.Repeat("乙", 20)},
	}}
	chunks := Split(doc)
	if len(chunks) != 2 {
		t.Fatalf("标题不同必须切块，得到 %d 块", len(chunks))
	}
	for _, c := range chunks {
		if len([]rune(c.Text)) > ChunkSize {
			t.Fatalf("块超长: %d", len([]rune(c.Text)))
		}
	}
}
