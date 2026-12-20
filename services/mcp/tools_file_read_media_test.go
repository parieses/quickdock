package mcp

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"os"
	"path/filepath"
	"testing"
)

// 内存构造一个最小 docx（word/document.xml 两个段落）。
func makeTestDocx(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte(`<?xml version="1.0"?><w:document xmlns:w="x"><w:body>` +
		`<w:p><w:r><w:t>第一段内容</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>第二段 &amp; 转义</w:t></w:r></w:p>` +
		`</w:body></w:document>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 内存构造一个最小 xlsx（sharedStrings + 一个工作表两行）。
func makeTestXlsx(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	ss, _ := zw.Create("xl/sharedStrings.xml")
	ss.Write([]byte(`<sst><si><t>名称</t></si><si><t>值</t></si></sst>`))
	sh, _ := zw.Create("xl/worksheets/sheet1.xml")
	sh.Write([]byte(`<worksheet><sheetData>` +
		`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>` +
		`<row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2"><v>42</v></c></row>` +
		`</sheetData></worksheet>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 内存构造一个最小 PDF：FlateDecode 内容流里两行文字。
func makeTestPDF(t *testing.T) []byte {
	t.Helper()
	content := []byte("BT /F1 12 Tf 72 720 Td (QuickDock PDF test) Tj 0 -20 Td (second line) Tj ET")
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	out.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	out.WriteString("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	out.WriteString("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>\nendobj\n")
	out.WriteString("4 0 obj\n<< /Length " + itoa(compressed.Len()) + " /Filter /FlateDecode >>\nstream\n")
	out.Write(compressed.Bytes())
	out.WriteString("\nendstream\nendobj\n")
	out.WriteString("trailer\n<< /Root 1 0 R /Size 5 >>\n%%EOF")
	return out.Bytes()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadStructuredFileDocx(t *testing.T) {
	path := writeFile(t, "测试.docx", makeTestDocx(t))
	info, _ := os.Stat(path)
	res, handled, err := readStructuredFile(path, info.Size())
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	m := res.(map[string]any)
	text := m["content"].(string)
	if !bytes.Contains([]byte(text), []byte("第一段内容")) || !bytes.Contains([]byte(text), []byte("第二段 & 转义")) {
		t.Fatalf("docx 文本抽取错误: %q", text)
	}
}

func TestReadStructuredFileXlsx(t *testing.T) {
	path := writeFile(t, "表.xlsx", makeTestXlsx(t))
	info, _ := os.Stat(path)
	res, handled, err := readStructuredFile(path, info.Size())
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	m := res.(map[string]any)
	text := m["content"].(string)
	// 共享字符串还原 + 数值 + 列对齐（B2 的 42 在 A2 的「值」后面）。
	if !bytes.Contains([]byte(text), []byte("名称\t值")) {
		t.Fatalf("表头错误: %q", text)
	}
	if !bytes.Contains([]byte(text), []byte("值\t42")) {
		t.Fatalf("数据行错误: %q", text)
	}
}

func TestReadStructuredFilePDF(t *testing.T) {
	path := writeFile(t, "文档.pdf", makeTestPDF(t))
	info, _ := os.Stat(path)
	res, handled, err := readStructuredFile(path, info.Size())
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	m := res.(map[string]any)
	if m["pages"] != 1 {
		t.Fatalf("页数应为 1: %v", m["pages"])
	}
	text := m["content"].(string)
	if !bytes.Contains([]byte(text), []byte("QuickDock PDF test")) ||
		!bytes.Contains([]byte(text), []byte("second line")) {
		t.Fatalf("PDF 文本抽取错误: %q", text)
	}
}

func TestReadStructuredFileImage(t *testing.T) {
	// 1x1 PNG（最小合法文件头 + 数据）。
	png := []byte{
		0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', // signature
		0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1F, 0x15, 0xC4, 0x89,
		0, 0, 0, 10, 'I', 'D', 'A', 'T', 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4,
		0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xAE, 0x42, 0x60, 0x82,
	}
	path := writeFile(t, "shot.png", png)
	info, _ := os.Stat(path)
	res, handled, err := readStructuredFile(path, info.Size())
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	m := res.(map[string]any)
	if m["type"] != "image" || m["format"] != "png" {
		t.Fatalf("类型/格式错误: %v/%v", m["type"], m["format"])
	}
	ref, _ := m["_image_ref"].(string)
	if ref != "abs:"+path {
		t.Fatalf("image_ref 应为 abs: 前缀的绝对路径: %q", ref)
	}
}

func TestSortSlideNames(t *testing.T) {
	// pptx 幻灯片与 xlsx 工作表共用排序：两种前缀都要认，
	// 否则 sheet1..sheet10 会全部取到 0，顺序随 zip 条目顺序漂移。
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "pptx slides",
			in: []string{
				"ppt/slides/slide10.xml", "ppt/slides/slide2.xml", "ppt/slides/slide1.xml",
			},
			want: []string{
				"ppt/slides/slide1.xml", "ppt/slides/slide2.xml", "ppt/slides/slide10.xml",
			},
		},
		{
			name: "xlsx sheets",
			in: []string{
				"xl/worksheets/sheet10.xml", "xl/worksheets/sheet2.xml", "xl/worksheets/sheet1.xml",
			},
			want: []string{
				"xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml", "xl/worksheets/sheet10.xml",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sortSlideNames(tc.in)
			for i := range tc.want {
				if tc.in[i] != tc.want[i] {
					t.Fatalf("第 %d 项 = %q，期望 %q；完整结果 %v", i, tc.in[i], tc.want[i], tc.in)
				}
			}
		})
	}
}

func TestReadStructuredFileNotHandled(t *testing.T) {
	path := writeFile(t, "code.go", []byte("package main\n"))
	info, _ := os.Stat(path)
	if _, handled, _ := readStructuredFile(path, info.Size()); handled {
		t.Fatal("普通文本文件不应被多模态分支接管")
	}
}

func TestReadStructuredFileFakeImage(t *testing.T) {
	// 改名的 .exe：扩展名 .png 但内容不是图片 → 必须拒绝。
	path := writeFile(t, "fake.png", []byte("MZ\x90\x00\x03binary"))
	info, _ := os.Stat(path)
	if _, handled, err := readStructuredFile(path, info.Size()); !handled || err == nil {
		t.Fatalf("伪图片应拒绝: handled=%v err=%v", handled, err)
	}
}
