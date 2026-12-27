package env

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/internal/sysutil"
)

// Install 一个已安装的运行时节（便携目录或系统 PATH 上检测到的）
type Install struct {
	Version string `json:"version"`
	Scope   string `json:"scope"`  // "portable" 便携目录 | "system" 系统 PATH
	Path    string `json:"path"`   // 便携=目录，系统=可执行文件
	Active  bool   `json:"active"` // 是否为当前激活（环境变量指向）版本
	// InSystemPath 表示该版本的 bin 目录是否真正出现在系统 PATH（HKCU）中。
	// 由后端读取真实系统 PATH 并比对得出（含 %变量% 展开），用于列表「环境变量设置」列如实回显。
	InSystemPath bool   `json:"inSystemPath"`
	Alias        string `json:"alias"` // 用户设置的别名
	Note         string `json:"note"`  // 用户设置的备注
}

// ServiceStatus 服务运行状态（nginx/redis 等支持以服务方式启动的运行时）
type ServiceStatus struct {
	Running bool `json:"running"`
	PID     int  `json:"pid"`
	Port    int  `json:"port"`
	// Ports 运行时实际侦听的全部端口，由各运行时从自身配置文件解析（见 ConfigPortsProvider）。
	// 端口不再写死为默认常量：用户改了配置（如 nginx 改 listen、caddy 改站点端口）后此处随之变化。
	// Caddy 为「两个一块显示」：首项是 admin 端口（默认 2019），其后是 Caddyfile 的站点端口。
	Ports   []int  `json:"ports"`
	Version string `json:"version"`
	// CPUPercent 相邻两次采样间隔内的 CPU 占用率（%），100% 表示占满一个逻辑核。
	// 前端每 3 秒轮询一次，故此处即「近 3 秒平均占用」。首次采样没有基线时为 null——
	// 刻意不回退成「进程启动至今的平均值」，那对刚启动的服务是误导性数字。
	CPUPercent *float64 `json:"cpuPercent"`
	// MemBytes 整个服务进程树的常驻内存合计（字节）。含 nginx worker、Ollama runner 等子进程：
	// 这类服务的实际内存大头在子进程上，只算主进程会严重低估。
	MemBytes int64 `json:"memBytes"`
	// ProcCount 进程树内的进程数，>1 表示服务派生了子进程。
	ProcCount int `json:"procCount"`
	// Health 健康探活结论（E-4）：""=非服务/无端口不判定；ok=端口可连；
	// pending=进程在但端口没监听（启动中或配置错）。仅诊断用，不改 running 语义。
	Health string `json:"health"`
	// HealthDetail pending 时的一句中文诊断，前端放状态徽标 title。
	HealthDetail string `json:"healthDetail"`
}

// RuntimeAdapter 单一受管运行时的统一接口。支持多版本：安装落到 runtime/<rt>/<version>，
// 检测同时覆盖便携目录与系统 PATH（修复「本机已装但提示未安装」）。
type RuntimeAdapter interface {
	Kind() Runtime
	DisplayName() string
	SupportedPlatforms() []string
	Recommended() []string
	InstalledVersions() []Install
	ExeFor(version string) string
	Install(ctx context.Context, version string, cb InstallCallback) error
	// DeleteVersion 删除某已安装版本（便携目录）。系统 PATH 上的版本通常无法在此删除，返回错误。
	DeleteVersion(version string) error
	// DetectArgs 返回导入外部安装时探测版本号所用的命令行参数（如 []string{"--version"}）。
	// 返回空切片表示该运行时不可通过版本探测导入（如 FTPDMIN 无 --version 且启动即服务）。
	DetectArgs() []string
	// ParseVersion 将 DetectArgs 探测到的标准输出解析为纯版本号（如 "7.4.0"）。
	// 解析失败时返回 error（导入流程据此拒绝无法识别的目录）。
	ParseVersion(output string) (string, error)
}

// ActiveEnvProvider 可选能力：某版本被设为「环境变量指向」时，除把其 bin 注册进 PATH 外，
// 还需额外写入的用户级环境变量。
//
// 用于把「按版本隔离」从 QuickDock 内部调用延伸到用户终端：Go 默认所有版本共享同一份
// $HOME/go/env，仅注册 PATH 不足以让终端里的 go 用上版本专属配置，故需一并写入 GOPATH/GOENV。
// 返回 nil/空表示该版本无需额外变量（会被清除）。
type ActiveEnvProvider interface {
	ActiveEnvVars(version string) map[string]string
}

// ExtraPathProvider 可选能力：除主 bin 目录外，还需一并注册进系统 PATH 的目录。
//
// 典型是 Git for Windows：它自带 usr/bin（uname/tail/sort 等 Unix 工具），构建脚本常直接
// 调用，只注册 cmd/ 会让这些脚本报 "uname: not found"。
// 目录与版本无关（运行时级），激活时注册、取消激活时一并移除。
type ExtraPathProvider interface {
	ExtraPathDirs() []string
}

// ServiceController 可选能力：以服务方式启动/停止并查询运行状态（nginx/redis 实现）。
type ServiceController interface {
	Start(ctx context.Context, version string, onLog func(string)) error
	Stop(version string) error
	Status(version string) ServiceStatus
	DefaultPort() int
}

// RuntimeInfo 提供给前端的运行时概览
type RuntimeInfo struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Group          string       `json:"group"` // 分组：language / network / database / middleware / ai / tool / special
	Platforms      []string     `json:"platforms"`
	Recommended    []string     `json:"recommended"` // 兜底可下载版本（拉取失败时使用）
	Installed      []Install    `json:"installed"`   // 已装版本列表（可多个）
	Sources        []SourceInfo `json:"sources"`
	ActiveSource   string       `json:"activeSource"`
	HasService     bool         `json:"hasService"`     // 是否支持服务启停/状态监听
	HasLog         bool         `json:"hasLog"`         // 是否支持运行日志查询（实现 LogProvider）
	WebConsolePort int          `json:"webConsolePort"` // Web 管理后台端口（0=无，实现 WebConsoleProvider）
	Enabled        bool         `json:"enabled"`        // 是否设为「常驻」（期望状态，由监督器保证运行）
	SingleVersion  bool         `json:"singleVersion"`  // 单版本语义：装新版本即原地覆盖，前端据此隐藏版本下拉框
}

type SourceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// linkEntry 用户「导入已有安装」时登记的外部目录（不复制文件，仅记录路径以便查看/切换）。
type linkEntry struct {
	Version string `json:"version"`
	Dir     string `json:"dir"` // 外部安装目录（其下含 exe 与配套文件）
}

// Manager 环境管理门面：聚合各运行时 adapter，供 AppService 调用。
type Manager struct {
	// adaptersMu 保护 adapters 表的替换（RebuildAdapters 会整表换掉）。
	// 读取方（adapter()）持读锁，避免与替换并发导致 map 读写竞争。
	adaptersMu sync.RWMutex
	adapters   map[Runtime]RuntimeAdapter
	// links 记录用户导入的外部安装目录（按运行时），loadLinks/saveLinks 持久化到 env/links.json
	linksMu sync.RWMutex
	links   map[Runtime][]linkEntry
	// detectCache 缓存真实检测出的已装版本（detect_cache.go），List/InstalledVersions 读缓存
	// 避免每次 spawn exe 探测版本；RefreshDetected 在触发点重扫并持久化到 env/detected.json
	detectMu    sync.RWMutex
	detectCache map[Runtime][]Install
	// enabled 记录各运行时的「期望常驻状态」（opt-in，默认关闭），持久化到 env/states.json。
	// 开启即表示用户希望该服务常驻：启动对账拉起 + 看门狗掉线自愈。
	enabledMu sync.RWMutex
	enabled   map[Runtime]bool
	// usageMu/usageSamples 记录各服务上次的累计 CPU 时间，用于跨轮询间隔求占用率增量。
	usageMu      sync.Mutex
	usageSamples map[int]usageSample
	// procSnap/procSnapAt 全机进程快照的短时缓存：同一轮轮询会逐运行时各查一次状态，
	// 没有这层缓存就会把整张进程表重复枚举十几遍。
	procSnapMu sync.Mutex
	procSnap   []sysutil.ProcStat
	procSnapAt time.Time
	// installMu 每运行时一把安装锁，防止「环境页安装」与「下载页自动安装」同时
	// 对同一运行时动手：两者会共写同一个 zip、互删暂存目录，装出来的东西半新半旧。
	// 用 TryLock 而非 Lock：重复请求应立刻回「正在安装」，而不是排队等到前一次跑完
	// （一次安装可能是 1.4 GB，排队等待在界面上表现为卡死）。
	installMuMu sync.Mutex
	installMu   map[Runtime]*sync.Mutex
	// installCancel 记录进行中安装的取消函数，供「取消安装」入口调用。
	// 与 installMu 共用 installMuMu 保护（写入口径都在安装开始/结束时）。
	installCancel map[Runtime]context.CancelFunc
}

