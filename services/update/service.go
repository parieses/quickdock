// Package update 自动更新：检查、下载、验签与安装。
package update

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/services"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

// UpdateService 承载自动更新领域方法。
type UpdateService struct {
	App *services.AppService

	// changelog / changelogEn 内嵌的 CHANGELOG.md 全文（main.go //go:embed 后经构造器注入）。
	// 双语：zh 是主文件（CI 更新说明也用它），en 是 CHANGELOG.en.md，GetChangelog 按界面语言选。
	// 存原文不存解析结果：解析在 GetChangelog 调用时才做，内存占用可忽略。
	changelog   string
	changelogEn string

	// 两个锁分工：lastUpdateCheckMu 保护缓存的读写，updateCheckMu 串行化发起检查本身。
	lastUpdateCheck   *UpdateStatus
	lastUpdateCheckMu sync.RWMutex
	updateCheckMu     sync.Mutex

	// autoStop 自动更新循环的退出信号：应用退出路径要能收尾常驻 goroutine，
	// 与 reminder/monitor 等循环的 schedulerQuit 同一纪律。
	autoStop     chan struct{}
	autoStopOnce sync.Once
}

// NewUpdateService 创建更新门面服务。changelog / changelogEn 是根目录 CHANGELOG.md 与
// CHANGELOG.en.md 的内嵌全文，供设置 → 关于的「版本更新日志」按界面语言展示；
// 传空串时 GetChangelog 返回空列表，不影响更新链路。
func NewUpdateService(app *services.AppService, changelog, changelogEn string) *UpdateService {
	return &UpdateService{App: app, changelog: changelog, changelogEn: changelogEn}
}

// ===== 内部辅助 =====

// recoverPanic 兜底 recover 打日志
func recoverPanic(context string) {
	logger.RecoverPanic(context)
}

// ===== UpdateStatus =====

// UpdateStatus 返回给前端的更新状态
type UpdateStatus struct {
	CurrentVersion   string  `json:"currentVersion"`
	State            string  `json:"state"` // idle / checking / available / up-to-date / downloading / ready / error
	AvailableVersion string  `json:"availableVersion,omitempty"`
	ReleaseNotes     string  `json:"releaseNotes,omitempty"`
	DownloadProgress float64 `json:"downloadProgress,omitempty"`
	Error            string  `json:"error,omitempty"`
}

// ===== UpdateService 方法 =====

// appVersion 返回当前版本号（内部使用）。
//
// 与对外方法分开是必要的：GetAppVersion 按 R11 必须返回 *services.ApiResult，
// 而 runCheck 等内部路径要的只是裸字符串，若去调对外方法就得层层解包。
func (a *UpdateService) appVersion() string {
	if a.App.AppVersion != "" {
		return a.App.AppVersion
	}
	return "0.0.0"
}

// GetAppVersion 返回当前应用版本号
func (a *UpdateService) GetAppVersion() *services.ApiResult {
	return services.Ok(a.appVersion())
}

// runCheck 执行一次更新探测（阻塞，串行于 updateCheckMu）
func (a *UpdateService) runCheck(ctx context.Context) *UpdateStatus {
	a.updateCheckMu.Lock()
	defer a.updateCheckMu.Unlock()

	release, err := a.App.App().Updater.Check(ctx)
	if err != nil {
		st := &UpdateStatus{
			CurrentVersion: a.appVersion(),
			State:          "error",
			Error:          friendlyError(err),
		}
		a.setLastCheck(st)
		return st
	}
	if release == nil {
		st := &UpdateStatus{CurrentVersion: a.appVersion(), State: "up-to-date"}
		a.setLastCheck(st)
		return st
	}

	// 该版本已被守卫判定为"替换后版本号不变"，不再提示
	if IsVersionSkipped(release.Version) {
		logger.W("[update] 版本 %s 已被忽略（连续替换后版本号未变化），本次按已是最新处理", release.Version)
		st := &UpdateStatus{CurrentVersion: a.appVersion(), State: "up-to-date"}
		a.setLastCheck(st)
		return st
	}

	st := &UpdateStatus{
		CurrentVersion:   a.appVersion(),
		State:            "available",
		AvailableVersion: release.Version,
		ReleaseNotes:     release.Notes,
	}
	a.setLastCheck(st)
	return st
}

func (a *UpdateService) setLastCheck(st *UpdateStatus) {
	a.lastUpdateCheckMu.Lock()
	a.lastUpdateCheck = st
	a.lastUpdateCheckMu.Unlock()
}

func (a *UpdateService) getLastCheck() *UpdateStatus {
	a.lastUpdateCheckMu.RLock()
	defer a.lastUpdateCheckMu.RUnlock()
	return a.lastUpdateCheck
}

func (a *UpdateService) emitUpdateStatus(st *UpdateStatus) {
	if a.App.App() == nil {
		return
	}
	a.App.App().Event.Emit("quickdock:update:status", st)
}

