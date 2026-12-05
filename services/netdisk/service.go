// Package netdisk 网盘页门面：把本机 OpenList 网关暴露成「列目录 + 下载」。
//
// 职责边界：
//   - 网关本体（安装/启停/状态/日志/管理员密码托管）归 internal/env 的
//     OpenListRuntime，本包只读它的连接信息；
//   - WebDAV 协议细节归 internal/netdisk（纯客户端），本包只做参数校验、
//     目标路径兜底与进度事件推送。
//
// 为什么不做「多网盘源」表：这一版只接本机 OpenList 网关，地址与账号都由
// 环境管理侧托管，多一张表就等于多一份会漂移的真相。以后要接远程网关时，
// 再在 db 层加源表并把 clientConfig 换成读表即可，本包的对外方法签名不用动。
package netdisk

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/netdisk"
	"quickdock/services"
)

// Downloader 把远端文件交给下载器建任务。
//
// 用接口而不是具体类型：本包不该编译期依赖下载器实现（反过来下载器以后想复用
// 网盘能力就会成环）。main.go 赋值时天然做一次签名检查。
type Downloader interface {
	DlAddNamed(uri, dir, name, optsJSON string) *services.ApiResult
}

// NetdiskService 网盘页门面。
type NetdiskService struct {
	App *services.AppService

	// Downloader 由 main 注入下载器服务；nil 表示下载器未接入（页面给提示）。
	Downloader Downloader

	// proxy 远端文件的本地预览通道（懒启动，见 ensureProxy）。
	mu    sync.Mutex
	proxy *netdisk.ProxyServer

	// transferCtx 是所有下载/上传的父 ctx：客户端在它之上再加整体/空闲超时，
	// Close 时一次取消全部在途传输，避免退出后还挂着 goroutine 写 .part。
	transferCtx    context.Context
	transferCancel context.CancelFunc

	// transfers 单任务取消表：key 与前端进度行一致（"down:"+远端路径 / "up:"+远端路径）。
	// 每条传输在父 ctx 上再套一层 WithCancel；CancelTransfer 只取消这一条，
	// Close 仍取消父 ctx 一次收走全部。独立锁，别和 proxy 的 mu 混用。
	transfersMu sync.Mutex
	transfers   map[string]*transferHandle

	// 网关状态探测的短缓存：首屏不再同步等 2s 的 PROPFIND，
	// 后台单飞刷新，后续调用读缓存值（结构不变）。
	setupMu         sync.Mutex
	setupNeed       bool
	setupAt         time.Time
	setupRefreshing bool
}

// transferHandle 单任务取消句柄。用指针而非直接存 func：Go 的 func 只能与 nil 比较，
// 同名 key 被后来的传输覆盖时，旧传输的 end 不能把新句柄误删。
type transferHandle struct {
	cancel context.CancelFunc
}

// NewNetdiskService 创建服务实例。
func NewNetdiskService(app *services.AppService) *NetdiskService {
	ctx, cancel := context.WithCancel(context.Background())
	return &NetdiskService{App: app, transferCtx: ctx, transferCancel: cancel,
		transfers: map[string]*transferHandle{}}
}

// Close 取消所有在途网盘传输。宿主退出流程调用（接线点在 App 关闭处）；
// 前端「取消全部传输」也复用这个已生成的 binding——不必为运行时取消单独造一个方法。
// 取消后重建 ctx：退出时无害，运行时则保证下一次上传/下载还能正常开跑。
func (s *NetdiskService) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transferCancel != nil {
		s.transferCancel()
	}
	// 单任务表随父 ctx 一起作废：里面的 cancel 已经随父取消生效，留着只会误报。
	s.transfersMu.Lock()
	s.transfers = map[string]*transferHandle{}
	s.transfersMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	s.transferCtx = ctx
	s.transferCancel = cancel
}

// beginTransfer 给一条传输建独立 ctx 并登记到取消表；end 必须在传输收尾时调用。
// 与前端 progress key 一致：dir:"down"/"up" + ":" + 远端路径。
func (s *NetdiskService) beginTransfer(key string) (context.Context, func()) {
	parent := s.transferContext()
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	s.transfersMu.Lock()
	if s.transfers == nil {
		s.transfers = map[string]*transferHandle{}
	}
	h := &transferHandle{cancel: cancel}
	s.transfers[key] = h
	s.transfersMu.Unlock()
	return ctx, func() {
		s.transfersMu.Lock()
		if s.transfers[key] == h {
			delete(s.transfers, key)
		}
		s.transfersMu.Unlock()
		cancel() // 释放 WithCancel 的父引用，避免长生命周期父 ctx 持有已完成的子 ctx
	}
}

// CancelTransfer 取消一条在途传输（带 ".part" 清理，由各 runXxx 的 fail 路径负责）。
// 找不到 key（已完成或从未开始）返回失败，让前端能立刻收掉按钮，而不是静默无反应。
func (s *NetdiskService) CancelTransfer(key string) *services.ApiResult {
	s.transfersMu.Lock()
	h, ok := s.transfers[key]
	s.transfersMu.Unlock()
	if !ok {
		return services.FailMsg("这条传输已完成或不存在")
	}
	h.cancel()
	return services.Ok(nil)
}

