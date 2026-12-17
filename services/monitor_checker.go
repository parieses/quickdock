package services

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/module"
	"quickdock/internal/netlog"
	"quickdock/internal/platform"
	"quickdock/internal/sysutil"

	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// 共享 HTTP Transport（连接池复用）：普通探测用默认传输，跳过 TLS 校验用独立单例。
// 两者都挂 netlog：监控探针是固定的定时外发请求，用户有权在面板上看到它连了谁。
var (
	monitorDefaultTransport = netlog.Wrap(netlog.Monitor, http.DefaultTransport)
	monitorSkipTLSTransport = netlog.Wrap(netlog.Monitor, &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}})
)

// monitorRegexCache 按 pattern 缓存编译后的正则（探测是定时高频操作，避免每次重编译）
var monitorRegexCache sync.Map // pattern → *regexp.Regexp

// monitorNoiseRe 剥掉脚本与样式：公告页/价格页的动态部分几乎都在这里，
// 不剥的话「内容变了」每轮都会命中，告警彻底失去意义。
var monitorNoiseRe = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)

// monitorBodyHash 规范化正文后取 SHA-256。与 linkcheck 的摘要口径不同（那边是原始前 256KB），
// 这里特意折叠空白并去脚本，牺牲一点灵敏度换「只在真的换了内容时提醒」。
func monitorBodyHash(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	s := monitorNoiseRe.ReplaceAllString(string(body), " ")
	r := []rune(strings.Join(strings.Fields(s), " "))
	const maxRunes = 256 << 10
	if len(r) > maxRunes {
		r = r[:maxRunes]
	}
	sum := sha256.Sum256([]byte(string(r)))
	return hex.EncodeToString(sum[:])
}

// StartMonitorChecker 启动网站监控检查器（仿 UptimeRobot）。
// 同样采用精确定时器：每次检测后按 interval 计算最近待检监控的等待时长并精确 sleep，
// 监控增删改/启停时用 monitorWake 立即唤醒重排。
func (a *AppService) StartMonitorChecker() {
	a.monitorWake = make(chan struct{}, 1)
	// 常驻循环 panic 由 RunInScheduler 兜底落盘后不重抛，避免一次异常让整个监控静默停摆
	a.StartModule(module.Monitor, func(quit <-chan struct{}) {
		a.monitorLoop(quit)
	})
}

func (a *AppService) wakeMonitorChecker() {
	if a.monitorWake == nil {
		return
	}
	select {
	case a.monitorWake <- struct{}{}:
	default:
	}
}

// WakeMonitorChecker 导出转发：供 services/monitor 门面在增删改/启停监控后唤醒检测循环重排。
func (a *AppService) WakeMonitorChecker() {
	a.wakeMonitorChecker()
}

func (a *AppService) monitorLoop(quit <-chan struct{}) {
	defer logger.RecoverPanic("monitor checker")
	// 首轮延迟 3 秒让窗口先出来，但这段等待必须可被停止信号打断：
	// 用户在设置里关掉监控后，后台不该还挂着 3 秒才真正退出。
	select {
	case <-quit:
		return
	case <-time.After(3 * time.Second):
	}
	for {
		a.runDueMonitors()
		dur := a.nextMonitorWait()
		timer := time.NewTimer(dur)
		select {
		case <-quit:
			timer.Stop()
			return
		case <-timer.C:
		case <-a.monitorWake:
			timer.Stop()
		}
	}
}

// runDueMonitors 检测所有「已到点」的监控（并发执行，互不影响）
func (a *AppService) runDueMonitors() {
	if a.DB == nil {
		return
	}
	now := time.Now().Unix()
	monitors, err := a.DB.ListMonitorsDue(now)
	if err != nil {
		logger.W("QuickDock: 监控查询失败: %v", err)
		return
	}
	for i := range monitors {
		m := &monitors[i]
		// 在检标记：慢探针（超时/连接挂起）未更新 last_checked_ts 期间，本监控会在下一周期
		// 再次被选为「待检」并启动第二个重叠协程，两个协程都会读到旧 last_status 而重复发通知。
		// LoadOrStore 原子保证同一时刻仅一个检查协程通过，避免宕机时重复通知。
		if _, loaded := a.monitorInflight.LoadOrStore(m.ID, struct{}{}); loaded {
			continue
		}
		// 纳入 taskWG：探测完成后要写 AddMonitorLog，DB 关闭后写会静默失败
		// （理由同 schedule_runner 的执行协程）。
		a.taskWG.Add(1)
		go func(m *db.Monitor) {
			defer a.taskWG.Done()
			defer a.monitorInflight.Delete(m.ID)
			defer func() {
				if r := recover(); r != nil {
					logger.E("QuickDock: monitor checker panic: %v", r)
				}
			}()
			a.checkOneMonitor(m)
		}(m)
	}
}

// nextMonitorWait 计算距「最近一次待检」还需等待的时长
func (a *AppService) nextMonitorWait() time.Duration {
	if a.DB == nil {
		return time.Minute
	}
	ms, err := a.DB.ListEnabledMonitors()
	if err != nil || len(ms) == 0 {
		return time.Minute
	}
	now := time.Now().Unix()
	minDur := 24 * time.Hour
	for i := range ms {
		next := ms[i].LastCheckedTs + int64(ms[i].IntervalSec)
		d := time.Duration(next-now) * time.Second
		if d < 0 {
			d = 0
		}
		if d < minDur {
			minDur = d
		}
	}
	if minDur < time.Second {
		minDur = time.Second
	}
	return minDur
}

