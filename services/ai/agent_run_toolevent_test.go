package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// tool 事件里的 args 决定前端能不能把卡画出来。
//
// 回归的是这个坑：clarify 的 args 一旦被截断，AiClarifyCard 的 JSON.parse
// 直接抛错、卡片静默不渲染——用户看到的是「AI 调了工具然后一句话不说」，
// 而不是「AI 在等我选方向」。
func TestToolEventArgs(t *testing.T) {
	args := `{"intro":"这三个答案能锁死选型","questions":[` +
		`{"question":"这个登录页最终是什么形态？","options":["贴进现有站点的独立页面","新项目的第一个页面","已有项目里新增一页","只是本地验证个想法"]},` +
		`{"question":"用什么技术栈？","options":["React","Vue","原生 HTML + JS，不上框架"]},` +
		`{"question":"交付到哪？","options":["直接写进工作目录","只给代码，我自己粘"]}]}`
	if len([]rune(args)) <= 200 {
		t.Fatalf("用例本身要长于 200 字才测得到截断，实际 %d", len([]rune(args)))
	}

	got := toolEventArgs("clarify", args)
	if got != args {
		t.Fatalf("clarify 的 args 应原样下发，实际被改成了 %d 字", len([]rune(got)))
	}
	// 前端解析这一步才是真正的断言：截断版一定 parse 失败。
	var parsed struct {
		Questions []struct {
			Options []string `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("前端会 parse 失败：%v", err)
	}
	if len(parsed.Questions) != 3 || len(parsed.Questions[0].Options) != 4 {
		t.Fatalf("问题/选项数量不对：%+v", parsed.Questions)
	}

	// 其它工具仍走摘要：一次 file_write 的 content 可能几十 KB。
	big := `{"path":"a.md","content":"` + strings.Repeat("长", 5000) + `"}`
	if out := toolEventArgs("file_write", big); len([]rune(out)) > 220 {
		t.Fatalf("file_write 仍应截断到 200 字左右，实际 %d", len([]rune(out)))
	}
}

// _activeForm（进行时状态短句）的提取与剥离。
//
// 提取失败必须安静：状态文案是锦上添花，模型把参数写坏时也不能在这里炸。
func TestActiveFormOf(t *testing.T) {
	if got := activeFormOf(`{"path":"a.md","_activeForm":"正在写入文档"}`); got != "正在写入文档" {
		t.Errorf("应取到 _activeForm: %q", got)
	}
	if got := activeFormOf(`{"path":"a.md"}`); got != "" {
		t.Errorf("没有 _activeForm 应回空串: %q", got)
	}
	if got := activeFormOf(`{not json`); got != "" {
		t.Errorf("参数写坏时应当安静地回空串: %q", got)
	}
	if got := activeFormOf(`{"_activeForm":"   "}`); got != "" {
		t.Errorf("纯空白等价于没有: %q", got)
	}
}

// 执行层必须剥掉 _activeForm：它是宿主与界面之间的内部键，工具不该看到
// （与 _cwd / _scope / _allow 同一条纪律）。
func TestPrepareToolCallStripsActiveForm(t *testing.T) {
	c := aiToolCall{ID: "c1", Name: "file_read", Args: `{"path":"a.md","_activeForm":"正在读取文档"}`}
	prep := prepareToolCall(context.Background(), c, "/proj")
	if prep.Err != nil {
		t.Fatalf("参数解析不应失败: %v", prep.Err)
	}
	if _, ok := prep.Args["_activeForm"]; ok {
		t.Error("执行参数不应残留 _activeForm")
	}
	if prep.Args["path"] != "a.md" {
		t.Errorf("正常参数应保留: %v", prep.Args["path"])
	}
	// 落库记录要给历史卡片保留用途短句：args 剥离后 form 不能跟着丢。
	rec := aiToolRecord{ID: c.ID, Name: c.Name, Args: prep.ArgsText, Form: activeFormOf(c.Args)}
	var out []struct {
		Args string `json:"args"`
		Form string `json:"form"`
	}
	if err := json.Unmarshal([]byte(encodeToolRecords([]aiToolRecord{rec})), &out); err != nil {
		t.Fatalf("落库记录应可解析: %v", err)
	}
	if len(out) != 1 || out[0].Form != "正在读取文档" || strings.Contains(out[0].Args, "_activeForm") {
		t.Fatalf("历史卡片应保留 form 且 args 不含内部键: %+v", out)
	}
}
