package ai

// 澄清挂起通道的单测：Ask 阻塞、deliver 唤醒、ctx 取消即收手。
//
// 不跑完整 runAgent（需要网络与 Key）：这里测的是「一旦写错就静默卡住整条对话」
// 的那一小段——通道键的注册与消费。

import (
	"context"
	"testing"
	"time"

	aitools "quickdock/services/ai/tools"
)

// waitClarifyKey 轮询到 Ask 注册好等待键为止。
func waitClarifyKey(t *testing.T, g *clarifyGate) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		g.mu.Lock()
		for k := range g.waits {
			g.mu.Unlock()
			return k
		}
		g.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("Ask 没有注册等待键")
	return ""
}

func TestClarifyGateAskDeliver(t *testing.T) {
	g := newClarifyGate(&recordSink{}, "conv-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	type out struct{ text, status string }
	done := make(chan out, 1)
	go func() {
		text, status := g.Ask(ctx, "先做哪个", []aitools.ClarifyQuestion{
			{Question: "先补哪块？", Options: []aitools.ClarifyOption{{Label: "小快件"}, {Label: "Git 冲突"}}},
		})
		done <- out{text, status}
	}()

	key := waitClarifyKey(t, g)
	if !g.deliver(key, clarifyReply{Text: "小快件", Status: "answered"}) {
		t.Fatal("deliver 应命中等待中的键")
	}
	got := <-done
	if got.text != "小快件" || got.status != "answered" {
		t.Fatalf("Ask 返回 (%q, %q)，要 (小快件, answered)", got.text, got.status)
	}
	// 键用后即焚：Ask 返回时 defer 已把它删掉，重复回传不能再命中。
	if g.deliver(key, clarifyReply{Text: "再来一次"}) {
		t.Fatal("已消费的键不该再命中")
	}
}

func TestClarifyGateSkip(t *testing.T) {
	g := newClarifyGate(&recordSink{}, "conv-2")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	done := make(chan string, 1)
	go func() {
		text, status := g.Ask(ctx, "", nil)
		if text != "" {
			t.Errorf("跳过时不该带答案，拿到 %q", text)
		}
		done <- status
	}()

	key := waitClarifyKey(t, g)
	g.deliver(key, clarifyReply{Status: "skipped"})
	if status := <-done; status != "skipped" {
		t.Fatalf("status = %q，要 skipped", status)
	}
}

func TestClarifyGateStopsOnCancel(t *testing.T) {
	g := newClarifyGate(&recordSink{}, "conv-3")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	_, status := g.Ask(ctx, "", nil)
	if status != "stopped" {
		t.Fatalf("取消后 status = %q，要 stopped", status)
	}
}
