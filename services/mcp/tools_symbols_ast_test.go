package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoASTDefs(t *testing.T) {
	src := []byte(`package demo

// FuncTarget 注释里出现 FuncTarget 不该算定义
type Holder struct{}

// FuncTarget 是该包的函数
func FuncTarget(a int) int { return a }

func (h Holder) FuncTarget() {}

type FuncTarget struct{ X int }

const FuncTarget = 3

var FuncTarget = 4
`)
	defs := goASTDefs(src, "FuncTarget")
	if len(defs) != 5 {
		t.Fatalf("期望 5 处定义（函数/方法/类型/常量/变量），实际 %d: %+v", len(defs), defs)
	}
	want := map[int]string{7: "func", 9: "method", 11: "type", 13: "const", 15: "var"}
	for line, kind := range want {
		if defs[line] != kind {
			t.Errorf("第 %d 行期望 %s，实际 %q（全部 %+v）", line, kind, defs[line], defs)
		}
	}
	// 注释行（第 3、5 行）不能被算成定义。
	if _, ok := defs[3]; ok {
		t.Error("注释行被误判为定义")
	}
	if _, ok := defs[6]; ok {
		t.Error("注释行被误判为定义")
	}
}

func TestGoASTDefsSyntaxErrorFallsBack(t *testing.T) {
	if got := goASTDefs([]byte("package demo\nfunc Broken("), "Broken"); got != nil {
		t.Fatalf("语法错误应返回 nil 让调用方回退正则，实际 %+v", got)
	}
}

func TestSymbolScanGoUsesAST(t *testing.T) {
	dir := t.TempDir()
	src := `package demo

// ASTProbe 在注释里提到 ASTProbe
func ASTProbe() {}

func caller() { ASTProbe() }
`
	if err := os.WriteFile(filepath.Join(dir, "demo.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := symbolScan(dir, "ASTProbe", "both")
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	defs := m["definitions"].([]map[string]any)
	if len(defs) != 1 || defs[0]["symbolType"] != "func" {
		t.Fatalf("期望 1 处 func 定义，实际 %+v", defs)
	}
	// 旧字段名留一版兼容：与 symbolType 同值。
	if defs[0]["kind"] != "func" {
		t.Fatalf("兼容字段 kind 应与 symbolType 同值，实际 %+v", defs[0])
	}
	// 顶层 kind 是查询范围，别和命中项的 symbolType 混。
	if m["kind"] != "both" {
		t.Fatalf("顶层 kind 应回显查询范围 both，实际 %v", m["kind"])
	}
	refs := m["references"].([]map[string]any)
	if len(refs) != 2 {
		// 注释行 + 调用行都含该标识符，按文本出现算引用
		t.Fatalf("期望 2 处引用（注释+调用），实际 %+v", refs)
	}
	for _, r := range refs {
		if !strings.Contains(r["text"].(string), "ASTProbe") {
			t.Errorf("引用行不含符号: %+v", r)
		}
	}
}
