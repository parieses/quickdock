package ai

// WP2：「上下文已用」弹框的数据源。
//
// 这块的失效方式是把用户引到错误结论：分母用错（拿物理窗口当上限）、
// 来源标错（把默认猜测说成「内置表认得」）、估算漏掉工具 schema。
// 所以逐条钉住这些口径，而不是只断言「能返回非空」。

import (
	"testing"

	"quickdock/internal/db"
)

// 窗口来源的判定顺序必须与 contextWindowOf 完全一致。
func TestContextWindowSource(t *testing.T) {
	// 档案显式配置最优先：用户填了就以他为朕。
	if got := contextWindowSource(AIProfile{Model: "gpt-5", ContextWindow: 32000}); got != "profile" {
		t.Errorf("档案配了 ContextWindow 时应为 profile，实际 %q", got)
	}
	// 没有模型名时谈不上查表。
	if got := contextWindowSource(AIProfile{}); got != "default" {
		t.Errorf("空模型应为 default，实际 %q", got)
	}
	// 内置表命中（gpt-5 系列在表里）。
	if got := contextWindowSource(AIProfile{Model: "gpt-5.4-mini"}); got != "table" {
		t.Errorf("内置表命中时应为 table，实际 %q", got)
	}
	// 内置表没收录、能力快照命中。
	if got := contextWindowSource(AIProfile{Model: "opencode-go/iceman-contributor-free"}); got != "caps" {
		t.Errorf("能力快照命中时应为 caps，实际 %q", got)
	}
	// 表里没有的名字落到默认。
	if got := contextWindowSource(AIProfile{Model: "totally-unknown-model-xyz"}); got != "default" {
		t.Errorf("未知模型应为 default，实际 %q", got)
	}

	// 学到的窗口优先于内置表——它是上游亲口说的。
	const learned = "unit-test-learned-model"
	learnedWindows.Store(learned, 64000)
	t.Cleanup(func() { learnedWindows.Delete(learned) })
	if got := contextWindowSource(AIProfile{Model: learned}); got != "learned" {
		t.Errorf("学到窗口后应为 learned，实际 %q", got)
	}
	// 而且 contextWindowOf 必须真的用上它，两处不能各说各话。
	if w := contextWindowOf(AIProfile{Model: learned}); w != 64000 {
		t.Errorf("contextWindowOf 没用学到值：%d", w)
	}
}

// 快照的各个数字要彼此自洽，且与库里的消息对得上。
func TestAIContextStats(t *testing.T) {
	svc, d := newTestAIService(t)

	conv, err := d.CreateAIConversation(db.NewAIConversation{Mode: "chat"})
	if err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	// 两条用户消息 + 一条带工具调用的助手消息：让字符数与条数都非零。
	for _, s := range []string{"帮我看看这个模块", "再补一下测试"} {
		if _, err := d.AddAIMessageUser(conv.ID, s, "", ""); err != nil {
			t.Fatalf("写用户消息失败: %v", err)
		}
	}

	res := svc.AIContextStats(conv.ID)
	if res.Code != 0 {
		t.Fatalf("AIContextStats 失败: %+v", res)
	}
	view, ok := res.Data.(AIContextStatsView)
	if !ok {
		t.Fatalf("返回类型不对: %T", res.Data)
	}

	if view.ConversationID != conv.ID {
		t.Errorf("会话 id 不对: %q", view.ConversationID)
	}
	// 上限的口径：出站上限必须小于物理窗口（扣了输出预留与固定开销），
	// 且历史软上限不得超过它。
	if view.Window <= 0 {
		t.Errorf("窗口应大于 0: %d", view.Window)
	}
	if view.Ceiling >= view.Window {
		t.Errorf("出站上限应小于物理窗口: ceiling=%d window=%d", view.Ceiling, view.Window)
	}
	if view.HistoryBudget > view.Ceiling {
		t.Errorf("历史软上限不该超过出站上限: %d > %d", view.HistoryBudget, view.Ceiling)
	}
	// 消息统计要对得上。
	if view.MessageCount != 2 {
		t.Errorf("消息条数 = %d，期望 2", view.MessageCount)
	}
	if view.HistoryChars <= 0 {
		t.Errorf("历史字符数应大于 0: %d", view.HistoryChars)
	}
	// 估算 = 历史字符 + 工具 schema，两者都得算进去。
	if view.EstimatedTokens <= 0 {
		t.Errorf("估算应大于 0: %d", view.EstimatedTokens)
	}
	if view.ToolTokens < 0 || view.ToolCount < 0 {
		t.Errorf("工具统计异常: count=%d tokens=%d", view.ToolCount, view.ToolTokens)
	}
	if view.ToolCount > 0 && view.ToolTokens == 0 {
		t.Errorf("有 %d 个工具却算出 0 token：工具定义开销被漏掉了", view.ToolCount)
	}
	// 新会话还没发过请求，实测应为 0（弹框据此显示「估算」而不是「实测」）。
	if view.MeasuredTokens != 0 {
		t.Errorf("未发过请求时实测应为 0，实际 %d", view.MeasuredTokens)
	}
}

