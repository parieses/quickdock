// 下载器常驻循环：ticker 驱动的进度快照、WS 事件接入、限速时段检查。
// 这里只放「自己会跑」的代码；业务方法留在 service.go。
package download

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"quickdock/internal/aria2"
	"quickdock/internal/db"
	envengine "quickdock/internal/env"
	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/services"
)

// recordState 把一次状态观察写进 dl_tasks。
//
// 只在状态变化时调用（emitSnapshot 里判），所以写频率跟任务状态切换次数同阶，
// 不是每秒一次。终态要盖 finished_at：历史列表按它显示「完成于何时」。
func (s *DownloadService) recordState(t aria2.TaskView) {
	now := time.Now().UnixMilli()
	var finished int64
	switch t.Status {
	case db.DlStatusComplete, db.DlStatusError, "removed":
		finished = now
	}
	if err := s.App.DB.UpdateDlTaskState(t.GID, t.Status, t.Total, t.Completed, t.Error, now, finished); err != nil {
		logger.W("[download] 记录任务状态失败 gid=%s: %v", t.GID, err)
	}
}

func (s *DownloadService) startPoller() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 任何「启用 / 新建任务 / 握手成功」走到这里都视为重新连上。
	s.disconnected.Store(false)
	if s.ticker != nil {
		return
	}
	// 1s ticker：WS 在线时事件负责即时刷新，轮询降为 3s 兜底；断线回到 1s。
	tk := time.NewTicker(time.Second)
	stop := make(chan struct{})
	s.ticker, s.stopCh = tk, stop
	s.startEventsLocked()
	go func() {
		n := 0
		for {
			select {
			case <-tk.C:
				n++
				if s.wsAlive.Load() && n%3 != 0 {
					continue
				}
				s.emitSnapshot()
			case <-stop:
				return
			}
		}
	}()
	go s.scheduleLoop(stop)
}

// startEventsLocked 调用方必须已持有 s.mu。
func (s *DownloadService) startEventsLocked() {
	if s.eventsCancel != nil {
		return
	}
	cfg, err := aria2.LoadConfig()
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.eventsCancel = cancel
	aria2.Subscribe(ctx, cfg, s.onEventConnect, s.onAria2Event)
}

func (s *DownloadService) onEventConnect(ok bool) {
	s.wsAlive.Store(ok)
	if app := s.App.App(); app != nil {
		app.Event.Emit("quickdock:dl:ws", ok)
	}
}

func (s *DownloadService) onAria2Event(n aria2.Notification) {
	// 事件到达就立刻要一次全量快照（异步，别卡住 WS 读循环）；
	// 终态通知由 emitSnapshot 统一发，notified 保证 WS 与轮询不会重复打扰。
	_ = n
	s.forceFull.Store(true)
	if !s.eventPending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.eventPending.Store(false)
		s.emitSnapshot()
	}()
}

func (s *DownloadService) stopPoller() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ticker != nil {
		s.ticker.Stop()
		s.ticker = nil
	}
	if s.stopCh != nil {
		close(s.stopCh)
		s.stopCh = nil
	}
	if s.eventsCancel != nil {
		s.eventsCancel()
		s.eventsCancel = nil
	}
	s.wsAlive.Store(false)
}

// dlTaskDelta 是 quickdock:dl:tasks 的载荷。
//
// 旧载荷是整表数组，1s 一次。200 条任务时前端每秒重建整张列表：即使只有一条
// 在走，也要给所有卡片重算 props。现在只推变化项，Full 只用来做首轮基线与
// 每分钟重同步（丢事件时自愈）。
type dlTaskDelta struct {
	Changed []aria2.TaskView `json:"changed"`
	Removed []string         `json:"removed"`
	Full    bool             `json:"full"`
}

// dlProgressStep 进度按百分点算阈值：1% 对 1GB 文件就是 10MB，足够让「1s 一次」
// 的观感不变，又不会为了 0.01% 把整条任务推下去。速度 / 连接数这类高频字段
// 不参与比较——它们每秒都在变，放进比对等于退回整表广播。
const dlProgressStep = 1.0

