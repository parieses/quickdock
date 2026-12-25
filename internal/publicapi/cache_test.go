package publicapi

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestCachedFetchCacheForceNegative(t *testing.T) {
	c := NewCachedFetch[int](time.Hour, time.Minute)
	calls := 0
	fn := func() (int, error) { calls++; return calls, nil }

	if v, err := c.Get("k", false, fn); err != nil || v != 1 {
		t.Fatalf("first: v=%d err=%v", v, err)
	}
	if v, err := c.Get("k", false, fn); err != nil || v != 1 {
		t.Fatalf("cached: v=%d err=%v", v, err)
	}
	if v, err := c.Get("k", true, fn); err != nil || v != 2 {
		t.Fatalf("force: v=%d err=%v", v, err)
	}
	if calls != 2 {
		t.Fatalf("calls=%d want 2", calls)
	}

	neg := NewCachedFetch[int](time.Hour, time.Minute)
	boom := errors.New("offline")
	fails := 0
	if _, err := neg.Get("k", false, func() (int, error) { fails++; return 0, boom }); !errors.Is(err, boom) {
		t.Fatalf("first err=%v", err)
	}
	if _, err := neg.Get("k", false, func() (int, error) { fails++; return 7, nil }); !errors.Is(err, boom) {
		t.Fatalf("negative cache err=%v", err)
	}
	if fails != 1 {
		t.Fatalf("fails=%d want 1", fails)
	}
}

func TestCachedFetchCoalesce(t *testing.T) {
	c := NewCachedFetch[int](time.Hour, time.Minute)
	var calls int
	fn := func() (int, error) {
		calls++
		time.Sleep(20 * time.Millisecond)
		return 42, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(force bool) {
			defer wg.Done()
			if v, err := c.Get("k", force, fn); err != nil || v != 42 {
				t.Errorf("v=%d err=%v", v, err)
			}
		}(i%2 == 0)
	}
	wg.Wait()
	if calls != 1 {
		t.Fatalf("calls=%d want 1", calls)
	}
}
