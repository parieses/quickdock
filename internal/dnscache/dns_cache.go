// Package dnscache 提供应用侧 DNS 解析缓存，降低 GetAddrInfoW 的重复调用。
//
// 三个热点调用点（monitor_checker.go / web.go / favicon.go）各自创建一个
// net.Resolver 实例——Go 的 Resolver 内部缓存不跨实例共享，所以同一个域名
// 每次查询都是一次 GetAddrInfoW 系统调用。本包提供一个共享缓存，同域名 30s
// 内只查一次，重复查询命中缓存返回既有结果。
//
// 设计约束：
//   - 缓存条目带 TTL（默认 30s），过期后自动失效，不会被长期使用锁死；
//   - RWMutex 保护读多写少：多数时刻加锁读，写频繁。
package dnscache

import (
	"context"
	"net"
	"sync"
	"time"
)

// DefaultCacheTTL 默认缓存有效期。监控 / AI 工具高频查同一域名时，30s 足够；
// 对 DNS 波动大的环境可手动调大。
const DefaultCacheTTL = 30 * time.Second

// entry 缓存条目。不同查询类型分别用对应字段存储。
type entry struct {
	ExpireAt time.Time

	// LookupIP 结果：仅 IPv4
	IPs []net.IP
	// LookupIPAddr / LookupHost 结果：全部（IPv4 + IPv6）
	IPAddrs []net.IPAddr
	// LookupHost 结果：地址字符串
	Hosts []string
	// LookupMX 结果：MX 记录
	MX []*net.MX
	// LookupCNAME 结果：CNAME 字符串
	CNAME string

	// Err 所有查询统一的错误
	Err error
}

// Cache 是线程安全的 DNS 缓存。
type Cache struct {
	mu   sync.RWMutex
	data map[string]*entry
	ttl  time.Duration
}

// New 创建缓存，ttl 为 0 或负数时回落到 DefaultCacheTTL。
func New(ttl time.Duration) *Cache {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &Cache{data: make(map[string]*entry), ttl: ttl}
}

// Get 命中返回 entry + true；未命中返回 nil + false。
func (c *Cache) Get(key string) (*entry, bool) {
	c.mu.RLock()
	e, ok := c.data[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.ExpireAt) {
		return nil, false
	}
	return e, true
}

// Put 写入一条缓存。
func (c *Cache) Put(key string, e *entry) {
	c.mu.Lock()
	c.data[key] = e
	c.mu.Unlock()
}

// SharedCache 全局共享实例，所有调用点复用。
var SharedCache = New(DefaultCacheTTL)

// LookupIPAddr 缓存全部解析结果（IPv4 + IPv6），供 favicon 等需要完整地址列表的场景。
func LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	c := SharedCache
	key := "addr:" + host
	if e, ok := c.Get(key); ok && e.Err == nil {
		return e.IPAddrs, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	c.Put(key, &entry{ExpireAt: time.Now().Add(c.ttl), IPAddrs: addrs, Err: err})
	return addrs, err
}

// LookupIP 仅缓存 IPv4 结果，供 web.go / monitor_checker ip4 分支使用。
func LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	c := SharedCache
	key := "ip4:" + host
	if e, ok := c.Get(key); ok && e.Err == nil {
		return e.IPs, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	var ips []net.IP
	for _, a := range addrs {
		if a.IP.To4() != nil {
			ips = append(ips, a.IP)
		}
	}
	c.Put(key, &entry{ExpireAt: time.Now().Add(c.ttl), IPs: ips, Err: err})
	return ips, err
}

// LookupHost 返回全部地址字符串（A + AAAA 拼接），供 monitor_checker default 分支使用。
func LookupHost(ctx context.Context, host string) ([]string, error) {
	c := SharedCache
	key := "host:" + host
	if e, ok := c.Get(key); ok && e.Err == nil {
		return e.Hosts, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	var hosts []string
	for _, a := range addrs {
		hosts = append(hosts, a.IP.String())
	}
	c.Put(key, &entry{ExpireAt: time.Now().Add(c.ttl), Hosts: hosts, Err: err})
	return hosts, err
}

// LookupMX 缓存 MX 记录。
func LookupMX(ctx context.Context, host string) ([]*net.MX, error) {
	c := SharedCache
	key := "mx:" + host
	if e, ok := c.Get(key); ok && e.Err == nil {
		return e.MX, nil
	}
	recs, err := net.DefaultResolver.LookupMX(ctx, host)
	c.Put(key, &entry{ExpireAt: time.Now().Add(c.ttl), MX: recs, Err: err})
	return recs, err
}

// LookupIPv6 仅缓存 IPv6 结果，供 monitor_checker aaaa 分支使用。
// 用同一份 LookupIPAddr 底层查询，只回填 ip6 字段。
func LookupIPv6(ctx context.Context, host string) ([]net.IP, error) {
	c := SharedCache
	key := "ip6:" + host
	if e, ok := c.Get(key); ok && e.Err == nil {
		return e.IPs, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	var ips []net.IP
	for _, a := range addrs {
		if a.IP.To4() == nil {
			ips = append(ips, a.IP)
		}
	}
	c.Put(key, &entry{ExpireAt: time.Now().Add(c.ttl), IPs: ips, Err: err})
	return ips, err
}

// LookupCNAME 缓存 CNAME 记录。
func LookupCNAME(ctx context.Context, host string) (string, error) {
	c := SharedCache
	key := "cname:" + host
	if e, ok := c.Get(key); ok && e.Err == nil {
		return e.CNAME, nil
	}
	cname, err := net.DefaultResolver.LookupCNAME(ctx, host)
	c.Put(key, &entry{ExpireAt: time.Now().Add(c.ttl), CNAME: cname, Err: err})
	return cname, err
}
