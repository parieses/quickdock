package env

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
)

// 上游版本列表缓存：内存 + 落盘 + 后台刷新。
//
// 为什么必须落盘：上游列表原本只有进程内缓存，重启即失效，而环境管理的
// 「更新总览」一次要对二十多个运行时问最新版本。全量同步打上游时，GitHub API
// 的匿名限额（60 次/小时/IP）一次打开就能撞穿，撞穿后各运行时退回内置推荐
// 清单——界面表现为「最新版比已装的还旧」「明明有新版本却显示已是最新」，
// 而且每次进页面都要重新等一遍。
//
// 现在的分工：
//   - 读：命中即返回（过期但有旧值也先给，界面秒出，不阻塞在网络上）；
//   - 写：每次拉取的结果（含失败）都更新内存与磁盘，失败用短 TTL 记，
//     避免「上游不通 → 每次打开总览都重试一遍」；
//   - 刷新：StartVersionRefresher 在后台按 TTL 补拉，完成后经 SetVersionsUpdateHook
//     推事件给前端，界面随之更新。

// versTTL 上游拉取成功后的有效期。
//
// 原来 1 小时：运行时版本迭代没那么快，而 23 个运行时都是启动时一起拉的，
// 过期时刻几乎重合，于是每到整点就一次「23 个全量打上游」——实测一天 348 次
// 上游请求，网络活动面板每小时冒出一大片。6 小时档配合 versCachePut 里的抖动，
// 一天仍有 4 轮巡检；现在改成 24 小时，后台巡检实际退化为「每天补一次」，
// 真正的及时性交给两个由用户动作触发的强制刷新：
//   - 打开某个运行时详情（EnvironmentPage 的 loadAvailable(force)）；
//   - 点安装 / 更新前确认一次最新版（见 services/env 的 EnvRefreshVersions）。
const versTTL = 24 * time.Hour

// versFailTTL 拉取失败（只剩内置兜底清单）的记录时长。
// 失败也要记：不记的话每次打开总览都会对不可达的源再试一遍，这正是
// 「每次都新检测」的由来。
const versFailTTL = 10 * time.Minute

// versRefreshInterval 后台刷新的巡检周期（只刷新已过期的项）。
const versRefreshInterval = 30 * time.Minute

// versRefreshWorkers 后台刷新的并发上限。十几个 GitHub API 同时打会互相拖慢，
// 也更容易一起撞上匿名限额。
const versRefreshWorkers = 3

const versCacheFileRel = "env/verscache.json"

// versCacheEntry 单个缓存项（只存「拉取到的结果」，过期判断靠 expired）。
type versCacheEntry struct {
	vs        []string
	fetchedAt time.Time
	expired   time.Time
	ok        bool // true=上游拉取成功；false=内置兜底清单（短 TTL）
}

var (
	versCacheMu   sync.RWMutex
	versCache     = make(map[string]versCacheEntry)
	versCacheRead bool                    // 磁盘缓存是否已成功加载（每进程一次）
	versInflight  = make(map[string]bool) // 正在拉取的 key，防后台刷新与页面查询各拉一遍

	// versLoadMu 串行化「首次加载」，避免并发首次访问各读一遍盘、也避免读到一半被写覆盖。
	versLoadMu sync.Mutex
	// versCacheLoadFailed 记录「这次加载因 IO/解析错误失败」。
	// 读失败时绝不能落盘：内存里是空的，一旦覆盖写就把磁盘上那份完好的缓存
	// 清成只剩当前这一项，下次启动退化成并发打上游（撞 GitHub 匿名限额）。
	// 文件不存在不算失败——那本来就等价于「还没有缓存」。
	versCacheLoadFailed bool

	// versPersistMu 串行化落盘：后台刷新是并发的（3 个 worker），共用一个 .tmp
	// 路径时两个 goroutine 交错写会写出半截 JSON，rename 也会互相踩。
	versPersistMu sync.Mutex

	versHookMu sync.RWMutex
	versHook   func(rt Runtime, vs []string)
)

// SetVersionsUpdateHook 注册「版本列表已刷新」回调，宿主据此推事件给前端。
func SetVersionsUpdateHook(fn func(rt Runtime, vs []string)) {
	versHookMu.Lock()
	versHook = fn
	versHookMu.Unlock()
}

func emitVersionsUpdate(rt Runtime, vs []string) {
	if len(vs) == 0 {
		return
	}
	versHookMu.RLock()
	fn := versHook
	versHookMu.RUnlock()
	if fn != nil {
		fn(rt, append([]string(nil), vs...))
	}
}

func versCacheKey(rt Runtime, sourceID, custom string) string {
	return string(rt) + "|" + sourceID + "|" + custom
}

// versCacheFilePath 缓存落盘位置。抽成变量是为了测试能指向临时目录，
// 生产代码恒为 <数据目录>/env/verscache.json（与 states.json 同目录）。
var versCacheFilePath = func() string {
	return filepath.Join(platform.DefaultDataDir(), versCacheFileRel)
} // ---- 磁盘读写 ----

type versCacheDisk struct {
	Entries map[string]versCacheDiskEntry `json:"entries"`
}

