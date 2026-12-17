package bookmark

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/linkcheck"
	"quickdock/internal/logger"
	"quickdock/internal/module"
	"quickdock/services"
)

// 死链检查：后台跑、前端轮询。
//
// 为什么不在 IPC 里同步跑完：几百条链接 × 单条最长 10 秒，一屏点下去要等几分钟，
// Wails 调用会一直挂在那里，用户既看不到进度也没法取消。改成「启动 → 立即返回 →
// 轮询状态」，与下载器、知识库建索引同一套交互模型。

// linkWorkers 并发数。取 6：单站点并发过高会被 WAF 拦（全变成 403），
// 太低又跑不完一遍。
const linkWorkers = 6

// 定时深度检查：首次启动后 5 分钟跑一遍，之后每小时一遍。
// 默认不放在启动时立刻跑：几百条链接 × 6 并发会把开机那几分钟的带宽与 CPU 全吃掉。
const (
	bookmarkHealthFirstDelay = 5 * time.Minute
	bookmarkHealthInterval   = 60 * time.Minute
)

// bookmarkHealthLastRunKey 上一轮全量检查的开始时间（unix 秒），落在 app_state。
//
// 只靠进程内的固定间隔不够用：开发时后端每改一次就重启一次，每次重启都从
// 「首轮延迟 5 分钟」重新开始，于是每重启一遍就全库深抓一遍、把「内容已变化」
// 重新推一遍。按落盘时间算剩余量，重启就不会打断检查节奏。
const bookmarkHealthLastRunKey = "bookmark_health_last_run"

// 内容摘要口径版本。1 = 原始 HTML 前 256KB 的 sha256（旧），2 = 剥离脚本/标签后的正文文本。
//
// 换口径那一轮必须只重建基线：旧基线与新口径不可比，直接比对会把整库判成「变了」，
// 一次推出几百条——正是这次要修的问题本身。版本号落 app_state，升级后自动跑一次
// 「静默重建」，之后才恢复正常告警。
const (
	bookmarkDigestVer    = "2"
	bookmarkDigestVerKey = "bookmark_digest_ver"
)

// StartLinkCheckScheduler 启动书签存活 + 内容变化的常驻循环。
// 由注入钩子在 lifecycle 里调用，循环本体纳入 AppService.schedWG，退出时不会比 DB 晚关。
//
// 走 StartModule：关掉这个模块后不再有每小时一遍的全量探测——那是最容易被
// 用户感知为「后台偷偷联网」的一条，必须能真正停下来。
func (s *BookmarkService) StartLinkCheckScheduler() {
	s.App.StartModule(module.BookmarkHealth, func(quit <-chan struct{}) {
		for {
			timer := time.NewTimer(s.nextLinkCheckDelay())
			select {
			case <-quit:
				timer.Stop()
				return
			case <-timer.C:
			}
			s.runScheduledLinkCheck()
		}
	})
}

// nextLinkCheckDelay 距上一轮全量检查还差多久（上限一个周期）。
func (s *BookmarkService) nextLinkCheckDelay() time.Duration {
	raw, err := s.App.DB.GetSetting(bookmarkHealthLastRunKey)
	if err != nil {
		return bookmarkHealthFirstDelay
	}
	ts, perr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if perr != nil || ts <= 0 {
		return bookmarkHealthFirstDelay
	}
	elapsed := time.Since(time.Unix(ts, 0))
	if elapsed < 0 {
		elapsed = 0 // 系统时间被往回调过：当作刚跑完，别等一个周期才补
	}
	if remain := bookmarkHealthInterval - elapsed; remain > 5*time.Second {
		return remain
	}
	// 已经超期：留一分钟余量，避免和刚启动的窗口抢带宽
	return time.Minute
}

func (s *BookmarkService) markHealthRun() {
	_ = s.App.DB.SetSetting(bookmarkHealthLastRunKey, strconv.FormatInt(time.Now().Unix(), 10))
}

