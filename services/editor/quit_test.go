package editor

import (
	"testing"
	"time"
)

func TestDirtyCountSync(t *testing.T) {
	resetQuitState()
	t.Cleanup(resetQuitState)
	s := newTestService(t)

	if got := DirtyCount(); got != 0 {
		t.Fatalf("初始计数应为 0，实际 %d", got)
	}
	if res := s.EditorSetDirtyCount(3); res.Code != 0 {
		t.Fatalf("同步计数失败: %s", res.Msg)
	}
	if got := DirtyCount(); got != 3 {
		t.Fatalf("计数应为 3，实际 %d", got)
	}
	// 负数只可能来自前端算错；归零而不是存进去，否则退出路径会判成「有脏内容」，
	// 弹一个「有 -1 个文件没保存」的框。
	s.EditorSetDirtyCount(-5)
	if got := DirtyCount(); got != 0 {
		t.Fatalf("负数应归零，实际 %d", got)
	}
}

func TestWaitQuitDecisionCancel(t *testing.T) {
	resetQuitState()
	t.Cleanup(resetQuitState)
	s := newTestService(t)

	got := make(chan string, 1)
	go func() { got <- WaitQuitDecision(2 * time.Second) }()
	// 等 WaitQuitDecision 把通道挂上再回话。直接睡是脆的，但这边没有可观测的信号；
	// 用轮询代替固定 sleep，慢机器上也不会假失败。
	waitForWaiter(t)
	s.EditorQuitDecision(QuitDecisionCancel)

	if v := <-got; v != QuitDecisionCancel {
		t.Fatalf("应返回 cancel，实际 %q", v)
	}
}

func TestWaitQuitDecisionQuit(t *testing.T) {
	resetQuitState()
	t.Cleanup(resetQuitState)
	s := newTestService(t)

	got := make(chan string, 1)
	go func() { got <- WaitQuitDecision(2 * time.Second) }()
	waitForWaiter(t)
	// 除 cancel 以外的一切取值都按放行处理：多一个拼错的分支不该把退出卡住。
	s.EditorQuitDecision("whatever")

	if v := <-got; v != "quit" {
		t.Fatalf("非 cancel 应返回 quit，实际 %q", v)
	}
}

func TestWaitQuitDecisionTimeout(t *testing.T) {
	resetQuitState()
	t.Cleanup(resetQuitState)

	start := time.Now()
	if v := WaitQuitDecision(60 * time.Millisecond); v != "quit" {
		t.Fatalf("超时应放行，实际 %q", v)
	}
	if d := time.Since(start); d < 50*time.Millisecond {
		t.Fatalf("没有真的等就返回了：%v", d)
	}
	// 超时后等待通道必须清干净，否则下一次确认会把回话投给已经没人读的通道。
	if ch := currentQuitChan(); ch != nil {
		t.Fatal("超时后等待通道未清空")
	}
}

func TestQuitDecisionWithoutWaiter(t *testing.T) {
	resetQuitState()
	t.Cleanup(resetQuitState)
	s := newTestService(t)

	// 超时之后前端才回话（用户手慢），或者用户重复点击：都必须静默成功。
	// 报错会让一个纯竞态看起来像故障，且用户没有任何可采取的动作。
	if res := s.EditorQuitDecision("quit"); res.Code != 0 {
		t.Fatalf("无等待者时应静默成功，实际 code=%v msg=%s", res.Code, res.Msg)
	}
}

// waitForWaiter 等到 WaitQuitDecision 挂上通道为止。
func waitForWaiter(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if currentQuitChan() != nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("WaitQuitDecision 迟迟没有挂上等待通道")
}

// currentQuitChan 只在测试里读等待通道：生产代码不需要这个视角，
// 加一个导出函数只会让它看起来像对外契约。
func currentQuitChan() chan string {
	quitMu.Lock()
	defer quitMu.Unlock()
	return quitRespCh
}