// runtimeOrder 运行时固定展示顺序
var runtimeOrder = []Runtime{RuntimeNode, RuntimePHP, RuntimeGo, RuntimeBun, RuntimeErlang, RuntimeRedis, RuntimeNginx, RuntimeGit, RuntimeCaddy, RuntimeTraefik, RuntimeComposer,
	RuntimeFFmpeg, RuntimePython, RuntimeApache, RuntimeMemcached, RuntimeMariaDB, RuntimeMySQL, RuntimePostgreSQL, RuntimeMongoDB,
	RuntimeMailpit, RuntimeMinIO, RuntimeRabbitMQ, RuntimeFrpc, RuntimeFTP, RuntimeWebDAV, RuntimeGh, RuntimeMkcert, RuntimeOllama, RuntimeStrata, RuntimeJDK, RuntimeMCP, RuntimeEverything, RuntimeAria2, RuntimeOpenList, RuntimeOCR, RuntimeASR}

// aria2 与其它工具一样在环境管理侧栏暴露（tool 分组、单版本）：安装、启停、
// 常驻开关都走环境管理那套，下载器页只是它的任务门面，一键启用复用同一适配器。

// newAdapters 创建全部运行时适配器。
//
// 必须由函数生成而非在 NewManager 里内联：数据目录迁移后需要重建整张表——
// 多数适配器（如 RedisRuntime）在构造时把 baseDir 固化成当时的
// platform.DefaultDataDir()，迁移后不重建就会继续往旧目录装东西。
func newAdapters() map[Runtime]RuntimeAdapter {
	return map[Runtime]RuntimeAdapter{
		RuntimeNode:       NewNodeRuntime(),
		RuntimePHP:        NewPHPRuntime(),
		RuntimeGo:         NewGoRuntime(),
		RuntimeRedis:      NewRedisRuntime(),
		RuntimeNginx:      NewNginxRuntime(),
		RuntimeGit:        NewGitRuntime(),
		RuntimeCaddy:      NewCaddyRuntime(),
		RuntimeComposer:   NewComposerRuntime(),
		RuntimeFFmpeg:     NewFFmpegRuntime(),
		RuntimePython:     NewPythonRuntime(),
		RuntimeApache:     NewApacheRuntime(),
		RuntimeMemcached:  NewMemcachedRuntime(),
		RuntimeMariaDB:    NewMariaDBRuntime(),
		RuntimeMySQL:      NewMySQLRuntime(),
		RuntimePostgreSQL: NewPostgresRuntime(),
		RuntimeMongoDB:    NewMongoRuntime(),
		RuntimeMailpit:    NewMailpitRuntime(),
		RuntimeMinIO:      NewMinioRuntime(),
		RuntimeFrpc:       NewFrpcRuntime(),
		RuntimeFTP:        NewFTPRuntime(),
		RuntimeGh:         NewGhRuntime(),
		RuntimeBun:        NewBunRuntime(),
		RuntimeErlang:     NewErlangRuntime(),
		RuntimeJDK:        NewJDKRuntime(),
		RuntimeTraefik:    NewTraefikRuntime(),
		RuntimeMkcert:     NewMkcertRuntime(),
		RuntimeRabbitMQ:   NewRabbitMQRuntime(),
		RuntimeOllama:     NewOllamaRuntime(),
		RuntimeStrata:     NewStrataRuntime(),
		RuntimeMCP:        NewMCPRuntime(),
		RuntimeWebDAV:     NewWebDAVRuntime(),
		RuntimeEverything: NewEverythingRuntime(),
		RuntimeAria2:      NewAria2Runtime(),
		RuntimeOpenList:   NewOpenListRuntime(),
		RuntimeOCR:        NewOCRRuntime(),
		RuntimeASR:        NewASRRuntime(),
	}
}

func NewManager() *Manager {
	m := &Manager{
		adapters:     newAdapters(),
		links:        map[Runtime][]linkEntry{},
		detectCache:  map[Runtime][]Install{},
		enabled:      map[Runtime]bool{},
		usageSamples: map[int]usageSample{},
	}
	m.loadLinks()
	m.loadDetected()
	m.loadStates()
	m.syncPHPLinks()
	return m
}

// RebuildAdapters 重建整张适配器表，使其指向当前的数据目录。
//
// 用途：数据目录迁移后调用。多数适配器在构造时把 baseDir 固化成当时的
// platform.DefaultDataDir()——不重建的话，后续「重装运行时」会装回旧目录，
// 迁移就白做了。
//
// 重建后 PHP 的导入目录链接需要重新注入（syncPHPLinks），否则 php-fpm 起不来。
func (m *Manager) RebuildAdapters() {
	m.adaptersMu.Lock()
	m.adapters = newAdapters()
	m.adaptersMu.Unlock()
	// 重建后检测缓存里的路径已失效（旧目录），清掉让它重新探测。
	m.detectMu.Lock()
	m.detectCache = map[Runtime][]Install{}
	m.detectMu.Unlock()
	m.syncPHPLinks()
}

// linksFile 返回 links 持久化文件路径（env/links.json）。
func (m *Manager) linksFile() string {
	return filepath.Join(platform.DefaultDataDir(), "env", "links.json")
}

func (m *Manager) loadLinks() {
	data, err := os.ReadFile(m.linksFile())
	if err != nil {
		return
	}
	var tmp map[Runtime][]linkEntry
	if json.Unmarshal(data, &tmp) == nil {
		m.linksMu.Lock()
		m.links = tmp
		m.linksMu.Unlock()
	}
}

// snapshotLinksLocked 在调用方已持有 linksMu（读或写）时返回 links 的深拷贝：
// map 与每个运行时的条目切片都不与 live 数据共享底层数组，使解锁后序列化/遍历不再触碰
// live map，避免与持写锁的写入方（removeLink/ImportVersion）并发触发
// concurrent map read and map write（runtime fatal error，不可 recover）。
func (m *Manager) snapshotLinksLocked() map[Runtime][]linkEntry {
	out := make(map[Runtime][]linkEntry, len(m.links))
	for rt, entries := range m.links {
		out[rt] = append([]linkEntry(nil), entries...)
	}
	return out
}

// saveLinks 持久化 links（自行取读锁）。未持锁时调用这个。
func (m *Manager) saveLinks() error {
	m.linksMu.RLock()
	defer m.linksMu.RUnlock()
	return m.saveLinksLocked()
}

// saveLinksLocked 序列化并落盘。调用方必须已持有 linksMu（读或写均可）。
// 单独拆出是因为 RWMutex 不可重入：removeLink 持写锁时不能再经 saveLinks 取读锁。
func (m *Manager) saveLinksLocked() error {
	data, err := json.MarshalIndent(m.snapshotLinksLocked(), "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.linksFile()), 0755); err != nil {
		return err
	}
	return os.WriteFile(m.linksFile(), data, 0644)
}

// linkedDir 返回某运行时某版本「导入目录」的真实路径（找到时 ok=true）。
func (m *Manager) linkedDir(rt Runtime, version string) (string, bool) {
	m.linksMu.RLock()
	defer m.linksMu.RUnlock()
	for _, l := range m.links[rt] {
		if l.Version == version {
			return l.Dir, true
		}
	}
	return "", false
}

// importExeName 返回某运行时可执行文件名（用于拼接导入目录下的 exe 路径）。
// 直接由 adapter.ExeFor 推导可执行文件名，去掉了原先维护一份「运行时→exe 名」映射的巨型 switch：
// 新增运行时只需在 adapter 实现 ExeFor 与 DetectArgs，无需再同步 importExeName。
// 返回 "" 表示该运行时不可导入（DetectArgs 为空，如 FTPDMIN）。
func (m *Manager) importExeName(rt Runtime) string {
	a, err := m.adapter(rt)
	if err != nil {
		return ""
	}
	if len(a.DetectArgs()) == 0 {
		return ""
	}
	// ExeFor 需要一个版本占位符；可执行文件名与具体版本无关，任意非空占位即可。
	return filepath.Base(a.ExeFor("0"))
}

// exeDirFor 返回某版本 bin 目录：导入版本取外部目录，其余取 adapter 约定目录。
func (m *Manager) exeDirFor(rt Runtime, version string) string {
	if dir, ok := m.linkedDir(rt, version); ok {
		return dir
	}
	a, err := m.adapter(rt)
	if err != nil {
		return ""
	}
	return filepath.Dir(a.ExeFor(version))
}