// checkOneMonitor 对单个监控执行一次检测，写入日志与状态，并在状态翻转时发通知
// 返回 (status, summary)
func (a *AppService) checkOneMonitor(m *db.Monitor) (string, string) {
	defer logger.RecoverPanic("monitor check:" + m.ID)
	// 用户可能在调度间隙停用了该监控，重查 enabled 状态与最新 last_status
	current, err := a.DB.GetMonitor(m.ID)
	if err != nil || !current.Enabled {
		return "", ""
	}
	// 维护窗口内：暂停检测且不写日志/不告警。用户维护后端时不想被一连串
	// 误报告警刷屏，设个 1 小时窗口比临时停用再改回来省事。
	if current.MaintenanceUntil > time.Now().Unix() {
		return "", ""
	}

	up, code, latency, errMsg := probeMonitor(current)
	status := "down"
	if up {
		status = "up"
	}
	checkedAt := nowStr()
	checkedTs := time.Now().Unix()

	// 内容变化：只在已建立基线且与本轮不同时成立。首次检测只记基线不告警，
	// 抓不到正文（非 HTTP / 请求失败）时保留旧基线，避免「失败一次就算变化」。
	contentChanged := false
	if current.ContentMatchType == "changed" && current.Kind == db.MonitorKindHTTP {
		if hash := current.RuntimeContentHash; hash != "" {
			contentChanged = current.ContentHash != "" && current.ContentHash != hash
			changedAt := int64(0)
			if contentChanged {
				changedAt = checkedTs
			}
			if err := a.DB.UpdateMonitorContentHash(m.ID, hash, changedAt); err != nil {
				logger.W("QuickDock: 监控内容基线写入失败 monitor=%s: %v", m.ID, err)
			}
		}
	}

	if err := a.DB.AddMonitorLog(&db.MonitorLog{
		MonitorID:  m.ID,
		CheckedAt:  checkedAt,
		CheckedTs:  checkedTs,
		Status:     status,
		StatusCode: code,
		LatencyMs:  latency,
		Error:      errMsg,
		Changed:    contentChanged,
	}); err != nil {
		logger.W("QuickDock: 监控日志写入失败 monitor=%s: %v", m.ID, err)
	}
	if err := a.DB.UpdateMonitorStatus(m.ID, status, checkedAt, checkedTs, latency, code, errMsg); err != nil {
		logger.W("QuickDock: 监控状态写入失败 monitor=%s: %v", m.ID, err)
	}

	// 维护连续失败计数（误报抑制用）：失败 +1，成功清零。
	threshold := current.DownAlertThreshold
	if threshold < 1 {
		threshold = 1
	}
	newDownCount := 0
	if !up {
		newDownCount = current.ConsecutiveDown + 1
	}
	if err := a.DB.UpdateMonitorConsecutiveDown(m.ID, newDownCount); err != nil {
		logger.W("QuickDock: 监控连续失败计数写入失败 monitor=%s: %v", m.ID, err)
	}

	// 摘要按类型给不同口径：tcp/ping 没有状态码，process 的 code 是进程数，
	// dns 的 code 是解析出的记录数，统一按 "up · %d · %dms" 打出来会出现
	// 「up · 0 · 3ms」这种看不懂的行。
	summary := fmt.Sprintf("%s · %dms", status, latency)
	switch current.Kind {
	case db.MonitorKindHTTP:
		summary = fmt.Sprintf("%s · %d · %dms", status, code, latency)
	case db.MonitorKindProcess:
		summary = fmt.Sprintf("%s · %d 个进程", status, code)
	case db.MonitorKindCmd:
		summary = fmt.Sprintf("%s · 退出码 %d · %dms", status, code, latency)
	case db.MonitorKindDNS:
		summary = fmt.Sprintf("%s · %d 条记录 · %dms", status, code, latency)
	case db.MonitorKindPing:
		summary = fmt.Sprintf("%s · RTT %dms", status, latency)
	}
	if !up && errMsg != "" {
		summary = errMsg
	}

	// SSL 证书到期检查（仅 HTTPS 监控）
	// 用刚重查的 current 副本读取证书配置，避免使用探测期间已过期的 m 副本值
	if current.Kind == db.MonitorKindHTTP {
		if u, perr := url.Parse(current.URL); perr == nil && strings.EqualFold(u.Scheme, "https") {
			host := u.Hostname()
			port := 443
			if p, e := strconv.Atoi(u.Port()); e == nil {
				port = p
			}
			if expiresAt, cerr := fetchCertExpiry(host, port, current.TimeoutSec); cerr == nil && expiresAt > 0 {
				now := time.Now().Unix()
				warnWindow := int64(current.CertWarnDays) * 86400
				newLastWarned := current.LastCertWarned
				// 证书被续期：新证书过期时间明显晚于上次记录（向后推移超过 1 天）说明换发了新证书，
				// 重置告警位，使新证书临近到期时能再次提醒（否则 LastCertWarned 置位后永不再告警）。
				if current.CertExpiresAt > 0 && expiresAt > current.CertExpiresAt+86400 {
					newLastWarned = 0
				}
				if expiresAt-now <= warnWindow && newLastWarned == 0 {
					daysLeft := (expiresAt - now) / 86400
					title := "🔐 证书即将过期：" + m.Name
					body := fmt.Sprintf("%s\n证书将于 %s 过期（剩 %d 天）", m.URL, time.Unix(expiresAt, 0).Format("2006-01-02"), daysLeft)
					if a.Notifier != nil {
						_ = a.Notifier.SendNotification(notifications.NotificationOptions{
							ID:    "mon-cert-" + m.ID + "-" + time.Now().Format("150405"),
							Title: title,
							Body:  body,
						})
					}
					a.sendWebhookNotify(title, body)
					// 证书临期是此前唯一「静默」的告警：桌面气泡和 webhook 都发了，
					// 却不进通知中心 —— 用户错过那一下气泡，就再也查不到"哪天提示过证书快过期"。
					// 去重靠 LastCertWarned（续期后重置），不会刷屏，放心入库。
					certDate := time.Unix(expiresAt, 0).Format("2006-01-02")
					PushNotificationI18n(a, "monitor", "warn", title, body, "monitor", m.ID, NotifyI18n{
						Title: []NotifyPart{NotifyKey("ncMonCertTitle", map[string]interface{}{"name": m.Name})},
						Body: []NotifyPart{NotifyKey("ncMonCertBody", map[string]interface{}{
							"url": m.URL, "date": certDate, "days": daysLeft,
						})},
					})
					newLastWarned = now
				}
				if err := a.DB.UpdateMonitorCert(m.ID, expiresAt, newLastWarned); err != nil {
					logger.W("QuickDock: 监控证书到期信息写入失败 monitor=%s: %v", m.ID, err)
				}
			}
		}
	}

	// 状态翻转通知（桌面 + Webhook）。
	// 误报抑制：宕机告警仅在连续失败达到阈值（downAlertThreshold）的那一次发出；
	// 恢复通知在首次探活成功时立即发出。用 current 副本避免探针期间读到过期开关。
	//
	// 多条件告警：latency_alert_ms>0 时，告警消息里会附带「延迟 Xms > 阈值」的说明。
	// 但它不参与是否告警的判定：过去写成「第 N 次失败 且 当次延迟超阈值」，
	// 第 N 次恰好延迟正常时计数继续涨到 N+1，等值条件再也不成立 → 本次故障永久不再告警。
	// 想区分「只是慢」和「真的挂了」需要额外的「已告警」状态位（DB 加列），
	// 在补上之前，连续 N 次失败就该告警——漏报真故障比多说一句「也变慢了」贵得多。
	prev := current.LastStatus
	downAlertTriggered := !up && newDownCount == threshold
	// 静默窗口：探测、计数、写日志照常，只把「推送」这一层摘掉。
	// 用 current 副本判断，避免探针期间用户刚点了静默却被当成生效前。
	// 不跳过 PushNotification 之外的东西是有意为之：静默期结束前用户翻列表，
	// 仍要能看到这条确实红过、以及停机日历上的痕迹。
	//
	// 已知取舍：静默期正好盖住整段故障时，恢复后不会再补发这条告警——
	// 但这是用户自己点的「别吵我」，且 last_status 与日志仍是事实，不算丢信息。
	muted := current.MuteUntil > time.Now().Unix()
	switch {
	case downAlertTriggered && current.NotifyDown && !muted:
		title := "🔴 监控告警：" + m.Name
		body := m.URL
		loc := NotifyI18n{Title: []NotifyPart{NotifyKey("ncMonDownTitle", map[string]interface{}{"name": m.Name})}}
		loc.Body = append(loc.Body, NotifyText(m.URL))
		if errMsg != "" {
			body += "\n" + errMsg
			loc.Body = append(loc.Body, NotifyText("\n"+errMsg))
		}
		if threshold > 1 {
			body += fmt.Sprintf("\n（连续 %d 次失败）", newDownCount)
			loc.Body = append(loc.Body, NotifyKey("ncMonDownFailures", map[string]interface{}{"n": newDownCount}))
		}
		if current.LatencyAlertMs > 0 && latency > current.LatencyAlertMs {
			body += fmt.Sprintf("\n（延迟 %dms > %dms）", latency, current.LatencyAlertMs)
			loc.Body = append(loc.Body, NotifyKey("ncMonDownLatency", map[string]interface{}{
				"ms": latency, "limit": current.LatencyAlertMs,
			}))
		}
		if a.Notifier != nil {
			_ = a.Notifier.SendNotification(notifications.NotificationOptions{
				ID:    "mon-down-" + m.ID + "-" + time.Now().Format("150405"),
				Title: title,
				Body:  body,
			})
		}
		a.sendWebhookNotify(title, body)
		// 同一次翻转也进通知中心：气泡弹完就没了，用户离开电脑十分钟回来
		// 只想知道「刚才是不是炸过」，那张表就是给这个问题的。
		PushNotificationI18n(a, "monitor", "error", title, body, "monitor", m.ID, loc)
	case status == "up" && prev == "down" && current.NotifyUp && !muted:
		title := "🟢 已恢复：" + m.Name
		body := fmt.Sprintf("%s\n响应 %d · %dms", m.URL, code, latency)
		if a.Notifier != nil {
			_ = a.Notifier.SendNotification(notifications.NotificationOptions{
				ID:    "mon-up-" + m.ID + "-" + time.Now().Format("150405"),
				Title: title,
				Body:  body,
			})
		}
		a.sendWebhookNotify(title, body)
		PushNotificationI18n(a, "monitor", "success", title, body, "monitor", m.ID, NotifyI18n{
			Title: []NotifyPart{NotifyKey("ncMonRecoverTitle", map[string]interface{}{"name": m.Name})},
			Body: []NotifyPart{NotifyKey("ncMonRecoverBody", map[string]interface{}{
				"url": m.URL, "code": code, "ms": latency,
			})},
		})
	}

	// 内容变化是独立事件：不改 last_status、不参与连续失败计数，也不受 NotifyUp 影响。
	// 复用 NotifyDown 作为这条监控的「告警总开关」——多一个开关对这样一个低频事件不值得。
	if contentChanged && current.NotifyDown && !muted {
		title := "🔄 内容已变化：" + current.Name
		body := strings.TrimSpace(current.URL) + "\n页面正文与上次检测不同"
		a.NotifyDesktop("mon-change-"+current.ID+"-"+time.Now().Format("150405"), title, body)
		a.sendWebhookNotify(title, body)
		PushNotificationI18n(a, "monitor", "info", title, body, "monitor", current.ID, NotifyI18n{
			Title: []NotifyPart{NotifyKey("ncMonContentTitle", map[string]interface{}{"name": current.Name})},
			Body:  []NotifyPart{NotifyKey("ncMonContentBody", map[string]interface{}{"url": current.URL})},
		})
	}

	// 状态翻转（up↔down）实时广播，给前端角标用。monitorDown 角标原本只靠 60s 轮询
	// 的 GetNavBadges 刷新：一次宕机恢复要等下一轮 tick、或用户点进监控页打已读才消失，
	// 那个恢复瞬间本就该即时反映。这里不看 NotifyUp/NotifyDown 开关——角标是「当前有几台挂了」
	// 的事实，与用户要不要收告警无关。首次检测（prev 为空）不算翻转，不广播。
	if prev != "" && status != prev && a.app != nil {
		a.app.Event.Emit("monitor:changed", map[string]any{
			"id":     m.ID,
			"status": status,
			"prev":   prev,
		})
	}
	return status, summary
}

