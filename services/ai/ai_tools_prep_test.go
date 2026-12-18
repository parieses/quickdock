package ai

// WP13：执行流水线的准备阶段。
//
// 这一段是**安全边界**，不是参数整理：`_cwd` / `_scope` / `_allow` 是宿主注入
// 的内部键，模型看不见也无从伪造。但「无从伪造」的前提是这里每次都先删再注入
// ——旧写法只在 cwd 非空时覆盖，模型编一个 `_cwd` 就能让写白名单多出一个根目录。
//
// 所以下面的用例全部是「模型恶意输入」的形状，而不是正常调用。

import (
	"context"
	"path/filepath"
	"testing"
)

func TestPrepareToolCallStripsForgedHostArgs(t *testing.T) {
	ctx := context.Background()
	c := aiToolCall{
		ID:   "call-1",
		Name: "file_write",
		Args: `{"path":"a.txt","content":"x","_cwd":"C:\\Windows","_scope":"C:\\","_allow":["C:\\Windows"]}`,
	}
	cwd := t.TempDir()
	prep := prepareToolCall(ctx, c, cwd)
	if prep.Err != nil {
		t.Fatalf("参数解析不该失败: %v", prep.Err)
	}
	if got := prep.Args["_cwd"]; got != cwd {
		t.Errorf("_cwd 必须是宿主注入的工作目录，实际 %v", got)
	}
	if got := prep.Args["_scope"]; got != cwd {
		t.Errorf("_scope 必须跟着工作目录，实际 %v", got)
	}
	if _, ok := prep.Args["_allow"]; ok {
		t.Errorf("模型伪造的 _allow 必须被清掉，实际 %v", prep.Args["_allow"])
	}
}

// 没有工作目录时，_cwd / _scope 必须**不存在**，而不是留着模型给的值。
func TestPrepareToolCallNoCwdDropsKeys(t *testing.T) {
	c := aiToolCall{ID: "c", Name: "file_read", Args: `{"path":"a.txt","_cwd":"/etc","_scope":"/"}`}
	prep := prepareToolCall(context.Background(), c, "")
	if prep.Err != nil {
		t.Fatalf("参数解析不该失败: %v", prep.Err)
	}
	if _, ok := prep.Args["_cwd"]; ok {
		t.Error("没有工作目录时不该注入 _cwd（更不该保留模型给的）")
	}
	if _, ok := prep.Args["_scope"]; ok {
		t.Error("没有工作目录时不该注入 _scope")
	}
}

// 参数不是合法 JSON：要给出错误，但卡片上的参数摘要仍要有内容可显示。
func TestPrepareToolCallBadJSON(t *testing.T) {
	c := aiToolCall{ID: "c", Name: "file_read", Args: `{"path":`}
	prep := prepareToolCall(context.Background(), c, t.TempDir())
	if prep.Err == nil {
		t.Fatal("坏 JSON 应当报错")
	}
	if prep.Raw != c.Args {
		t.Errorf("原始参数要回显给模型: %q", prep.Raw)
	}
	if prep.ArgsText == "" {
		t.Error("参数摘要不该是空串：卡片要能显示模型写了什么")
	}
}

// 读技能目录要被识别出来并注入 _allow：否则会变成「不弹卡但静默读取失败」。
//
// 这里只验「路径来自技能根时被认出来」这条判定本身；skillsRoot 指向真实
// 数据目录，所以用一个绝对路径参数模拟。
func TestPrepareToolCallSkillReadDetection(t *testing.T) {
	root := skillsRoot()
	ctx := context.Background()
	c := aiToolCall{
		ID:   "c1",
		Name: "file_read",
		Args: `{"path":` + quoteJSON(filepath.Join(root, "demo", "SKILL.md")) + `}`,
	}
	prep := prepareToolCall(ctx, c, t.TempDir())
	if prep.Err != nil {
		t.Fatalf("参数解析失败: %v", prep.Err)
	}
	if !prep.SkillRead {
		t.Fatal("读技能目录应被识别出来（否则会弹一张不该存在的确认卡）")
	}
	allow, ok := prep.Args["_allow"].([]string)
	if !ok || len(allow) != 1 || allow[0] != root {
		t.Errorf("_allow 应指向技能根，实际 %v", prep.Args["_allow"])
	}

	// 普通文件不算：_allow 不该被注入。
	plain := aiToolCall{ID: "c2", Name: "file_read", Args: `{"path":"a.txt"}`}
	p2 := prepareToolCall(ctx, plain, t.TempDir())
	if p2.SkillRead {
		t.Error("普通读取不该被当成技能读取")
	}
}

// 写技能目录只在 skill_creator 生效时开例外：ctx 没标或目标不在技能根，
// 都不能给 _allow，否则提示注入就能把「让模型读 SKILL.md」升级成「让它落盘新技能」。
func TestPrepareToolCallSkillWriteRequiresCreator(t *testing.T) {
	root := skillsRoot()
	cwd := t.TempDir()
	target := filepath.Join(root, "demo", "SKILL.md")
	c := aiToolCall{
		ID:   "c1",
		Name: "file_write",
		Args: `{"path":` + quoteJSON(target) + `,"content":"---\nname: demo\n---\n"}`,
	}

	// 没有 skill_creator：路径虽然在技能根，也不放行。
	plain := prepareToolCall(context.Background(), c, cwd)
	if plain.SkillWrite {
		t.Error("未启用 skill_creator 时不该识别为技能写入")
	}
	if _, has := plain.Args["_allow"]; has {
		t.Errorf("未启用 skill_creator 时不该注入 _allow: %v", plain.Args["_allow"])
	}

	// 启用了 skill_creator：放行且只放行技能根。
	enabled := prepareToolCall(withSkillWriteAllowed(context.Background(), true), c, cwd)
	if !enabled.SkillWrite {
		t.Fatal("skill_creator 生效时应识别技能写入")
	}
	allow, ok := enabled.Args["_allow"].([]string)
	if !ok || len(allow) != 1 || allow[0] != root {
		t.Errorf("_allow 应指向技能根，实际 %v", enabled.Args["_allow"])
	}

	// 同一个 ctx 下写普通文件仍不能拿到额外根目录。
	local := aiToolCall{ID: "c2", Name: "file_write", Args: `{"path":` + quoteJSON(filepath.Join(cwd, "x.txt")) + `,"content":"x"}`}
	p2 := prepareToolCall(withSkillWriteAllowed(context.Background(), true), local, cwd)
	if p2.SkillWrite {
		t.Error("工作目录内的普通文件不该被当成技能写入")
	}
	if _, has := p2.Args["_allow"]; has {
		t.Errorf("普通写入不该注入 _allow: %v", p2.Args["_allow"])
	}
}

// quoteJSON 把一个路径变成合法的 JSON 字符串字面量（Windows 反斜杠要转义）。
func quoteJSON(s string) string {
	out := make([]rune, 0, len(s)+2)
	out = append(out, '"')
	for _, r := range s {
		switch r {
		case '"':
			out = append(out, '\\', '"')
		case '\\':
			out = append(out, '\\', '\\')
		default:
			out = append(out, r)
		}
	}
	out = append(out, '"')
	return string(out)
}