// transferContext 取当前传输父 ctx 的快照。Close 会在运行时重建它，
// 所有读点必须走这里持锁读，否则与 Close 的写构成数据竞争。
func (s *NetdiskService) transferContext() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transferCtx
}

// GatewayInfo 网关连接概览，前端据此决定是「引导安装」还是「直接列目录」。
type GatewayInfo struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Port      int    `json:"port"`
	AdminURL  string `json:"adminUrl"` // 网页后台（配百度/夸克账号只能在这里做）
	DavURL    string `json:"davUrl"`   // WebDAV 根地址（本页取数用）
	Username  string `json:"username"`
	Version   string `json:"version"`
	// PreviewBase 预览地址前缀，形如 http://127.0.0.1:PORT/<token>/f?p=
	// 前端拼上 base64url(远端路径) 即可给 <video>/<img> 直接使用；文本预览再追加 &text=1。
	// 空串表示代理没起来，页面应退化成「只能下载」。
	PreviewBase string `json:"previewBase"`
	// NeedSetup 网关已运行，但根目录一个存储都没有（或根本列不出来）。
	// 前端据此显示「去管理后台添加网盘」的引导页，而不是把网关的 HTTP 500
	// 原样弹成一条没有下一步动作的 toast。
	NeedSetup bool `json:"needSetup"`
	// External 当前连接的是用户在别处自建的 OpenList（Docker / 手工安装 / 另一台机器），
	// 而不是本机受管安装。前端据此把「安装 / 启动」换成「外部网关」标识与断开入口。
	External bool `json:"external"`
	// ExternalEndpoint 外部网关的 WebDAV 地址（仅 External 为真时有值，用于回填弹窗）。
	ExternalEndpoint string `json:"externalEndpoint"`
}

// downloadProgress 下载进度事件载荷（quickdock:netdisk:download）。
type downloadProgress struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"` // 服务器未给 Content-Length 时为 -1
	Percent int    `json:"percent"`
	Phase   string `json:"phase"` // downloading | done | error
	Err     string `json:"err"`
}

// NetdiskStatus 返回网关状态。前端首屏调用：未装 → 引导安装；装了没跑 → 给启动按钮。
func (s *NetdiskService) NetdiskStatus() *services.ApiResult {
	if s.App == nil {
		return services.FailMsg("服务未初始化")
	}
	// 外部网关优先：连着自己的 OpenList 时，本机装没装、跑没跑都不影响这一页。
	if cfg, ok := s.external(); ok {
		return s.externalStatus(cfg)
	}
	if s.App.Env == nil {
		return services.FailMsg("环境管理未初始化")
	}
	rt := s.App.Env.OpenListRuntime()
	if rt == nil {
		return services.FailMsg("网盘网关未注册")
	}
	info := GatewayInfo{
		Port: rt.Port(),
		// 直达后台登录页（OpenList 前端路由为 /@manage）。指向根路径会停在文件
		// 浏览页，而用户点这个按钮的目的几乎总是「去加网盘账号」。
		AdminURL: rt.BaseURL() + "/@manage",
		DavURL:   rt.BaseURL() + "/dav",
		Username: rt.AdminUser(),
	}
	for _, ins := range rt.InstalledVersions() {
		info.Installed = true
		info.Version = ins.Version
		break
	}
	st := rt.Status("")
	info.Running = st.Running
	if st.Version != "" {
		info.Version = st.Version
	}
	if info.Running {
		info.NeedSetup = s.gatewayNeedSetupCached()
	}
	// 预览代理按需启动：只有页面真的打开才占一个本地端口。
	if p := s.ensureProxy(); p != nil {
		info.PreviewBase = p.Base() + "/f?p="
	}
	return services.Ok(info)
}

// Startup 应用启动时预热预览代理。
//
// aria2 会按 aria2.session 恢复网盘任务，恢复瞬间就来拉流；如果代理等到「用户
// 打开网盘页」才监听，这批任务会先撞 502，等 aria2 把重试次数耗尽就变成错误。
// 启动即监听的成本只是一个回环端口（与 fsview 的媒体服务同量级），换来的是
// 重启后网盘任务能直接续传。
func (s *NetdiskService) Startup() {
	s.ensureProxy()
}

// ensureProxy 懒启动远端文件的本地预览通道。
//
// 失败不阻断页面：返回 nil，前端看到 previewBase 为空就只显示「下载」，
// 而不是让整页因为「起不来一个端口」而不可用。
func (s *NetdiskService) ensureProxy() *netdisk.ProxyServer {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proxy != nil {
		return s.proxy
	}
	p, err := netdisk.StartProxy(func() (*netdisk.Client, error) {
		c, r := s.client()
		if r != nil {
			return nil, errors.New(r.Msg)
		}
		return c, nil
	})
	if err != nil {
		logger.W("[netdisk] 启动预览代理失败: %v", err)
		return nil
	}
	s.proxy = p
	return p
}

