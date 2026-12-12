package ai

// 会话级模型覆盖：同一条档案下的两条会话可以各用各的型号。
//
// 回归背景：档案内二级下拉（optgroup 里的具体模型）以前直接改档案的全局
// ModelID，于是 A 会话切成推理模型，共用同一档案的 B 会话跟着变——「这条排查
// 任务用慢而准的模型、那条随手问答用快的」这个用法根本不成立。
// 模型选择是会话属性，必须落在会话上。

import (
	"testing"

	"quickdock/internal/db"
)

func TestConvModelOverride(t *testing.T) {
	svc, d := newTestAIService(t)

	// 一个档案、两个模型：档案默认 model-a。
	cfg := AIProfile{
		ID:      "p-multi",
		ModelID: "model-a",
		Model:   "model-a",
		Models: []AIModelEntry{
			{ID: "model-a"},
			{ID: "model-b"},
		},
	}
	if r := svc.AISaveProfiles(AISaveProfilesRequest{
		Active:   cfg.ID,
		Profiles: []AIProfile{cfg},
	}); r.Code != 0 {
		t.Fatalf("保存档案失败: %+v", r)
	}

	convA, err := d.CreateAIConversation(db.NewAIConversation{Mode: "chat"})
	if err != nil {
		t.Fatalf("建会话 A 失败: %v", err)
	}
	convB, err := d.CreateAIConversation(db.NewAIConversation{Mode: "chat"})
	if err != nil {
		t.Fatalf("建会话 B 失败: %v", err)
	}
	for _, id := range []string{convA.ID, convB.ID} {
		if err := d.SetAIConversationProfile(id, cfg.ID); err != nil {
			t.Fatalf("绑定档案失败 conv=%s: %v", id, err)
		}
	}

	modelOf := func(convID string) string {
		c, ok := svc.aiProfileForRun("", convID)
		if !ok {
			t.Fatalf("取档案失败 conv=%s", convID)
		}
		return modelNameOf(c)
	}

	// 未覆盖时两条会话都用档案默认。
	if got := modelOf(convA.ID); got != "model-a" {
		t.Fatalf("未覆盖时应为 model-a，实际 %q", got)
	}

	// 只在 B 会话里切到 model-b。
	if r := svc.AISetConversationModel(convB.ID, "model-b"); r.Code != 0 {
		t.Fatalf("设置会话模型失败: %+v", r)
	}
	if got := modelOf(convB.ID); got != "model-b" {
		t.Errorf("B 会话应为 model-b，实际 %q", got)
	}
	// A 会话不能被带着换——这正是本次修复的核心。
	if got := modelOf(convA.ID); got != "model-a" {
		t.Errorf("A 会话被 B 的切换污染：%q（应为 model-a）", got)
	}
	// 档案原件也不能被就地改写：cfg.Models / 缓存是共享的，写了会让所有会话一起变。
	if fresh, ok := svc.getAIProfileByID(cfg.ID); !ok || modelNameOf(fresh) != "model-a" {
		t.Errorf("档案原件被覆盖污染：%q（应为 model-a）", modelNameOf(fresh))
	}

	// 不在启用列表里的型号要被拒绝：存进去只会变成一个永远被忽略的孤键。
	if r := svc.AISetConversationModel(convB.ID, "model-不存在"); r.Code == 0 {
		t.Error("不在启用列表里的型号应被拒绝")
	}
	// 拒绝之后 B 仍是 model-b，不该被这次失败写坏。
	if got := modelOf(convB.ID); got != "model-b" {
		t.Errorf("失败的写入不该改变生效值，实际 %q", got)
	}

	// 库里残留了别的档案的型号（档案被换过 / 模型被下线）：读的时候一律忽略，
	// 回落到档案自己的 ModelID，而不是拿一个上游不认的名字去发请求。
	if err := d.SetSetting(aiConvModelKey(convA.ID), "model-已下线"); err != nil {
		t.Fatalf("写入残留值失败: %v", err)
	}
	if got := modelOf(convA.ID); got != "model-a" {
		t.Errorf("无效覆盖应被忽略，实际 %q（应为 model-a）", got)
	}

	// 空串 = 清除，回落到档案默认。
	if r := svc.AISetConversationModel(convB.ID, ""); r.Code != 0 {
		t.Fatalf("清除会话模型失败: %+v", r)
	}
	if got := modelOf(convB.ID); got != "model-a" {
		t.Errorf("清除后应回落 model-a，实际 %q", got)
	}
}

// 会话不存在时必须明确拒绝，而不是静默写一个孤儿键。
func TestConvModelOverrideMissingConv(t *testing.T) {
	svc, _ := newTestAIService(t)
	r := svc.AISetConversationModel("conv-不存在", "model-a")
	if r.Code == 0 {
		t.Fatalf("会话不存在时应失败，实际 %+v", r)
	}
}