// CheckOneMonitor 导出转发：供 services/monitor 门面在「立即检测」时复用常驻检测逻辑。
func (a *AppService) CheckOneMonitor(m *db.Monitor) (string, string) {
	return a.checkOneMonitor(m)
}

// probeMonitor 按探测类型分派到具体探针。
//
// 六类探针共用同一套 interval/超时/日志/告警，差异只在「怎么判 up」——
// 所以这里只做分派，状态翻转、连续失败计数、通知在上层统一处理。
func probeMonitor(m *db.Monitor) (up bool, code int, latencyMs int, errMsg string) {
	switch strings.ToLower(strings.TrimSpace(m.Kind)) {
	case db.MonitorKindTCP:
		return probeTCP(m)
	case db.MonitorKindProcess:
		return probeProcess(m)
	case db.MonitorKindCmd:
		return probeCmd(m)
	case db.MonitorKindDNS:
		return probeDNS(m)
	case db.MonitorKindPing:
		return probePing(m)
	default:
		return probeHTTP(m)
	}
}

// probeTCP 连接一次 host:port，连上即 up。
// 用于数据库/Redis/MQ 这类「有端口但没有可判断的 HTTP 响应」的服务——
// 它们恰恰是本地开发环境里最容易悄悄挂掉的东西。
func probeTCP(m *db.Monitor) (up bool, code int, latencyMs int, errMsg string) {
	target := strings.TrimSpace(m.Target)
	if target == "" {
		return false, 0, 0, "未配置探测目标（需要 host:port）"
	}
	// 只填端口（如 3306）时补 127.0.0.1：本地服务探活里这是绝大多数场景，
	// 逼用户每次都写完整地址只会让他们填错。
	if !strings.Contains(target, ":") {
		if _, err := strconv.Atoi(target); err == nil {
			target = "127.0.0.1:" + target
		}
	}
	timeout := m.TimeoutSec
	if timeout <= 0 {
		timeout = 5
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", target, time.Duration(timeout)*time.Second)
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		return false, 0, latency, "连接失败：" + friendlyMonitorNetError(err)
	}
	_ = conn.Close()
	return true, 0, latency, ""
}

