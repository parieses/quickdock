package ai

import (
	"fmt"
	"testing"
	"time"
)

// TestInjectHandedSurvivesMoreThan32Drains 回归旧的 32 条固定上限：
// 连续接走 40 句后，第 1 句的 id 仍应被记住，迟到重试不会再入队。
func TestInjectHandedSurvivesMoreThan32Drains(t *testing.T) {
	q := &injectQueue{}
	ids := make([]string, 40)
	for i := range ids {
		ids[i] = fmt.Sprintf("inj-%d", i)
		if !q.push(InjectMessage{ID: ids[i], Text: "hi"}) {
			t.Fatalf("第 %d 句应能入队", i)
		}
		if got := q.drain(); len(got) != 1 || got[0].ID != ids[i] {
			t.Fatalf("第 %d 次 drain = %+v", i, got)
		}
	}
	if q.push(InjectMessage{ID: ids[0], Text: "again"}) {
		t.Errorf("已接走的 id 不应再入队（handed 记录在第 33 句之后被淘汰了）")
	}
	if q.pending() {
		t.Errorf("重复 id 不应留在待接队列里")
	}
}

// TestInjectHandedExpiresAfterTTL 过期记录应被清理，不应永久占内存。
func TestInjectHandedExpiresAfterTTL(t *testing.T) {
	q := &injectQueue{}
	if !q.push(InjectMessage{ID: "old", Text: "a"}) {
		t.Fatal("首次入队失败")
	}
	q.drain()
	q.mu.Lock()
	if len(q.handed) != 1 {
		q.mu.Unlock()
		t.Fatalf("handed 数量 = %d，期望 1", len(q.handed))
	}
	q.handed[0].at = time.Now().Add(-injectHandedTTL - time.Second)
	q.mu.Unlock()

	if !q.push(InjectMessage{ID: "old", Text: "b"}) {
		t.Errorf("超过 TTL 的已接走记录不应再拦截同一 id")
	}
}