// digestVerChanged 摘要口径是否换过版本（未写过也算，首次安装同样只重建基线）。
func (s *BookmarkService) digestVerChanged() bool {
	cur, err := s.App.DB.GetSetting(bookmarkDigestVerKey)
	if err != nil {
		return true
	}
	return strings.TrimSpace(cur) != bookmarkDigestVer
}

func (s *BookmarkService) runScheduledLinkCheck() {
	linkState.Lock()
	if linkState.status.Running {
		linkState.Unlock()
		return // 用户正在手动检查，本轮跳过，不与它抢同一批链接
	}
	items, err := s.App.DB.ListWebItems(0)
	if err != nil || len(items) == 0 {
		linkState.Unlock()
		s.markHealthRun() // 没有可查的条目也算「跑过」，否则 nextLinkCheckDelay 会一直返回到期、每分钟空转
		return
	}
	linkState.status = LinkCheckStatus{
		Running: true, Total: len(items), Deep: true,
		StartedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	linkState.Unlock()
	s.runLinkCheck(items, true) // 同步跑，保证退出宽限期内能被 schedWG 等到
}

// LinkCheckStatus 当前/最近一次检查的进度快照。
type LinkCheckStatus struct {
	Running    bool   `json:"running"`
	Total      int    `json:"total"`
	Done       int    `json:"done"`
	OK         int    `json:"ok"`
	Broken     int    `json:"broken"`
	Moved      int    `json:"moved"`
	Blocked    int    `json:"blocked"`
	Failed     int    `json:"failed"`
	TimedOut   int    `json:"timedOut"`
	Deep       bool   `json:"deep"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

// linkState 进程内单例。检查是「全库一次」的语义，同时跑两份没有意义。
var linkState = struct {
	sync.Mutex
	status LinkCheckStatus
}{}

// StartLinkCheck 启动一轮检查。ids 为空表示全库网页条目。
//
// deep 为真时顺带抓正文摘要，用来判断「页面内容悄悄变了」；代价是流量与耗时都翻倍，
// 默认关闭。
func (s *BookmarkService) StartLinkCheck(ids []string, deep bool) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}

	linkState.Lock()
	if linkState.status.Running {
		linkState.Unlock()
		return services.FailMsg("检查正在进行中")
	}
	linkState.Unlock()

	var items []db.WebItem
	var err error
	if len(ids) == 0 {
		items, err = s.App.DB.ListWebItems(0)
	} else {
		for _, id := range ids {
			if it, e := s.App.DB.GetWebItem(id); e == nil && it != nil {
				items = append(items, *it)
			}
		}
	}
	if err != nil {
		return services.Fail(err)
	}
	if len(items) == 0 {
		return services.FailMsg("没有可检查的网页条目")
	}

	linkState.Lock()
	linkState.status = LinkCheckStatus{
		Running:   true,
		Total:     len(items),
		Deep:      deep,
		StartedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	linkState.Unlock()

	go s.runLinkCheck(items, deep)
	return services.Ok(linkState.status)
}

func (s *BookmarkService) runLinkCheck(items []db.WebItem, deep bool) {
	defer logger.RecoverToLog("bookmark:runLinkCheck")

	// 摘要口径换过版本时，本轮只重建基线、不判变化（理由见 bookmarkDigestVer）
	baselineOnly := deep && s.digestVerChanged()

	jobs := make(chan db.WebItem)
	var wg sync.WaitGroup

	// 本轮判为变化的条目：汇总成一条通知再推，逐条推会把通知中心瞬间刷满
	// （实测一轮 201 条，同一分钟 90 条涌入），用户根本来不及看。
	var hitsMu sync.Mutex
	hits := make([]changedHit, 0, 8)

	for i := 0; i < linkWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer logger.RecoverToLog("bookmark:linkWorker")
			for it := range jobs {
				res := linkcheck.Check(context.Background(), it.URL, deep)
				changed := s.persistHealth(it.ID, res, deep, baselineOnly)
				s.bumpStatus(res.Status)
				// 冷却窗口内已提醒过的页面不再计票：带随机广告位/时间戳的页面
				// 每轮都会被判变化，不拦的话汇总里永远是同一批名字。
				if changed && shouldNotifyChange(it.ID, time.Now()) {
					hitsMu.Lock()
					hits = append(hits, changedHit{ID: it.ID, Name: it.Name})
					hitsMu.Unlock()
				}
			}
		}()
	}

	for _, it := range items {
		jobs <- it
	}
	close(jobs)
	wg.Wait()

	linkState.Lock()
	linkState.status.Running = false
	linkState.status.FinishedAt = time.Now().Format("2006-01-02 15:04:05")
	final := linkState.status
	linkState.Unlock()

	s.markHealthRun()
	if deep && baselineOnly {
		_ = s.App.DB.SetSetting(bookmarkDigestVerKey, bookmarkDigestVer)
		logger.I("QuickDock: 书签内容摘要口径升级，本轮已重建基线（不推变化提醒）")
	}
	s.notifyChanges(hits)

	logger.I("QuickDock: 死链检查完成 共=%d 正常=%d 死链=%d 跳转=%d 受限=%d 超时=%d 异常=%d",
		final.Total, final.OK, final.Broken, final.Moved, final.Blocked, final.TimedOut, final.Failed)
}

// changedHit 一轮检查里判为「内容变了」的条目。
type changedHit struct {
	ID   string
	Name string
}

// changeNotifyCooldown 同一条目的变化提醒间隔。
//
// 24 小时是「用户还愿意知道」与「不重复打扰」的折中：正文摘要已经滤掉了
// token/nonce 这类噪声，剩下的多是公告页、价格页这类真的会反复更新的页面，
// 一天一次足够。窗口只在进程内（重启清零），代价是重启后可能补报一次——
// 但那时只会是一条汇总，不会刷屏。
const changeNotifyCooldown = 24 * time.Hour

var changeNotifyState = struct {
	sync.Mutex
	last map[string]time.Time
}{last: map[string]time.Time{}}

func shouldNotifyChange(id string, now time.Time) bool {
	changeNotifyState.Lock()
	defer changeNotifyState.Unlock()
	if t, ok := changeNotifyState.last[id]; ok && now.Sub(t) < changeNotifyCooldown {
		return false
	}
	changeNotifyState.last[id] = now
	return true
}

// notifyChanges 把一轮里的变化通知压成一条。
func (s *BookmarkService) notifyChanges(hits []changedHit) {
	if len(hits) == 0 {
		return
	}
	// 只列前 8 条：通知正文再长也读不完，用户要看全量可以去书签页的「已变化」。
	const maxList = 8
	var b strings.Builder
	listPart := []services.NotifyPart{}
	for i, h := range hits {
		if i >= maxList {
			break
		}
		b.WriteString("· " + h.Name + "\n")
		if i > 0 {
			listPart = append(listPart, services.NotifyText("\n"))
		}
		listPart = append(listPart, services.NotifyText("· "+h.Name))
	}
	if len(hits) > maxList {
		b.WriteString(fmt.Sprintf("…等 %d 个", len(hits)))
		listPart = append(listPart, services.NotifyText("\n"), services.NotifyKey("ncBookmarkMore", map[string]interface{}{"n": len(hits)}))
	}

	title := fmt.Sprintf("🔄 %d 个网页内容有更新", len(hits))
	titlePart := services.NotifyKey("ncBookmarkManyTitle", map[string]interface{}{"n": len(hits)})
	if len(hits) == 1 {
		title = "🔄 网页内容已变化：" + hits[0].Name
		titlePart = services.NotifyKey("ncBookmarkOneTitle", map[string]interface{}{"name": hits[0].Name})
	}
	body := strings.TrimSpace(b.String()) + "\n\n在书签页「已变化」里查看"
	bodyParts := append(listPart, services.NotifyText("\n\n"), services.NotifyKey("ncBookmarkViewAll", nil))

	s.App.NotifyDesktop("bookmark-change-"+time.Now().Format("20060102150405"), title, body)
	_ = s.App.SendWebhookMessage(title, body, "")
	// refId 指向第一条：点通知能落到书签页并定位到那条，比只写个汇总标题有用
	services.PushNotificationI18n(s.App, "bookmark", "info", title, body, "bookmark", hits[0].ID, services.NotifyI18n{
		Title: []services.NotifyPart{titlePart},
		Body:  bodyParts,
	})
}

// persistHealth 落库。写库失败只记日志：单条写失败不该中断整轮检查。
// 返回该条目本轮是否判为「内容已变化」。
//
// baselineOnly 为真时只写摘要、不算变化：换了摘要口径后的第一轮不能拿新摘要
// 去比旧基线，否则整库都会被判成变化。
func (s *BookmarkService) persistHealth(itemID string, res linkcheck.Result, deep, baselineOnly bool) bool {
	h := db.ItemHealth{
		ItemID:      itemID,
		Status:      string(res.Status),
		Code:        res.Code,
		FinalURL:    res.FinalURL,
		ErrMsg:      res.Err,
		ContentHash: res.ContentHash,
		CheckedAt:   time.Now().Format("2006-01-02 15:04:05"),
	}
	// 「内容变了」只在深度检查且有上一轮摘要时成立：首次检查没有基线，
	// 把每一条都标成已变化只会制造噪声。
	if deep && !baselineOnly && res.ContentHash != "" {
		if prev := s.App.DB.PrevContentHash(itemID); prev != "" && prev != res.ContentHash {
			h.Changed = true
		}
	}
	if !deep {
		// 浅检查没读正文，对「内容变没变」一无所知：把上一轮的结论原样带回，
		// 否则整行覆盖会把「已变化」抹成 0。
		h.Changed = s.App.DB.ItemChanged(itemID)
	}
	if err := s.App.DB.UpsertItemHealth(h); err != nil {
		logger.W("QuickDock: 写入检查结果失败 id=%s: %v", itemID, err)
	}
	return h.Changed
}

func (s *BookmarkService) bumpStatus(st linkcheck.Status) {
	linkState.Lock()
	defer linkState.Unlock()
	linkState.status.Done++
	switch st {
	case linkcheck.StatusOK:
		linkState.status.OK++
	case linkcheck.StatusBroken:
		linkState.status.Broken++
	case linkcheck.StatusMoved:
		linkState.status.Moved++
	case linkcheck.StatusBlocked:
		linkState.status.Blocked++
	case linkcheck.StatusTimeout:
		linkState.status.TimedOut++
	default:
		linkState.status.Failed++
	}
}

// LinkCheckStatus 返回进度快照，前端每秒轮询一次。
func (s *BookmarkService) LinkCheckStatus() *services.ApiResult {
	linkState.Lock()
	defer linkState.Unlock()
	return services.Ok(linkState.status)
}

// ListHealth 列出检查结果，status 为空表示全部。
func (s *BookmarkService) ListHealth(status string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	rows, err := s.App.DB.ListItemHealth(status)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(rows)
}

// ClearHealth 清空检查结果（重新扫一遍之前用）。
func (s *BookmarkService) ClearHealth() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.ClearItemHealth(); err != nil {
		return services.Fail(err)
	}
	return services.OkMsg(nil, "已清空检查结果")
}

// ApplyMovedURL 把条目地址换成跳转后的最终地址（「地址已变」时的一键更新）。
func (s *BookmarkService) ApplyMovedURL(itemID, newURL string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if newURL == "" {
		return services.FailMsg("目标地址为空")
	}
	if err := s.App.DB.UpdateItem(itemID, map[string]interface{}{"value": newURL}); err != nil {
		return services.Fail(err)
	}
	return services.OkMsg(nil, "地址已更新")
}
