package ai

import (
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
