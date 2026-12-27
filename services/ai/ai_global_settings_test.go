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
	// 逐段预算（globalSectionCaps）：「常驻要求」段写超长，只截自己这 1000 字，
	// 不能再像旧实现那样从整段尾部一刀切——那时它会把后面的段整段吞掉。
	if err := d.SetValue(globalRulesKey, strings.Repeat("长", globalSectionCaps[1]*2)); err != nil {
		t.Fatal(err)
	}
	if err := d.SetValue(globalStyleKey, "简明扼要"); err != nil {
		t.Fatal(err)
	}
	got := svc.globalInstructionBlock()
	runes := []rune(got)
	// 段落 = 标签 + 换行 + 裁到 1000 字的正文（TruncateRunes 补一个省略号），两段以 \n\n 相接。
	want := len([]rune("【常驻要求】\n")) + globalSectionCaps[1] + 1 /*省略号*/ +
		len([]rune("\n\n")) + len([]rune("【回复风格】\n简明扼要"))
	if len(runes) != want {
		t.Fatalf("超长段应裁到自身预算且不吞后面的段，期望 %d 字，实际 %d:\n%s", want, len(runes), got)
	}
	if !strings.Contains(got, "【回复风格】\n简明扼要") {
		t.Errorf("回复风格段被超长的人物设定挤掉了:\n%s", got)
	}
	if !strings.Contains(got, "…") {
		t.Errorf("被裁的段落应带省略号:\n%s", got)
	}
}