// probeProcess 判断本机进程是否存在（不区分大小写，可省略 .exe）。
// code 复用为「匹配到的进程数」：同一个 exe 多开时用户能一眼看出开了几个。
func probeProcess(m *db.Monitor) (up bool, code int, latencyMs int, errMsg string) {
	want := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(m.Target), ".exe"))
	if want == "" {
		return false, 0, 0, "未配置探测目标（需要进程名）"
	}
	start := time.Now()
	procs, err := sysutil.ListProcesses()
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		return false, 0, latency, "无法枚举进程：" + err.Error()
	}
	matched := 0
	for _, p := range procs {
		name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(p.Name), ".exe"))
		if name == want {
			matched++
		}
	}
	if matched == 0 {
		return false, 0, latency, "进程未运行：" + strings.TrimSpace(m.Target)
	}
	return true, matched, latency, ""
}

// probeCmd 执行一条命令，退出码 0 即 up；输出可选参与内容匹配。
// 给「本机健康脚本」留的口子：用户已经有一条能判断好坏的脚本时，
// 不必为了接进监控把它翻译成 HTTP 接口。
func probeCmd(m *db.Monitor) (up bool, code int, latencyMs int, errMsg string) {
	cmdline := strings.TrimSpace(m.Target)
	if cmdline == "" {
		return false, 0, 0, "未配置探测目标（需要可执行命令）"
	}
	timeout := m.TimeoutSec
	if timeout <= 0 {
		timeout = 10
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		shell := os.Getenv("COMSPEC")
		if shell == "" {
			shell = "cmd.exe"
		}
		cmd = sysutil.CommandContext(ctx, shell, "/d", "/s", "/c", cmdline)
	} else {
		cmd = sysutil.CommandContext(ctx, "/bin/sh", "-c", cmdline)
	}
	start := time.Now()
	out, err := cmd.CombinedOutput()
	// 同一条管道里 cmd 的提示是 OEM 代码页、go/node 的输出是 UTF-8，按行逐段解码。
	out = []byte(platform.DecodeConsoleText(string(out)))
	latency := int(time.Since(start).Milliseconds())
	if ctx.Err() == context.DeadlineExceeded {
		return false, -1, latency, fmt.Sprintf("命令超时（%ds）", timeout)
	}
	if err != nil {
		exitCode := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		}
		return false, exitCode, latency, fmt.Sprintf("退出码 %d：%s", exitCode, clipProbeOutput(out))
	}
	// 内容匹配对命令同样生效：只靠退出码判断不了「脚本跑完了但输出 error」这类情况。
	if !matchesContent(out, m) {
		return false, 0, latency, fmt.Sprintf("输出不符：%s '%s'", m.ContentMatchType, m.ContentMatchPattern)
	}
	return true, 0, latency, ""
}