// BinDirFor 返回「项目级版本切换」在打开条目时应前置到 PATH 的 bin 目录：
// want 已安装则用它，否则回退到 ResolveVersion 的决策（激活版本 → 首个已装版本）。
// 与场景绑定复用同一套版本决策，避免绑定里写死的版本被卸载后注入一个不存在的目录。
// 运行时未知或未装任何版本时返回 ""（调用方据此跳过注入，不视为错误）。
func (m *Manager) BinDirFor(rt Runtime, want string) string {
	if _, err := m.adapter(rt); err != nil {
		return ""
	}
	ver, err := m.ResolveVersion(rt, want)
	if err != nil {
		return ""
	}
	return m.exeDirFor(rt, ver)
}

// ConfigPathFor 返回某运行时某版本的配置文件绝对路径；该运行时未实现 ConfigProvider 时返回错误。
// 供站点配置生成（把 include 片段放到配置文件同级目录）定位落盘位置。
func (m *Manager) ConfigPathFor(rt Runtime, version string) (string, error) {
	a, err := m.adapter(rt)
	if err != nil {
		return "", err
	}
	p, ok := a.(ConfigProvider)
	if !ok {
		return "", fmt.Errorf("%s 不支持配置文件", a.DisplayName())
	}
	path := p.ConfigPath(version)
	if path == "" {
		return "", fmt.Errorf("%s 未定义配置文件路径", a.DisplayName())
	}
	return path, nil
}

// scopeFor 返回某版本 scope：导入版本为 "linked"，其余取 adapter 判定。
func (m *Manager) scopeFor(rt Runtime, version string) string {
	if _, ok := m.linkedDir(rt, version); ok {
		return "linked"
	}
	a, err := m.adapter(rt)
	if err != nil {
		return ""
	}
	// 优先查检测结果缓存（无 spawn），缓存未命中（外部新装的版本）再兜底真实扫描
	for _, ins := range m.cachedInstalls(rt) {
		if ins.Version == version {
			return ins.Scope
		}
	}
	for _, ins := range a.InstalledVersions() {
		if ins.Version == version {
			return ins.Scope
		}
	}
	return ""
}

// mergeLinks 将用户导入的外部目录作为 installed 项追加（scope=linked）。
func (m *Manager) mergeLinks(rt Runtime, installs []Install) []Install {
	m.linksMu.RLock()
	// 持锁内拷贝出独立切片：解锁后再遍历会触碰 live 底层数组，
	// 而 removeLink 可能同时持写锁改写它。
	lk := append([]linkEntry(nil), m.links[rt]...)
	m.linksMu.RUnlock()
	for _, l := range lk {
		installs = append(installs, Install{Version: l.Version, Scope: "linked", Path: l.Dir})
	}
	return installs
}

// linksToMap 把 linkEntry 列表压成 version→dir 映射，便于注入到具体运行时适配器。
func linksToMap(entries []linkEntry) map[string]string {
	m := make(map[string]string, len(entries))
	for _, e := range entries {
		m[e.Version] = e.Dir
	}
	return m
}

// syncPHPLinks 把导入版 PHP 目录同步给 PHPRuntime，使其也能以 php-fpm 方式启停（自行取读锁）。
func (m *Manager) syncPHPLinks() {
	m.linksMu.RLock()
	defer m.linksMu.RUnlock()
	m.syncPHPLinksLocked()
}

// syncPHPLinksLocked 同 syncPHPLinks，但调用方必须已持有 linksMu（读或写均可）。
// 单独拆出是因为 RWMutex 不可重入：removeLink 持写锁时不能再经 syncPHPLinks 取读锁。
func (m *Manager) syncPHPLinksLocked() {
	if p, ok := m.lookupAdapter(RuntimePHP).(*PHPRuntime); ok {
		p.SetLinkedDirs(linksToMap(m.links[RuntimePHP]))
	}
}

// lookupAdapter 取适配器（加读锁）。
//
// 所有对 m.adapters 的直接访问都必须经由本方法或 adapter()——
// RebuildAdapters 会整表替换，直接访问会与替换产生 map 读写竞争（Go 会直接 panic）。
func (m *Manager) lookupAdapter(rt Runtime) RuntimeAdapter {
	m.adaptersMu.RLock()
	defer m.adaptersMu.RUnlock()
	return m.adapters[rt]
}

func (m *Manager) adapter(rt Runtime) (RuntimeAdapter, error) {
	a := m.lookupAdapter(rt)
	if a == nil {
		return nil, fmt.Errorf("不支持的运行时: %s", rt)
	}
	return a, nil
}

// EverythingRuntime 返回 Everything 引擎实例（未启用时返回 nil）。
// 供 facade / MCP / 命令面板等需要 Everything 专属能力的调用方取用。
func (m *Manager) EverythingRuntime() *EverythingRuntime {
	if e, ok := m.lookupAdapter(RuntimeEverything).(*EverythingRuntime); ok {
		return e
	}
	return nil
}

// OpenListRuntime 返回网盘网关实例（未注册时返回 nil）。
// 供 services/netdisk 取网关端口、管理员密码与安装位置 —— 这些信息的归属方是本包，
// 让调用方自己去拼 runtime/openlist 路径会出现第二份「网盘数据在哪」的答案。
func (m *Manager) OpenListRuntime() *OpenListRuntime {
	if r, ok := m.lookupAdapter(RuntimeOpenList).(*OpenListRuntime); ok {
		return r
	}
	return nil
}

// MCPRuntime 返回内置 MCP 服务适配器（未注册时返回 nil）。
// 供 services/mcp 把面板设置写回 config.json —— 等级这类配置的归属方是本包，
// 让调用方自己去拼 runtime/mcp 路径会出现第二份「配置在哪」的答案。
func (m *Manager) MCPRuntime() *MCPRuntime {
	if r, ok := m.lookupAdapter(RuntimeMCP).(*MCPRuntime); ok {
		return r
	}
	return nil
}

// EverythingReady 报告 Everything 检索「能力就绪」：已装 + es.exe 在位 + 进程在跑。
// 走带 TTL 的缓存版（见 EverythingRuntime.IsAvailableCached）：这个判定挂在工具装配路径上，
// 每轮对话都会问一次，不能每次都枚举进程。file_search 靠它决定挂不挂。
func (m *Manager) EverythingReady() bool {
	e := m.EverythingRuntime()
	if e == nil {
		return false
	}
	return e.IsAvailableCached()
}

// List 返回所有运行时概览（顺序：Node → PHP → Go → Redis → Nginx → Git）。
// 已装版本读检测结果缓存（detect_cache.go），不做真实探测——真实探测由触发点
// （启动后台扫描/导入/安装/删除）执行并重新保存，保证本方法毫秒级返回、前端列表不闪。
func (m *Manager) List() []RuntimeInfo {
	// 系统 PATH 只读取一次（注册表读操作），供所有运行时复用，避免 List 遍历 6 个运行时时重复读注册表。
	pathVal, _ := sysReadPath()
	entries := splitSystemPath(pathVal)
	var out []RuntimeInfo
	for _, rt := range runtimeOrder {
		a := m.lookupAdapter(rt)
		var si []SourceInfo
		for _, s := range ListSources(rt) {
			si = append(si, SourceInfo{ID: s.ID, Name: s.Name})
		}
		_, hasSvc := a.(ServiceController)
		_, hasLog := a.(LogProvider)
		wcPort := 0
		if wp, ok := a.(WebConsoleProvider); ok {
			wcPort = wp.WebConsolePort("")
		}
		installed := m.mergeLinks(rt, m.cachedInstalls(rt))
		out = append(out, RuntimeInfo{
			ID:             string(rt),
			Name:           a.DisplayName(),
			Group:          registry[rt].group,
			Platforms:      orEmpty(a.SupportedPlatforms()),
			Recommended:    orEmpty(a.Recommended()),
			Installed:      orEmpty(mergeMeta(rt, installed, activeVersion(rt), entries)),
			Sources:        orEmpty(si),
			ActiveSource:   ActiveSource(rt),
			HasService:     hasSvc,
			HasLog:         hasLog,
			WebConsolePort: wcPort,
			Enabled:        m.Enabled(rt),
			SingleVersion:  registry[rt].singleVersion,
		})
	}
	return out
}

// mergeMeta 将用户元数据（激活版本/别名/备注）合并进已安装版本列表，
// 并计算每个版本是否真正注册进系统 PATH（InSystemPath）。
// active 为该运行时当前激活版本，entries 为已展开+Clean 的系统 PATH 目录集合（调用方一次性算好传入，
// 避免 List 遍历 6 个运行时时重复读注册表）。
func mergeMeta(rt Runtime, installs []Install, active string, entries map[string]bool) []Install {
	for i := range installs {
		vm := versionMetaOf(rt, installs[i].Version)
		installs[i].Alias = vm.Alias
		installs[i].Note = vm.Note
		installs[i].Active = active != "" && active == installs[i].Version
		installs[i].InSystemPath = binInSystemPath(installs[i], entries)
	}
	return installs
}