// taskMateriallyChanged 判断两次快照之间这条任务有没有值得推给前端的实质变化。
func taskMateriallyChanged(old, next aria2.TaskView) bool {
	if old.Status != next.Status || old.Stale != next.Stale {
		return true
	}
	if old.Name != next.Name || old.Error != next.Error || old.Path != next.Path ||
		old.Dir != next.Dir || old.URL != next.URL || old.Source != next.Source {
		return true
	}
	if old.Total != next.Total || old.FileCount != next.FileCount ||
		old.InfoHash != next.InfoHash || old.IsTorrent != next.IsTorrent ||
		old.TorrentName != next.TorrentName {
		return true
	}
	d := next.Progress - old.Progress
	if d < 0 {
		d = -d
	}
	return d >= dlProgressStep
}

func (s *DownloadService) emitSnapshot() {
	if !s.snapMu.TryLock() {
		return
	}
	defer s.snapMu.Unlock()

	s.tickCount++
	full := s.forceFull.Swap(false) || s.tickCount%5 == 0
	tasks, err := s.snapshotLocked(full)
	s.mu.Lock()
	if err != nil {
		// 全量刷新失败要把标记放回去，否则下一轮会带着旧缓存走快路径。
		if full {
			s.forceFull.Store(true)
		}
		s.failStreak++
		streak := s.failStreak
		blocked := s.engineBlocked.Load()
		if blocked {
			// 熔断后不再每 30 轮刷 W：10 分钟一条 I 足够提醒，日志别再滚屏。
			if streak == 3 || streak%600 == 0 {
				logger.I("[download] aria2 启动已被配置阻断，等待下载设置修正后重试（连续失败 %d 次）", streak)
			}
		} else if streak == 3 || streak%30 == 0 {
			logger.W("[download] 轮询 aria2 连续失败 %d 次: %v", streak, err)
		}
		s.mu.Unlock()
		// 连续失败到阈值才自愈：单次超时可能只是 daemon 正在保存会话 / 合并分片。
		// 异步执行，别把 Stop+Start 阻塞在快照推送链路上。
		if streak >= 6 && !blocked {
			go s.recoverEngine(err)
		}
		return
	}
	if s.failStreak >= 3 {
		logger.I("[download] aria2 状态轮询已恢复")
	}
	s.failStreak = 0
	newly := []aria2.TaskView{}
	failed := []aria2.TaskView{}
	// 首轮只记基线：aria2 会话恢复出来的历史终态会被一次性拉回来，逐个弹
	// 「下载完成」是纯打扰。从第二轮起，连「第一次看到就已经是终态」的任务也
	// 要补一条通知——几秒就下完的小文件可能整个生命周期都落在两轮轮询之间，
	// 若继续用 old != "" 门槛，这条通知会永久丢失（notified 只负责去重）。
	firstPass := !s.primed
	for _, t := range tasks {
		old := s.prev[t.GID]
		if !t.Stale && old != t.Status && !firstPass {
			if t.Status == "complete" {
				newly = append(newly, t)
			}
			if t.Status == "error" {
				failed = append(failed, t)
			}
		}
		// 状态一变就把快照写进 dl_tasks：这是重启后唯一还能看到的历史来源。
		// stale 项本身就是从库里读出来的，再写回去只会在每个 full tick 刷一遍
		// updated_at（纯写放大），跳过。
		if !t.Stale && old != t.Status {
			s.recordState(t)
		}
		s.prev[t.GID] = t.Status
	}
	s.primed = true
	// 每 10 分钟裁一次历史：只留最近 500 条终态记录，避免几年后这张表几千行
	// 全都拉到内存里参与合并。非终态（还在跑）的记录不在删除范围内。
	if s.tickCount%600 == 0 {
		if n, err := s.App.DB.PruneDlTasks(500); err != nil {
			logger.W("[download] 清理下载历史失败: %v", err)
		} else if n > 0 {
			logger.I("[download] 已清理 %d 条过期下载历史", n)
		}
	}
	// 任务被移除后清掉去重标记，否则重试生成的新状态可能被旧记录挡住。
	// 只把「当前真正在 aria2 里」的任务算活跃：tasks 还混着 historyViews 补的
	// stale 历史项，把它们当 alive 会让这些 GID 的标记永远留在 map 里不回收。
	alive := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		if !t.Stale {
			alive[t.GID] = true
		}
	}
	for k := range s.notified {
		if i := strings.LastIndexByte(k, ':'); i > 0 && !alive[k[:i]] {
			delete(s.notified, k)
		}
	}
	for gid := range s.prev {
		if !alive[gid] {
			delete(s.prev, gid)
		}
	}
	s.sizeMu.Lock()
	for gid := range s.knownSize {
		if !alive[gid] {
			delete(s.knownSize, gid)
		}
	}
	for gid := range s.sizeProbeTried {
		if !alive[gid] {
			delete(s.sizeProbeTried, gid)
		}
	}
	s.sizeMu.Unlock()
	// —— 增量打包 ——
	// 首轮（sent 为空）与每分钟一次必须给整表：前端在页面卸载期间可能漏掉事件，
	// 光靠 DlList 兜底不够，full 是最后一道自愈。
	pushAll := len(s.sent) == 0 || s.tickCount%60 == 0
	delta := dlTaskDelta{Full: pushAll}
	nextSent := make(map[string]aria2.TaskView, len(tasks))
	for _, t := range tasks {
		nextSent[t.GID] = t
	}
	if pushAll {
		delta.Changed = tasks
	} else {
		for _, t := range tasks {
			if old, ok := s.sent[t.GID]; !ok || taskMateriallyChanged(old, t) {
				delta.Changed = append(delta.Changed, t)
			}
		}
		for gid := range s.sent {
			if _, ok := nextSent[gid]; !ok {
				delta.Removed = append(delta.Removed, gid)
			}
		}
	}
	s.mu.Unlock()

	if app := s.App.App(); app != nil {
		// 没有变化就不发。空事件也会让前端重建一次数组，一秒一次纯属白烧。
		if delta.Full || len(delta.Changed) > 0 || len(delta.Removed) > 0 {
			app.Event.Emit("quickdock:dl:tasks", delta)
			// 只在真正推出去之后才认这份基线：app 未就绪时吞掉的事件，下一轮
			// 还得整表补上，否则前端会永久缺这一段。
			s.mu.Lock()
			s.sent = nextSent
			s.mu.Unlock()
		}
		// 全局统计按真实时间 5s 一次：WS 在线时轮询会降频，按 tick 计数会越推越慢。
		if time.Since(s.lastGlobal) >= 5*time.Second {
			s.lastGlobal = time.Now()
			if cfg, e := aria2.LoadConfig(); e == nil {
				if g, e := aria2.NewClient(cfg).GetGlobalStat(); e == nil {
					app.Event.Emit("quickdock:dl:global", GlobalStatView{
						DownloadSpeed: parseInt64(g.DownloadSpeed),
						UploadSpeed:   parseInt64(g.UploadSpeed),
						Active:        int(parseInt64(g.NumActive)),
						Waiting:       int(parseInt64(g.NumWaiting)),
						Stopped:       int(parseInt64(g.NumStopped)),
						StoppedTotal:  int(parseInt64(g.NumStoppedTotal)),
					})
				}
			}
		}
	}
	for _, t := range newly {
		s.notifyTerminal(t, true)
	}
	for _, t := range failed {
		s.notifyTerminal(t, false)
	}
	// 同时完成多个任务时只打开第一个所在目录，避免一次弹出一堆资源管理器窗口。
	if len(newly) > 0 {
		s.onCompleted(newly[0])
	}
	s.maybeGuardDisk(tasks)
}

