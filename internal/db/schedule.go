package db

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"quickdock/internal/logger"
)

// ScheduledTask 定时任务
// 动作(action)：app=打开软件/文件  dir=打开目录  url=打开网页  command=执行命令  http=HTTP 请求
//
//	ai=跑一段 AI 提示词（每次新建一个会话，结果落进 AI 会话库供回看）
//
//	todo=重复待办（由待办的重复规则在内部创建，用户不能直接新建这种动作，
//	故 validateScheduledTask 的动作白名单里没有它）
//
// 调度(scheduleKind)：once=一次性  interval=固定间隔  daily=每天  weekly=每周
//
//	monthly=每月（dayOfMonth 指定几号）  cron=标准 5 段 cron 表达式
type ScheduledTask struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Action       string `json:"action"`      // app | dir | url | command | http
	Target       string `json:"target"`      // 路径 / 网址 / 命令 / http url
	WorkingDir   string `json:"workingDir"`  // app/command 的工作目录
	HTTPMethod   string `json:"httpMethod"`  // GET/POST/...
	HTTPHeaders  string `json:"httpHeaders"` // 每行 "Key: Value"
	HTTPBody     string `json:"httpBody"`
	ScheduleKind string `json:"scheduleKind"` // once | interval | daily | weekly | monthly | cron
	RunAt        string `json:"runAt"`        // once：YYYY-MM-DD HH:MM:SS
	IntervalSec  int    `json:"intervalSec"`  // interval：间隔秒数
	TimeOfDay    string `json:"timeOfDay"`    // daily/weekly/monthly：HH:MM:SS
	Weekdays     string `json:"weekdays"`     // weekly：CSV，0=周日..6=周六
	// CronExpr 标准 5 段 cron（分 时 日 月 周）。只有 scheduleKind=cron 时使用，
	// 新列默认 ''，存量行行为不变。
	CronExpr string `json:"cronExpr"`
	// DayOfMonth monthly 的「每月几号」：1-31；-1=该月最后一天；0=老数据（沿用以
	// 计算当天日号为准的旧口径）。显式存下来才不会像旧实现那样，1/31 跑过 2/28
	// 之后永久漂到 28 号。
	DayOfMonth int  `json:"dayOfMonth"`
	Enabled    bool `json:"enabled"`
	Notify     bool `json:"notify"` // 执行后是否发通知（总开关）
	// RetryCount 定时触发失败后最多重试几次（0 = 不重试，上限 3）。
	//
	// 为什么是逐任务配置而不是全局开关：重试意味着「同一件会失败的事再做一遍」，
	// 而命令/HTTP 请求可能有副作用（下单、重启服务）。该不该重试只有任务的
	// 作者知道，全局默认重试等于替所有人做了个危险决定。
	//
	// 只对定时触发生效：手动「立即运行」时用户就在屏幕前，失败了再点一次
	// 比让 RPC 挂着等 30 秒好。
	RetryCount int `json:"retryCount"`
	// NotifyChannels 通知渠道 CSV：system=系统通知 / webhook=已配置机器人。
	// 与 Notify 是「总开关 × 分渠道」的关系：Notify 关掉就都不发，
	// Notify 开着时再按这里决定发往哪几处。
	NotifyChannels string `json:"notifyChannels"`
	// AIMode 只对 action='ai' 生效：chat=纯问答（不挂工具）/ agent=可用工具。
	// 空串按 chat 处理，老数据（非 AI 动作）永远不读这一列。
	AIMode string `json:"aiMode"`
	// AIScope 预留「回到同一会话」（continue）。当前只实现 new；字段先落下来，
	// 免得将来支持续跑时要再动一次表结构。
	AIScope string `json:"aiScope"`
	// ValidFrom / ValidUntil 有效期（YYYY-MM-DD HH:MM:SS，空 = 不限）。
	// 对所有动作通用：过了 ValidUntil 的任务自动停用，不再排下一次。
	ValidFrom  string `json:"validFrom"`
	ValidUntil string `json:"validUntil"`
	// NotifyPolicy 通知策略：always=每次 / failed=仅失败 / never=都不发。
	// 与 Notify 总开关、NotifyChannels 分渠道是三层叠加，不是替代关系。
	// 老库补列默认 always，升级后行为不变。
	NotifyPolicy string `json:"notifyPolicy"`
	NextRun      string `json:"nextRun"`    // 下次运行 YYYY-MM-DD HH:MM:SS（'' 表示不再运行）
	LastRun      string `json:"lastRun"`    // 上次运行 YYYY-MM-DD HH:MM:SS
	LastStatus   string `json:"lastStatus"` // ok | fail | ''
	LastResult   string `json:"lastResult"` // 上次运行简要结果
	Sort         int    `json:"sort"`
	CreatedAt    string `json:"createdAt"`
}

