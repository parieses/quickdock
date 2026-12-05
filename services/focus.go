package services

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// ---- 番茄钟 / 专注计时 ----
// 前端待办页跑倒计时，到点的"专注完成"通过本方法发系统通知 + 可选 webhook。

// NotifyFocusComplete 专注计时结束时调用：发系统通知 + 机器人/webhook 推送。
// title 为待办标题；minutes 为本次专注时长（分钟）。
func (a *AppService) NotifyFocusComplete(title string, minutes int) *ApiResult {
	title = trimTitle(title)
	if title == "" {
		title = "专注计时"
	}
	if minutes <= 0 {
		minutes = 25
	}
	msg := fmt.Sprintf("「%s」专注 %d 分钟已到，休息一下吧 🍅", title, minutes)

	// 系统通知
	if a.Notifier != nil {
		_ = a.Notifier.SendNotification(notifications.NotificationOptions{
			ID:    "focus-" + fmt.Sprintf("%d", time.Now().UnixNano()),
			Title: "🍅 专注完成：" + title,
			Body:  fmt.Sprintf("已专注 %d 分钟，该休息了", minutes),
		})
	}
	// 可选 webhook（复用监控通知的 webhook 通道）
	a.sendWebhookNotify("🍅 专注完成", msg)
	return Ok(nil)
}

// NotifyFocusStart 专注开始时可选的提示（可选调用，不发 webhook，避免刷屏）。
func (a *AppService) NotifyFocusStart(title string, minutes int) *ApiResult {
	if a.Notifier == nil {
		return Ok(nil)
	}
	title = trimTitle(title)
	if title == "" {
		title = "专注计时"
	}
	if minutes <= 0 {
		minutes = 25
	}
	_ = a.Notifier.SendNotification(notifications.NotificationOptions{
		ID:    "focus-start-" + fmt.Sprintf("%d", time.Now().UnixNano()),
		Title: "🍅 开始专注",
		Body:  fmt.Sprintf("「%s」开始 %d 分钟计时", title, minutes),
	})
	return Ok(nil)
}

// trimTitle 清理标题（限长，避免通知内容过长）
func trimTitle(s string) string {
	if len(s) == 0 {
		return ""
	}
	r := []rune(s)
	if len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}

// ---- 运行中的专注计时（后端持有） ----
//
// 为什么计时状态要落在后端而不是只放 localStorage：localStorage 只在「同一个
// 窗口、同一份 profile」里有效。切到别的窗口/页面重开一个实例、或者干脆重启应用，
// 那条运行中的会话就凭空消失了——用户回来只看到计时归零，而 focus_sessions 里
// 也没有它（那里只存已完成的）。把「本轮还剩多少秒」放进 app_state，前端就只是
// 显示器：任何时刻重新挂载都能问后端「现在到哪了」。
//
// 存的是绝对截止时间戳而不是每秒递减的剩余秒数：后者要求后端也每秒自减
// （一个纯粹的 ticker goroutine 换来的只是同样精度的数字），而绝对时间戳
// 天然对「查询时刻」无状态，重启前后也一致。

// focusStateKey app_state 里的键。不经前端键值接口（GetValue/SetValue）暴露：
// 那是给设置页用的白名单，计时状态属于运行态，只走这几个专门方法。
const focusStateKey = "focus_running"

// focusState 一轮专注的持久化状态。
type focusState struct {
	TodoID    string `json:"todoId"`
	Title     string `json:"title"`
	Minutes   int    `json:"minutes"`
	TotalSec  int    `json:"totalSec"`
	StartedAt int64  `json:"startedAt"` // unix 毫秒：落库时的 startedAt 由它换算
	EndAt     int64  `json:"endAt"`     // unix 毫秒：运行中的截止时刻（暂停时为 0）
	Running   bool   `json:"running"`
	Remaining int    `json:"remaining"` // 秒：暂停时的剩余量、运行时的快照
	UpdatedAt int64  `json:"updatedAt"`
}

// readFocusState 读当前本轮状态；不存在返回 nil。
func (a *AppService) readFocusState() *focusState {
	if a.DB == nil {
		return nil
	}
	raw, err := a.DB.GetSetting(focusStateKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var st focusState
	if json.Unmarshal([]byte(raw), &st) != nil {
		return nil
	}
	return &st
}

// writeFocusState 落状态；st 为 nil 表示清除。
func (a *AppService) writeFocusState(st *focusState) error {
	if st == nil {
		return a.DB.SetSetting(focusStateKey, "")
	}
	st.UpdatedAt = time.Now().UnixMilli()
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return a.DB.SetSetting(focusStateKey, string(data))
}

// remainingSec 按当前时刻算剩余秒数（向上取整：剩 0.4 秒仍显示 1 秒，
// 归零瞬间不会出现「显示 0 但还没到点」的错觉）。
func (st *focusState) remainingSec(nowMs int64) int {
	if !st.Running || st.EndAt <= 0 {
		return st.Remaining
	}
	left := st.EndAt - nowMs
	if left <= 0 {
		return 0
	}
	return int((left + 999) / 1000)
}

// focusPayload 返回给前端的状态（含实时剩余量）。
func (st *focusState) payload() map[string]any {
	now := time.Now().UnixMilli()
	remaining := st.remainingSec(now)
	return map[string]any{
		"active":    true,
		"todoId":    st.TodoID,
		"title":     st.Title,
		"minutes":   st.Minutes,
		"totalSec":  st.TotalSec,
		"startedAt": st.StartedAt,
		"endAt":     st.EndAt,
		"running":   st.Running,
		"remaining": remaining,
		"done":      st.Running && remaining == 0,
	}
}

// FocusStart 开始一轮专注计时（分钟）。已有进行中的会话时直接覆盖——
// 用户点了「开始」就是想开始新的一轮，拦一道「要不要先结束上一轮」只会多一次点击。
func (a *AppService) FocusStart(minutes int, todoID, title string) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if minutes < 1 || minutes > 1440 {
		return FailMsg("专注时长非法")
	}
	title = trimTitle(title)
	if title == "" {
		title = "专注计时"
	}
	now := time.Now()
	st := &focusState{
		TodoID:    todoID,
		Title:     title,
		Minutes:   minutes,
		TotalSec:  minutes * 60,
		StartedAt: now.UnixMilli(),
		EndAt:     now.Add(time.Duration(minutes) * time.Minute).UnixMilli(),
		Running:   true,
		Remaining: minutes * 60,
	}
	if err := a.writeFocusState(st); err != nil {
		return Fail(err)
	}
	return Ok(st.payload())
}

