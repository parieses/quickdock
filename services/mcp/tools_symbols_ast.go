package mcp

// Go 源码用真 AST 判定「定义」「用法」「大纲」，替代原来的正则模式。
//
// 为什么只对 Go 做：go/parser 是标准库、零依赖、离线可用，而 JS/TS 要接真
// parser 得引第三方或起 node 子进程，与本项目「零依赖、全语言可用」的定位
// 冲突。其它语言继续用正则（见 tools_symbols.go），解析失败的 Go 文件也
// 回退到正则——不让一份语法不完整的文件拖垮整个扫描。
//
// 这里刻意一次解析同时产出三样东西：批量查符号时每个文件只读一遍，
// 不能因为多了签名/用法就多解析几遍。

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"strings"
)

const (
	symbolSigMaxRune = 400 // 签名/声明文本上限
	symbolDocMaxRune = 400 // 文档注释上限
)

// astDef 一条 AST 定义：类型 + 完整签名 + 文档注释。
type astDef struct {
	kind      string // func/method/type/const/var
	signature string // 不含函数体的声明文本
	doc       string // 紧邻的文档注释（或行尾注释）
}

// astOutline 大纲里的一条顶层符号。receiver 非空表示它是方法。
type astOutline struct {
	name      string
	kind      string
	line      int
	receiver  string
	signature string
	doc       string
}

// astInfo 一次文件解析的完整结果。defs/usage 都是「符号名 → 行号 → 值」。
type astInfo struct {
	defs    map[string]map[int]astDef
	usage   map[string]map[int]string
	outline []astOutline
}

// parseGoAST 解析一个 Go 文件，按需要提取定义、用法与大纲。
// ok=false 表示语法不完整，调用方回退正则。
func parseGoAST(data []byte, syms []string, wantOutline bool) (*astInfo, bool) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", data, parser.ParseComments)
	if err != nil {
		return nil, false
	}
	wanted := make(map[string]bool, len(syms))
	for _, s := range syms {
		if s != "" {
			wanted[s] = true
		}
	}
	info := &astInfo{
		defs:  make(map[string]map[int]astDef, len(wanted)),
		usage: make(map[string]map[int]string, len(wanted)),
	}
	recordDef := func(name string, pos token.Pos, d astDef) {
		if !wanted[name] || !pos.IsValid() {
			return
		}
		line := fset.Position(pos).Line
		if info.defs[name] == nil {
			info.defs[name] = map[int]astDef{}
		}
		info.defs[name][line] = d
	}
	addOutline := func(o astOutline) {
		if wantOutline {
			info.outline = append(info.outline, o)
		}
	}

	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			kind, receiver := "func", ""
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
				receiver = nodeText(fset, d.Recv.List[0].Type)
			}
			name := ""
			if d.Name != nil {
				name = d.Name.Name
			}
			sig, doc := funcSig(fset, d), docText(d.Doc)
			line := fset.Position(d.Name.Pos()).Line
			recordDef(name, d.Name.Pos(), astDef{kind: kind, signature: sig, doc: doc})
			addOutline(astOutline{name: name, kind: kind, line: line,
				receiver: receiver, signature: sig, doc: doc})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					name := ""
					if s.Name != nil {
						name = s.Name.Name
					}
					sig := "type " + nodeText(fset, s)
					doc := docText(d.Doc, s.Doc, s.Comment)
					line := fset.Position(s.Name.Pos()).Line
					recordDef(name, s.Name.Pos(), astDef{kind: "type", signature: sig, doc: doc})
					addOutline(astOutline{name: name, kind: "type", line: line,
						signature: sig, doc: doc})
				case *ast.ValueSpec:
					kind := "var"
					if d.Tok == token.CONST {
						kind = "const"
					}
					decl := nodeText(fset, s)
					doc := docText(d.Doc, s.Doc, s.Comment)
					for _, id := range s.Names {
						sig := kind + " " + decl
						line := fset.Position(id.Pos()).Line
						recordDef(id.Name, id.Pos(), astDef{kind: kind, signature: sig, doc: doc})
						addOutline(astOutline{name: id.Name, kind: kind, line: line,
							signature: sig, doc: doc})
					}
				}
			}
		}
	}

	// 用法：调用 > 赋值 > 类型 > 普通出现。同一行出现多种时取最高优先级。
	setUsage := func(expr ast.Expr, u string) {
		id, ok := identOf(expr)
		if !ok || !wanted[id.Name] || !id.Pos().IsValid() {
			return
		}
		line := fset.Position(id.Pos()).Line
		m := info.usage[id.Name]
		if m == nil {
			m = map[int]string{}
			info.usage[id.Name] = m
		}
		if usageRank(u) > usageRank(m[line]) {
			m[line] = u
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			setUsage(x.Fun, "call")
		case *ast.CompositeLit:
			setUsage(x.Type, "type")
		case *ast.AssignStmt:
			// x := Probe 里 Probe 在 RHS；Probe = 5 里在 LHS。两侧都标，
			// 调用优先级更高，不会把 Probe() 覆写成 assign。
			for _, e := range x.Lhs {
				setUsage(e, "assign")
			}
			for _, e := range x.Rhs {
				setUsage(e, "assign")
			}
		case *ast.Ident:
			setUsage(x, "other")
		}
		return true
	})
	return info, true
}

// goASTDefs 保留旧签名：只取定义行 → 类型，供既有调用方与测试用。
func goASTDefs(data []byte, sym string) map[int]string {
	info, ok := parseGoAST(data, []string{sym}, false)
	if !ok {
		return nil
	}
	out := map[int]string{}
	for line, d := range info.defs[sym] {
		out[line] = d.kind
	}
	return out
}

// funcSig 输出不含函数体的签名。浅拷贝后把 Body/Doc 摘掉再格式化，
// 比手工拼参数列表稳（泛型、可变参数、多返回值都能原样保留）。
func funcSig(fset *token.FileSet, d *ast.FuncDecl) string {
	if d == nil || d.Name == nil {
		return ""
	}
	cp := *d
	cp.Body = nil
	cp.Doc = nil
	return nodeText(fset, &cp)
}

func nodeText(fset *token.FileSet, n ast.Node) string {
	if n == nil {
		return ""
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, n); err != nil {
		return ""
	}
	return truncateSymbolText(b.String(), symbolSigMaxRune)
}

func docText(groups ...*ast.CommentGroup) string {
	var b strings.Builder
	for _, g := range groups {
		if g == nil {
			continue
		}
		if t := g.Text(); t != "" {
			b.WriteString(t)
		}
	}
	return truncateSymbolText(strings.TrimSpace(b.String()), symbolDocMaxRune)
}

func truncateSymbolText(s string, max int) string {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n > max {
		return string([]rune(s)[:max]) + "…"
	}
	return s
}

// identOf 取表达式对应的标识符：pkg.Foo 取 Foo，*T 取 T。
func identOf(e ast.Expr) (*ast.Ident, bool) {
	switch x := e.(type) {
	case *ast.Ident:
		return x, true
	case *ast.SelectorExpr:
		return x.Sel, true
	case *ast.StarExpr:
		return identOf(x.X)
	case *ast.ParenExpr:
		return identOf(x.X)
	}
	return nil, false
}

func usageRank(u string) int {
	switch u {
	case "call":
		return 4
	case "assign":
		return 3
	case "type":
		return 2
	case "other":
		return 1
	}
	return 0
}
