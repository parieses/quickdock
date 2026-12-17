package db

import "testing"

// TestAIMessageProjectionDropsWire 下发前端的投影查询不带 wire / estimated_tokens：
// 列表、分页、定位三条读路径都不应把工具对话原文带出来；内部路径（上下文 / 分叉）
// 拿到的仍是完整行，分叉复制后 wire 原样保留。
func TestAIMessageProjectionDropsWire(t *testing.T) {
	d := openTestDB(t)
	conv, err := d.CreateAIConversation(NewAIConversation{Title: "投影"})
	if err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	if _, err := d.AddAIMessage(conv.ID, "user", "问题"); err != nil {
		t.Fatalf("写用户消息失败: %v", err)
	}
	wire := `[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"x"}]`
	asst, err := d.SaveAssistantTurn(conv.ID, AssistantTurn{
		Content: "答", Model: "m1",
		ToolCalls: `[{"id":"c1","name":"read"}]`, ToolRounds: 1,
		Wire: wire, Action: "explain",
	})
	if err != nil {
		t.Fatalf("写助手消息失败: %v", err)
	}

	checkTrimmed := func(name string, msgs []AIMessage) {
		t.Helper()
		if len(msgs) != 2 {
			t.Fatalf("%s: 应返回 2 条，got %d", name, len(msgs))
		}
		for i, m := range msgs {
			if m.Wire != "" {
				t.Fatalf("%s[%d]: 前端投影不应携带 wire", name, i)
			}
			if m.EstimatedTokens != 0 {
				t.Fatalf("%s[%d]: 前端投影不应携带 estimated_tokens", name, i)
			}
			if m.Action != "" {
				t.Fatalf("%s[%d]: 前端投影不应携带 action", name, i)
			}
			if m.RowID <= 0 {
				t.Fatalf("%s[%d]: 投影应带 row_id，got %d", name, i, m.RowID)
			}
		}
		if msgs[1].Content != "答" || msgs[1].Model != "m1" || msgs[1].ToolCalls == "" || msgs[1].ToolRounds != 1 {
			t.Fatalf("%s: 助手消息展示字段缺失: %+v", name, msgs[1])
		}
	}

	full, err := d.ListAIMessages(conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkTrimmed("ListAIMessages", full)

	page, err := d.ListAIMessagesPage(conv.ID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	checkTrimmed("ListAIMessagesPage", page)

	around, err := d.ListAIMessagesAround(conv.ID, asst.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	checkTrimmed("ListAIMessagesAround", around)

	ctx, err := d.ListAIMessagesForContext(conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ctx) != 2 || ctx[1].Wire != wire || ctx[1].Action != "explain" || ctx[1].EstimatedTokens <= 0 {
		t.Fatalf("内部上下文查询应保留 wire/action/estimated_tokens: %+v", ctx)
	}

	// 分叉复制要原样带走 wire（否则分叉会话的前缀缓存会失效）。
	nc, _, err := d.ForkAIConversation(conv.ID, asst.ID)
	if err != nil {
		t.Fatal(err)
	}
	forked, err := d.ListAIMessagesForContext(nc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(forked) != 2 || forked[1].Wire != wire {
		t.Fatalf("分叉后应保留 wire，got %+v", forked)
	}
}
