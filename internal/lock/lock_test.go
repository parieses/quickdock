package lock

import (
	"path/filepath"
	"sync"
	"testing"

	"quickdock/internal/db"
)

func initLockTest(t *testing.T) *db.Database {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "lock.db"))
	if err != nil {
		t.Fatal(err)
	}
	// 每个用例从干净状态机开始，避免上一例的失败退避影响下一例。
	std = &manager{}
	subMu.Lock()
	listeners = nil
	subMu.Unlock()
	Init(d)
	t.Cleanup(func() {
		std = &manager{}
		_ = d.Close()
	})
	return d
}

func TestSetPasswordLockAndVerify(t *testing.T) {
	initLockTest(t)
	code, err := SetPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	// 展示时按 4-4-4-4 分段，长度 = 16 位有效字符 + 3 个连字符。
	if len(code) != recoveryLen+3 {
		t.Fatalf("恢复码长度异常: %d", len(code))
	}
	if IsLocked() {
		t.Fatal("设置密码后不应立即锁死用户")
	}
	Lock()
	if !IsLocked() {
		t.Fatal("Lock 后应处于锁定态")
	}
	if err := Verify("wrong-pass"); err == nil {
		t.Fatal("错误密码不应解锁")
	}
	if !IsLocked() {
		t.Fatal("校验失败后仍应锁定")
	}
	if err := Verify("secret123"); err != nil {
		t.Fatalf("正确密码应解锁: %v", err)
	}
	if IsLocked() {
		t.Fatal("Verify 成功后应解锁")
	}
}

func TestConcurrentLockAndVerify(t *testing.T) {
	initLockTest(t)
	if _, err := SetPassword("secret123"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			Lock()
			if err := Verify("secret123"); err != nil {
				t.Errorf("并发解锁失败: %v", err)
			}
		}()
	}
	wg.Wait()
	if IsLocked() {
		t.Fatal("并发 Lock/Verify 结束后应为解锁态")
	}
}

func TestVerifyUnlockedIsIdempotent(t *testing.T) {
	initLockTest(t)
	if _, err := SetPassword("secret123"); err != nil {
		t.Fatal(err)
	}
	// 未锁定时即使传错密码也应直接返回成功（幂等语义）。
	if err := Verify("nonsense"); err != nil {
		t.Fatalf("未锁定时 Verify 应幂等成功: %v", err)
	}
}

func TestRetryAfterBackoff(t *testing.T) {
	initLockTest(t)
	if _, err := SetPassword("secret123"); err != nil {
		t.Fatal(err)
	}
	Lock()
	for i := 0; i < freeAttempts; i++ {
		if err := Verify("bad-password"); err == nil {
			t.Fatal("错误密码不应解锁")
		}
	}
	if RetryAfter() <= 0 {
		t.Fatal("连续失败后应进入退避")
	}
}

func TestAutoLockMinutesBounds(t *testing.T) {
	initLockTest(t)
	if err := SetAutoLockMinutes(-1); err == nil {
		t.Fatal("负数应拒绝")
	}
	if err := SetAutoLockMinutes(maxAutoLockMinutes + 1); err == nil {
		t.Fatal("超过上限应拒绝")
	}
}

func TestSubscribeReceivesBothTransitions(t *testing.T) {
	initLockTest(t)
	if _, err := SetPassword("secret123"); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var events []bool
	Subscribe(func(locked bool) {
		mu.Lock()
		events = append(events, locked)
		mu.Unlock()
	})
	Lock()
	if err := Verify("secret123"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) < 2 || !events[0] || events[1] {
		t.Fatalf("锁定/解锁事件序列异常: %+v", events)
	}
}