// ===== 磁盘守卫 / 引擎自愈 =====

const (
	// 0/0 任务的 URL 大小探测：失败（预签名过期等）也冷却，别每轮发请求。
	sizeProbeCooldown = 5 * time.Minute
	// 磁盘检查是本地系统调用，但别跟 1s 轮询一起跑；30s 足够在写满前拦住。
	diskGuardInterval = 30 * time.Second
	// 低于 1GiB 就暂停：aria2 的 write cache 刷盘失败会让整个 daemon 卡死，
	// 等真的写到 0 字节再处理已经来不及了。
	diskGuardMinFree = uint64(1) << 30
	// 自愈冷却：避免卡死实例反复 Stop+Start 形成重启风暴。
	engineRecoverCooldown = 60 * time.Second
	// 连续这么多次自愈都失败就停手，等配置被修正；3 次 × 60s 足够排除偶发抖动。
	engineRecoverMaxFails = 3
)

// maybeGuardDisk 只在间隔到了时才起一次检查，避免每轮快照都创建 goroutine。
func (s *DownloadService) maybeGuardDisk(tasks []aria2.TaskView) {
	s.mu.Lock()
	if time.Since(s.diskCheckedAt) < diskGuardInterval {
		s.mu.Unlock()
		return
	}
	s.diskCheckedAt = time.Now()
	s.mu.Unlock()
	go s.guardDiskSpace(tasks)
}

