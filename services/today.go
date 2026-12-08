package services

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// 今日 / 本周时间线的统一事件形状。
//
// 为什么在后端聚合而不是前端发四条 IPC 自己拼：四类事件的时间口径不同
// （todo 是本地日期串、focus 是 RFC3339、running focus 是毫秒时间戳），
// 放在一处归一化才能保证「按时间排一列」这件事只有一个实现。
type DayTimelineItem struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // todo | reminder | schedule | focus | focus_running
	At       string `json:"at"`   // YYYY-MM-DD HH:MM:SS（本地时间）
	EndAt    string `json:"endAt"`
	Title    string `json:"title"`
	Sub      string `json:"sub"`
	TodoID   string `json:"todoId"`
	RefType  string `json:"refType"`
	RefID    string `json:"refID"`
	AllDay   bool   `json:"allDay"`
	Done     bool   `json:"done"`
	Priority string `json:"priority"`
}

// DayTimelineResult 是 GetDayTimeline 的显式返回体。
// Items 必须是空切片而不是 nil —— Wails 绑定生成的 TS 会把它标成数组，
// 前端直接 v-for，nil 会序列化成 null 而不是 []。
type DayTimelineResult struct {
	From  string            `json:"from"`
	To    string            `json:"to"`
	Items []DayTimelineItem `json:"items"`
}

const (
	todayKindTodo      = "todo"
	todayKindReminder  = "reminder"
	todayKindSchedule  = "schedule"
	todayKindFocus     = "focus"
	todayKindFocusRun  = "focus_running"
	todayLayout        = "2006-01-02 15:04:05"
	todayDayLayout     = "2006-01-02"
	todayDisplayLayout = "15:04"
)

// normalizeDayRange 把 from/to 归一成日期与完整时间戳两组边界。
// 只给日期时按「当天 00:00:00 ~ 23:59:59」处理；给了时间串则原样采用日期部分，
// 避免前端传 ISO 串时因时区偏移在跨日边界上漏事件。
func normalizeDayRange(from, to string) (dayFrom, dayTo, tsFrom, tsTo string) {
	dayFrom = strings.TrimSpace(from)
	dayTo = strings.TrimSpace(to)
	if len(dayFrom) > 10 {
		dayFrom = dayFrom[:10]
	}
	if len(dayTo) > 10 {
		dayTo = dayTo[:10]
	}
	if len(dayFrom) != 10 {
		dayFrom = time.Now().Format(todayDayLayout)
	}
	if len(dayTo) < 10 {
		dayTo = dayFrom
	}
	if dayTo < dayFrom {
		dayTo = dayFrom
	}
	return dayFrom, dayTo, dayFrom + " 00:00:00", dayTo + " 23:59:59"
}

func tlStr(v interface{}) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func tlInt(v interface{}) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case bool:
		if x {
			return 1
		}
	}
	return 0
}

