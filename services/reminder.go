package services

import (
	"fmt"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/module"

	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// StartReminderScheduler 启动待办定时提醒调度器（常驻 goroutine）
// 每 10 秒轮询一次，对「已到提醒时间、未完成、未发送」的待办推送系统通知。
//
// 走 StartModule 而不是自己起 goroutine：这样「设置里关掉待办提醒」与
// 「退出应用」是同一条停止路径，不会出现「关了还在发通知」的半死状态。
func (a *AppService) StartReminderScheduler() {
	a.StartModule(module.Reminder, func(quit <-chan struct{}) {
		// 延迟 3 秒启动，确保通知服务已完成 ServiceStartup 初始化；
		// 等待期间收到停止信号要能立刻退出。
		select {
		case <-quit:
			return
		case <-time.After(3 * time.Second):
		}
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
				a.checkReminders()
			}
		}
	})
}

// ---------- 模块启停 ----------

// StartModule 幂等启动一个后台模块；fn 收到 quit 后必须返回。
//
// 为什么按模块维护独立通道、而不复用 schedulerQuit：那是全局单通道，
// close 一次全停——用户想关掉 RSS，就得连监控、调度、待办提醒一起停。
// 独立通道让「关一个」和「全退出」共用同一条代码路径，同时互不牵连。
func (a *AppService) StartModule(id module.ID, fn func(quit <-chan struct{})) {
	a.modulesMu.Lock()
	if a.moduleQuits == nil {
		a.moduleQuits = make(map[module.ID]chan struct{}, 8)
	}
	if _, running := a.moduleQuits[id]; running {
		a.modulesMu.Unlock()
		return // 幂等：重复点「启用」不会起第二个循环
	}
	quit := make(chan struct{})
	a.moduleQuits[id] = quit
	a.modulesMu.Unlock()

	a.RunInScheduler(func() {
		defer a.forgetModule(id, quit)
		fn(quit)
	})
}

// forgetModule 只清自己那一份：期间可能已经 Stop 过又被 Start，
// 新那份不该被这次退出抹掉，否则「运行中」状态会与真实情况错位。
func (a *AppService) forgetModule(id module.ID, quit chan struct{}) {
	a.modulesMu.Lock()
	if cur, ok := a.moduleQuits[id]; ok && cur == quit {
		delete(a.moduleQuits, id)
	}
	a.modulesMu.Unlock()
}

// StopModule 停止一个模块，返回是否真的停了一个在跑的模块。
func (a *AppService) StopModule(id module.ID) bool {
	a.modulesMu.Lock()
	quit, ok := a.moduleQuits[id]
	if ok {
		delete(a.moduleQuits, id)
	}
	a.modulesMu.Unlock()
	if !ok {
		return false
	}
	close(quit)
	return true
}

// ModuleRunning 报告模块循环当前是否在跑。
func (a *AppService) ModuleRunning(id module.ID) bool {
	a.modulesMu.Lock()
	defer a.modulesMu.Unlock()
	_, ok := a.moduleQuits[id]
	return ok
}

// StopSchedulers 关闭所有常驻循环。必须在 ServiceShutdown 关闭数据库之前调用。
//
// 先按模块逐个停，再关全局通道兜底：模块化之后正常路径上所有循环都挂在
// 各自的通道上，全局通道只剩「尚未迁移的循环」这一种用途。两条都执行是为了
// 不漏停——多 close 一个没人监听的通道没有任何代价。
func (a *AppService) StopSchedulers() {
	a.modulesMu.Lock()
	ids := make([]module.ID, 0, len(a.moduleQuits))
	for id := range a.moduleQuits {
		ids = append(ids, id)
	}
	a.modulesMu.Unlock()
	for _, id := range ids {
		a.StopModule(id)
	}

	if a.schedulerQuit == nil {
		return
	}
	a.schedulerQuitOnce.Do(func() { close(a.schedulerQuit) })
}

// SchedulerQuit 暴露全局退出通道给尚未纳入模块化的常驻循环。
// 新写的循环请用 StartModule，不要再用这个。
func (a *AppService) SchedulerQuit() <-chan struct{} { return a.schedulerQuit }

// RunInScheduler 把子包的常驻循环纳入 schedWG，保证退出时 DB 不会先于它关闭。
func (a *AppService) RunInScheduler(fn func()) {
	a.schedWG.Add(1)
	go func() {
		defer a.schedWG.Done()
		defer logger.RecoverPanic("scheduler task")
		fn()
	}()
}

// schedulerDrainTimeout 退出时等待常驻协程收尾的宽限期。
//
// 不能无限等：慢探针/HTTP 任务最长能跑 30s，点退出后卡半分钟无法接受。
// 给一个短宽限期让「正好在飞」的任务把结果落库，超时就放弃剩余结果——
// 宁可丢最后几条执行记录，也不能让应用退不出去。
const schedulerDrainTimeout = 3 * time.Second