// ---- DNS / ping 目标校验（保存时与探测时共用，避免两处规则漂移）----
//
// RE2 没有 lookahead，所以「禁止以 - 开头」用首字符类 [A-Za-z0-9] 表达，
// 而不是 (?!) 否定环视；包级 MustCompile 写错会在 init 期 panic 且 go vet 查不出，
// 下面两条只用最朴素的字符类，写完已人工核对语法。

// dnsTargetRe 主机名白名单：字母数字、点、连字符，首字符不得为 '-' 或 '.'。
var dnsTargetRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.\-]*$`)

// pingTimeRe 抓系统 ping 输出里的 RTT：Windows "time=12ms"/"time<1ms"、
// Linux/macOS "time=0.045 ms"。两者单位都是毫秒，只取数字与小数点。
var pingTimeRe = regexp.MustCompile(`(?i)time[=<]\s*([0-9]+(?:\.[0-9]+)?)`)

// parseDNSTarget 拆出可选记录类型前缀并校验主机名。
// record 为空表示默认 A/AAAA（LookupHost）；其余为 a / aaaa / mx / cname。
func parseDNSTarget(raw string) (record, host string, err error) {
	target := strings.TrimSpace(raw)
	if target == "" {
		return "", "", fmt.Errorf("DNS 探测需要填目标，如 example.com 或 A:example.com")
	}
	host = target
	if idx := strings.IndexByte(target, ':'); idx >= 0 {
		prefix := target[:idx]
		host = target[idx+1:]
		switch strings.ToUpper(prefix) {
		case "A":
			record = "a"
		case "AAAA":
			record = "aaaa"
		case "MX":
			record = "mx"
		case "CNAME":
			record = "cname"
		default:
			return "", "", fmt.Errorf("不支持的 DNS 记录类型：%s（仅支持 A / AAAA / MX / CNAME）", prefix)
		}
	}
	// 主机名只允许白名单字符；顺带挡掉空格、控制字符、shell 元字符与以 '-' 开头。
	if !dnsTargetRe.MatchString(host) {
		return "", "", fmt.Errorf("DNS 主机名不合法：%s（只允许字母数字、点、连字符）", host)
	}
	return record, host, nil
}

// ValidateDNSTarget 供 services/monitor 保存前校验（跨包复用，故导出）。
func ValidateDNSTarget(raw string) error {
	_, _, err := parseDNSTarget(raw)
	return err
}

// parsePingTarget 校验 ping 目标：合法 host/IP 白名单字符，首字符不得为 '-'。
// ':' 放行是为了 IPv6（如 ::1）；'-' 开头会被 ping 当成命令行 flag，项目里踩过同款坑。
func parsePingTarget(raw string) (host string, err error) {
	target := strings.TrimSpace(raw)
	if target == "" {
		return "", fmt.Errorf("ping 探测需要填目标，如 192.168.1.1 或 example.com")
	}
	if strings.HasPrefix(target, "-") {
		return "", fmt.Errorf("ping 目标不能以 '-' 开头（会被当作命令参数）：%s", target)
	}
	for _, r := range target {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '-' || r == ':' {
			continue
		}
		return "", fmt.Errorf("ping 目标含非法字符：%s（只允许字母数字、点、连字符、冒号）", target)
	}
	return target, nil
}

// ValidatePingTarget 供 services/monitor 保存前校验（跨包复用，故导出）。
func ValidatePingTarget(raw string) error {
	_, err := parsePingTarget(raw)
	return err
}

// probeDNS 解析一次域名，拿到 ≥1 条记录即 up；超时/NXDOMAIN/无结果判 down。
// 用 PreferGo 的纯 Go Resolver，确保 context 的 deadline 真能打断卡住的查询
// （cgo 解析器可能忽略取消，把本监控的检查协程一直占住）。
func probeDNS(m *db.Monitor) (up bool, code int, latencyMs int, errMsg string) {
	record, host, perr := parseDNSTarget(m.Target)
	if perr != nil {
		return false, 0, 0, perr.Error()
	}
	timeout := m.TimeoutSec
	if timeout <= 0 {
		timeout = 5
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()
	resolver := &net.Resolver{PreferGo: true}

	start := time.Now()
	var count int
	var err error
	switch record {
	case "a":
		var ips []net.IP
		ips, err = resolver.LookupIP(ctx, "ip4", host)
		count = len(ips)
	case "aaaa":
		var ips []net.IP
		ips, err = resolver.LookupIP(ctx, "ip6", host)
		count = len(ips)
	case "mx":
		var recs []*net.MX
		recs, err = resolver.LookupMX(ctx, host)
		count = len(recs)
	case "cname":
		var cname string
		cname, err = resolver.LookupCNAME(ctx, host)
		if cname != "" {
			count = 1
		}
	default: // 空：A/AAAA 都查
		var addrs []string
		addrs, err = resolver.LookupHost(ctx, host)
		count = len(addrs)
	}
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return false, 0, latency, fmt.Sprintf("DNS 解析超时（%ds）：%s", timeout, host)
		}
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return false, 0, latency, "DNS 无此域名（NXDOMAIN）：" + host
		}
		return false, 0, latency, "DNS 解析失败：" + err.Error()
	}
	if count == 0 {
		return false, 0, latency, "DNS 未返回任何记录：" + host
	}
	return true, count, latency, ""
}

// probePing 调系统 ping 一次，从输出判定是否收到回包。
// 不用 raw ICMP：Windows 要管理员权限、各平台差异大；系统 ping 自带超时与重试。
// 命令走参数数组（绝不拼 shell），目标经白名单校验且不许以 '-' 开头，避免被当成 flag。
func probePing(m *db.Monitor) (up bool, code int, latencyMs int, errMsg string) {
	host, perr := parsePingTarget(m.Target)
	if perr != nil {
		return false, 0, 0, perr.Error()
	}
	timeout := m.TimeoutSec
	if timeout <= 0 {
		timeout = 5
	}
	// ctx 是硬上限，比 ping 自己的 -w/-W 多留 2s 覆盖进程启动开销；
	// 万一 ping 卡死，CommandContext 会把它杀掉，不会挂住检查协程。
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout+2)*time.Second)
	defer cancel()

	// 各平台参数单位不同：windows -w 毫秒、linux -W 秒、darwin -W 毫秒。
	// 全部写在本文件同一 switch 里，两个平台的代码都参与静态检查。
	var args []string
	switch runtime.GOOS {
	case "windows":
		args = []string{"-n", "1", "-w", strconv.Itoa(timeout * 1000), host}
	case "linux":
		args = []string{"-c", "1", "-W", strconv.Itoa(timeout), host}
	case "darwin":
		args = []string{"-c", "1", "-W", strconv.Itoa(timeout * 1000), host}
	default:
		// 其它 unix 沿用 linux 口径（秒级 -W），至少不会把毫秒当秒传进去。
		args = []string{"-c", "1", "-W", strconv.Itoa(timeout), host}
	}

	start := time.Now()
	rawOut, cmdErr := sysutil.CommandContext(ctx, "ping", args...).CombinedOutput()
	// ping.exe 整段输出都是当前 OEM 代码页（中文 Windows 为 GBK），直接当 UTF-8
	// 会在「ping 不通：...」里留一地 U+FFFD。整段来自同一个程序，用 Bytes 口径解码。
	out := platform.DecodeConsoleBytes(rawOut)
	latency := int(time.Since(start).Milliseconds())
	if ctx.Err() == context.DeadlineExceeded {
		return false, 0, latency, fmt.Sprintf("ping 超时（%ds）：%s", timeout, host)
	}
	if !pingOutputOK(runtime.GOOS, string(out)) {
		reason := clipProbeOutput(out)
		if reason == "（无输出）" && cmdErr != nil {
			reason = cmdErr.Error() // 命令压根没跑起来，错误比空输出有用
		}
		return false, 0, latency, "ping 不通：" + reason
	}
	// 成功时优先用输出里的 RTT（time=），取不到就退回整次耗时。
	if mt := pingTimeRe.FindStringSubmatch(string(out)); mt != nil {
		if f, e := strconv.ParseFloat(mt[1], 64); e == nil && f >= 0 {
			latency = int(f + 0.5)
		}
	}
	return true, 0, latency, ""
}

// pingOutputOK 按平台从 ping 输出里找「确实收到回包」的标志。
// 不信任退出码：Windows ping 在 100% 丢包时仍可能返回 0。
func pingOutputOK(goos, out string) bool {
	l := strings.ToLower(out)
	if goos == "windows" {
		return strings.Contains(l, "ttl=") || strings.Contains(l, "reply from")
	}
	// Linux "1 received"，macOS "1 packets received"，两者回包行都带 ttl=。
	return strings.Contains(l, "ttl=") ||
		strings.Contains(l, "1 received") ||
		strings.Contains(l, "1 packets received")
}

// clipProbeOutput 把命令输出压成一行短提示：探针结果要进 last_error 与通知正文，
// 原样塞几百行日志既刷屏也没有信息量（用户要看全文可以去日志页）。
func clipProbeOutput(b []byte) string {
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "（无输出）"
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 3 {
		s = strings.Join(lines[:3], " / ") + " …"
	} else {
		s = strings.Join(lines, " / ")
	}
	r := []rune(strings.TrimSpace(s))
	if len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return string(r)
}

// probeHTTP 实际发起 HTTP 请求并判定 up/down
func probeHTTP(m *db.Monitor) (up bool, code int, latencyMs int, errMsg string) {
	method := strings.ToUpper(strings.TrimSpace(m.Method))
	if method == "" {
		method = "GET"
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(m.TimeoutSec)*time.Second)
	defer cancel()

	var body io.Reader
	if m.HTTPBody != "" && method != "GET" && method != "HEAD" {
		body = strings.NewReader(m.HTTPBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, m.URL, body)
	if err != nil {
		return false, 0, 0, "请求构建失败：" + err.Error()
	}
	req.Header.Set("User-Agent", "QuickDock-Monitor/1.0")
	// 自定义请求头：一行一条 "Name: Value"。# 开头的行与空行忽略，方便临时停用某一行。
	// 没有它的话，需要 Token 的接口一律 401，POST/PUT/PATCH 这些方法也就没什么用了。
	for name, value := range parseHeaderLines(m.HTTPHeaders) {
		req.Header.Set(name, value)
	}

	// 复用共享 Transport（连接池），不每探测新建；超时由 ctx 控制
	transport := http.RoundTripper(monitorDefaultTransport)
	if m.SkipTLSVerify {
		transport = monitorSkipTLSTransport
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if m.FollowRedirects {
				return nil
			}
			return http.ErrUseLastResponse
		},
	}
	resp, err := doMonitorRequest(client, req)
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		return false, 0, latency, "请求失败：" + friendlyMonitorNetError(err)
	}
	defer resp.Body.Close()
	// 读取响应体（带 2MB 上限，用于内容匹配；其余丢弃）
	// 变量名不能叫 body：上面那个 body 是请求体（io.Reader），
	// 同名 := 会撞上「no new variables on left side」，而且类型也不同。
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	m.RuntimeContentHash = monitorBodyHash(respBody)

	if !matchesExpected(resp.StatusCode, m.ExpectedStatus) {
		return false, resp.StatusCode, latency,
			fmt.Sprintf("状态码不符：期望 %s，实际 %d", m.ExpectedStatus, resp.StatusCode)
	}

	// 内容匹配（关键字/正则）
	if !matchesContent(respBody, m) {
		return false, resp.StatusCode, latency,
			fmt.Sprintf("内容不符：%s '%s'", m.ContentMatchType, m.ContentMatchPattern)
	}
	return true, resp.StatusCode, latency, ""
}

// doMonitorRequest 发一次探测请求。共享 Transport 会复用 keep-alive 连接，
// 对端如果在两次探测之间把它关掉，下一次请求就会拿到 wsarecv / connection reset
// 这类瞬时错误——正常站点因此被记成 down 并触发告警。幂等方法重试一次，
// 第二次 Close=true 强制新连接；非幂等方法绝不重试，避免重复下单/写入。
func doMonitorRequest(client *http.Client, req *http.Request) (*http.Response, error) {
	resp, err := client.Do(req)
	if err == nil || (req.Method != http.MethodGet && req.Method != http.MethodHead) || !isStaleConnError(err) {
		return resp, err
	}
	retry := req.Clone(req.Context())
	retry.Close = true
	return client.Do(retry)
}

// isStaleConnError 识别「复用连接被对端关掉」这一类传输错误。
// 只按错误文本判、不引 syscall：错误写法各平台不同（Windows wsarecv / Unix reset by peer），
// 判错最多是少重试一次，不会把真故障吞掉。
func isStaleConnError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "wsarecv") ||
		strings.Contains(s, "forcibly closed") ||
		strings.Contains(s, "connection reset") ||
		strings.Contains(s, "broken pipe") ||
		strings.Contains(s, "eof")
}

// friendlyMonitorNetError 把 Go 网络层的原始报错翻译成用户能看懂的白话。
// last_error 会直接展示在监控列表、日志和告警通知里，"wsarecv: An existing
// connection was forcibly closed by the remote host" 这种原文对普通用户
// 等于乱码。只按错误文本的关键词匹配（错误措辞各平台不同，不引 syscall）；
// 没命中就原样返回——宁可显示原文，也不能把未知故障翻译错。
func friendlyMonitorNetError(err error) string {
	raw := err.Error()
	s := strings.ToLower(raw)
	switch {
	case strings.Contains(s, "forcibly closed by the remote host"),
		strings.Contains(s, "connection reset by peer"),
		strings.Contains(s, "broken pipe"):
		// TCP RST / 管道断裂：对方（服务器或中间防火墙）主动掐断了连接
		return "服务器断开了连接（对方主动重置，通常是服务重启、崩溃或防火墙拦截）"
	case strings.Contains(s, "no such host"):
		return "域名无法解析（找不到这台服务器，检查网址拼写或 DNS）"
	case strings.Contains(s, "connection refused"):
		return "服务器拒绝连接（端口没开放，或服务没启动）"
	case strings.Contains(s, "i/o timeout"),
		strings.Contains(s, "context deadline exceeded"),
		strings.Contains(s, "client.timeout"):
		return "请求超时（服务器在限时内没有响应）"
	case strings.Contains(s, "certificate") && strings.Contains(s, "expired"):
		return "HTTPS 证书已过期"
	case strings.Contains(s, "certificate is valid for"):
		return "HTTPS 证书域名不匹配"
	case strings.Contains(s, "tls"), strings.Contains(s, "x509"), strings.Contains(s, "certificate"):
		return "HTTPS 证书或握手失败"
	case strings.Contains(s, "no route to host"),
		strings.Contains(s, "network is unreachable"),
		strings.Contains(s, "network unreachable"):
		return "网络不可达（到服务器的路由不通，检查本机网络）"
	case strings.Contains(s, "eof"):
		return "服务器未返回响应就关闭了连接"
	}
	return raw
}

// parseHeaderLines 把 "Name: Value" 多行文本解析成 header 表。
// 空行、以 # 开头的行、以及没有冒号的行全部跳过：这些多半是用户留的注释或写错的
// 半行，宁可静默忽略，也不要因为一个格式错误让整条监控永远「请求失败」。
func parseHeaderLines(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "" {
			continue
		}
		out[name] = strings.TrimSpace(line[idx+1:])
	}
	return out
}

// matchesContent 按 content_match_type 判定响应体是否满足条件。
// 无匹配配置时直接通过；非法正则视为不匹配。
func matchesContent(body []byte, m *db.Monitor) bool {
	if m.ContentMatchType == "" || m.ContentMatchType == "none" || m.ContentMatchPattern == "" {
		return true
	}
	s := string(body)
	switch m.ContentMatchType {
	case "changed":
		// 变化判定在 checkOneMonitor 里按基线做，这里不参与 up/down 判定。
		// 否则内容一变就把监控标成 down，uptime 统计会被彻底污染。
		return true
	case "contains":
		return strings.Contains(s, m.ContentMatchPattern)
	case "not_contains":
		return !strings.Contains(s, m.ContentMatchPattern)
	case "regex":
		re, ok := monitorRegexCache.Load(m.ContentMatchPattern)
		if !ok {
			r, err := regexp.Compile(m.ContentMatchPattern)
			if err != nil {
				return false // 非法正则：判定为不匹配
			}
			re = r
			monitorRegexCache.Store(m.ContentMatchPattern, r)
		}
		return re.(*regexp.Regexp).MatchString(s)
	}
	return true
}

// fetchCertExpiry 通过独立 TLS 握手读取对端证书过期时间（unix 秒）。
// 使用 InsecureSkipVerify 确保即使证书已过期/自签也能读到 NotAfter。
func fetchCertExpiry(host string, port, timeoutSec int) (int64, error) {
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	dialer := &net.Dialer{Timeout: time.Duration(timeoutSec) * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", net.JoinHostPort(host, strconv.Itoa(port)),
		&tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	state := conn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return 0, fmt.Errorf("无对等证书")
	}
	return state.PeerCertificates[0].NotAfter.Unix(), nil
}

// matchesExpected 判断状态码是否满足期望（支持 any / 2xx/3xx... / 精确码）
func matchesExpected(code int, expected string) bool {
	expected = strings.TrimSpace(expected)
	// "any" 必须真的是任意：过去它落到默认分支按 2xx/3xx 判，于是「返回 401 才算正常」
	// （需要鉴权的健康检查）、「返回 5xx 才算命中」（故障演练）这类监控根本配不出来。
	// code=0 表示压根没拿到响应，那种情况在调用处已经判 down 了。
	if strings.EqualFold(expected, "any") {
		return code > 0
	}
	if expected == "" {
		return code >= 200 && code < 400
	}
	if strings.HasSuffix(expected, "xx") && len(expected) == 3 {
		if digit, err := strconv.Atoi(expected[:1]); err == nil {
			return code/100 == digit
		}
	}
	if n, err := strconv.Atoi(expected); err == nil {
		return code == n
	}
	return code >= 200 && code < 400
}