// CheckForUpdates 手动检查更新（阻塞直到检查完成）
//
// 语义说明：网络失败等探测期错误由 UpdateStatus.State="error" 表达，仍走 Code=0——
// 「检查完了，结论是失败」与「接口本身没跑起来」不是一回事，前者不该触发前端
// 的统一错误弹窗。只有更新器压根没初始化这种前置失败才返回 Code=1。
func (a *UpdateService) CheckForUpdates() *services.ApiResult {
	if a.App.App() == nil || a.App.App().Updater == nil {
		return services.FailMsg("更新器未初始化")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return services.Ok(a.runCheck(ctx))
}

// DownloadUpdate 下载发现的更新（阻塞直到下载完成）
func (a *UpdateService) DownloadUpdate() *services.ApiResult {
	if a.App.App() == nil || a.App.App().Updater == nil {
		return services.FailMsg("更新器未初始化")
	}

	state := a.App.App().Updater.State()
	// 失败后 wails 把状态置为 StateError，但待安装的 release 仍在（transition 不清
	// pending）。这里只认 StateAvailable 的话，用户点「重试」会立刻收到
	// 「没有待下载的更新」——重试入口形同虚设，下载器里的断点续传也永远跑不到。
	if state != updater.StateAvailable && state != updater.StateError {
		return services.FailMsg("没有待下载的更新")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	// 走 Fail 而非包成 State="error" 的 Ok：下载失败是需要用户知道并可能重试的
	// 操作失败，且 Fail 会带调用点落日志——此前更新失败在日志里完全无痕。
	if err := a.App.App().Updater.DownloadAndInstall(ctx); err != nil {
		return services.Fail(err)
	}

	return services.Ok(&UpdateStatus{
		CurrentVersion: a.appVersion(),
		State:          "ready",
	})
}

// RestartApp 在下载并验签完成后执行"就地替换"更新
func (a *UpdateService) RestartApp() *services.ApiResult {
	logger.I("[update] 就地替换更新：派生 helper，父进程退出后覆盖 exe 并重新拉起（免安装器/UAC）")
	if a.App.App() == nil || a.App.App().Updater == nil {
		return services.FailMsg("更新器未初始化")
	}

	if a.App.PrepareQuitFn != nil {
		a.App.PrepareQuitFn()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	targetVersion := ""
	if lc := a.getLastCheck(); lc != nil {
		targetVersion = lc.AvailableVersion
	}
	MarkPendingUpdate(targetVersion)

	if err := a.App.App().Updater.Restart(ctx); err != nil {
		ClearPendingUpdate()
		return services.Fail(fmt.Errorf("启动就地替换更新失败: %w", err))
	}
	return services.Ok(nil)
}

// GetUpdateState 获取当前更新器状态
func (a *UpdateService) GetUpdateState() *services.ApiResult {
	if a.App.App() == nil || a.App.App().Updater == nil {
		// 更新器不可用是正常状态（如开发模式），不是接口失败，故仍返回 Code=0。
		return services.Ok(&UpdateStatus{
			CurrentVersion: a.appVersion(),
			State:          "unavailable",
		})
	}

	live := a.App.App().Updater.State()
	// 下载失败后 wails 置为 error，但 release 仍待安装（可重试）。对用户来说
	// 「这次没下完」不等于「没有更新」，面板要继续给「下载」按钮——否则重试
	// 入口直接消失，只能靠再点一次「检查更新」碰运气。
	if live == updater.StateError {
		if lc := a.getLastCheck(); lc != nil && lc.AvailableVersion != "" {
			return services.Ok(&UpdateStatus{
				CurrentVersion:   a.appVersion(),
				State:            "available",
				AvailableVersion: lc.AvailableVersion,
				ReleaseNotes:     lc.ReleaseNotes,
			})
		}
	}
	st := &UpdateStatus{
		CurrentVersion: a.appVersion(),
		State:          string(live),
	}
	if live == updater.StateAvailable {
		if lc := a.getLastCheck(); lc != nil {
			st.AvailableVersion = lc.AvailableVersion
			st.ReleaseNotes = lc.ReleaseNotes
		}
	}
	return services.Ok(st)
}

// SkipUpdate 跳过指定版本的更新
func (a *UpdateService) SkipUpdate(version string) *services.ApiResult {
	if a.App.App() == nil || a.App.App().Updater == nil {
		return services.FailMsg("更新器未初始化")
	}
	a.App.App().Updater.SkipVersion(version)
	return services.Ok(nil)
}

// 启动后首次自动检查的延迟与重试策略
const (
	autoCheckFirstDelay    = 30 * time.Second // 避开启动峰值
	autoCheckRetryInterval = 5 * time.Minute  // 首次失败（网络/代理未就绪）后的重试间隔
	autoCheckMaxAttempts   = 3                // 首次检查最多尝试次数
	autoCheckInterval      = 24 * time.Hour   // 稳定后的周期
)

// StartAutoUpdateChecker 启动后台定时检查
//
// 注意：首次检查必须在进入 ticker 循环「之前」显式调用一次。
// ticker.C 要等满一个周期才首次触发，若只靠 for range ticker.C，
// 启动后的首次自动检查会被推迟整整一个周期（24h）——曾因此导致
// 「新版本已发布但应用从不主动提示」。同理，首次检查若因网络/代理
// 尚未就绪而失败，需短间隔重试，否则同样要等 24h 才会再试。
func (a *UpdateService) StartAutoUpdateChecker() {
	if a.App.App() == nil || a.App.App().Updater == nil {
		return
	}
	if a.autoStop == nil {
		a.autoStop = make(chan struct{})
		// Once 必须一起重置：Stop 用 once 保证只 close 一次，用完不复位的话，
		// 「关掉模块再启用」时新的那一刻 once 已经是 done，Stop 会变成空操作，
		// 循环再也停不下来。
		a.autoStopOnce = sync.Once{}
	}
	stop := a.autoStop
	go func() {
		defer recoverPanic("auto update checker")

		// sleep 全部走 timer + select：stop 关闭时立刻退出，不等 sleep 醒。
		wait := func(d time.Duration) bool {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-stop:
				return false
			case <-t.C:
				return true
			}
		}

		if !wait(autoCheckFirstDelay) {
			return
		}
		for attempt := 1; attempt <= autoCheckMaxAttempts; attempt++ {
			if a.backgroundCheck() {
				break
			}
			if attempt == autoCheckMaxAttempts {
				logger.W("[update] 启动自动检查连续失败 %d 次，转为每 %s 检查一次",
					autoCheckMaxAttempts, autoCheckInterval)
				break
			}
			logger.W("[update] 启动自动检查失败（第 %d/%d 次），%s 后重试",
				attempt, autoCheckMaxAttempts, autoCheckRetryInterval)
			if !wait(autoCheckRetryInterval) {
				return
			}
		}

		ticker := time.NewTicker(autoCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.backgroundCheck()
			}
		}
	}()
}

// StopAutoUpdateChecker 令自动更新循环退出（幂等）。退出路径在关 DB 之前调。
//
// 停完把 autoStop 置回 nil，让 StartAutoUpdateChecker 能重新建通道 + 重置 once，
// 这样「设置里关掉更新检查再打开」才真的能恢复检查，而不是表面启停。
func (a *UpdateService) StopAutoUpdateChecker() {
	if a.autoStop == nil {
		return
	}
	a.autoStopOnce.Do(func() { close(a.autoStop) })
	a.autoStop = nil
}

// backgroundCheck 单次后台检查。
// 返回 true 表示本次检查「成功完成」（无论结果是已是最新还是有更新）；
// 返回 false 表示检查失败（如网络错误），调用方可据此重试。
func (a *UpdateService) backgroundCheck() bool {
	u := a.App.App().Updater
	switch u.State() {
	case updater.StateReady, updater.StateDownloading, updater.StateVerifying,
		updater.StateInstalling, updater.StateAvailable:
		// 已处于"有更新/安装中"状态，无需重复检查
		return true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	status := a.runCheck(ctx)
	if status == nil {
		return false
	}
	a.emitUpdateStatus(status)
	if status.State == "error" {
		return false
	}

	if status.State == "available" {
		logger.I("[update] 后台检查发现新版本 %s（当前 %s）", status.AvailableVersion, status.CurrentVersion)
	} else {
		logger.I("[update] 后台检查完成：%s（当前 %s）", status.State, status.CurrentVersion)
	}
	return true
}

// friendlyError 将底层网络错误转为用户友好的中文提示
func friendlyError(err error) string {
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "connectex") || strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "i/o timeout") || strings.Contains(lower, "no route to host") ||
		strings.Contains(lower, "wsarecv") || strings.Contains(lower, "connection attempt failed"):
		return "网络连接失败，无法访问 GitHub。请检查网络或配置代理（HTTPS_PROXY），也可手动从 GitHub Releases 下载。"
	case strings.Contains(lower, "no such host") || strings.Contains(lower, "dns lookup failed"):
		return "DNS 解析失败，无法解析 GitHub 域名。请检查网络连接或 DNS 配置。"
	case strings.Contains(lower, "tls") || strings.Contains(lower, "certificate"):
		return "TLS/SSL 连接错误。请检查系统时间或网络环境。"
	case strings.Contains(lower, "context deadline exceeded") ||
		strings.Contains(lower, "client.timeout") || strings.Contains(lower, "exceeded while reading"):
		return "下载超时：安装包体积较大或网络连接较慢导致下载未完成。已下载的部分已保存，点击重试会从断点继续；也可配置代理（HTTPS_PROXY 环境变量）或手动从 GitHub Releases 下载安装。"
	case strings.Contains(lower, "github: download"):
		return "下载安装包失败：直连 GitHub 与加速镜像均无法访问。请检查网络或配置代理（HTTPS_PROXY），也可手动从 GitHub Releases 页面下载安装。"
	default:
		return msg
	}
}