// gatewayNeedSetup 判断网关是否还停在「没添加存储 / 根目录列不出来」的初始态。
//
// 为什么在 Status 里探测：没有存储时 OpenList 的 WebDAV 根目录会直接失败
// （细节只在它自己的日志里 "storage not found; please add a storage first"），
// 首次装完点进网盘页只会看到一条 HTTP 500 toast，用户不知道下一步该做什么。
// 这里用一次短超时的根目录 PROPFIND 把「500」变成可引导的状态：
//   - 列得出且非空 → 已配置好；
//   - 列得出但为空 → 根目录没有任何挂载点，就是没添加存储；
//   - 列不出来     → 网关没准备好（无存储 / 驱动未登录 / 刚启动），显示引导页
//     让用户去后台确认，回来点「刷新」。
//
// 401、连不上、SQLITE_BUSY 三种例外一律返回 false：前两者是瞬时状态，写锁死了
// hint() 另有「重启网关」的专门指引，都不该被误读成「没加存储」。
//
// 探测本身失败也返回 false：Status 是状态概览，不能因为一次探测把正常页锁死。
func (s *NetdiskService) gatewayNeedSetup() bool {
	c, r := s.client()
	if r != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	entries, err := c.List(ctx, "/")
	if err != nil {
		if errors.Is(err, netdisk.ErrUnauthorized) ||
			errors.Is(err, netdisk.ErrGatewayUnreachable) ||
			s.gatewayDatabaseLocked() {
			return false
		}
		return true
	}
	return len(entries) == 0
}

// gatewaySetupTTL 网关「是否需要引导配置」结果的缓存有效期。
// 状态探测要发一次根目录 PROPFIND（网关未就绪时最多等 2s），首屏同步等它
// 会明显拖慢加载；缓存 + 单飞后台刷新后，后续首屏/轮询直接读值。
const gatewaySetupTTL = 20 * time.Second

// gatewayNeedSetupCached 返回缓存的引导标记，必要时在后台单飞刷新。
// 第一次调用还没有缓存时先返回 false 并异步探测，绝不阻塞首屏。
func (s *NetdiskService) gatewayNeedSetupCached() bool {
	s.setupMu.Lock()
	if s.setupAt.IsZero() || time.Since(s.setupAt) >= gatewaySetupTTL {
		if !s.setupRefreshing {
			s.setupRefreshing = true
			go s.refreshGatewayNeedSetup()
		}
	}
	need := s.setupNeed
	s.setupMu.Unlock()
	return need
}

func (s *NetdiskService) refreshGatewayNeedSetup() {
	need := s.gatewayNeedSetup() // 内部自带 2s 超时与哨兵错误判断
	s.setupMu.Lock()
	s.setupNeed = need
	s.setupAt = time.Now()
	s.setupRefreshing = false
	s.setupMu.Unlock()
}

