package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSymbolTestFile(t *testing.T, dir, name, src string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// 签名 + 文档注释：模型不用再为了看参数/返回值多调一次 file_read。
func TestSymbolSignatureAndDoc(t *testing.T) {
	dir := t.TempDir()
	writeSymbolTestFile(t, dir, "work.go", `package demo

// DoWork 做一件事
// 第二行说明
func DoWork(n int, s string) (bool, error) { return true, nil }
`)
	res, err := symbolScan(dir, "DoWork", "both")
	if err != nil {
		t.Fatal(err)
	}
	defs := res.(map[string]any)["definitions"].([]map[string]any)
	if len(defs) != 1 {
		t.Fatalf("期望 1 条定义，实际 %+v", defs)
	}
	sig, _ := defs[0]["signature"].(string)
	if !strings.Contains(sig, "DoWork") || !strings.Contains(sig, "n int") ||
		!strings.Contains(sig, "string") || !strings.Contains(sig, "error") {
		t.Fatalf("签名应含参数与返回值，实际 %q", sig)
	}
	if strings.Contains(sig, "return true") {
		t.Fatalf("签名不该带函数体，实际 %q", sig)
	}
	doc, _ := defs[0]["doc"].(string)
	if !strings.Contains(doc, "做一件事") || !strings.Contains(doc, "第二行说明") {
		t.Fatalf("文档注释应完整，实际 %q", doc)
	}
}

// usage 标注与 kind=callers：真正调用的行才能回答「改它影响哪里」。
func TestSymbolUsageAndCallers(t *testing.T) {
	dir := t.TempDir()
	writeSymbolTestFile(t, dir, "probe.go", `package demo

func Probe() {}

// Probe 在注释里也出现
func user() {
	Probe()
	x := Probe
	_ = x
}
`)
	all, err := symbolScan(dir, "Probe", "both")
	if err != nil {
		t.Fatal(err)
	}
	refs := all.(map[string]any)["references"].([]map[string]any)
	byText := map[string]string{}
	for _, r := range refs {
		usage, _ := r["usage"].(string) // 注释行按文本算引用，但没有 AST 用法
		byText[strings.TrimSpace(r["text"].(string))] = usage
	}
	if byText["Probe()"] != "call" {
		t.Fatalf("调用行 usage 应为 call，实际 %v", byText)
	}
	if byText["x := Probe"] != "assign" {
		t.Fatalf("赋值行 usage 应为 assign，实际 %v", byText)
	}

	callers, err := symbolScan(dir, "Probe", "callers")
	if err != nil {
		t.Fatal(err)
	}
	crefs := callers.(map[string]any)["references"].([]map[string]any)
	if len(crefs) != 1 || strings.TrimSpace(crefs[0]["text"].(string)) != "Probe()" {
		t.Fatalf("callers 应只留调用行，实际 %+v", crefs)
	}
	if _, ok := callers.(map[string]any)["definitions"]; ok {
		t.Error("callers 不应返回 definitions")
	}
}

// 批量：一次扫描出多个符号，各自有独立结果；不再有顶层单符号字段。
func TestSymbolScanMulti(t *testing.T) {
	dir := t.TempDir()
	writeSymbolTestFile(t, dir, "multi.go", `package demo

func Alpha() {}
func Beta() {}
func user() { Alpha(); Beta() }
`)
	res, err := symbolScanMulti(dir, []string{"Alpha", "Beta"}, "both", scanOpts{})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	results := m["results"].([]map[string]any)
	if len(results) != 2 {
		t.Fatalf("期望 2 组结果，实际 %+v", results)
	}
	for _, r := range results {
		if r["definitionCount"] != 1 || r["referenceCount"] != 1 {
			t.Fatalf("符号 %v 的定义/引用数不对：%+v", r["symbol"], r)
		}
	}
	if _, ok := m["definitions"]; ok {
		t.Error("多符号模式不该输出顶层 definitions（会和 results 混淆）")
	}
	if m["scannedFiles"].(int) != 1 {
		t.Fatalf("多符号应共享一次遍历，实际扫了 %v 个文件", m["scannedFiles"])
	}
}

// file 精确定位：目录里两个文件都有定义时，只扫指定的那个。
func TestSymbolScanSingleFile(t *testing.T) {
	dir := t.TempDir()
	a := writeSymbolTestFile(t, dir, "a.go", "package demo\nfunc OnlyA() {}\n")
	writeSymbolTestFile(t, dir, "b.go", "package demo\nfunc OnlyA() {}\n")
	res, err := symbolScanMulti(a, []string{"OnlyA"}, "both", scanOpts{singleFile: true})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	if m["scannedFiles"].(int) != 1 || m["definitionCount"] != 1 {
		t.Fatalf("单文件模式应只扫 1 个文件、1 条定义，实际 %+v", m)
	}
}

// outline：不传符号，列出文件全部顶层符号，方法带 receiver。
func TestSymbolOutline(t *testing.T) {
	dir := t.TempDir()
	p := writeSymbolTestFile(t, dir, "shape.go", `package demo

// Thing 是一个类型
type Thing struct{}

// Run 跑起来
func (t Thing) Run(n int) error { return nil }
`)
	res, err := symbolScanMulti(p, nil, "both", scanOpts{singleFile: true, outline: true})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	list := m["outline"].([]map[string]any)
	if m["outlineCount"] != 2 {
		t.Fatalf("期望 2 条大纲（type + method），实际 %+v", list)
	}
	byName := map[string]map[string]any{}
	for _, item := range list {
		byName[item["name"].(string)] = item
	}
	thing := byName["Thing"]
	if thing == nil || thing["symbolType"] != "type" || !strings.Contains(thing["doc"].(string), "是一个类型") {
		t.Fatalf("类型大纲应带类型与文档，实际 %+v", thing)
	}
	run := byName["Run"]
	if run == nil || run["receiver"] != "Thing" || run["symbolType"] != "method" ||
		!strings.Contains(run["signature"].(string), "n int") {
		t.Fatalf("方法大纲应带 receiver 与签名，实际 %+v", run)
	}
}

// 重命名预览：只返回编辑清单，不落盘。
func TestSymbolRenamePreview(t *testing.T) {
	dir := t.TempDir()
	p := writeSymbolTestFile(t, dir, "old.go", "package demo\nfunc Old() {}\nfunc user() { Old() }\n")
	res, err := symbolScanMulti(p, []string{"Old"}, "both", scanOpts{singleFile: true, renameTo: "New"})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	list := m["renamePreview"].([]map[string]any)
	if m["renamePreviewCount"] != 2 || len(list) != 2 {
		t.Fatalf("期望 2 条预览（定义+调用），实际 %+v", m)
	}
	for _, item := range list {
		if item["old"] != "Old" || item["new"] != "New" || item["path"] != p {
			t.Fatalf("预览项不对：%+v", item)
		}
	}
	body, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(body), "func Old()") {
		t.Fatalf("预览不应修改文件，实际内容 %q", string(body))
	}
}