// 会话级窗口覆盖必须盖过 active 模型条目自带的 ContextWindow。
//
// 回归背景：多模型档案里每个条目都能配窗口，modelContextWindowOf 优先读它。
// 会话弹框的滑块只写档案级 cfg.ContextWindow 时，用户拖到 1M 生效的仍是
// 条目上的 128K —— 弹框拿上一发实测 token 除以按 128K 算出的 ceiling，
// 直接顶到 100%，看起来就像「切换了没生效」。
func TestConvWindowOverrideBeatsModelEntry(t *testing.T) {
	svc, d := newTestAIService(t)

	conv, err := d.CreateAIConversation(db.NewAIConversation{Mode: "chat"})
	if err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	// 一个档案、两个模型：当前选中的那个自带 128K，另一个 1M。
	// 覆盖若只写档案级字段，就会被子项的 128K 盖掉。
	cfg := AIProfile{
		ID:      "p-multi",
		ModelID: "model-128k",
		Model:   "model-128k",
		Models: []AIModelEntry{
			{ID: "model-128k", ContextWindow: 128000},
			{ID: "model-1m", ContextWindow: 1000000},
		},
	}
	if r := svc.AISaveProfiles(AISaveProfilesRequest{
		Active:   cfg.ID,
		Profiles: []AIProfile{cfg},
	}); r.Code != 0 {
		t.Fatalf("保存档案失败: %+v", r)
	}
	if err := d.SetAIConversationProfile(conv.ID, cfg.ID); err != nil {
		t.Fatalf("绑定档案失败: %v", err)
	}

	// 未覆盖时生效的是子项的 128K。
	base, ok := svc.aiProfileForRun("", conv.ID)
	if !ok || modelContextWindowOf(base) != 128000 {
		t.Fatalf("未覆盖时窗口应为子项 128000，实际 %d", modelContextWindowOf(base))
	}

	// 设成 1M 后，子弹窗的 128K 必须被盖掉（1000 KB）。
	if r := svc.AISetContextWindow(conv.ID, 1000); r.Code != 0 {
		t.Fatalf("设置窗口覆盖失败: %+v", r)
	}
	over, ok := svc.aiProfileForRun("", conv.ID)
	if !ok {
		t.Fatal("覆盖后取档案失败")
	}
	if got := modelContextWindowOf(over); got != 1000000 {
		t.Errorf("覆盖后窗口应为 1000000，实际 %d", got)
	}
	// 档案原件不能被就地改写——cfg.Models 与缓存共享底层数组，
	// 就地改会让别的会话跟着变成 1M。
	fresh, _ := svc.getAIProfileByID(cfg.ID)
	if got := modelContextWindowOf(fresh); got != 128000 {
		t.Errorf("覆盖污染了档案原件：窗口变成 %d", got)
	}

	// 统计接口同样要按覆盖后的窗口给上限，弹框百分比才不会顶到 100%。
	res := svc.AIContextStats(conv.ID)
	if res.Code != 0 {
		t.Fatalf("AIContextStats 失败: %+v", res)
	}
	view := res.Data.(AIContextStatsView)
	if view.Window != 1000000 || view.WindowOverrideKB != 1000 {
		t.Errorf("统计未按覆盖值给窗口: window=%d override=%d", view.Window, view.WindowOverrideKB)
	}

	// 清除覆盖后回到子项的 128K。
	if r := svc.AISetContextWindow(conv.ID, 0); r.Code != 0 {
		t.Fatalf("清除覆盖失败: %+v", r)
	}
	cleared, _ := svc.aiProfileForRun("", conv.ID)
	if got := modelContextWindowOf(cleared); got != 128000 {
		t.Errorf("清除覆盖后应回到 128000，实际 %d", got)
	}
}