const schedCols = `id, name, action, target, working_dir, http_method, http_headers, http_body,
	schedule_kind, run_at, interval_sec, time_of_day, weekdays, cron_expr, day_of_month,
	enabled, notify, notify_channels,
	retry_count, ai_mode, ai_scope, valid_from, valid_until, notify_policy,
	next_run, last_run, last_status, last_result, sort, created_at`

func scanScheduledTask(rows interface{ Scan(...interface{}) error }) (ScheduledTask, error) {
	var t ScheduledTask
	var enabled, notify int
	err := rows.Scan(&t.ID, &t.Name, &t.Action, &t.Target, &t.WorkingDir,
		&t.HTTPMethod, &t.HTTPHeaders, &t.HTTPBody,
		&t.ScheduleKind, &t.RunAt, &t.IntervalSec, &t.TimeOfDay, &t.Weekdays,
		&t.CronExpr, &t.DayOfMonth,
		&enabled, &notify, &t.NotifyChannels, &t.RetryCount,
		&t.AIMode, &t.AIScope, &t.ValidFrom, &t.ValidUntil, &t.NotifyPolicy,
		&t.NextRun, &t.LastRun, &t.LastStatus, &t.LastResult,
		&t.Sort, &t.CreatedAt)
	t.Enabled = enabled != 0
	t.Notify = notify != 0
	return t, err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// normalizeNotifyChannels 把通知渠道归一成 "system" / "webhook" 的子集。
// 空值（含全是不认识的词）一律视为「两个都要」——与老库升级的默认值一致，
// 这样前端漏传字段时不会静默把通知关掉，而「不通知」由上层 Notify 总开关表达。
func normalizeNotifyChannels(s string) string {
	sys, hook := false, false
	for _, p := range strings.Split(s, ",") {
		switch strings.TrimSpace(p) {
		case "system":
			sys = true
		case "webhook":
			hook = true
		}
	}
	switch {
	case sys && hook, !sys && !hook:
		return "system,webhook"
	case sys:
		return "system"
	}
	return "webhook"
}

// CreateScheduledTask 新建定时任务（next_run 由调用方预先算好传入 t.NextRun）
func (d *Database) CreateScheduledTask(t *ScheduledTask) (*ScheduledTask, error) {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return nil, fmt.Errorf("任务名称不能为空")
	}
	if strings.TrimSpace(t.Target) == "" {
		return nil, fmt.Errorf("执行目标不能为空")
	}
	if t.ID == "" {
		t.ID = newID()
	}
	t.CreatedAt = time.Now().Format(time.RFC3339)
	t.NotifyChannels = normalizeNotifyChannels(t.NotifyChannels)

	var maxSort int
	d.mu.Lock()
	defer d.mu.Unlock()
	_ = d.conn.QueryRow("SELECT COALESCE(MAX(sort), 0) FROM scheduled_tasks").Scan(&maxSort)
	t.Sort = maxSort + 1

	_, err := d.conn.Exec(
		`INSERT INTO scheduled_tasks
			(id, name, action, target, working_dir, http_method, http_headers, http_body,
			 schedule_kind, run_at, interval_sec, time_of_day, weekdays, cron_expr, day_of_month,
			 enabled, notify, notify_channels,
			 retry_count, ai_mode, ai_scope, valid_from, valid_until, notify_policy,
			 next_run, last_run, last_status, last_result, sort, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', '', ?, ?)`,
		t.ID, t.Name, t.Action, t.Target, t.WorkingDir, t.HTTPMethod, t.HTTPHeaders, t.HTTPBody,
		t.ScheduleKind, t.RunAt, t.IntervalSec, t.TimeOfDay, t.Weekdays, t.CronExpr, t.DayOfMonth,
		b2i(t.Enabled), b2i(t.Notify),
		t.NotifyChannels, t.RetryCount,
		t.AIMode, t.AIScope, t.ValidFrom, t.ValidUntil, t.NotifyPolicy,
		t.NextRun, t.Sort, t.CreatedAt,
	)
	return t, err
}