// guardDiskSpace 在活跃任务把目标盘写满之前强制暂停全部任务。
// 这是「下载过大文件 → aria2 daemon 无响应」的治本兜底：新建弹框的大小预检
// 只能覆盖添加瞬间，多任务并行/其它程序占盘仍会把剩余空间吃到 0。
func (s *DownloadService) guardDiskSpace(tasks []aria2.TaskView) {
	if s.App == nil {
		return
	}
	cfg, err := aria2.LoadConfig()
	if err != nil || cfg.IsRemote() {
		return // 文件写在远端，本机剩余空间不适用
	}
	dirs := make(map[string]bool)
	active := false
	for _, t := range tasks {
		if t.Status != "active" {
			continue
		}
		active = true
		d := strings.TrimSpace(t.Dir)
		if d == "" {
			d = cfg.DownloadDir
		}
		if d != "" {
			// Windows 路径大小写不敏感，按盘去重免得同一卷查 N 次。
			dirs[strings.ToLower(filepath.Clean(d))] = true
		}
	}
	if !active {
		// 任务都停了，允许下次空间再次吃紧时重新触发。
		s.diskPaused.Store(false)
		return
	}
	if s.diskPaused.Load() {
		return
	}
	var minFree uint64
	found := false
	for d := range dirs {
		ds, e := aria2.CheckDiskSpace(d)
		if e != nil || ds.Free == 0 {
			continue
		}
		if !found || ds.Free < minFree {
			minFree, found = ds.Free, true
		}
	}
	if !found || minFree >= diskGuardMinFree {
		return
	}
	if err := s.simpleCall(func(c *aria2.Client) error { return c.PauseAll(true) }); err != nil {
		logger.W("[download] 磁盘空间不足，自动暂停全部任务失败: %v", err)
		return
	}
	s.diskPaused.Store(true)
	s.invalidate()
	logger.W("[download] 目标盘仅剩 %d 字节，已自动暂停全部任务，避免 aria2 写盘卡死", minFree)
	title := "磁盘空间不足"
	body := "目标盘剩余空间不足 1 GiB，已自动暂停全部下载任务。清理磁盘或更换保存目录后可继续。"
	services.PushNotificationI18n(s.App, "system", "error", title, body, "page:download", "disk-guard", services.NotifyI18n{
		Title: []services.NotifyPart{services.NotifyKey("ncDlDiskLowTitle", nil)},
		Body:  []services.NotifyPart{services.NotifyKey("ncDlDiskLowBody", nil)},
	})
	s.App.NotifyDesktop("dl-disk-guard", title, body)
}