// NetdiskListDir 列出网关上的目录。path 为空表示根（各网盘的挂载点都在这层）。
func (s *NetdiskService) NetdiskListDir(path string) *services.ApiResult {
	c, r := s.client()
	if r != nil {
		return r
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	entries, err := c.List(ctx, path)
	if err != nil {
		return services.FailMsg(s.hint(err))
	}
	return services.Ok(entries)
}

// NetdiskTest 测试网关 WebDAV 是否可用（前端「重试连接」用）。
func (s *NetdiskService) NetdiskTest() *services.ApiResult {
	c, r := s.client()
	if r != nil {
		return r
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.Test(ctx); err != nil {
		return services.FailMsg(s.hint(err))
	}
	return services.Ok(nil)
}

// hint 把网关的典型失败翻译成「用户能照着做」的一句话。
//
// 三种已知成因：
//  1. 401：密码库里的值与网关库不一致（data/ 被重建、手工改过密码、上次 set 失败）。
//     重启动网关会让 Start 里的 ensureAdminPassword 用库里的值重新 set 一遍。
//  2. 500 + 网关日志出现 `database is locked`：OpenList 在一次写事务失败后留下永久
//     写锁，自身无法自愈。WebDAV 那一侧只有 "Internal Server Error"，不读它的日志
//     就永远查不出原因，只能重启进程。
//  3. 其它 500：多半是网关还没配置好（一个存储都没加、驱动未登录、刚启动还没
//     加载完）。首屏已有引导页，这里再兜一句可操作的指引，别只甩一个状态码。
func (s *NetdiskService) hint(err error) string {
	// 外部网关的账号是用户自己填的，没有「QuickDock 托管的密码」这回事，
	// 受管那套「重启会自动同步密码」的指引对着外部网关是错的。
	if _, external := s.external(); external {
		return s.externalHint(err)
	}
	if errors.Is(err, netdisk.ErrUnauthorized) {
		return "网关拒绝认证：QuickDock 记的管理员密码与网关库不一致。到「环境管理 → OpenList」点停止再启动，会自动同步密码"
	}
	if strings.Contains(err.Error(), "HTTP 500") && s.gatewayDatabaseLocked() {
		return "网关数据库被锁死（SQLITE_BUSY）：OpenList 在一次写库失败后留下了永久写锁，只能重启解除。点右上角「重启网关」或到「环境管理 → OpenList」停止再启动。"
	}
	if strings.Contains(err.Error(), "HTTP 500") {
		return "网关返回 500：多半是还没添加存储或网盘账号未登录。先点「管理后台」添加百度/夸克等网盘并确认能打开目录，回来点「刷新」；仍失败就点「重启网关」。"
	}
	return err.Error()
}

// gatewayDatabaseLocked 读网关日志判断是不是撞上了 sqlite 死锁。
// 取不到适配器时一律当 false：不要把一个不确定的推断塞进提示里。
func (s *NetdiskService) gatewayDatabaseLocked() bool {
	if s.App == nil || s.App.Env == nil {
		return false
	}
	rt := s.App.Env.OpenListRuntime()
	if rt == nil {
		return false
	}
	return rt.DatabaseLocked()
}

// NetdiskDownload 把网盘文件下载到本地路径（异步，进度走事件）。
// destPath 由前端经保存对话框传入，这里只做绝对路径校验与目录兜底。
func (s *NetdiskService) NetdiskDownload(remotePath, destPath string) *services.ApiResult {
	remotePath = strings.TrimSpace(remotePath)
	destPath = strings.TrimSpace(destPath)
	if remotePath == "" || destPath == "" {
		return services.FailMsg("下载路径不能为空")
	}
	if !filepath.IsAbs(destPath) {
		return services.FailMsg("保存路径必须是绝对路径")
	}
	c, r := s.client()
	if r != nil {
		return r
	}
	go s.runDownload(c, remotePath, destPath)
	return services.Ok(nil)
}

// runDownload 实际下载协程：所有失败都以事件收尾，不留悬挂进度。
func (s *NetdiskService) runDownload(c *netdisk.Client, remotePath, destPath string) {
	emit := func(p downloadProgress) {
		if s.App == nil || s.App.App() == nil {
			return
		}
		s.App.App().Event.Emit("quickdock:netdisk:download", p)
	}
	name := baseName(remotePath)
	base := downloadProgress{Name: name, Path: remotePath}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		base.Phase, base.Err = "error", "创建本地目录失败："+err.Error()
		emit(base)
		return
	}
	// 原子落盘：先写同目录下的 <dest>.part，成功后再 rename 覆盖目标文件。
	// 直接写 destPath 的话，中途断网/杀掉进程会把用户已有的同名文件截成半截，
	// 而覆盖语义只应在「下载完整成功」时生效。
	partPath := destPath + ".part"
	f, err := os.Create(partPath)
	if err != nil {
		base.Phase, base.Err = "error", "无法创建本地文件："+err.Error()
		emit(base)
		return
	}
	// 失败收尾：只删半成品，目标文件（若已存在）保持原样。
	fail := func(msg string) {
		_ = f.Close()
		_ = os.Remove(partPath)
		base.Phase, base.Err = "error", msg
		emit(base)
	}

	// 百分比节流：Content-Length 未知（total<=0）时按每 1MB 推一次。
	lastPercent, lastMB := -1, int64(-1)
	onProgress := func(done, total int64) {
		if total > 0 {
			if pct := int(done * 100 / total); pct != lastPercent {
				lastPercent = pct
				emit(downloadProgress{Name: name, Path: remotePath,
					Done: done, Total: total, Percent: pct, Phase: "downloading"})
			}
			return
		}
		if mb := done >> 20; mb != lastMB {
			lastMB = mb
			emit(downloadProgress{Name: name, Path: remotePath,
				Done: done, Total: -1, Phase: "downloading"})
		}
	}

	// 父 ctx 上挂一层单任务 ctx：每条传输可被 CancelTransfer 单独取消。
	ctx, end := s.beginTransfer("down:" + remotePath)
	defer end()
	total, err := c.Download(ctx, remotePath, f, onProgress)
	if err != nil {
		fail(err.Error()) // 只删 .part，用户已有的同名文件保持原样
		return
	}
	// 落盘完成才 rename：写 .part 只保证「不破坏目标」，rename 才是原子替换。
	if err := f.Close(); err != nil {
		fail("写入本地文件失败：" + err.Error())
		return
	}
	if err := os.Rename(partPath, destPath); err != nil {
		fail("替换目标文件失败：" + err.Error())
		return
	}
	base.Phase, base.Done, base.Total, base.Percent = "done", total, total, 100
	emit(base)
}

// ---- 外部网关（用户自建的 OpenList）----
//
// 为什么支持：用户可能在 Docker / 手工安装里已经跑着一套 OpenList，换机器或重装
// QuickDock 后不该被逼着装第二份（本机两份网关还会争同一个 5244 端口）。
// 这里只保存连接信息（WebDAV 地址 + 管理员账号），不碰对方的数据目录与配置。

// externalSettingKey 外部网关连接信息的 app_state 键（后端内部键，前端只能经方法读写）。
const externalSettingKey = "netdisk_external"

type externalConfig struct {
	Endpoint string `json:"endpoint"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// external 读外部网关配置；未配置或解析失败都返回 false（回落到受管网关）。
func (s *NetdiskService) external() (externalConfig, bool) {
	var cfg externalConfig
	if s.App == nil || s.App.DB == nil {
		return cfg, false
	}
	raw, err := s.App.DB.GetSetting(externalSettingKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return cfg, false
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, false
	}
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return cfg, false
	}
	return cfg, true
}

// newExternalClient 按外部配置建客户端。
//
// 私网地址的 https 放宽证书校验：本地/内网网关几乎都是自签证书，强制校验等于
// 让这条入口只能用 http。公网地址仍严格校验，避免把「连错主机」变成静默信任。
func newExternalClient(cfg externalConfig) (*netdisk.Client, error) {
	return netdisk.New(netdisk.Config{
		Endpoint:    cfg.Endpoint,
		Username:    cfg.Username,
		Password:    cfg.Password,
		InsecureTLS: isPrivateEndpoint(cfg.Endpoint),
	})
}

// isPrivateEndpoint 判断端点是否指向本机 / 内网（含 .local 与私有网段）。
func isPrivateEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "::1" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// NetdiskConnectExternal 连接用户已有的 OpenList。
//
// 先建客户端再 Test 一次：地址打不通/账号错在这一步就返回，不会把一份坏配置
// 落盘——否则下次打开页面直接进「网关未运行」，用户还得自己找地方改回来。
func (s *NetdiskService) NetdiskConnectExternal(endpoint, username, password string) *services.ApiResult {
	cfg := externalConfig{
		Endpoint: strings.TrimSpace(endpoint),
		Username: strings.TrimSpace(username),
		Password: password,
	}
	if cfg.Endpoint == "" {
		return services.FailMsg("请填写网关地址")
	}
	// 用户通常只贴到根路径（http://127.0.0.1:5244），而 WebDAV 挂在 /dav 下。
	// 自动补全比让人自己猜后缀省事，也不会误伤已经写全的地址。
	if !strings.HasSuffix(strings.TrimRight(cfg.Endpoint, "/"), "/dav") {
		cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/") + "/dav"
	}
	c, err := newExternalClient(cfg)
	if err != nil {
		return services.FailMsg(err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if terr := c.Test(ctx); terr != nil {
		return services.FailMsg("连接失败：" + s.externalHint(terr))
	}
	if s.App == nil || s.App.DB == nil {
		return services.FailMsg("数据库未初始化")
	}
	b, _ := json.Marshal(cfg)
	if err := s.App.DB.SetSetting(externalSettingKey, string(b)); err != nil {
		return services.FailMsg(err.Error())
	}
	return services.Ok(true)
}

// NetdiskDisconnectExternal 断开外部网关，回到本机受管安装（装了就用、没装就引导安装）。
func (s *NetdiskService) NetdiskDisconnectExternal() *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return services.FailMsg("数据库未初始化")
	}
	if err := s.App.DB.SetSetting(externalSettingKey, ""); err != nil {
		return services.FailMsg(err.Error())
	}
	return services.Ok(true)
}

// externalStatus 外部网关的状态：受管侧装没装与这里无关，只看地址通不通。
func (s *NetdiskService) externalStatus(cfg externalConfig) *services.ApiResult {
	info := GatewayInfo{
		Installed:        true,
		External:         true,
		ExternalEndpoint: cfg.Endpoint,
		DavURL:           cfg.Endpoint,
		Username:         cfg.Username,
	}
	if u, err := url.Parse(cfg.Endpoint); err == nil && u.Host != "" {
		info.AdminURL = u.Scheme + "://" + u.Host + "/@manage"
	}
	if c, err := newExternalClient(cfg); err == nil {
		// 3s：状态探测跑在 30s 轮询里，不能因为对面不可达把整页卡住。
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		list, lerr := c.List(ctx, "/")
		cancel()
		if lerr == nil {
			info.Running = true
			info.NeedSetup = len(list) == 0
		}
	}
	if p := s.ensureProxy(); p != nil {
		info.PreviewBase = p.Base() + "/f?p="
	}
	return services.Ok(info)
}

// externalHint 外部网关的失败提示：受管那套「重启会自动同步密码」在这里没有意义。
func (s *NetdiskService) externalHint(err error) string {
	if errors.Is(err, netdisk.ErrUnauthorized) {
		return "网关拒绝认证：账号或密码不正确。点「连接设置」重新填写 OpenList 的管理员账号密码。"
	}
	if strings.Contains(err.Error(), "HTTP 500") {
		return "网关返回 500：先到 OpenList 后台确认已添加存储且能打开目录，再回来刷新。"
	}
	return err.Error()
}

// client 组装 WebDAV 客户端：地址与账号都取自网关适配器。
func (s *NetdiskService) client() (*netdisk.Client, *services.ApiResult) {
	// 外部网关优先：用户明确指定了「用我自己的那套」，就不该再去看本机装没装。
	if cfg, ok := s.external(); ok {
		c, err := newExternalClient(cfg)
		if err != nil {
			return nil, services.FailMsg(err.Error())
		}
		return c, nil
	}
	if s.App == nil || s.App.Env == nil {
		return nil, services.FailMsg("环境管理未初始化")
	}
	rt := s.App.Env.OpenListRuntime()
	if rt == nil {
		return nil, services.FailMsg("网盘网关未注册")
	}
	if st := rt.Status(""); !st.Running {
		return nil, services.FailMsg("网盘网关未运行，请先启动 OpenList")
	}
	pwd := rt.AdminPassword()
	if pwd == "" {
		// 密码未托管（例如整库锁定，或用户手工安装的网关）：照常尝试匿名/已存
		// 凭据以外的方式只会得到 401，这里提前给出可操作的提示。
		return nil, services.FailMsg("未取到网关管理员密码，请在 OpenList 后台登录后到「密码库」补一条账号，或重启网关重新托管")
	}
	c, err := netdisk.New(netdisk.Config{
		Endpoint: rt.BaseURL() + "/dav",
		Username: rt.AdminUser(),
		Password: pwd,
	})
	if err != nil {
		return nil, services.FailMsg(err.Error())
	}
	return c, nil
}

// ---- 文件管理 ----

// NetdiskMkdir 在 parent 目录下新建一级目录。
func (s *NetdiskService) NetdiskMkdir(parent, name string) *services.ApiResult {
	name, err := validName(name)
	if err != nil {
		return services.FailMsg(err.Error())
	}
	c, r := s.client()
	if r != nil {
		return r
	}
	target := joinRemote(parent, name)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.Mkdir(ctx, target); err != nil {
		return services.FailMsg(s.hint(err))
	}
	return services.Ok(target)
}

// NetdiskRename 重命名（同目录改名）。newName 只含名字，不含路径。
func (s *NetdiskService) NetdiskRename(remotePath, newName string) *services.ApiResult {
	// 先剪掉尾斜杠：path.Dir("/a/b/") 会得到 "/a/b"，拼出来的新路径就多了一层。
	remotePath = strings.TrimRight(strings.TrimSpace(remotePath), "/")
	if remotePath == "" {
		return services.FailMsg("路径不能为空")
	}
	newName, err := validName(newName)
	if err != nil {
		return services.FailMsg(err.Error())
	}
	target := joinRemote(path.Dir(remotePath), newName)
	if target == remotePath {
		return services.Ok(target)
	}
	c, r := s.client()
	if r != nil {
		return r
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.Move(ctx, remotePath, target); err != nil {
		return services.FailMsg(s.hint(err))
	}
	return services.Ok(target)
}

// NetdiskMove 把选中的条目批量移动到目标目录。
//
// 与 NetdiskRename 同一条通道（WebDAV/OpenList 都是 MOVE），区别只在于目标路径
// 是从别处拼出来的而不是「同目录改名」——所以这里不能复用 Rename（它强制保留
// 原名、只换目录内的名字）。
//
// 逐个搬、失败收集后一起回报：一条被占用或没权限不该让其余选中项跟着不动。
// 搬到自身所在目录的项直接跳过（MOVE 到一个已存在的同一路径在某些网关上是 409，
// 而用户拖拽时经常整块选中、其中一部分本来就在目标目录里）。
func (s *NetdiskService) NetdiskMove(pathsJSON, targetDir string) *services.ApiResult {
	paths, err := decodePaths(pathsJSON)
	if err != nil {
		return services.FailMsg("路径列表格式不正确")
	}
	if len(paths) == 0 {
		return services.FailMsg("没有选中任何项目")
	}
	targetDir = strings.TrimRight(strings.TrimSpace(targetDir), "/")
	if targetDir == "" {
		targetDir = "/"
	}
	c, r := s.client()
	if r != nil {
		return r
	}

	moved, skipped := 0, 0
	failed := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimRight(p, "/")
		if p == "" {
			continue
		}
		// 目标与源同目录：视为已就位，不算失败也不算移动
		if strings.TrimRight(path.Dir(p), "/") == strings.TrimRight(targetDir, "/") {
			skipped++
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		merr := c.Move(ctx, p, joinRemote(targetDir, baseName(p)))
		cancel()
		if merr != nil {
			if errors.Is(merr, netdisk.ErrUnauthorized) {
				return services.FailMsg(s.hint(merr))
			}
			failed = append(failed, baseName(p)+"："+merr.Error())
			continue
		}
		moved++
	}
	if moved == 0 && len(failed) > 0 {
		return services.FailMsg(strings.Join(failed, "；"))
	}
	return services.OkMsg(map[string]any{"moved": moved, "skipped": skipped, "failed": failed}, "已移动")
}

// NetdiskDelete 批量删除。逐个删，失败的收集起来一起回报——
// 一个文件删不掉（被占用/权限）不该让其余选中项也跟着失败。
func (s *NetdiskService) NetdiskDelete(pathsJSON string) *services.ApiResult {
	paths, err := decodePaths(pathsJSON)
	if err != nil {
		return services.FailMsg("路径列表格式不正确")
	}
	if len(paths) == 0 {
		return services.FailMsg("没有选中任何项目")
	}
	c, r := s.client()
	if r != nil {
		return r
	}
	deleted, failed := 0, make([]string, 0, len(paths))
	for _, p := range paths {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		derr := c.Delete(ctx, p)
		cancel()
		if derr != nil {
			if errors.Is(derr, netdisk.ErrUnauthorized) {
				return services.FailMsg(s.hint(derr))
			}
			failed = append(failed, baseName(p)+"："+derr.Error())
			continue
		}
		deleted++
	}
	if deleted == 0 {
		return services.FailMsg(strings.Join(failed, "；"))
	}
	return services.OkMsg(map[string]any{"deleted": deleted, "failed": failed}, "已删除")
}

// NetdiskSearch 在指定目录下按名称递归搜索（护栏见 netdisk.SearchOptions）。
//
// 超时但已找到一部分时返回那一部分而不是报错：网盘搜索本来就是「尽力而为」，
// 让用户看到部分结果比看到一个红色错误有用。
func (s *NetdiskService) NetdiskSearch(remotePath, keyword string) *services.ApiResult {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return services.Ok([]netdisk.Entry{})
	}
	c, r := s.client()
	if r != nil {
		return r
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	items, err := c.Search(ctx, remotePath, keyword, netdisk.SearchOptions{})
	if err != nil && len(items) == 0 {
		return services.FailMsg(s.hint(err))
	}
	return services.Ok(items)
}

// validName 校验用户输入的单段名字（新建目录 / 重命名）。
//
// 名字里出现分隔符等于让用户从 UI 拼远端路径，会绕过「只改这一段」的预期，
// 所以一律拒绝；".." 也必须挡掉。
func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", errors.New("名称不能为空")
	case name == "." || name == "..":
		return "", errors.New("名称不合法")
	case strings.ContainsAny(name, `/\`):
		return "", errors.New("名称不能包含 / 或 \\")
	case len([]rune(name)) > 120:
		return "", errors.New("名称不能超过 120 个字符")
	}
	return name, nil
}

// joinRemote 拼远端路径。不直接用 path.Join：它会清洗 ".."，而合法文件名里
// 本不该出现 ".."，清洗只会把一个非法输入悄悄变成另一个路径。
func joinRemote(dir, name string) string {
	dir = strings.TrimRight(strings.TrimSpace(dir), "/")
	if dir == "" {
		return "/" + name
	}
	return dir + "/" + name
}

// decodePaths 解析前端传来的 JSON 路径数组（空项已剔除）。
func decodePaths(raw string) ([]string, error) {
	var in []string
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(in))
	for _, p := range in {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

// ---- 上传 / 批量下载 / 交给下载器 ----

// uploadProgress 上传进度事件载荷（quickdock:netdisk:upload）。
// 字段名与下载事件对齐，前端可以共用一套进度行渲染。
type uploadProgress struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Percent int    `json:"percent"`
	Phase   string `json:"phase"` // uploading | done | error
	Err     string `json:"err"`
	Index   int    `json:"index"` // 第几个 / 共几个，批量上传时显示 "2/5"
	Count   int    `json:"count"`
}

// NetdiskUpload 把本机选中的文件上传到 remoteDir（异步，进度走事件）。
func (s *NetdiskService) NetdiskUpload(localPathsJSON, remoteDir string) *services.ApiResult {
	locals, err := decodePaths(localPathsJSON)
	if err != nil {
		return services.FailMsg("文件列表格式不正确")
	}
	if len(locals) == 0 {
		return services.FailMsg("没有选择文件")
	}
	c, r := s.client()
	if r != nil {
		return r
	}
	go s.runUploads(c, locals, remoteDir)
	return services.Ok(len(locals))
}

// runUploads 逐个上传。串行而不是并发：网盘上传本就是带宽瓶颈，并发只会让
// 每个文件都变慢，还会触发网关的连接数限制。
func (s *NetdiskService) runUploads(c *netdisk.Client, locals []string, remoteDir string) {
	emit := func(p uploadProgress) {
		if s.App == nil || s.App.App() == nil {
			return
		}
		s.App.App().Event.Emit("quickdock:netdisk:upload", p)
	}
	count := len(locals)
	for i, lp := range locals {
		name := filepath.Base(lp)
		remote := joinRemote(remoteDir, name)
		// 每条上传独立可取消（批量里也能只停其中一个）；end 必须在每个分支收尾调用。
		itemCtx, end := s.beginTransfer("up:" + remote)
		row := uploadProgress{
			Name: name, Path: remote,
			Index: i + 1, Count: count, Phase: "uploading", Total: -1,
		}
		st, err := os.Stat(lp)
		if err != nil {
			end()
			row.Phase, row.Err = "error", "找不到本地文件："+err.Error()
			emit(row)
			continue
		}
		if st.IsDir() {
			end()
			row.Phase, row.Err = "error", "暂不支持上传文件夹"
			emit(row)
			continue
		}
		f, err := os.Open(lp)
		if err != nil {
			end()
			row.Phase, row.Err = "error", "无法读取本地文件："+err.Error()
			emit(row)
			continue
		}
		row.Total = st.Size()
		emit(row)
		uerr := c.UploadGuarded(itemCtx, row.Path, f, st.Size(), func(done, total int64) {
			pct := 0
			if total > 0 {
				pct = int(done * 100 / total)
			}
			emit(uploadProgress{
				Name: name, Path: row.Path, Done: done, Total: total, Percent: pct,
				Phase: "uploading", Index: i + 1, Count: count,
			})
		})
		f.Close()
		end()
		if uerr != nil {
			row.Phase, row.Err = "error", s.hint(uerr)
			emit(row)
			continue
		}
		row.Done, row.Percent, row.Phase = st.Size(), 100, "done"
		emit(row)
	}
}

// NetdiskDownloadBatch 把选中的文件下载到同一个本地目录（每个文件一条进度事件）。
func (s *NetdiskService) NetdiskDownloadBatch(pathsJSON, destDir string) *services.ApiResult {
	paths, err := decodePaths(pathsJSON)
	if err != nil {
		return services.FailMsg("路径列表格式不正确")
	}
	if len(paths) == 0 {
		return services.FailMsg("没有选中任何文件")
	}
	destDir = strings.TrimSpace(destDir)
	if !filepath.IsAbs(destDir) {
		return services.FailMsg("保存目录必须是绝对路径")
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return services.FailMsg("创建保存目录失败：" + err.Error())
	}
	c, r := s.client()
	if r != nil {
		return r
	}
	// used 记下本批已分配的路径：两个同名的远端文件（不同目录）在同一批里
	// 都会 Stat 到「目标不存在」，只看磁盘就会出现两个任务写同一个文件。
	used := make(map[string]bool, len(paths))
	for _, p := range paths {
		dest := uniqueDest(destDir, baseName(p), used)
		used[dest] = true
		go s.runDownload(c, p, dest)
	}
	return services.Ok(len(paths))
}

// uniqueDest 同名文件不覆盖：依次试 "名字 (1).ext"。
// used 是本批已分配的目标（磁盘上还不存在），只有真的撞名才进循环。
func uniqueDest(dir, name string, used map[string]bool) string {
	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); err != nil && !used[dest] {
		return dest
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		cand := filepath.Join(dir, stem+" ("+strconv.Itoa(i)+")"+ext)
		if _, err := os.Stat(cand); err != nil && !used[cand] {
			return cand
		}
	}
	return dest
}

// NetdiskSendToDownloader 把选中的文件交给 aria2 下载（下载器页可见进度）。
//
// 为什么不是把网关地址直接给 aria2：网关要 Basic Auth，而 aria2 的 http-user /
// http-pass 会明文进任务记录；而且网关地址一旦换了端口就全失效。走本机代理
// （带随机令牌、Range 透传）既免了凭据外泄，也让 aria2 的分段请求能落到网关上。
func (s *NetdiskService) NetdiskSendToDownloader(pathsJSON string) *services.ApiResult {
	paths, err := decodePaths(pathsJSON)
	if err != nil {
		return services.FailMsg("路径列表格式不正确")
	}
	if len(paths) == 0 {
		return services.FailMsg("没有选中任何文件")
	}
	if s.Downloader == nil {
		return services.FailMsg("下载器未接入，请重启 QuickDock")
	}
	p := s.ensureProxy()
	if p == nil {
		return services.FailMsg("本地代理通道未启动，无法把网盘文件交给下载器")
	}
	added, failed := 0, make([]string, 0, len(paths))
	for _, rp := range paths {
		name := baseName(rp)
		opts, _ := json.Marshal(map[string]string{
			"out": name,
			// 单连接：网关与各家网盘对多段 Range 的支持参差，夸克多连接还容易
			// 触发限流。网盘任务宁可慢一点，也不要下一半出错。
			"split":                     "1",
			"max-connection-per-server": "1",
		})
		res := s.Downloader.DlAddNamed(p.URL(rp, false), "", name, string(opts))
		if res == nil || res.Code != 0 {
			msg := "未知错误"
			if res != nil {
				msg = res.Msg
			}
			failed = append(failed, name+"："+msg)
			continue
		}
		added++
	}
	if added == 0 {
		return services.FailMsg(strings.Join(failed, "；"))
	}
	return services.OkMsg(map[string]any{"added": added, "failed": failed}, "已交给下载器")
}

// baseName 取远端路径最后一段作为展示名（不引 path 包只为这一个用途）。
func baseName(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