// ListScheduledTasks 返回全部定时任务（按 sort、创建时间）
func (d *Database) ListScheduledTasks() ([]ScheduledTask, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(`SELECT ` + schedCols + ` FROM scheduled_tasks ORDER BY sort ASC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScheduledTask
	for rows.Next() {
		t, err := scanScheduledTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetScheduledTask 按 ID 查询
func (d *Database) GetScheduledTask(id string) (*ScheduledTask, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	row := d.conn.QueryRow(`SELECT `+schedCols+` FROM scheduled_tasks WHERE id = ?`, id)
	t, err := scanScheduledTask(row)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// UpdateScheduledTask 更新可编辑字段与 next_run（调用方预先算好 t.NextRun）
func (d *Database) UpdateScheduledTask(t *ScheduledTask) error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return fmt.Errorf("任务名称不能为空")
	}
	if strings.TrimSpace(t.Target) == "" {
		return fmt.Errorf("执行目标不能为空")
	}
	t.NotifyChannels = normalizeNotifyChannels(t.NotifyChannels)
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec(
		`UPDATE scheduled_tasks SET
			name = ?, action = ?, target = ?, working_dir = ?, http_method = ?, http_headers = ?, http_body = ?,
			schedule_kind = ?, run_at = ?, interval_sec = ?, time_of_day = ?, weekdays = ?,
			cron_expr = ?, day_of_month = ?, enabled = ?, notify = ?,
			notify_channels = ?, retry_count = ?, ai_mode = ?, ai_scope = ?,
			valid_from = ?, valid_until = ?, notify_policy = ?, next_run = ?
		 WHERE id = ?`,
		t.Name, t.Action, t.Target, t.WorkingDir, t.HTTPMethod, t.HTTPHeaders, t.HTTPBody,
		t.ScheduleKind, t.RunAt, t.IntervalSec, t.TimeOfDay, t.Weekdays,
		t.CronExpr, t.DayOfMonth, b2i(t.Enabled), b2i(t.Notify),
		t.NotifyChannels, t.RetryCount,
		t.AIMode, t.AIScope, t.ValidFrom, t.ValidUntil, t.NotifyPolicy,
		t.NextRun, t.ID,
	)
	return err
}

// SetScheduledTaskSort 只更新 sort 列（拖拽排序）。
// 不复用 UpdateScheduledTask：那条语句刻意不写 sort（排序权重不属于可编辑调度
// 字段），而且会把 name/target/next_run 一起覆盖 —— 拖一下列表就重算节拍、
// 甚至因为空字段校验失败，代价太大。
func (d *Database) SetScheduledTaskSort(id string, sort int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec(`UPDATE scheduled_tasks SET sort = ? WHERE id = ?`, sort, id)
	return err
}

// DeleteScheduledTask 硬删除（不进回收站）。
// 只给系统自动清理路径用：待办的重复配置被取消 / 待办被删时连带删掉它派生的
// recur-<id> 记录。这类删除用户没有主动发出，进回收站只会在列表里凭空多出一条。
func (d *Database) DeleteScheduledTask(id string) error {
	return d.DeleteWhere("scheduled_tasks", "id = ?", id)
}

// DeleteScheduledTaskToRecycle 用户主动删除定时任务：先拍墓碑再真删。
//
// 定时任务和项目/笔记一样是配了一堆字段的心血（命令行、HTTP 请求体、周期），
// 误删要从零重配。走同一套 tombstone 机制：删除前把整行拍进 payload，
// 「设置 → 历史 → 回收站」里一键恢复。
//
// 执行历史（schedule_runs）不入墓碑：它是任务的产出日志而非配置本身，
// 且可能动辄上千行；任务回来后历史为空是可接受的代价。
//
// 与硬删除分成两个方法而不是加 bool 开关：开关会让每个调用方都得先自问
// 「我这次要不要留后路」，而这恰好是写错了一时半会发现不了的那类参数。
func (d *Database) DeleteScheduledTaskToRecycle(id string) error {
	d.mu.RLock()
	rows, err := captureRows(d.conn, "scheduled_tasks", "id = ?", id)
	d.mu.RUnlock()
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return d.DeleteWhere("scheduled_tasks", "id = ?", id)
	}
	if err := d.AddTombstone(RecycleSchedule, id, rowLabel(rows[0]),
		map[string][]map[string]interface{}{"scheduled_tasks": rows}); err != nil {
		return err
	}
	return d.DeleteWhere("scheduled_tasks", "id = ?", id)
}

// SetTaskEnabled 启用/停用，并更新 next_run（重新排期或清空）
func (d *Database) SetTaskEnabled(id string, enabled bool, nextRun string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec("UPDATE scheduled_tasks SET enabled = ?, next_run = ? WHERE id = ?",
		b2i(enabled), nextRun, id)
	return err
}

// ListDueTasks 返回「已启用、有下次运行时间、已到点」的任务
func (d *Database) ListDueTasks(now string) ([]ScheduledTask, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(
		`SELECT `+schedCols+` FROM scheduled_tasks
		 WHERE enabled = 1 AND next_run <> '' AND next_run <= ?
		 ORDER BY next_run ASC`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScheduledTask
	for rows.Next() {
		t, err := scanScheduledTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListEnabledWithNextRun 返回「已启用且有下次运行时间」的任务（供调度器计算最近等待时长）
func (d *Database) ListEnabledWithNextRun() ([]ScheduledTask, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(
		`SELECT ` + schedCols + ` FROM scheduled_tasks
		 WHERE enabled = 1 AND next_run <> ''
		 ORDER BY next_run ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScheduledTask
	for rows.Next() {
		t, err := scanScheduledTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetTaskRunResult 记录一次运行结果，并写入下次运行时间与启用状态
func (d *Database) SetTaskRunResult(id, lastRun, status, result, nextRun string, enabled bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	result = truncateUTF8(result, scheduleResultMaxBytes)
	_, err := d.conn.Exec(
		`UPDATE scheduled_tasks SET last_run = ?, last_status = ?, last_result = ?, next_run = ?, enabled = ? WHERE id = ?`,
		lastRun, status, result, nextRun, b2i(enabled), id,
	)
	return err
}

// scheduleResultMaxBytes 执行结果列的字节上限。
const scheduleResultMaxBytes = 500

// truncateUTF8 按字节上限截断，且保证不切坏 UTF-8 序列。
// 直接 s[:n] 会把中文/emoji 劈成半个字符，JSON 序列化时变成 U+FFFD 乱码；
// 命令动作的输出（dir/ls/构建日志）现在会进这一列，踩中的概率不低。
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s)
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return string(b[:cut])
}

// ScheduleRun 单次执行历史（append-only，按保留策略清理）
type ScheduleRun struct {
	ID         string `json:"id"`
	TaskID     string `json:"taskId"`
	TaskName   string `json:"taskName"` // 执行时的任务名快照，重命名/删除后仍可追溯
	RunAt      string `json:"runAt"`    // 执行时刻（2006-01-02 15:04:05）
	Status     string `json:"status"`   // ok | fail
	Result     string `json:"result"`   // 结果概要（≤500 字）
	DurationMs int64  `json:"durationMs"`
	CreatedTs  int64  `json:"createdTs"` // Unix 毫秒，用于排序与保留策略清理
}

const (
	// scheduleRunKeepPerTask 每个任务保留的最近执行条数（防止单任务历史无限膨胀）。
	// 原来是 100：对「每分钟跑一次」的任务只够一小时半，排查一次偶发失败常常
	// 翻不到当天早些时候的记录。500 条 × 每行 ≤1KB，按 20 个任务算也就 10MB 上限，
	// 且 30 天年龄上限仍是第一道闸。前端 ScheduleRunHistoryDialog 的 LIMIT
	// 必须与之对齐，否则会显示「只剩这么多」的假象。
	scheduleRunKeepPerTask = 500
	// scheduleRunMaxAgeDays 全局保留天数：超过该天数的记录一律清理
	scheduleRunMaxAgeDays = 30
)

// NormalizeScheduledRunConvRefs 把某个任务历史运行结果里的「会话 <id>」统一指向它的主会话。
//
// 用途：AI 定时任务现在是「一个任务一条会话」，但早期每次运行各开一条，那些会话后来
// 被并进主会话、旧 id 随之消失，而运行历史里还留着旧 id——点「查看会话」就跳到空处。
// 这里按「这个任务只该有一条会话」的事实把引用改对；摘要、时间、状态一律不动。
//
// 幂等：已经指向主会话的行不会再被写。
func (d *Database) NormalizeScheduledRunConvRefs(taskID, keepConvID string) (int, error) {
	taskID = strings.TrimSpace(taskID)
	keepConvID = strings.TrimSpace(keepConvID)
	if taskID == "" || keepConvID == "" {
		return 0, nil
	}
	rows, err := d.ListTableWhere("schedule_runs",
		"task_id = ? AND result LIKE '会话 %'", taskID)
	if err != nil {
		return 0, err
	}
	const marker = "会话 "
	fixed := 0
	for _, r := range rows {
		id, result := str(r["id"]), str(r["result"])
		if id == "" || !strings.HasPrefix(result, marker) {
			continue
		}
		rest := result[len(marker):]
		sep := strings.Index(rest, " · ")
		if sep <= 0 {
			continue
		}
		if rest[:sep] == keepConvID {
			continue
		}
		next := marker + keepConvID + rest[sep:]
		if err := d.ExecuteParams(
			`UPDATE schedule_runs SET result = ? WHERE id = ?`,
			[]interface{}{next, id},
		); err != nil {
			return fixed, err
		}
		fixed++
	}
	return fixed, nil
}

// InsertScheduleRun 追加一条执行历史，并就地执行保留策略清理（避免无限增长）。
// 清理与插入在同一把写锁内，保证「写入即收敛」：
//  1. 每任务仅保留最近 scheduleRunKeepPerTask 条（按 created_ts 倒序）；
//  2. 全局清理 created_ts 早于 maxAgeDays 天前的记录。
func (d *Database) InsertScheduleRun(taskID, taskName, status, result string, durationMs int64) error {
	result = truncateUTF8(result, scheduleResultMaxBytes)
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.conn.Exec(
		`INSERT INTO schedule_runs (id, task_id, task_name, run_at, status, result, duration_ms, created_ts)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		newID(), taskID, taskName, now.Format("2006-01-02 15:04:05"),
		status, result, durationMs, now.UnixMilli(),
	); err != nil {
		return err
	}
	// 保留策略 1：每任务仅留最近 N 条（子查询 LIMIT 用同 task_id 两次，安全）
	if _, err := d.conn.Exec(
		`DELETE FROM schedule_runs WHERE task_id = ? AND id NOT IN (
			SELECT id FROM schedule_runs WHERE task_id = ? ORDER BY created_ts DESC, id DESC LIMIT ?)`,
		taskID, taskID, scheduleRunKeepPerTask,
	); err != nil {
		logger.W("QuickDock: 清理 schedule_runs 失败(per-task): %v", err)
	}
	// 保留策略 2：清理超过保留天数的记录（全局）
	cutoff := now.AddDate(0, 0, -scheduleRunMaxAgeDays).UnixMilli()
	if _, err := d.conn.Exec(`DELETE FROM schedule_runs WHERE created_ts < ?`, cutoff); err != nil {
		logger.W("QuickDock: 清理 schedule_runs 失败(age): %v", err)
	}
	return nil
}

// ScheduleTaskStat 按任务聚合的执行统计（近 N 天）。
//
// 放 db 层而不是 service 层现算：分位数的样本必须一次取全（同一份 WHERE），
// 分两次查会在两次之间插进新行，成功率与 p50 就来自不同样本集。
type ScheduleTaskStat struct {
	TaskID      string  `json:"taskId"`
	TaskName    string  `json:"taskName"`
	Runs        int     `json:"runs"`
	OK          int     `json:"ok"`
	Fail        int     `json:"fail"`
	SuccessRate float64 `json:"successRate"` // 0..100，一位小数由前端格式化
	AvgMs       int64   `json:"avgMs"`
	P50Ms       int64   `json:"p50Ms"`
	P95Ms       int64   `json:"p95Ms"`
	MaxMs       int64   `json:"maxMs"`
	LastRunAt   string  `json:"lastRunAt"`
}

// ScheduleTaskStats 汇总最近 days 天每个任务的执行次数、成功率与耗时分布。
//
// 任务名取窗口内最后一条快照（子查询按 created_ts 倒序），这样任务改名后
// 统计里显示的是近期的名字，而不是更早的旧名。
func (d *Database) ScheduleTaskStats(days int) ([]ScheduleTaskStat, error) {
	if days < 1 || days > 365 {
		days = 30
	}
	cutoff := time.Now().AddDate(0, 0, -days).UnixMilli()
	d.mu.RLock()
	rows, err := d.conn.Query(
		`SELECT task_id, task_name, status, duration_ms, run_at, created_ts
		 FROM schedule_runs WHERE created_ts >= ?
		 ORDER BY created_ts ASC`, cutoff)
	if err != nil {
		d.mu.RUnlock()
		return nil, err
	}
	defer d.mu.RUnlock()
	defer rows.Close()

	type agg struct {
		stat ScheduleTaskStat
		durs []int64
	}
	byTask := make(map[string]*agg)
	var order []string
	for rows.Next() {
		var taskID, name, status, runAt string
		var dur, ts int64
		if err := rows.Scan(&taskID, &name, &status, &dur, &runAt, &ts); err != nil {
			return nil, err
		}
		a := byTask[taskID]
		if a == nil {
			a = &agg{stat: ScheduleTaskStat{TaskID: taskID}}
			byTask[taskID] = a
			order = append(order, taskID)
		}
		a.stat.Runs++
		if status == "ok" {
			a.stat.OK++
		} else {
			a.stat.Fail++
		}
		a.durs = append(a.durs, dur)
		// 行按时间升序遍历：最后一次赋值就是最新一条
		a.stat.TaskName = name
		a.stat.LastRunAt = runAt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]ScheduleTaskStat, 0, len(order))
	for _, id := range order {
		a := byTask[id]
		s := a.stat
		if s.Runs > 0 {
			s.SuccessRate = float64(s.OK) / float64(s.Runs) * 100
		}
		var sum int64
		for _, v := range a.durs {
			sum += v
		}
		s.AvgMs = sum / int64(len(a.durs))
		// 就地排序取样：这里已经不再需要时间顺序
		sort.Slice(a.durs, func(i, j int) bool { return a.durs[i] < a.durs[j] })
		s.P50Ms = a.durs[(len(a.durs)-1)/2]
		idx := (len(a.durs) * 95) / 100
		if idx >= len(a.durs) {
			idx = len(a.durs) - 1
		}
		s.P95Ms = a.durs[idx]
		s.MaxMs = a.durs[len(a.durs)-1]
		out = append(out, s)
	}
	// 执行次数多的在前：统计页第一屏该是「跑得最多的那几个」
	sort.Slice(out, func(i, j int) bool { return out[i].Runs > out[j].Runs })
	return out, nil
}

// ListScheduleRuns 返回指定任务的执行历史（按时间倒序，最多 limit 条）。
// limit 非法（≤0 或 >1000）时回退到 200。
func (d *Database) ListScheduleRuns(taskID string, limit int) ([]ScheduleRun, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(
		`SELECT id, task_id, task_name, run_at, status, result, duration_ms, created_ts
		 FROM schedule_runs WHERE task_id = ? ORDER BY created_ts DESC LIMIT ?`,
		taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanScheduleRuns(rows)
}

// ListAllScheduleRuns 返回全部任务的执行历史（按时间倒序，最多 limit 条）。
//
// 与 ListScheduleRuns 并存的原因：单任务视角回答不了「昨晚有没有任务失败」，
// 而这正是 MCP 侧最常被问的问题。让工具层逐任务各查一遍再合并，任务一多就是
// N 次查询 + 一次重排序，不如让 SQL 一次给出。
func (d *Database) ListAllScheduleRuns(limit int) ([]ScheduleRun, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(
		`SELECT id, task_id, task_name, run_at, status, result, duration_ms, created_ts
		 FROM schedule_runs ORDER BY created_ts DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanScheduleRuns(rows)
}

// scanScheduleRuns 共用的行扫描：两个列表方法的列与顺序必须一致，抽出来避免各改各的。
func scanScheduleRuns(rows *sql.Rows) ([]ScheduleRun, error) {
	var out []ScheduleRun
	for rows.Next() {
		var r ScheduleRun
		if err := rows.Scan(&r.ID, &r.TaskID, &r.TaskName, &r.RunAt, &r.Status,
			&r.Result, &r.DurationMs, &r.CreatedTs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteScheduleRunsForTask 级联删除某任务的全部执行历史（任务删除时调用）
func (d *Database) DeleteScheduleRunsForTask(taskID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec(`DELETE FROM schedule_runs WHERE task_id = ?`, taskID)
	return err
}