type versCacheDiskEntry struct {
	Versions  []string `json:"versions"`
	FetchedAt int64    `json:"fetchedAt"` // unix 毫秒
	OK        bool     `json:"ok"`        // 是否来自上游（false=兜底清单）
}

// versCacheEnsureLoaded 首次访问时把磁盘缓存读进内存。
//
// 关键点：只有「读成功」或「文件确实不存在」才置已加载标记并允许后续覆盖写。
// 一旦读失败（IO 抖动、权限被拦、文件正在被别的实例写），就只标记失败、不再重试，
// 但后续 versCachePersist 会跳过落盘——宁可这次运行少一份缓存，也不能把磁盘上
// 那份完好的缓存清空。
func versCacheEnsureLoaded() {
	versLoadMu.Lock()
	defer versLoadMu.Unlock()
	if versCacheRead || versCacheLoadFailed {
		return
	}
	loadFailed := false
	b, err := os.ReadFile(versCacheFilePath())
	if err != nil {
		if !os.IsNotExist(err) {
			// 文件存在但读不出来：不能当「没有缓存」处理。
			loadFailed = true
			logger.W("[env][vers] 读取版本缓存失败，本次运行不覆盖磁盘缓存: %v", err)
		}
	} else {
		var disk versCacheDisk
		if uerr := json.Unmarshal(b, &disk); uerr != nil {
			loadFailed = true
			logger.W("[env][vers] 版本缓存内容损坏，本次运行不覆盖磁盘缓存: %v", uerr)
		} else if len(disk.Entries) > 0 {
			versCacheMu.Lock()
			for k, e := range disk.Entries {
				if len(e.Versions) == 0 {
					continue
				}
				at := time.UnixMilli(e.FetchedAt)
				ttl := versTTL
				if !e.OK {
					ttl = versFailTTL
				}
				versCache[k] = versCacheEntry{vs: e.Versions, fetchedAt: at, expired: at.Add(ttl), ok: e.OK}
			}
			versCacheMu.Unlock()
			logger.I("[env][vers] 已载入版本列表缓存 %d 项", len(disk.Entries))
		}
	}
	if loadFailed {
		versCacheLoadFailed = true
		return
	}
	versCacheRead = true
}

// versCachePersist 原子落盘（临时文件 + rename）。失败只记日志：
// 缓存写不进去只是下次多一次网络请求，不影响功能。
//
// 若本次运行未能成功加载既有缓存，直接跳过写入：用「内存里只有当前这一项」的
// 状态覆盖磁盘，等于把缓存清空，下次启动会并发打上游并撞匿名限额。
func versCachePersist() {
	versLoadMu.Lock()
	skip := versCacheLoadFailed
	versLoadMu.Unlock()
	if skip {
		logger.W("[env][vers] 既有缓存加载失败，跳过写入以免清空磁盘缓存")
		return
	}
	versPersistMu.Lock()
	defer versPersistMu.Unlock()

	versCacheMu.RLock()
	disk := versCacheDisk{Entries: make(map[string]versCacheDiskEntry, len(versCache))}
	for k, e := range versCache {
		disk.Entries[k] = versCacheDiskEntry{Versions: e.vs, FetchedAt: e.fetchedAt.UnixMilli(), OK: e.ok}
	}
	versCacheMu.RUnlock()

	b, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return
	}
	path := versCacheFilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		logger.W("[env][vers] 创建缓存目录失败: %v", err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		logger.W("[env][vers] 写入版本缓存失败: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		logger.W("[env][vers] 替换版本缓存失败: %v", err)
		_ = os.Remove(tmp)
	}
}

// ---- 缓存访问 ----

// versCacheGet 取一项缓存（返回副本，调用方改不到内部切片）。
func versCacheGet(key string) (versCacheEntry, bool) {
	versCacheEnsureLoaded()
	versCacheMu.RLock()
	e, ok := versCache[key]
	versCacheMu.RUnlock()
	if !ok || len(e.vs) == 0 {
		return versCacheEntry{}, false
	}
	e.vs = append([]string(nil), e.vs...)
	return e, true
}

// versCachePut 写入一项缓存（内存 + 磁盘），成功拉取时顺带推事件。
func versCachePut(key string, rt Runtime, vs []string, upstream bool, now time.Time) {
	ttl := versTTL
	if !upstream {
		ttl = versFailTTL
	}
	// 抖动只加在成功项上：失败项用 10 分钟短 TTL，语义是「尽快重试」，
	// 抖成 10~12 分钟只会让这个语义变模糊；而整点全量那一波本来就是成功项。
	// 抖动把过期时刻打散后，每轮巡检通常只碰到一两个运行时。
	if upstream {
		if jitter := int64(ttl / 5); jitter > 0 {
			ttl += time.Duration(rand.Int64N(jitter))
		}
	}
	versCacheEnsureLoaded()
	versCacheMu.Lock()
	versCache[key] = versCacheEntry{
		vs:        append([]string(nil), vs...),
		fetchedAt: now,
		expired:   now.Add(ttl),
		ok:        upstream,
	}
	versCacheMu.Unlock()
	versCachePersist()
	if upstream {
		emitVersionsUpdate(rt, vs)
	}
}