// binDirOf 返回某安装版本的 bin 目录：便携=Path 本身；系统=可执行文件所在目录。
func binDirOf(ins Install) string {
	if ins.Scope == "system" {
		return filepath.Dir(ins.Path)
	}
	return ins.Path
}

// splitSystemPath 把 PATH 原始字符串拆成已展开（%变量%→真实值）、已 Clean 的目录集合（小写键），
// 便于 O(1) 判断某个 bin 目录是否在 PATH 中。PATH 含 %USERPROFILE% 等占位符时也能正确比对。
func splitSystemPath(p string) map[string]bool {
	out := map[string]bool{}
	for _, e := range strings.Split(p, ";") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		e = expandEnvVars(e)
		out[strings.ToLower(filepath.Clean(e))] = true
	}
	return out
}

// expandEnvVars 将 Windows 风格 %VAR% 占位符替换为进程环境变量值（未知变量原样保留）。
func expandEnvVars(s string) string {
	return envVarRe.ReplaceAllStringFunc(s, func(m string) string {
		name := m[1 : len(m)-1]
		if v := os.Getenv(name); v != "" {
			return v
		}
		return m
	})
}

var envVarRe = regexp.MustCompile(`%([^%]+)%`)

// binInSystemPath 判断 ins 的 bin 目录是否出现在系统 PATH 条目集合中（大小写不敏感）。
func binInSystemPath(ins Install, entries map[string]bool) bool {
	if ins.Path == "" {
		return false
	}
	bin := binDirOf(ins)
	return entries[strings.ToLower(filepath.Clean(bin))]
}

// orEmpty 将 nil 切片转为空切片，避免 JSON 序列化为 null 导致前端数组访问报错
// （例如未安装任何版本时 InstalledVersions 返回 nil，前端 r.installed.length 会在 null 上抛错）。
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Install 安装指定运行时的指定版本（先切换下载源，再委托 adapter）。
// 等价于 InstallCtx(context.Background(), ...)：调用方无法取消。
func (m *Manager) Install(rt Runtime, version, sourceID, custom string, cb InstallCallback) error {
	return m.InstallCtx(context.Background(), rt, version, sourceID, custom, cb)
}

// InstallCtx 同 Install，但整个流程受 parent 控制：parent 取消时下载与解压都会尽快中断。
// 取消后不保留任何半装文件（解压会删掉写了一半的目标文件），下次可重新安装。
func (m *Manager) InstallCtx(parent context.Context, rt Runtime, version, sourceID, custom string, cb InstallCallback) error {
	// 单版本运行时（aria2/git/ollama 等）允许调用方不传版本：用 registry 推荐版本兜底，
	// 避免前端 EnvList 尚未回填 recommended 时被「版本号为空」拦下。未知运行时仍会
	// 在 validateVersion 处照常报错（Versions 对未知运行时返回空清单）。
	if version == "" {
		if vs := Versions(rt); len(vs) > 0 {
			version = vs[0]
		}
	}
	if err := validateVersion(version); err != nil {
		return err
	}
	a, err := m.adapter(rt)
	if err != nil {
		return err
	}
	// 同一运行时同一时刻只允许一个安装流程。两个入口（环境页 / 下载页自动安装）都会
	// 走到这里，没有互斥时会互删暂存目录、共写同一个 zip，结果是装出半套文件。
	lock := m.installLock(rt)
	if !lock.TryLock() {
		return fmt.Errorf("%s 正在安装中，请等待当前安装完成", DisplayName(rt))
	}
	defer lock.Unlock()
	// 注册取消函数：CancelInstall 拿到它即可让下载/解压中途停下。
	// 这里用独立 ctx 而不是 parent，是为了让「安装页取消」与「调用方超时」两条路都能触发。
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	m.setInstallCancel(rt, cancel)
	defer m.clearInstallCancel(rt)
	if sourceID != "" {
		SetActiveSource(rt, sourceID)
	}
	if custom != "" {
		SetCustomSource(rt, custom)
	}
	if err := a.Install(ctx, version, cb); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return fmt.Errorf("%w: %v", ErrInstallCanceled, cerr)
		}
		return err
	}
	// 安装完成后重扫并重新保存检测结果，列表立即含新版本（触发点之一）
	m.RefreshDetected(rt)

	// 首次安装自动注册到系统 PATH：装完即可在终端里使用，不必再手动点「设置环境变量」。
	// 已存在激活版本时不改动，避免覆盖用户显式选择的版本。
	if activeVersion(rt) == "" {
		target := m.installedVersionFor(rt, version)
		if e := m.SetActive(rt, target); e != nil {
			logger.W("[env] %s %s 安装后自动注册 PATH 失败: %v", rt, target, e)
		} else if cb.OnLog != nil {
			cb.OnLog("已注册到系统 PATH（新开终端生效）")
		}
	}
	return nil
}

// installLock 取（必要时创建）某运行时的安装互斥锁。
func (m *Manager) installLock(rt Runtime) *sync.Mutex {
	m.installMuMu.Lock()
	defer m.installMuMu.Unlock()
	if m.installMu == nil {
		m.installMu = make(map[Runtime]*sync.Mutex, len(runtimeOrder))
	}
	l, ok := m.installMu[rt]
	if !ok {
		l = &sync.Mutex{}
		m.installMu[rt] = l
	}
	return l
}

// setInstallCancel 登记某运行时当前安装流程的取消函数。
func (m *Manager) setInstallCancel(rt Runtime, cancel context.CancelFunc) {
	m.installMuMu.Lock()
	defer m.installMuMu.Unlock()
	if m.installCancel == nil {
		m.installCancel = make(map[Runtime]context.CancelFunc, 4)
	}
	m.installCancel[rt] = cancel
}

// clearInstallCancel 安装结束时摘掉取消函数（只在仍指向自己时删，避免误删下一次的）。
func (m *Manager) clearInstallCancel(rt Runtime) {
	m.installMuMu.Lock()
	defer m.installMuMu.Unlock()
	delete(m.installCancel, rt)
}

// CancelInstall 取消某运行时正在进行的安装。
// 返回是否确有安装在进行：没有在装时返回 false，调用方可据此提示用户。
func (m *Manager) CancelInstall(rt Runtime) bool {
	m.installMuMu.Lock()
	cancel, ok := m.installCancel[rt]
	m.installMuMu.Unlock()
	if !ok || cancel == nil {
		return false
	}
	cancel()
	return true
}

// InstallRunning 判断某运行时当前是否有安装流程在进行（UI 据此显示/隐藏取消入口）。
func (m *Manager) InstallRunning(rt Runtime) bool {
	m.installMuMu.Lock()
	defer m.installMuMu.Unlock()
	cancel, ok := m.installCancel[rt]
	return ok && cancel != nil
}

// AvailableVersions 返回某运行时的全量可下载版本（上游拉取，失败兜底推荐列表）。
func (m *Manager) AvailableVersions(rt Runtime) []string {
	if _, err := m.adapter(rt); err != nil {
		return nil
	}
	return AvailableVersions(rt, "", "")
}

// RefreshVersions 忽略缓存有效期立即检查一次上游版本（进入运行时详情 / 点安装前）。
// 两分钟内刚拉过时直接返回缓存，避免反复切换运行时打穿上游限额。
func (m *Manager) RefreshVersions(rt Runtime) []string {
	if _, err := m.adapter(rt); err != nil {
		return nil
	}
	return ForceRefreshVersions(rt, "", "")
}

// InstalledVersions 返回某运行时已安装的全部版本（便携 + 系统 + 导入目录，已合并别名/备注/激活状态）。
// 读检测结果缓存，与 List 同源。
func (m *Manager) InstalledVersions(rt Runtime) ([]Install, error) {
	if _, err := m.adapter(rt); err != nil {
		return nil, err
	}
	pathVal, _ := sysReadPath()
	entries := splitSystemPath(pathVal)
	return mergeMeta(rt, m.mergeLinks(rt, m.cachedInstalls(rt)), activeVersion(rt), entries), nil
}

// activeEnvProvider 取某运行时实现的可选能力 ActiveEnvProvider，未实现则返回 nil。
func (m *Manager) activeEnvProvider(rt Runtime) ActiveEnvProvider {
	a, err := m.adapter(rt)
	if err != nil {
		return nil
	}
	p, _ := a.(ActiveEnvProvider)
	return p
}

// applyActiveEnvVars 同步「激活版本」所需的额外用户级环境变量（见 ActiveEnvProvider）。
// version 为空即清除（各键写空值 → 删除）。写入失败不阻断激活流程：PATH 已注册，
// 缺少这些变量只是退回默认行为，不该让整个激活失败。
func (m *Manager) applyActiveEnvVars(rt Runtime, version string) {
	p := m.activeEnvProvider(rt)
	if p == nil {
		return
	}
	for name, val := range p.ActiveEnvVars(version) {
		if err := sysSetEnvVar(name, val); err != nil {
			logger.W("[env] 写入环境变量 %s 失败（可忽略）: %v", name, err)
		}
	}
}