// FocusStatus 查询当前计时状态；没有进行中的会话时回 {active:false}。
// done=true 表示「到点了但还没结算」——前端据此落 focus_sessions 并调 FocusStop。
func (a *AppService) FocusStatus() *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	st := a.readFocusState()
	if st == nil {
		return Ok(map[string]any{"active": false})
	}
	return Ok(st.payload())
}

// FocusPause 暂停：把剩余秒数固化下来，清掉截止时间。
func (a *AppService) FocusPause() *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	st := a.readFocusState()
	if st == nil {
		return Ok(map[string]any{"active": false})
	}
	st.Remaining = st.remainingSec(time.Now().UnixMilli())
	st.Running = false
	st.EndAt = 0
	if err := a.writeFocusState(st); err != nil {
		return Fail(err)
	}
	return Ok(st.payload())
}

// FocusResume 继续：按剩余秒数重新起算截止时间，startedAt 保持首次开始时刻
// （会话的 startedAt 应是「这一轮真正开始的时间」，暂停不重置）。
func (a *AppService) FocusResume() *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	st := a.readFocusState()
	if st == nil {
		return Ok(map[string]any{"active": false})
	}
	if st.Remaining < 0 {
		st.Remaining = 0
	}
	if st.StartedAt == 0 {
		st.StartedAt = time.Now().UnixMilli()
	}
	st.EndAt = time.Now().Add(time.Duration(st.Remaining) * time.Second).UnixMilli()
	st.Running = true
	if err := a.writeFocusState(st); err != nil {
		return Fail(err)
	}
	return Ok(st.payload())
}

// FocusStop 结束（完成/放弃都走这里）：清除后端状态。
// 会话本身仍由前端调 SaveFocusSession 落库——那里已经有「只有完成才落库」的口径，
// 在这里再写一次会出现两条记录。
func (a *AppService) FocusStop() *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if err := a.writeFocusState(nil); err != nil {
		return Fail(err)
	}
	return Ok(map[string]any{"active": false})
}

// ---- 专注会话落库 / 统计 ----
// 前端番茄钟到点完成时先写 localStorage 保底，再异步调下面的接口把会话落进
// focus_sessions；统计面板再用 ListFocusSessions / FocusStats 读出来。
// 门面只做参数校验 + 委托 db 层，风格照 services/link.go。

// 入参上限：id / 标题 / 时间串都远小于 500 字节，挡住异常长串避免拖慢查询。
const maxFocusParamLen = 500

// SaveFocusSession 落一条专注会话。data: db.FocusSession（落库行）
func (a *AppService) SaveFocusSession(todoID, title, startedAt, endedAt string, minutes int, done bool) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if len(todoID) > maxFocusParamLen || len(title) > maxFocusParamLen ||
		len(startedAt) > maxFocusParamLen || len(endedAt) > maxFocusParamLen {
		return FailMsg("参数过长")
	}
	if startedAt == "" || endedAt == "" {
		return FailMsg("时间不能为空")
	}
	if minutes < 1 || minutes > 1440 {
		return FailMsg("专注时长非法")
	}
	return wrap(a.DB.SaveFocusSession(todoID, title, startedAt, endedAt, minutes, done))
}

// ListFocusSessions 列出 [from, to] 内开始的会话。data: []db.FocusSession
func (a *AppService) ListFocusSessions(from, to string) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if len(from) > maxFocusParamLen || len(to) > maxFocusParamLen {
		return FailMsg("参数过长")
	}
	return wrap(a.DB.ListFocusSessions(from, to))
}

// FocusStats 汇总最近 days 天的完成会话。data: map，键 sessions/minutes/byTodo/daily
func (a *AppService) FocusStats(days int) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if days < 1 || days > 3650 {
		return FailMsg("天数非法")
	}
	s, err := a.DB.FocusStats(days)
	if err != nil {
		return Fail(err)
	}
	return Ok(map[string]interface{}{
		"sessions": s.Sessions,
		"minutes":  s.Minutes,
		"byTodo":   s.ByTodo,
		"daily":    s.Daily,
	})
}