// versForceMinInterval 「用户动作触发的强制刷新」的最小间隔。
//
// 强制刷新是同步打上游的（进详情、点安装），如果用户在两三个运行时之间来回点，
// 每次切换都真的发一轮请求，就又回到「点一下冒一串网络活动」的老毛病。
// 两分钟内刚拉过就直接用缓存——这个窗口内上游也不会有新版本。
const versForceMinInterval = 2 * time.Minute

// ForceRefreshVersions 忽略 TTL 立即拉一次上游版本列表，并同步返回结果。
//
// 用于「用户主动要求知道最新」的两个场景：进入某个运行时详情、点安装/更新。
// 与 AvailableVersions 的区别是不走「先给旧值 + 后台刷新」，而是等这次拉取完成
// （失败时退回缓存或内置清单），调用方拿到的就是本次的结果。
func ForceRefreshVersions(rt Runtime, sourceID, custom string) []string {
	def := registry[rt]
	key := versCacheKey(rt, sourceID, custom)
	if def.versURL == "" || def.versParse == nil {
		// 没有上游版本源（外部程序类）时按普通读路径处理。
		return AvailableVersions(rt, sourceID, custom)
	}
	if e, ok := versCacheGet(key); ok && len(e.vs) > 0 && time.Since(e.fetchedAt) < versForceMinInterval {
		return e.vs
	}
	vs, upstream := fetchUpstreamVersions(rt)
	// 这次没拉到上游：已有的真实列表比内置兜底清单准，保留它，只把 TTL 压成
	// 失败短 TTL（10 分钟）让后台稍后重试——直接拿兜底清单覆盖会把用户手上
	// 「能装的最新版」换成一份可能滞后半年的静态清单。
	if !upstream {
		if e, ok := versCacheGet(key); ok && len(e.vs) > 0 {
			versCachePut(key, rt, e.vs, false, time.Now())
			return e.vs
		}
	}
	if len(vs) == 0 {
		if e, ok := versCacheGet(key); ok {
			return e.vs
		}
		return nil
	}
	versCachePut(key, rt, vs, upstream, time.Now())
	return vs
}

// ---- 后台刷新 ----

// refreshVersions 立即重新拉取某运行时的版本列表并写缓存。
// 同一 key 已有拉取在飞时直接返回，避免后台巡检与页面查询重复打上游。
func refreshVersions(rt Runtime, sourceID, custom string) {
	def := registry[rt]
	if def.versURL == "" || def.versParse == nil {
		return
	}
	key := versCacheKey(rt, sourceID, custom)
	versCacheEnsureLoaded()
	versCacheMu.Lock()
	if versInflight[key] {
		versCacheMu.Unlock()
		return
	}
	versInflight[key] = true
	versCacheMu.Unlock()
	defer func() {
		versCacheMu.Lock()
		delete(versInflight, key)
		versCacheMu.Unlock()
	}()

	vs, upstream := fetchUpstreamVersions(rt)
	if len(vs) == 0 {
		return
	}
	versCachePut(key, rt, vs, upstream, time.Now())
}

// StartVersionRefresher 启动后台版本列表刷新：启动后先补一遍，之后每
// versRefreshInterval 巡检一次，只刷新已过期的运行时。
//
// quit 关闭即退出。**阻塞到退出才返回**：它由 AppService.StartModule 在独立
// 协程里调用，这样「设置里关掉环境版本检查」才能真的停掉这条循环，
// 而不是只把统计藏起来、后台继续每小时联网。
func StartVersionRefresher(quit <-chan struct{}) {
	defer logger.RecoverToLog("env:vers-refresh")
	// 稍等再开跑：让主窗口先画出来，别和应用启动时的 PATH 扫描抢网络与磁盘。
	select {
	case <-quit:
		return
	case <-time.After(4 * time.Second):
	}
	for {
		refreshExpiredVersions(quit)
		select {
		case <-quit:
			return
		case <-time.After(versRefreshInterval):
		}
	}
}

// refreshExpiredVersions 把「没缓存或已过期」的运行时逐个补拉一次。
func refreshExpiredVersions(quit <-chan struct{}) {
	now := time.Now()
	var targets []Runtime
	for _, rt := range runtimeOrder {
		def := registry[rt]
		if def.versURL == "" || def.versParse == nil {
			continue
		}
		if e, ok := versCacheGet(versCacheKey(rt, "", "")); ok && now.Before(e.expired) {
			continue
		}
		targets = append(targets, rt)
	}
	if len(targets) == 0 {
		return
	}
	logger.I("[env][vers] 后台刷新 %d 个运行时的版本列表", len(targets))

	sem := make(chan struct{}, versRefreshWorkers)
	var wg sync.WaitGroup
	for _, rt := range targets {
		select {
		case <-quit:
			wg.Wait()
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(rt Runtime) {
			defer wg.Done()
			defer func() { <-sem }()
			refreshVersions(rt, "", "")
		}(rt)
	}
	wg.Wait()
}