// pathDirsFor 返回某版本激活时要注册进 PATH 的全部目录：主 bin 目录 + 运行时额外目录。
func (m *Manager) pathDirsFor(rt Runtime, version string) []string {
	var dirs []string
	if d := m.exeDirFor(rt, version); d != "" {
		dirs = append(dirs, d)
	}
	a, err := m.adapter(rt)
	if err == nil {
		if p, ok := a.(ExtraPathProvider); ok {
			for _, d := range p.ExtraPathDirs() {
				if d != "" {
					dirs = append(dirs, d)
				}
			}
		}
	}
	return dirs
}

// registerRuntimePaths / unregisterRuntimePaths 成对处理 pathDirsFor 的全部目录。
func (m *Manager) registerRuntimePaths(rt Runtime, version string) error {
	for _, d := range m.pathDirsFor(rt, version) {
		if e := sysRegisterPath(d); e != nil {
			return fmt.Errorf("写入系统环境变量失败: %w", e)
		}
	}
	return nil
}

func (m *Manager) unregisterRuntimePaths(rt Runtime, version string) {
	for _, d := range m.pathDirsFor(rt, version) {
		_ = sysUnregisterPath(d)
	}
}

// installedVersionFor 安装后按目录反查登记列表里实际使用的版本号。
// 部分运行时安装时用的是完整版本串（Git 的 2.45.0.windows.1），而登记列表剥掉了后缀
// （2.45.0）；直接用安装串写激活元数据，列表里就看不出激活状态。
func (m *Manager) installedVersionFor(rt Runtime, version string) string {
	dir := m.exeDirFor(rt, version)
	if dir == "" {
		return version
	}
	installs, err := m.InstalledVersions(rt)
	if err != nil {
		return version
	}
	want := filepath.Clean(dir)
	for _, ins := range installs {
		if ins.Path != "" && strings.EqualFold(filepath.Clean(ins.Path), want) {
			return ins.Version
		}
	}
	return version
}

// RebindRuntime 把指定运行时的「环境变量指向」重新注册到当前数据目录下的安装。
//
// 与 ReinstallRuntime 的区别：不下载任何东西。数据目录迁移改成「整体打包搬运」后，
// 运行时本体（便携 Go/Node/Git、模块缓存、依赖树）已经随压缩包搬到新目录了，
// 这里只需要把「哪个版本处于激活状态」重新写一遍环境变量：
//   - PATH 条目（旧目录的 bin → 新目录的 bin）
//   - 版本专属变量（Go 的 GOPATH / GOENV）
//
// 前置条件：调用方必须先 RebuildAdapters()——适配器的 baseDir 在构造时被固化成当时的
// platform.DefaultDataDir()，不重建的话算出来的还是旧目录路径。
//
// version 为空时用当前激活版本；没有激活版本则视为无事可做。
func (m *Manager) RebindRuntime(runtimeID, version string) error {
	rt := Runtime(runtimeID)
	if version == "" {
		version = activeVersion(rt)
		if version == "" {
			return nil // 没有激活版本，不涉及环境变量
		}
	}
	// 系统 PATH 上的版本（用户自己装在系统里的）不受数据目录影响，不用管。
	if m.scopeFor(rt, version) == "system" {
		return nil
	}
	// rebindActive 会：注册新路径 → 移除旧版本路径 → 写版本专属变量 → 更新激活元数据。
	// 迁移前后版本号通常相同（go 1.27.2 → go 1.27.2），所以不能用 SetActive
	// （它在版本号没变时会跳过重新注册），必须走 rebindActive 这条无条件重绑的路径。
	return m.rebindActive(rt, version)
}

// ReinstallRuntime 重新下载并安装指定运行时的指定版本。
//
// 用途：运行时缺失时重新下载并安装到当前数据目录。
// 数据目录迁移已改为「整体打包搬运」，迁移流程不再调用本方法（见 RebindRuntime）。
//
// version 为空时用该运行时的推荐版本。sourceID 为空时沿用当前下载源。
func (m *Manager) ReinstallRuntime(runtimeID, version string) error {
	rt := Runtime(runtimeID)
	if version == "" {
		version = Versions(rt)[0]
	}
	cb := InstallCallback{}
	if err := m.Install(rt, version, "", "", cb); err != nil {
		return err
	}
	// 装完后确保激活状态指向新目录里的这份（迁移前激活的是旧目录里的版本）。
	//
	// 注意不能直接调 SetActive：它在「版本号没变」时会跳过重新注册——
	// 而迁移场景恰恰是版本号相同、路径变了（go 1.27.2 → 新的 1.27.2），
	// 结果 PATH 仍指向旧目录，等于没迁移。故这里显式走「先注销旧的、再注册新的」。
	if m.scopeFor(rt, version) != "system" {
		if err := m.rebindActive(rt, version); err != nil {
			return err
		}
	}
	return nil
}

// rebindActive 把激活版本重新绑定到当前目录下的安装（数据目录迁移后用）。
//
// 与 SetActive 的区别：不看「版本号是否变化」，而是无条件重新注册路径——
// 迁移前后版本号往往相同但实际路径已变（旧的在新目录、新的是刚下载的），
// 按版本号判断会漏掉重新注册，PATH 会继续指向旧目录。
//
// 顺序：先写新路径，再移除旧路径——反过来会让用户在切换过程中出现「两条都没有」的窗口。
func (m *Manager) rebindActive(rt Runtime, version string) error {
	prev := activeVersion(rt)
	if m.scopeFor(rt, version) != "system" {
		if e := m.registerRuntimePaths(rt, version); e != nil {
			return e
		}
	}
	if prev != "" && prev != version && m.scopeFor(rt, prev) != "system" {
		m.unregisterRuntimePaths(rt, prev)
	}
	// 同步版本专属的环境变量（Go 的 GOPATH/GOENV 等），使终端里直接执行 go
	// 也命中新目录里的配置。
	m.applyActiveEnvVars(rt, version)
	return writeActiveMeta(rt, version)
}

// SetActive 设置某运行时的激活版本（其 bin 目录即“环境变量指向”的版本）。version=="" 清除激活。
// 副作用：将激活版本的 bin 目录写入当前用户（HKCU）的 PATH 环境变量，使系统全局可用；
// 同时把上一个激活的便携/导入版本从 PATH 移除。系统 PATH 上的版本不重复注册（其本身已在 PATH 中）。
// 若该运行时实现 ActiveEnvProvider，还会同步写入其所需的额外环境变量（如 Go 的版本专属 GOPATH/GOENV）。
func (m *Manager) SetActive(rt Runtime, version string) error {
	prev := activeVersion(rt)
	scopeOf := func(v string) string { return m.scopeFor(rt, v) }
	if version == "" {
		// 清除激活：从系统 PATH 移除旧版本 bin（含运行时额外目录），并清除额外环境变量
		if prev != "" && scopeOf(prev) != "system" {
			m.unregisterRuntimePaths(rt, prev)
		}
		m.applyActiveEnvVars(rt, "")
	} else if version != prev {
		// 设置/切换激活：先写入新版本 bin，再移除旧版本
		if scopeOf(version) != "system" {
			if e := m.registerRuntimePaths(rt, version); e != nil {
				return e
			}
		}
		if prev != "" && scopeOf(prev) != "system" {
			m.unregisterRuntimePaths(rt, prev)
		}
		// 同步版本专属的环境变量，使终端里直接执行 go 也命中该版本配置
		m.applyActiveEnvVars(rt, version)
	}
	return writeActiveMeta(rt, version)
}

// UnsetActive 取消某版本的"环境变量指向"状态：直接把该版本 bin 目录从系统 PATH 注销
// （不依赖 activeVersion 元数据，避免元数据漂移导致注销失败、PATH 中残留旧版本 bin）。
// 随后清空 active 元数据。系统 PATH 上的版本不写入过 PATH，无需注销。
func (m *Manager) UnsetActive(rt Runtime, version string) error {
	if _, err := m.adapter(rt); err != nil {
		return err
	}
	scope := m.scopeFor(rt, version)
	if scope != "system" {
		m.unregisterRuntimePaths(rt, version)
	}
	// 一并清除该运行时此前写入的额外用户级环境变量（如 Go 的版本专属 GOPATH/GOENV）
	m.applyActiveEnvVars(rt, "")
	return writeActiveMeta(rt, "")
}

// SetVersionMeta 更新某版本的别名与备注
func (m *Manager) SetVersionMeta(rt Runtime, version, alias, note string) error {
	if _, err := m.adapter(rt); err != nil {
		return err
	}
	return SetVersionMeta(rt, version, alias, note)
}

