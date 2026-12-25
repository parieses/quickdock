package publicapi

import (
	"sync"
	"time"
)

// CachedFetch 合并同 key 的并发抓取，并按成功/失败分别缓存：
// 成功缓存 ttl，失败缓存 negTTL（1~2 分钟，避免外网抖动时反复重打）。
// force=true 跳过缓存但仍合并进行中的同 key 请求，保证手动刷新即时且不叠请求。
type CachedFetch[T any] struct {
	mu       sync.Mutex
	ttl      time.Duration
	negTTL   time.Duration
	entries  map[string]entry[T]
	inflight map[string]*call[T]
}

type entry[T any] struct {
	val T
	err error
	at  time.Time
}

type call[T any] struct {
	done chan struct{}
	val  T
	err  error
}

func NewCachedFetch[T any](ttl, negTTL time.Duration) *CachedFetch[T] {
	return &CachedFetch[T]{
		ttl:      ttl,
		negTTL:   negTTL,
		entries:  map[string]entry[T]{},
		inflight: map[string]*call[T]{},
	}
}

func (c *CachedFetch[T]) Get(key string, force bool, fn func() (T, error)) (T, error) {
	c.mu.Lock()
	if !force {
		if e, ok := c.entries[key]; ok {
			ttl := c.ttl
			if e.err != nil {
				ttl = c.negTTL
			}
			if time.Since(e.at) < ttl {
				c.mu.Unlock()
				return e.val, e.err
			}
		}
	}
	if running, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		<-running.done
		return running.val, running.err
	}
	running := &call[T]{done: make(chan struct{})}
	c.inflight[key] = running
	c.mu.Unlock()

	val, err := fn()
	c.mu.Lock()
	c.entries[key] = entry[T]{val: val, err: err, at: time.Now()}
	delete(c.inflight, key)
	c.mu.Unlock()
	running.val, running.err = val, err
	close(running.done)
	return val, err
}