// recoverEngine 处理「进程还在但 RPC 全超时 / 进程已退出」两种掉线。
// 环境层看门狗只看端口，识别不出卡死的 daemon，所以由轮询链路自己兜底。
func (s *DownloadService) recoverEngine(lastErr error) {
	if s.App == nil || s.App.Env == nil || s.disconnected.Load() || s.engineBlocked.Load() {
		return
	}
	cfg, err := aria2.LoadConfig()
	if err != nil || cfg.IsRemote() {
		return // 远程引擎不归本机管，别去动用户机器上的进程
	}
	if !s.recovering.CompareAndSwap(false, true) {
		return
	}
	defer s.recovering.Store(false)
	s.mu.Lock()
	if time.Since(s.lastRecover) < engineRecoverCooldown {
		s.mu.Unlock()
		return
	}
	s.lastRecover = time.Now()
	s.mu.Unlock()

	logger.W("[download] aria2 连续无响应，尝试自愈重启: %v", lastErr)
	s.emitEnginePhase("recovering")
	ver := aria2Version()
	// Stop 内部按端口杀进程树（带镜像校验），能清掉卡死但还占着端口的实例。
	_ = s.App.Env.Stop(envengine.RuntimeAria2, ver)
	if err := s.App.Env.Start(envengine.RuntimeAria2, ver, nil); err != nil {
		// 环境层看门狗现在也认「假活」并会走同一条清理重启路径，两边可能撞在一起。
		// 「服务已在运行」说明对方刚把引擎拉起来，属于自愈已成功，不能再报失败、
		// 更不能把 phase 标成 failed 再弹一条「请手动启动」的通知。
		if strings.Contains(err.Error(), "服务已在运行") {
			logger.I("[download] aria2 已由环境层看门狗拉起，跳过重复自愈")
			s.noteRecoverSuccess()
			s.emitEnginePhase("recovered")
			s.invalidate()
			return
		}
		s.mu.Lock()
		s.recoverFails++
		fails := s.recoverFails
		if fails >= engineRecoverMaxFails {
			s.engineBlocked.Store(true)
		}
		s.mu.Unlock()
		if fails >= engineRecoverMaxFails {
			logger.E("[download] aria2 连续 %d 次自愈失败，已停止自动重启；最后一次错误: %v", fails, err)
			s.emitEnginePhase("failed")
			services.PushNotificationI18n(s.App, "system", "error", "下载引擎无法启动",
				"已停止反复重试。请到「下载设置 - 常规」检查保存目录与端口，保存后会自动重试。",
				"page:download", "engine", services.NotifyI18n{
					Title: []services.NotifyPart{services.NotifyKey("ncDlEngineStartFailTitle", nil)},
					Body:  []services.NotifyPart{services.NotifyKey("ncDlEngineStartFailBody", nil)},
				})
			return
		}
		logger.E("[download] aria2 自愈重启失败（第 %d/%d 次）: %v", fails, engineRecoverMaxFails, err)
		s.emitEnginePhase("failed")
		services.PushNotificationI18n(s.App, "system", "error", "下载引擎异常",
			"引擎无响应且自动重启失败，请在环境管理中手动启动 aria2", "page:download", "engine",
			services.NotifyI18n{
				Title: []services.NotifyPart{services.NotifyKey("ncDlEngineErrorTitle", nil)},
				Body:  []services.NotifyPart{services.NotifyKey("ncDlEngineErrorBody", nil)},
			})
		return
	}
	logger.I("[download] aria2 自愈重启完成，任务将从会话恢复")
	s.noteRecoverSuccess()
	s.emitEnginePhase("recovered")
	services.PushNotificationI18n(s.App, "system", "warning", "下载引擎已重启",
		"引擎曾无响应，已自动恢复；未完成任务从会话继续下载。", "page:download", "engine",
		services.NotifyI18n{
			Title: []services.NotifyPart{services.NotifyKey("ncDlEngineRestartedTitle", nil)},
			Body:  []services.NotifyPart{services.NotifyKey("ncDlEngineRestartedBody", nil)},
		})
	s.invalidate()
}

// noteRecoverSuccess 清掉失败累计：任何一次成功（含看门狗先拉起）都说明
// 引擎本身没问题，不该把旧账带进下一次掉线、平白触发熔断。
func (s *DownloadService) noteRecoverSuccess() {
	s.mu.Lock()
	s.recoverFails = 0
	s.mu.Unlock()
	s.engineBlocked.Store(false)
}

// resetEngineBlock 用户改了设置或手动点「启动」时调用：解除熔断、清冷却，
// 让下一次轮询立刻重试，而不是再等一个 60s。
func (s *DownloadService) resetEngineBlock() {
	s.mu.Lock()
	s.recoverFails = 0
	s.lastRecover = time.Time{}
	s.failStreak = 0
	s.mu.Unlock()
	s.engineBlocked.Store(false)
	s.forceFull.Store(true)
}

// emitEnginePhase 把自愈进度推给下载页：卡死时界面原本会一直停在旧快照，
// 用户只看到日志里刷「daemon 未响应」，不知道引擎正在自动恢复。
func (s *DownloadService) emitEnginePhase(phase string) {
	if app := s.App.App(); app != nil {
		app.Event.Emit("quickdock:dl:engine", map[string]string{"phase": phase})
	}
}