// DeleteVersion 删除某已安装版本：便携目录直接删除；导入的外部目录仅移除登记（不删用户文件）。
// 系统 PATH 上的版本无法在此删除。若删除的是当前激活的便携/导入版本，会先将其 bin 目录从系统 PATH 注销。
func (m *Manager) DeleteVersion(rt Runtime, version string, removeData bool) error {
	if err := validateVersion(version); err != nil {
		return err
	}
	if dir, ok := m.linkedDir(rt, version); ok {
		// 导入版本：仅移除登记，保留外部目录
		m.removeLink(rt, version)
		if activeVersion(rt) == version {
			_ = sysUnregisterPath(dir)
			writeActiveMeta(rt, "")
		}
		return ClearVersionMeta(rt, version)
	}
	a, err := m.adapter(rt)
	if err != nil {
		return err
	}
	if activeVersion(rt) == version {
		scope := ""
		for _, ins := range a.InstalledVersions() {
			if ins.Version == version {
				scope = ins.Scope
				break
			}
		}
		if scope == "portable" {
			_ = sysUnregisterPath(filepath.Dir(a.ExeFor(version)))
		}
	}
	// 选择性清理数据目录（仅当用户勾选 removeData，且运行时实现了 DataDirProvider）
	if removeData {
		if dd, ok := a.(DataDirProvider); ok {
			if dir := dd.DataDir(version); dir != "" {
				if rerr := os.RemoveAll(dir); rerr != nil {
					logger.W("[env] 删除数据目录失败 %s: %v", dir, rerr)
				} else {
					logger.I("[env] 已删除数据目录 %s", dir)
				}
			}
		}
	}
	if err := a.DeleteVersion(version); err != nil {
		return err
	}
	if err := ClearVersionMeta(rt, version); err != nil {
		return err
	}
	// 删除后重扫并重新保存检测结果，缓存与磁盘一致（避免已删版本从缓存复活）
	m.RefreshDetected(rt)
	return nil
}

// removeLink 从 links 中移除某运行时的某导入版本并持久化。
func (m *Manager) removeLink(rt Runtime, version string) {
	m.linksMu.Lock()
	defer m.linksMu.Unlock()
	entries := m.links[rt]
	// 新建切片而非原地过滤（entries[:0]）：原地过滤会写 entries 的底层数组，
	// 而该数组可能正被持读锁的读者遍历，造成读到撕裂数据。
	out := make([]linkEntry, 0, len(entries))
	for _, l := range entries {
		if l.Version != version {
			out = append(out, l)
		}
	}
	m.links[rt] = out
	// 已持写锁，走 Locked 版本：RWMutex 不可重入，此处再取读锁会永久死锁。
	_ = m.saveLinksLocked()
	m.syncPHPLinksLocked()
}

// ImportVersion 导入一个已存在的外部安装目录：探测其版本号后登记为 linked 安装，
// 使其出现在环境管理的版本列表中（可查看、可切换环境变量），但不复制/删除用户文件。
func (m *Manager) ImportVersion(rt Runtime, dir string) (string, error) {
	if _, err := m.adapter(rt); err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if err := validateImportDir(dir); err != nil {
		return "", err
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("目录不存在: %s", dir)
	}
	exeName := m.importExeName(rt)
	if exeName == "" {
		return "", fmt.Errorf("不支持导入该运行时: %s", rt)
	}
	// 在目录及其常见子目录中寻找可执行文件
	candidates := []string{
		filepath.Join(dir, exeName),
		filepath.Join(dir, "bin", exeName),
	}
	exePath := ""
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			exePath = c
			break
		}
	}
	if exePath == "" {
		return "", fmt.Errorf("在 %s 下未找到 %s", dir, exeName)
	}
	version, err := m.detectVersion(rt, exePath)
	if err != nil {
		return "", err
	}
	if version == "" {
		return "", fmt.Errorf("无法识别 %s 的版本号", exeName)
	}
	m.linksMu.Lock()
	// 去重：同版本已登记则跳过（避免重复列示与激活歧义），仅更新目录
	dup := false
	for i, l := range m.links[rt] {
		if l.Version == version {
			m.links[rt][i].Dir = dir
			dup = true
			break
		}
	}
	if !dup {
		m.links[rt] = append(m.links[rt], linkEntry{Version: version, Dir: dir})
	}
	m.linksMu.Unlock()
	if err := m.saveLinks(); err != nil {
		return "", err
	}
	// 导入后同步给 PHP 适配器，使其可被 php-fpm 启停
	m.syncPHPLinks()
	// 导入后触发一次真实检测并重新保存（用户要求的触发点之一），使系统 PATH 上的同运行时
	// 版本、以及缓存与磁盘尽快对齐；导入的外部目录本身经 links.json 在 List 时合并展示。
	m.RefreshDetected(rt)
	return version, nil
}

// detectVersion 运行外部 exe 探测其版本号。版本探测参数与输出解析已下沉到 adapter
// （DetectArgs / ParseVersion），此处仅负责拉起进程并调用 adapter 的解析器，
// 不再维护一份「运行时→参数/解析」的巨型 switch。
func (m *Manager) detectVersion(rt Runtime, exe string) (string, error) {
	a, err := m.adapter(rt)
	if err != nil {
		return "", err
	}
	args := a.DetectArgs()
	if len(args) == 0 {
		return "", fmt.Errorf("不支持导入该运行时: %s", rt)
	}
	// Windows GUI 进程（正式版无控制台）拉起 console 子进程会闪出黑框，必须隐藏
	cmd := sysutil.Command(exe, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("执行版本探测失败: %w", err)
	}
	return a.ParseVersion(string(out))
}

// ---- 通用配置读写（适用于实现了 ConfigProvider 的 runtime）----
// 新增一个可编辑配置的 runtime 只需让它实现 ConfigProvider（声明配置文件路径），
// 无需再各自加一对 API 与前端弹窗。

// ConfigSupport 判断某 runtime 是否具备可编辑的配置文件。
func (m *Manager) ConfigSupport(rt Runtime) bool {
	a, err := m.adapter(rt)
	if err != nil {
		return false
	}
	_, ok := a.(ConfigProvider)
	return ok
}

// ConfigGet 读取某 runtime 某版本的配置文件。
func (m *Manager) ConfigGet(rt Runtime, version string) (*RuntimeConfig, error) {
	if err := validateVersion(version); err != nil {
		return nil, err
	}
	a, err := m.adapter(rt)
	if err != nil {
		return nil, err
	}
	p, ok := a.(ConfigProvider)
	if !ok {
		return nil, fmt.Errorf("%s 不支持配置编辑", DisplayName(rt))
	}
	return ReadConfig(p, version)
}

// ConfigSet 写回某 runtime 某版本的配置文件（整体覆盖）。
func (m *Manager) ConfigSet(rt Runtime, version, raw string) error {
	if err := validateVersion(version); err != nil {
		return err
	}
	a, err := m.adapter(rt)
	if err != nil {
		return err
	}
	p, ok := a.(ConfigProvider)
	if !ok {
		return fmt.Errorf("%s 不支持配置编辑", DisplayName(rt))
	}
	return WriteConfig(p, version, raw)
}

// PHPConfigGet 读取某已装 PHP 版本的配置（php.ini 正文、禁用函数、错误日志、扩展列表）。
func (m *Manager) PHPConfigGet(rt Runtime, version string) (*PHPConfig, error) {
	if rt != RuntimePHP {
		return nil, fmt.Errorf("仅 PHP 支持配置编辑")
	}
	dir := m.exeDirFor(rt, version)
	if dir == "" {
		return nil, fmt.Errorf("未找到 PHP 版本: %s", version)
	}
	return readPHPConfig(dir)
}

// PHPConfigSet 写回某已装 PHP 版本的配置（指定字段；Raw 非空时整体覆盖 php.ini）。
func (m *Manager) PHPConfigSet(rt Runtime, version string, patch PHPConfigPatch) error {
	if rt != RuntimePHP {
		return fmt.Errorf("仅 PHP 支持配置编辑")
	}
	dir := m.exeDirFor(rt, version)
	if dir == "" {
		return fmt.Errorf("未找到 PHP 版本: %s", version)
	}
	return writePHPConfig(dir, patch)
}

// RedisConfigGet / RedisConfigSet 已废弃：Redis 实现了通用 ConfigProvider，
// 统一走 Manager.ConfigGet / ConfigSet（EnvConfigGet / EnvConfigSet），无需特化 API。

// LogProvider 可选能力：运行时可将自身运行日志（如 redis.log）提供给前端查询。
// 实现后即通过通用 Manager.LogGet 暴露，无需为每个运行时单独加一对 API。
type LogProvider interface {
	// LogGet 读取某版本的运行日志（尾部内容），用于前端日志弹窗查询。
	LogGet(version string) (string, error)
}

