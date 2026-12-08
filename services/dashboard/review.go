package dashboard

import (
	"sort"
	"strconv"
	"time"

	"quickdock/services"
	aisvc "quickdock/services/ai"
)

// 周复盘（ReviewWeek）的数据口径。
//
// 为什么放在 dashboard 而不是新开一个服务：这些数字和总览上的卡片读的是同一批表
// （待办 / 专注 / 脚本 / 监控 / 订阅），再开一个门面只会让 main.go 多一层注入，
// 而它没有自己的生命周期（没有常驻 goroutine、没有后台任务）。
//
// 为什么数字全由后端算：前端算就得把历史全拉过去（专注会话几千行、monitor_logs
// 上万行），IPC 序列化比十条 COUNT 贵得多；而且「近 7 天」的边界一旦前端各写一份，
// 就会跟「AI 用量」卡的口径对不上。

// ReviewFocusTop 专注时长最高的一条（按标题快照聚合，待办改名后仍读得懂）。
type ReviewFocusTop struct {
	Title    string `json:"title"`
	Minutes  int    `json:"minutes"`
	Sessions int    `json:"sessions"`
}

// WeeklyReview 近 7 天的复盘数字。全部只读，不落库。
//
// 时间窗口刻意用「含今天在内的 7 个自然日」而不是「本周一到现在」：
// 周一早上打开时后者是空的，用户会以为功能坏了；滚动 7 天永远有内容，
// 而且和 AI 用量卡（也是近 7 天）是同一个窗口。
type WeeklyReview struct {
	From string `json:"from"` // 起始日 YYYY-MM-DD
	To   string `json:"to"`   // 结束日（今天）
	Days int    `json:"days"`

	TodosDone    int `json:"todosDone"`
	TodosCreated int `json:"todosCreated"`

	FocusMinutes  int              `json:"focusMinutes"`
	FocusSessions int              `json:"focusSessions"`
	FocusTop      []ReviewFocusTop `json:"focusTop"`

	AIRequests int     `json:"aiRequests"`
	AITokens   int     `json:"aiTokens"`
	AICost     float64 `json:"aiCost"` // 元；价目表未收录的模型不计价

	ScriptRuns   int `json:"scriptRuns"`
	ScriptFailed int `json:"scriptFailed"`

	ScheduleRuns   int `json:"scheduleRuns"`
	ScheduleFailed int `json:"scheduleFailed"`

	MonitorAlerts int `json:"monitorAlerts"` // 站点「进入异常」次数（changed=1 的 down）

	FeedNew    int `json:"feedNew"`    // 这段时间抓进来的新条目
	FeedUnread int `json:"feedUnread"` // 其中还没读的

	NotesNew int `json:"notesNew"`
	LinksNew int `json:"linksNew"` // 新增网页条目（书签导入 / 剪藏都算）
}

// ReviewWeek 汇总近 7 天。任何一路查询失败都只让该字段为 0，不整体失败——
// 复盘是用来回看的，不该因为某张表读不到就整个打不开。
func (s *DashboardService) ReviewWeek() *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return services.FailMsg("database not initialized")
	}
	dbh := s.App.DB

	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -6)
	out := WeeklyReview{
		From:     start.Format("2006-01-02"),
		To:       now.Format("2006-01-02"),
		Days:     7,
		FocusTop: []ReviewFocusTop{},
	}
	since := start.Format(time.RFC3339)
	sinceTs := start.Unix()

	count := func(table, where string, args ...interface{}) int {
		n, err := dbh.CountWhere(table, where, args...)
		if err != nil {
			return 0
		}
		return n
	}

	// 待办：done 由 status 派生（见 schema.go 的归一迁移），两处都判一次更稳。
	out.TodosDone = count("todos", `status = 'done' AND completed_at <> '' AND julianday(completed_at) >= julianday(?)`, since)
	out.TodosCreated = count("todos", `julianday(created_at) >= julianday(?)`, since)
	out.ScriptRuns = count("script_runs", `julianday(started_at) >= julianday(?)`, since)
	// 失败口径用「不在正常终态里」而不是列举失败名：历史版本写过 fail / error，
	// 以后再加状态时也不会因为漏了一种就少算。
	out.ScriptFailed = count("script_runs",
		`julianday(started_at) >= julianday(?) AND status NOT IN ('ok','canceled','running')`, since)
	out.ScheduleRuns = count("schedule_runs", `created_ts >= ?`, sinceTs)
	out.ScheduleFailed = count("schedule_runs",
		`created_ts >= ? AND status NOT IN ('ok','success','canceled','running')`, sinceTs)
	out.MonitorAlerts = count("monitor_logs", `changed = 1 AND status = 'down' AND checked_ts >= ?`, sinceTs)
	out.FeedNew = count("feed_entries", `julianday(fetched_at) >= julianday(?)`, since)
	out.FeedUnread = count("feed_entries", `read = 0 AND julianday(fetched_at) >= julianday(?)`, since)
	out.NotesNew = count("notes", `is_folder = 0 AND julianday(created_at) >= julianday(?)`, since)
	out.LinksNew = count("items", `type = '网页' AND julianday(created_at) >= julianday(?)`, since)

	out.FocusMinutes, out.FocusSessions, out.FocusTop = reviewFocus(dbh, since)

	// AI 用量走现成门面：峰谷价、缓存抵扣、未收录模型它都处理过了，
	// 这里自己再算一遍必然和「AI 用量」卡对不上。
	if res := s.AI.AIUsageStats(out.Days); res != nil && res.Code == 0 {
		if u, ok := res.Data.(aisvc.AIUsageStats); ok {
			out.AIRequests = u.Requests
			out.AITokens = u.TotalTokens
			out.AICost = u.EstimatedCost
		}
	}

	return services.Ok(out)
}

// reviewFocus 汇总窗口内走完的专注会话：总分钟、次数、时长前三。
//
// 只认 done=1：中途放弃不落库（见 internal/db/focus_session.go），所以这里不筛也不会有噪音。
func reviewFocus(dbh interface {
	Query(string, ...interface{}) ([]map[string]interface{}, error)
}, since string) (minutes, sessions int, top []ReviewFocusTop) {
	top = []ReviewFocusTop{}
	rows, err := dbh.Query(
		`SELECT title, minutes FROM focus_sessions
		 WHERE done = 1 AND julianday(started_at) >= julianday(?)`, since)
	if err != nil {
		return 0, 0, top
	}
	type bucket struct{ minutes, sessions int }
	agg := make(map[string]*bucket, len(rows))
	for _, r := range rows {
		mins := reviewInt(r["minutes"])
		title := reviewStr(r["title"])
		minutes += mins
		sessions++
		b := agg[title]
		if b == nil {
			b = &bucket{}
			agg[title] = b
		}
		b.minutes += mins
		b.sessions++
	}
	for title, b := range agg {
		top = append(top, ReviewFocusTop{Title: title, Minutes: b.minutes, Sessions: b.sessions})
	}
	// map 遍历无序：必须显式排序，否则同一份数据每次打开顺序都不一样。
	sort.Slice(top, func(i, j int) bool {
		if top[i].Minutes != top[j].Minutes {
			return top[i].Minutes > top[j].Minutes
		}
		return top[i].Title < top[j].Title
	})
	if len(top) > 3 {
		top = top[:3]
	}
	return minutes, sessions, top
}

func reviewStr(v interface{}) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	}
	return ""
}

func reviewInt(v interface{}) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case int:
		return n
	case float64:
		return int(n)
	case []byte:
		i, _ := strconv.Atoi(string(n))
		return i
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}
