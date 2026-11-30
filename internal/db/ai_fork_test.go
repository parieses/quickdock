package db

import "testing"

// TestForkAIConversation 会话分叉的完整口径：
//
//   - 只复制到分叉点（含）为止的消息，之后的留在原会话；
//   - 新会话继承 mode/space/cwd/skills/permission/profile/plan/goal；
//   - 标题带「分叉·」前缀；新消息 ID 全部重新分配、conv_id 指向新会话；
//   - 分叉点消息不在源会话时报错。
func TestForkAIConversation(t *testing.T) {
	d := openTestDB(t)

	conv, err := d.CreateAIConversation(NewAIConversation{Title: "原始任务", Mode: "agent", Cwd: "D:/proj", Permission: "full"})
	if err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	_ = d.SetAIConversationGoal(conv.ID, "把功能做完")
	_ = d.SetAIConversationPlan(conv.ID, `[{"title":"step1"}]`, "doing")

	// 三轮问答：分叉点在第二条 assistant 上。
	m1, _ := d.AddAIMessage(conv.ID, "user", "第一问")
	a1, _ := d.SaveAssistantTurn(conv.ID, AssistantTurn{Content: "第一答", Model: "m1"})
	m2, _ := d.AddAIMessage(conv.ID, "user", "第二问")
	a2, _ := d.SaveAssistantTurn(conv.ID, AssistantTurn{Content: "第二答", Model: "m1", ToolCalls: `[{"id":"t1"}]`, ToolRounds: 1})
	d.AddAIMessage(conv.ID, "user", "第三问（分叉后不该带上的）")

	nc, n, err := d.ForkAIConversation(conv.ID, a2.ID)
	if err != nil {
		t.Fatalf("分叉失败: %v", err)
	}
	if n != 4 {
		t.Fatalf("应复制 4 条消息（到第二答为止），got %d", n)
	}
	got, err := d.GetAIConversation(nc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "分叉·原始任务" {
		t.Fatalf("标题应带分叉前缀: %s", got.Title)
	}
	if got.Mode != "agent" || got.Cwd != "D:/proj" || got.Permission != "full" {
		t.Fatalf("属性继承不符: %+v", got)
	}
	if got.Goal != "把功能做完" || got.PlanStatus != "doing" || got.Plan == "" {
		t.Fatalf("计划与目标应一并带上: %+v", got)
	}
	if got.PromptTokens != 0 || got.RequestCount != 0 {
		t.Fatalf("会话级用量应清零: %+v", got)
	}

	msgs, err := d.ListAIMessages(nc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("新会话应有 4 条消息，got %d", len(msgs))
	}
	last := msgs[len(msgs)-1]
	if last.ID == a2.ID {
		t.Fatal("消息 id 必须重新分配，不能与源会话共享")
	}
	if last.Content != "第二答" || last.ToolRounds != 1 {
		t.Fatalf("分叉点消息内容/工具轮不符: %+v", last)
	}
	for _, m := range msgs {
		if m.ConvID != nc.ID {
			t.Fatalf("conv_id 应指向新会话: %s", m.ConvID)
		}
	}
	if containsID(msgs, m1.ID) || containsID(msgs, a1.ID) || containsID(msgs, m2.ID) {
		t.Fatal("任何一条消息都不该沿用源会话的 id")
	}

	// 分叉点不存在 → 报错，且不留下半成品
	if _, _, err := d.ForkAIConversation(conv.ID, "no-such-message"); err == nil {
		t.Fatal("分叉点不在会话中应报错")
	}
}

func containsID(msgs []AIMessage, id string) bool {
	for _, m := range msgs {
		if m.ID == id {
			return true
		}
	}
	return false
}