// LogGet 读取某运行时某版本的运行日志（仅实现了 LogProvider 的运行时可用）。
func (m *Manager) LogGet(rt Runtime, version string) (string, error) {
	a, err := m.adapter(rt)
	if err != nil {
		return "", err
	}
	p, ok := a.(LogProvider)
	if !ok {
		return "", fmt.Errorf("%s 不支持日志查询", DisplayName(rt))
	}
	return p.LogGet(version)
}

// WebConsoleProvider 可选能力：返回该运行时 Web 管理后台端口（0=无）。
// 实现后通过 RuntimeInfo.WebConsolePort 暴露给前端，运行时运行中且端口已知时显示「打开控制台」按钮。
type WebConsoleProvider interface {
	WebConsolePort(version string) int
}

// readLogTail 读取日志文件尾部最多 8KB，供各运行时实现 LogProvider 时复用（避免重复样板）。
func readLogTail(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) > 8192 {
		data = data[len(data)-8192:]
	}
	return string(data), nil
}

// ConfigValidator 可选能力：启动前对配置文件做语法校验（如 nginx -t / apache -t / caddy validate）。
// 实现后由 Manager.Start 在拉起服务前统一调用，校验失败则拦下并提示校验输出（含错误行号/原因）。
type ConfigValidator interface {
	// ValidateConfig 校验指定版本的配置，合法返回 nil，否则返回可读性错误（含出错位置/原因）。
	ValidateConfig(version string) error
}

// DataDirProvider 可选能力：返回指定版本的数据目录（如 PostgreSQL/MongoDB 的 data 目录）。
// 实现后，卸载版本时若用户勾选「同时删除数据」，Manager.DeleteVersion 会一并清理该目录。
type DataDirProvider interface {
	DataDir(version string) string
}

// SitesConfigHost 可选能力：运行时的主配置能引入 QuickDock 生成的站点片段，并支持热重载。
//
// 「站点」页生成的片段本身只是文件，必须被主配置引用才会生效 —— 这正是「配置写好了却打不开」
// 的唯一根因。实现该能力的运行时（caddy 等）由 Manager 转发下面三件事。
type SitesConfigHost interface {
	// SitesDir 存放站点片段的目录（主配置应引用它）。
	SitesDir(version string) string
	// ConfigNeedsSitesImport 主配置是否缺少对片段目录的引用（用户手写的主配置会命中）。
	ConfigNeedsSitesImport(version string) bool
	// Reload 热重载配置；运行时未在跑时为 no-op。
	Reload(version string) error
}

// SitesDirFor 返回该运行时存放站点片段的目录。
func (m *Manager) SitesDirFor(rt Runtime, version string) (string, error) {
	a, err := m.adapter(rt)
	if err != nil {
		return "", err
	}
	h, ok := a.(SitesConfigHost)
	if !ok {
		return "", fmt.Errorf("%s 不支持托管站点片段", DisplayName(rt))
	}
	return h.SitesDir(version), nil
}

// SitesConfigNeedsImport 报告主配置是否缺少对站点片段目录的引用。
// true 表示站点配置不会生效，需要用户在主配置里加一行（QuickDock 不改写用户手写的配置）。
func (m *Manager) SitesConfigNeedsImport(rt Runtime, version string) (bool, error) {
	a, err := m.adapter(rt)
	if err != nil {
		return false, err
	}
	h, ok := a.(SitesConfigHost)
	if !ok {
		return false, fmt.Errorf("%s 不支持托管站点片段", DisplayName(rt))
	}
	return h.ConfigNeedsSitesImport(version), nil
}

// ReloadRuntime 让运行中的运行时重新加载配置（站点片段增删后调用）。
// 不支持该能力的运行时返回 nil —— 站点片段与它无关，不该算失败。
func (m *Manager) ReloadRuntime(rt Runtime, version string) error {
	a, err := m.adapter(rt)
	if err != nil {
		return err
	}
	h, ok := a.(SitesConfigHost)
	if !ok {
		return nil
	}
	return h.Reload(version)
}

