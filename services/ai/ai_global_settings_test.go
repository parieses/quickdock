package ai

import (
	"strings"
	"testing"
)

func TestGlobalInstructionBlock(t *testing.T) {
	svc, d := newTestAIService(t)

	if got := svc.globalInstructionBlock(); got != "" {
		t.Fatalf("未配置时应返回空串，实际 %q", got)
	}

	if err := d.SetValue(globalPersonaKey, " 你是一名耐心的老师 "); err != nil {
		t.Fatal(err)
	}
	if err := d.SetValue(globalRulesKey, "改文件前先备份"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetValue(globalStyleKey, "  "); err != nil {
		t.Fatal(err)
	}

	got := svc.globalInstructionBlock()
	for _, want := range []string{"【人物设定】", "你是一名耐心的老师", "【常驻要求】", "改文件前先备份"} {
		if !strings.Contains(got, want) {
			t.Errorf("拼装结果缺少 %q，实际:\n%s", want, got)
		}
	}
	if strings.Contains(got, "【回复风格】") {
		t.Errorf("空白设定不应出现在结果里:\n%s", got)
	}
}

func TestGlobalInstructionBlockCap(t *testing.T) {
	svc, d := newTestAIService(t)
	if err := d.SetValue(globalRulesKey, strings.Repeat("长", globalInstructionCap*2)); err != nil {
		t.Fatal(err)
	}
	got := []rune(svc.globalInstructionBlock())
	if len(got) != globalInstructionCap {
		t.Fatalf("超长设定应裁到 %d 字，实际 %d", globalInstructionCap, len(got))
	}
}
