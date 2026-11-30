package mcp

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSymbolScanDefinitionsAndReferences code_symbols 的核心口径：
//
//   - 定义按语言模式识别（Go 的 func/type、TS 的 function/class），定义行不重复计入引用；
//   - 引用按词边界匹配（Symbol 不会命中 Symbolic）；
//   - 非 code_symbols 的扩展名集合外文件跳过。
func TestSymbolScanDefinitionsAndReferences(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package main\n\nfunc readFileText(path string) error { return nil }\n\nvar x = readFileText\n")
	write("b.ts", "export function readFileText(p: string) {}\nconst s = readFileText;\nconst symbolic = 1;\n")
	write("c.md", "readFileText 不该被扫到\n")
	write("d.log", "readFileText\n")

	res, err := symbolScan(dir, "readFileText", "both")
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	defs := out["definitions"].([]map[string]any)
	refs := out["references"].([]map[string]any)

	if len(defs) != 2 {
		t.Fatalf("应有 2 条定义（go func + ts function），got %d: %v", len(defs), defs)
	}
	defByExt := map[string]bool{}
	for _, d := range defs {
		defByExt[filepath.Ext(d["path"].(string))] = true
	}
	if !defByExt[".go"] || !defByExt[".ts"] {
		t.Fatalf("定义应覆盖 go 与 ts: %v", defByExt)
	}
	// 引用：a.go 的 var x 行 + b.ts 的 const s 行；symbolic 不该命中（词边界），
	// 定义行不计入引用，.md/.log 不在扩展名集合里。
	if len(refs) != 2 {
		t.Fatalf("应有 2 条引用，got %d: %v", len(refs), refs)
	}
	for _, r := range refs {
		if filepath.Ext(r["path"].(string)) == ".md" || filepath.Ext(r["path"].(string)) == ".log" {
			t.Fatalf("非源码文件不该出现在引用里: %v", r)
		}
		if got := r["text"].(string); got == "const symbolic = 1;" {
			t.Fatalf("词边界失效，Symbolic 命中了 Symbol: %v", r)
		}
	}
}

// TestSymbolScanKindFilter kind 参数：只要定义时结果里没有引用键，反之亦然。
func TestSymbolScanKindFilter(t *testing.T) {
	dir := t.TempDir()
	body := "func foo() {}\nfoo()\n"
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	onlyDefs, err := symbolScan(dir, "foo", "definitions")
	if err != nil {
		t.Fatal(err)
	}
	m := onlyDefs.(map[string]any)
	if _, ok := m["references"]; ok {
		t.Fatal("kind=definitions 不该返回 references")
	}
	if len(m["definitions"].([]map[string]any)) != 1 {
		t.Fatalf("应有 1 条定义: %v", m["definitions"])
	}

	onlyRefs, err := symbolScan(dir, "foo", "references")
	if err != nil {
		t.Fatal(err)
	}
	m = onlyRefs.(map[string]any)
	if _, ok := m["definitions"]; ok {
		t.Fatal("kind=references 不该返回 definitions")
	}
	// 定义行不计入引用：只剩 foo() 那一行。
	if len(m["references"].([]map[string]any)) != 1 {
		t.Fatalf("引用应只有调用行 1 条: %v", m["references"])
	}
}

// TestSymbolDefPatternsUnknownExt 未知扩展名不判定义（返回 nil），
// 但扫描仍会进行——引用统计覆盖所有源码扩展名集合里的文件。
func TestSymbolDefPatternsUnknownExt(t *testing.T) {
	if p := symbolDefPatterns(".toml", "foo"); p != nil {
		t.Fatalf("未知扩展名应返回 nil，got %v", p)
	}
	if p := symbolDefPatterns(".go", "foo"); len(p) == 0 {
		t.Fatal("go 应有定义模式")
	}
}