// 模型条目显式配了窗口时，来源应显示为「档案里配的」而不是「内置表匹配」。
func TestContextWindowSourceModelEntry(t *testing.T) {
	cfg := AIProfile{
		Model:   "gpt-5.4-mini", // 内置表里是 400K
		ModelID: "custom",
		Models:  []AIModelEntry{{ID: "custom", ContextWindow: 1000000}},
	}
	if got := contextWindowSource(cfg); got != "profile" {
		t.Errorf("模型条目配了窗口应为 profile，实际 %q", got)
	}
	if got := modelContextWindowOf(cfg); got != 1000000 {
		t.Errorf("模型条目窗口应为 1000000，实际 %d", got)
	}
}

// 缺少会话 id / 会话不存在时给可读错误，不返回半截数据。
func TestAIContextStatsErrors(t *testing.T) {
	svc, _ := newTestAIService(t)

	if res := svc.AIContextStats(""); res.Code == 0 {
		t.Error("空 convID 应当失败")
	}
	if res := svc.AIContextStats("no-such-conv"); res.Code == 0 {
		t.Error("不存在的会话应当失败")
	}
}

// 弹框的「已观测最大输入」必须取会话内观测过的最大值，而不是最新一发：
// 正文压缩后最新一发会变小，只看它会把已知下界报低。
func TestObservedMaxPrompt(t *testing.T) {
	svc, d := newTestAIService(t)
	conv, err := d.CreateAIConversation(db.NewAIConversation{Mode: "chat"})
	if err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	rememberRequestSize(conv.ID, 9000)
	rememberRequestSize(conv.ID, 15000)
	rememberRequestSize(conv.ID, 12000)
	t.Cleanup(func() { forgetRequestSize(conv.ID) })

	res := svc.AIContextStats(conv.ID)
	if res.Code != 0 {
		t.Fatalf("AIContextStats 失败: %+v", res)
	}
	view := res.Data.(AIContextStatsView)
	if view.ObservedMaxPrompt != 15000 {
		t.Errorf("已观测最大输入应为 15000，实际 %d", view.ObservedMaxPrompt)
	}
	if view.MeasuredTokens != 12000 {
		t.Errorf("最新一发实测应为 12000，实际 %d", view.MeasuredTokens)
	}
}

// 设置页的窗口预览必须复用同一条判定链：能查到的给真来源，查不到给 default。
func TestAIContextWindowPreview(t *testing.T) {
	svc, _ := newTestAIService(t)

	if res := svc.AIContextWindowPreview("  "); res.Code != 0 {
		t.Fatalf("空模型不应报错: %+v", res)
	} else if p := res.Data.(AIContextWindowPreview); p.Window != 0 || p.Source != "" {
		t.Errorf("空模型应返回空预览，实际 %+v", p)
	}

	res := svc.AIContextWindowPreview("gpt-5.4-mini")
	if res.Code != 0 {
		t.Fatalf("预览失败: %+v", res)
	}
	p := res.Data.(AIContextWindowPreview)
	if p.Window != 400000 || p.Source != "table" {
		t.Errorf("gpt-5.4-mini 预览应为 400000/table，实际 %d/%s", p.Window, p.Source)
	}

	// 能力快照命中。
	p = svc.AIContextWindowPreview("opencode-go/iceman-contributor-free").Data.(AIContextWindowPreview)
	if p.Source != "caps" || p.Window <= 0 {
		t.Errorf("能力快照命中应为 caps 且窗口 > 0，实际 %d/%s", p.Window, p.Source)
	}

	// 未知模型：落到 32K 保守默认。
	p = svc.AIContextWindowPreview("totally-unknown-model-xyz").Data.(AIContextWindowPreview)
	if p.Window != aiContextDefaultWindow || p.Source != "default" {
		t.Errorf("未知模型应为 %d/default，实际 %d/%s", aiContextDefaultWindow, p.Window, p.Source)
	}
}