// GetDayTimeline 聚合 [from, to] 内的待办到期、提醒、定时任务下次执行与专注会话。
// 四路各自 try/降级：一路查询失败只让这一路为空，不影响其余三路与页面主体。
func (a *AppService) GetDayTimeline(from, to string) *ApiResult {
	if r := CheckDB(a.DB); r != nil {
		return r
	}
	dayFrom, dayTo, tsFrom, tsTo := normalizeDayRange(from, to)
	out := &DayTimelineResult{From: dayFrom, To: dayTo, Items: []DayTimelineItem{}}

	// ① 待办：到期日、开始时刻、提醒时刻分别落一条事件。
	// 重复待办由调度器推进的是同一行，这里按它当前排期显示，不展开虚拟 occurrence
	// （展开是前端视图层的事，改期语义必须走 TodoPage 的「本次 + 推进模板」）。
	if rows, err := a.DB.Query(
		`SELECT id, title, status, priority, due_date, start_time, end_time, reminder_time, reminder_sent
		 FROM todos
		 WHERE (due_date >= ? AND due_date <= ?)
		    OR (start_time >= ? AND start_time <= ?)
		    OR (reminder_time >= ? AND reminder_time <= ?)
		 ORDER BY due_date, start_time`,
		dayFrom, dayTo, tsFrom, tsTo, tsFrom, tsTo); err == nil {
		for _, r := range rows {
			id, title := tlStr(r["id"]), tlStr(r["title"])
			status := tlStr(r["status"])
			done := status == "done"
			due := tlStr(r["due_date"])
			start := tlStr(r["start_time"])
			end := tlStr(r["end_time"])
			remind := tlStr(r["reminder_time"])
			priority := tlStr(r["priority"])
			if start != "" {
				out.Items = append(out.Items, DayTimelineItem{
					ID: "todo-start-" + id, Kind: todayKindTodo, At: start, EndAt: end,
					Title: title, Sub: "开始", TodoID: id, RefType: "todo", RefID: id,
					Done: done, Priority: priority,
				})
			} else if due != "" {
				out.Items = append(out.Items, DayTimelineItem{
					ID: "todo-due-" + id, Kind: todayKindTodo, At: due + " 00:00:00",
					Title: title, Sub: "截止", TodoID: id, RefType: "todo", RefID: id,
					Done: done, AllDay: true, Priority: priority,
				})
			}
			if remind != "" && tlInt(r["reminder_sent"]) == 0 && !done && remind >= tsFrom && remind <= tsTo {
				out.Items = append(out.Items, DayTimelineItem{
					ID: "remind-" + id, Kind: todayKindReminder, At: remind,
					Title: title, Sub: "提醒", TodoID: id, RefType: "todo", RefID: id,
					Priority: priority,
				})
			}
		}
	}

	// ② 定时任务：只取已启用、有 next_run 的用户任务。
	// action='todo' 是重复待办在调度层的内部实现，展示上已由 ① 覆盖，不能再列一次。
	if rows, err := a.DB.Query(
		`SELECT id, name, next_run FROM scheduled_tasks
		 WHERE enabled = 1 AND next_run <> '' AND next_run >= ? AND next_run <= ?
		   AND action <> 'todo'
		 ORDER BY next_run`, tsFrom, tsTo); err == nil {
		for _, r := range rows {
			id := tlStr(r["id"])
			out.Items = append(out.Items, DayTimelineItem{
				ID: "sched-" + id, Kind: todayKindSchedule, At: tlStr(r["next_run"]),
				Title: tlStr(r["name"]), Sub: "定时任务", RefType: "schedule", RefID: id,
			})
		}
	}

	// ③ 专注历史：只用完成会话（中途放弃不落库，见 db/focus_session.go 注释）。
	if sessions, err := a.DB.ListFocusSessions(tsFrom, tsTo); err == nil {
		for _, s := range sessions {
			if !s.Done || s.StartedAt == "" {
				continue
			}
			out.Items = append(out.Items, DayTimelineItem{
				ID: "focus-" + s.ID, Kind: todayKindFocus, At: s.StartedAt, EndAt: s.EndedAt,
				Title: s.Title, Sub: fmt.Sprintf("专注 %d 分钟", s.Minutes),
				TodoID: s.TodoID, RefType: "focus", RefID: s.ID, Done: true,
			})
		}
	}

	// ④ 运行中的专注：状态在 app_state 而非 focus_sessions（后者只存已完成）。
	// 暂停时 EndAt=0，按 StartedAt 落在区间内显示；正常运行时按截止时刻入列。
	if st := a.readFocusState(); st != nil && st.StartedAt > 0 {
		startMs, endMs := st.StartedAt, st.EndAt
		fromMs := parseDayMillis(dayFrom, false)
		toMs := parseDayMillis(dayTo, true)
		atMs := endMs
		if atMs == 0 {
			atMs = startMs
		}
		if atMs >= fromMs && atMs <= toMs {
			out.Items = append(out.Items, DayTimelineItem{
				ID: "focus-running", Kind: todayKindFocusRun,
				At: time.UnixMilli(startMs).Format(todayLayout),
				EndAt: func() string {
					if endMs == 0 {
						return ""
					}
					return time.UnixMilli(endMs).Format(todayLayout)
				}(),
				Title: st.Title, Sub: "专注中", TodoID: st.TodoID,
				RefType: "focus", RefID: "running",
			})
		}
	}

	sort.SliceStable(out.Items, func(i, j int) bool {
		if out.Items[i].At == out.Items[j].At {
			return out.Items[i].Kind < out.Items[j].Kind
		}
		return out.Items[i].At < out.Items[j].At
	})
	return Ok(out)
}

func parseDayMillis(day string, end bool) int64 {
	s := day + " 00:00:00"
	if end {
		s = day + " 23:59:59"
	}
	t, err := time.ParseInLocation(todayLayout, s, time.Local)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}