// notifyTerminal 把一个终态推到 toast / 应用内通知中心 / 桌面气泡。
// 轮询与 WS 事件都会走到这里，notified 以 gid:status 去重，不会重复打扰。
func (s *DownloadService) notifyTerminal(t aria2.TaskView, ok bool) {
	if s.App == nil {
		return
	}
	key := t.GID + ":" + t.Status
	s.mu.Lock()
	if s.notified[key] {
		s.mu.Unlock()
		return
	}
	s.notified[key] = true
	s.mu.Unlock()

	cfg, err := aria2.LoadConfig()
	if err != nil || cfg.NotifyDisabled {
		return
	}
	level, title := "error", "下载失败"
	titleKey := "ncDlFailedTitle"
	if ok {
		level, title = "success", "下载完成"
		titleKey = "ncDlDoneTitle"
	}
	body := t.Name
	loc := services.NotifyI18n{
		Title: []services.NotifyPart{services.NotifyKey(titleKey, nil)},
		Body:  []services.NotifyPart{services.NotifyText(t.Name)},
	}
	if !ok && t.Error != "" {
		body = t.Name + "：" + t.Error
		loc.Body = []services.NotifyPart{services.NotifyKey("ncDlErrorBody", map[string]interface{}{
			"name": t.Name, "error": t.Error,
		})}
	}
	notice := DlNotice{OK: ok, Name: t.Name, Error: t.Error}
	services.PushNotificationI18n(s.App, "system", level, title, body, "page:download", t.GID, loc)
	s.App.NotifyDesktop("dl-"+t.GID, title, body)
	if app := s.App.App(); app != nil {
		app.Event.Emit("quickdock:dl:notice", notice)
	}
}

func (s *DownloadService) onCompleted(t aria2.TaskView) {
	cfg, err := aria2.LoadConfig()
	if err != nil || !cfg.AutoOpenFolder {
		return
	}
	target := t.Path
	if target == "" {
		target = t.Dir
	}
	if target == "" {
		return
	}
	if err := platform.RevealInExplorer(target); err != nil {
		logger.W("[download] 打开下载目录失败: %v", err)
	}
}

// ===== 限速时段 =====

func (s *DownloadService) scheduleLoop(stop <-chan struct{}) {
	tk := time.NewTicker(time.Minute)
	defer tk.Stop()
	s.checkSchedule()
	for {
		select {
		case <-tk.C:
			s.checkSchedule()
		case <-stop:
			return
		}
	}
}

func (s *DownloadService) checkSchedule() {
	cfg, err := aria2.LoadConfig()
	if err != nil {
		return
	}
	in := false
	if cfg.Schedule.Enabled {
		in = inTimeWindow(cfg.Schedule.Start, cfg.Schedule.End, time.Now())
	}
	if s.scheduleOn.Swap(in) == in {
		return
	}
	dl, ul := cfg.DownloadLimit, cfg.UploadLimit
	if in {
		if cfg.Schedule.DownloadLimit != "" {
			dl = cfg.Schedule.DownloadLimit
		}
		if cfg.Schedule.UploadLimit != "" {
			ul = cfg.Schedule.UploadLimit
		}
	}
	opts := map[string]string{
		"max-overall-download-limit": aria2.SpeedLimitArg(dl),
		"max-overall-upload-limit":   aria2.SpeedLimitArg(ul),
	}
	if err := aria2.NewClient(cfg).ChangeGlobalOption(opts); err != nil {
		logger.W("[download] 限速时段切换失败（in=%v）: %v", in, err)
	} else {
		logger.I("[download] 限速时段切换 in=%v down=%s up=%s", in, dl, ul)
	}
}

func parseHHMM(v string) (int, bool) {
	p := strings.Split(strings.TrimSpace(v), ":")
	if len(p) != 2 {
		return 0, false
	}
	h, err := strconv.Atoi(p[0])
	if err != nil {
		return 0, false
	}
	m, err := strconv.Atoi(p[1])
	if err != nil {
		return 0, false
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// inTimeWindow 支持跨零点（Start > End，例如 23:00 - 07:00）。
func inTimeWindow(start, end string, now time.Time) bool {
	a, ok1 := parseHHMM(start)
	b, ok2 := parseHHMM(end)
	if !ok1 || !ok2 {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if a <= b {
		return cur >= a && cur < b
	}
	return cur >= a || cur < b
}