// waitForSchedulers 等到三个常驻循环及其派生的执行协程全部返回。
//
// 为什么必须在 DB.Close() 之前做：循环本体收到退出信号立即返回，但此前派生出的
// 探测/执行协程仍在跑并持有 DB 引用。DB 一旦先关，写回执行结果
// （SetTaskRunResult / AddMonitorLog）会静默失败，任务执行结果永久丢失。
func (a *AppService) waitForSchedulers() {
	done := make(chan struct{})
	go func() {
		a.schedWG.Wait()
		a.taskWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		logger.I("[退出] 常驻循环与执行协程已全部收尾")
	case <-time.After(schedulerDrainTimeout):
		logger.W("[退出] 等待常驻协程收尾超时（%v），放弃剩余执行结果", schedulerDrainTimeout)
	}
}

// checkReminders 检查并发送到期的待办提醒
func (a *AppService) checkReminders() {
	if a.DB == nil || a.Notifier == nil {
		return
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	todos, err := a.DB.ListDueReminders(now)
	if err != nil {
		logger.W("QuickDock: 提醒查询失败: %v", err)
		return
	}
	for _, t := range todos {
		body := buildReminderBody(t)
		err := a.Notifier.SendNotification(notifications.NotificationOptions{
			ID:    "reminder-" + t.ID,
			Title: "⏰ " + t.Title,
			Body:  body,
		})
		if err != nil {
			logger.W("QuickDock: 提醒发送失败: %v", err)
			continue
		}
		_ = a.DB.MarkReminderSent(t.ID)
		// 进通知中心：桌面通知是一闪而过的，人不在电脑前就彻底丢了。
		// 放在 MarkReminderSent 之后，与「系统通知发失败就重试」的既有语义一致
		// （失败时 continue 不会走到这里，所以通知中心也不会被同一提醒刷屏）。
		PushNotificationI18n(a, "todo", "warn", "⏰ "+t.Title, body, "todo", t.ID, NotifyI18n{
			Title: []NotifyPart{NotifyKey("ncTodoReminderTitle", map[string]interface{}{"title": t.Title})},
			Body:  reminderI18nBody(t),
		})
	}
}

// buildReminderBody 组合提醒正文：时间区间 + 备注
func buildReminderBody(t db.Todo) string {
	parts := []string{}
	if t.StartTime != "" {
		if t.EndTime != "" {
			parts = append(parts, fmt.Sprintf("时间：%s ～ %s", t.StartTime, t.EndTime))
		} else {
			parts = append(parts, fmt.Sprintf("开始：%s", t.StartTime))
		}
	} else if t.ReminderTime != "" {
		parts = append(parts, fmt.Sprintf("提醒：%s", t.ReminderTime))
	}
	if t.Note != "" {
		parts = append(parts, t.Note)
	}
	if len(parts) == 0 {
		return "该提醒时间已到"
	}
	return joinLines(parts)
}

// reminderI18nBody 提醒正文的结构化文案（与 buildReminderBody 同顺序/同内容，
// 设置项标题走字典，备注是用户原文）。
func reminderI18nBody(t db.Todo) []NotifyPart {
	parts := []NotifyPart{}
	if t.StartTime != "" {
		if t.EndTime != "" {
			parts = append(parts, NotifyKey("ncTodoTimeRange", map[string]interface{}{
				"start": t.StartTime, "end": t.EndTime,
			}))
		} else {
			parts = append(parts, NotifyKey("ncTodoStartAt", map[string]interface{}{"start": t.StartTime}))
		}
	} else if t.ReminderTime != "" {
		parts = append(parts, NotifyKey("ncTodoRemindAt", map[string]interface{}{"at": t.ReminderTime}))
	}
	if t.Note != "" {
		if len(parts) > 0 {
			parts = append(parts, NotifyText("\n"))
		}
		parts = append(parts, NotifyText(t.Note))
	}
	if len(parts) == 0 {
		return []NotifyPart{NotifyKey("ncTodoReminderDue", nil)}
	}
	return parts
}

func joinLines(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\n"
		}
		out += p
	}
	return out
}

// SendTestNotification 发送一条测试通知（前端「发送测试提醒」按钮调用）
func (a *AppService) SendTestNotification(title, body string) *ApiResult {
	if a.Notifier == nil {
		return Fail(fmt.Errorf("通知服务不可用"))
	}
	if title == "" {
		title = "快启坞提醒"
	}
	if body == "" {
		body = "这是一条测试提醒，确认系统通知工作正常。"
	}
	err := a.Notifier.SendNotification(notifications.NotificationOptions{
		ID:    "test-" + time.Now().Format("20060102150405"),
		Title: title,
		Body:  body,
	})
	if err != nil {
		return Fail(err)
	}
	return Ok(nil)
}