// Start 启动某运行时的服务（仅 nginx/redis 支持）。
func (m *Manager) Start(rt Runtime, version string, onLog func(string)) error {
	if err := validateVersion(version); err != nil {
		return err
	}
	logger.I("[env] Manager.Start rt=%s version=%s", rt, version)
	a, err := m.adapter(rt)
	if err != nil {
		return err
	}
	sc, ok := a.(ServiceController)
	if !ok {
		return fmt.Errorf("该运行时不支持服务管理")
	}
	// 启动前端口冲突检测：默认服务端口被「外部程序」占用时提前拦截，避免 bind 失败被误判 running。
	// 本会话已拉起（Ours=true）的单例场景交由运行时内部的多版本互斥逻辑处理，这里不拦截。
	if pc, perr := m.PortConflict(rt, version); perr == nil && pc.Occupied && !pc.Ours {
		who := pc.Image
		switch {
		case pc.PID != 0:
			who = fmt.Sprintf("PID %d · %s", pc.PID, pc.Image)
		case who == "":
			who = "未知程序"
		}
		return fmt.Errorf("端口 %d 已被占用（%s），无法启动 %s，请先释放该端口", pc.Port, who, a.DisplayName())
	}
	// 启动前配置校验（如 nginx -t / apache -t / caddy validate）；不通过则拦下并提示校验输出。
	if v, ok := a.(ConfigValidator); ok {
		if cerr := v.ValidateConfig(version); cerr != nil {
			return fmt.Errorf("配置校验未通过: %w", cerr)
		}
	}
	if err := sc.Start(context.Background(), version, onLog); err != nil {
		return err
	}
	if msg := m.confirmStart(a, rt, version); msg != "" {
		// 进程已经退出，留着的跟踪记录会让状态面继续显示「启动中」；
		// 清掉后回到「已停止」，同时把原因抛给调用方（前端弹错误而不是静默）。
		svcMgr.forget(rt)
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// startConfirmWindow 与 startExitGrace 是「启动后看一眼」的两个时长。
//
// 多数运行时的失败形态是「子进程起来、打一行错误、立刻退出」：Start 只负责把进程
// 拉起来，返回 nil 时调用方以为成功，可紧接着状态面就从「启动中」跳回「已停止」，
// 原因只留在日志文件里没人看。这个确认专门把这些情况转成一次明确的失败。
//
// 两个分支的等待时长不同，是因为它们的含义不同：
//   - 进程还活着：只需要确认端口起没起。等太久会把「点启动 → 看到反应」拖成三秒空窗，
//     而慢启动（首次初始化数据库）本来就该交给状态面显示「启动中」。
//   - 进程已经退出：再宽限一下把端口等起来，避免把「交了棒但子进程还没开始监听」
//     误报成崩溃。
const (
	startConfirmWindow = 3 * time.Second
	startExitGrace     = 2 * time.Second
)

// confirmStart 确认服务是否真的起来了。返回空串表示「起来了，或还没到能下结论的时刻」。
//
// 判定需要端口这个客观锚点：Everything 这类 GUI、MCP/WebDAV 这类宿主进程内服务没有
// 监听端口，从端口判断成败不成立，直接跳过。
func (m *Manager) confirmStart(a RuntimeAdapter, rt Runtime, version string) string {
	if rt == RuntimeStrata {
		// Strata 自己有一套更细的确认（认它 `strata: ` 开头的错误行并翻成中文），
		// 这里再等一遍只会让「首次下载引擎/模型」那次点击多等几秒。
		return ""
	}
	sc, ok := a.(ServiceController)
	if !ok {
		return ""
	}
	port := sc.DefaultPort()
	if port <= 0 {
		return ""
	}
	start := time.Now()
	for {
		if isPortOpen(port) {
			return ""
		}
		if !svcMgr.running(rt) {
			// 父进程已经退出：可能 fork 出去的子进程还没开始监听，也可能就是失败了。
			if waitPortOpen(port, startExitGrace) {
				return ""
			}
			return m.startFailure(a, version, port)
		}
		if time.Since(start) >= startConfirmWindow {
			// 进程还活着：交给状态面显示「启动中」，不能据此判失败。
			return ""
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// startFailure 组装「为什么没起来」。能从日志里认出一行错误就带上它——
// 这是用户唯一能据此动手的线索，比一句笼统的「启动失败」有用得多。
func (m *Manager) startFailure(a RuntimeAdapter, version string, port int) string {
	head := fmt.Sprintf("%s 启动后立即退出，端口 %d 未监听", a.DisplayName(), port)
	lp, ok := a.(LogProvider)
	if !ok {
		return head + "（该运行时没有落盘启动日志，可尝试在命令行手动运行看报错）"
	}
	// LogGet 返回的就是日志尾部内容，正好拿来挑错误行——不必再问路径。
	if tail, err := lp.LogGet(version); err == nil {
		if line := startErrorLine(strings.Split(tail, "\n")); line != "" {
			return head + "：" + line
		}
	}
	return head + "，完整输出见日志"
}

// logPathProvider 是各适配器普遍实现、但没写进 LogProvider 契约的日志路径方法。
//
// LogProvider 只承诺「能读到尾部内容」，而自检要报告「文件在哪、多大」。
// 用可选窄接口探测，而不是去扩大 LogProvider——那样三十多个实现都得跟着改。
type logPathProvider interface {
	LogPath(version string) string
}

// startErrorLine 从日志尾部挑一行最像「启动失败原因」的。
//
// 不解析各家格式（每个工具的错误写法都不一样），只按关键词从后往前找：尾部八成是
// 失败前最后说的话，而关键词只是用来跳过前面的版本横幅与「正在监听」这类正常输出。
func startErrorLine(lines []string) string {
	keywords := []string{
		"error", "failed", "failure", "fatal", "panic", "exception",
		"denied", "refused", "not found", "no such", "unable", "invalid",
		"already in use", "address in use", "unknown option", "unknown directive",
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		for _, kw := range keywords {
			if strings.Contains(low, kw) {
				return line
			}
		}
	}
	return ""
}

// waitPortOpen 在期限内等待端口开始监听（没有可等待的端口时视为成功）。
func waitPortOpen(port int, timeout time.Duration) bool {
	if port <= 0 {
		return true
	}
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
		if isPortOpen(port) {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// Stop 停止某运行时的服务。
func (m *Manager) Stop(rt Runtime, version string) error {
	logger.I("[env] Manager.Stop rt=%s version=%s", rt, version)
	a, err := m.adapter(rt)
	if err != nil {
		return err
	}
	sc, ok := a.(ServiceController)
	if !ok {
		return fmt.Errorf("该运行时不支持服务管理")
	}
	return sc.Stop(version)
}

// Restart 重启某运行时的服务：先停止（忽略停止错误——可能本就未运行），再复用 Start 的端口冲突与配置校验重新拉起。
func (m *Manager) Restart(rt Runtime, version string, onLog func(string)) error {
	if err := validateVersion(version); err != nil {
		return err
	}
	logger.I("[env] Manager.Restart rt=%s version=%s", rt, version)
	a, err := m.adapter(rt)
	if err != nil {
		return err
	}
	if _, ok := a.(ServiceController); !ok {
		return fmt.Errorf("该运行时不支持服务管理")
	}
	// 先停（忽略错误：未运行时 Stop 可能报“未在运行”，不应阻断重启）
	_ = m.Stop(rt, version)
	// 端口冲突检测与配置校验交由 Start 统一处理
	return m.Start(rt, version, onLog)
}

// Status 查询某运行时服务状态。非服务类运行时返回 running=false。
func (m *Manager) Status(rt Runtime, version string) (ServiceStatus, error) {
	a, err := m.adapter(rt)
	if err != nil {
		return ServiceStatus{}, err
	}
	sc, ok := a.(ServiceController)
	if !ok {
		return ServiceStatus{}, nil
	}
	st := sc.Status(version)
	// 优先以配置文件解析出的实际端口覆盖写死的默认端口常量（未实现该能力则保持 Status 原值）
	if cp, ok := a.(ConfigPortsProvider); ok {
		if ports := cp.ConfiguredPorts(version); len(ports) > 0 {
			st.Ports = ports
		}
	}
	if len(st.Ports) == 0 && st.Port > 0 {
		st.Ports = []int{st.Port}
	}
	// 填充进程树资源占用（内存 / 进程数 / CPU 增量）
	m.attachUsage(&st)
	// 健康探活（诊断增强）：带 2s TTL 缓存，状态表 3s 轮询不会每次都拨号。
	st.Health, st.HealthDetail = probeServiceHealth(string(rt), version, st.Running, st.Ports)
	return st, nil
}

// GitStatus 返回当前 Git 环境的综合状态（版本/路径/SSH/Git LFS），供环境管理页状态表展示。
func (m *Manager) GitStatus() GitStatusInfo {
	if a, err := m.adapter(RuntimeGit); err == nil {
		if g, ok := a.(*GitRuntime); ok {
			return g.Status()
		}
	}
	return GitStatusInfo{}
}

// PortConflict 查询某运行时默认服务端口是否被「其它程序」占用（启动前可视化提示用）。
// 仅服务类运行时有意义；非服务类返回零值。Occupied=true 且 Ours=false 表示端口被外部/孤儿进程占据，
// 此时直接启动会因 bind 失败而误判 running，前端应给出明确冲突警告。
type PortConflict struct {
	Occupied bool   `json:"occupied"` // 端口是否被占用
	Port     int    `json:"port"`     // 被探测的端口
	PID      int    `json:"pid"`      // 占用者 PID（0=未知）
	Image    string `json:"image"`    // 占用者可执行文件路径
	Ours     bool   `json:"ours"`     // 占用者是否就是本会话拉起的该运行时（此时不算冲突）
}

// EnableRabbitMQManagement 针对运行中的 RabbitMQ 节点启用管理后台插件（rabbitmq_management，端口 15672）。
func (m *Manager) EnableRabbitMQManagement(version string, onLog func(string)) error {
	a := m.lookupAdapter(RuntimeRabbitMQ)
	if a == nil {
		return fmt.Errorf("RabbitMQ 运行时未注册")
	}
	r, ok := a.(*RabbitMQRuntime)
	if !ok {
		return fmt.Errorf("RabbitMQ 运行时类型异常")
	}
	return r.EnableManagementPlugin(version, onLog)
}

// DisableRabbitMQManagement 关闭 RabbitMQ 管理后台插件（rabbitmq_management，端口 15672）。
func (m *Manager) DisableRabbitMQManagement(version string, onLog func(string)) error {
	a := m.lookupAdapter(RuntimeRabbitMQ)
	if a == nil {
		return fmt.Errorf("RabbitMQ 运行时未注册")
	}
	r, ok := a.(*RabbitMQRuntime)
	if !ok {
		return fmt.Errorf("RabbitMQ 运行时类型异常")
	}
	return r.DisableManagementPlugin(version, onLog)
}

// IsRabbitMQManagementEnabled 返回 RabbitMQ 管理后台是否已启用。
func (m *Manager) IsRabbitMQManagementEnabled(version string) bool {
	a := m.lookupAdapter(RuntimeRabbitMQ)
	if a == nil {
		return false
	}
	r, ok := a.(*RabbitMQRuntime)
	if !ok {
		return false
	}
	enabled, _ := r.IsManagementEnabled(version)
	return enabled
}

func (m *Manager) PortConflict(rt Runtime, version string) (PortConflict, error) {
	a, err := m.adapter(rt)
	if err != nil {
		return PortConflict{}, err
	}
	sc, ok := a.(ServiceController)
	if !ok {
		return PortConflict{}, nil
	}
	port := sc.DefaultPort()
	pc := PortConflict{Port: port}
	if !isPortOpen(port) {
		return pc, nil
	}
	pc.Occupied = true
	if v, _ := svcMgr.info(rt); v != "" {
		pc.Ours = true
	}
	if pid := findListenPID(port); pid != 0 {
		pc.PID = pid
		pc.Image = processExePath(pid)
		// 占用默认端口的进程本身就是该运行时的可执行文件（导入/后台运行的实例也算"自己的"），
		// 此时端口被自己占用不算冲突，前端不应弹"端口被占用"警告。
		if m.portOccupiedByOwnRuntime(a, rt, pc.Image) {
			pc.Ours = true
		}
	}
	return pc, nil
}

// portOccupiedByOwnRuntime 判断占用某运行时默认端口的进程是否属于该运行时自身。
// 覆盖两类"自己的"进程：①本会话经 svcMgr 拉起的；②导入/后台运行的（svcMgr 无记录，
// 但进程 exe 名或路径与该运行时一致）。命中则返回 true，调用方据此将 PortConflict.Ours 置真，
// 避免已正常运行的服务误报"端口被占用"。
func (m *Manager) portOccupiedByOwnRuntime(a RuntimeAdapter, rt Runtime, image string) bool {
	if image == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(image))
	// 1) 可执行文件名匹配（覆盖便携版与系统 PATH 导入版，如 redis-server.exe / nginx.exe）
	if want := strings.ToLower(m.importExeName(rt)); want != "" && base == want {
		return true
	}
	// 2) 进程路径落在某个已安装版本目录/导入目录下（覆盖 linked 目录匹配）
	for _, ins := range a.InstalledVersions() {
		dir := filepath.Dir(ins.Path)
		if dir != "" && strings.Contains(strings.ToLower(image), strings.ToLower(dir)) {
			return true
		}
	}
	return false
}
