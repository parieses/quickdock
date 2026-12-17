package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/module"
	"quickdock/internal/platform"

	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// scheduleHTTPClient 共享 HTTP 客户端（定时任务 HTTP 请求，连接复用）
var scheduleHTTPClient = &http.Client{Timeout: 30 * time.Second}

const schedTimeLayout = "2006-01-02 15:04:05"

// schedCommandTimeout 命令类任务的等待上限，与 HTTP 动作的 30s 对齐：
// 到点仍未退出按「仍在运行」收尾，不杀进程（见 platform.RunCommandCapture）。
const schedCommandTimeout = 30 * time.Second

// schedResultMaxRunes 执行结果串的最大长度（按 rune，中文不吃亏）。
// 结果会进三处消费面：任务卡与运行历史（单行省略显示）、机器人通知
// （企微 text 消息上限 2048 字节）。必须自己收紧——DB 层虽还有 500 字节
// 兜底，但等到那一步已是按字节硬切，没必要把摘要先撑到那儿。
const schedResultMaxRunes = 300

func nowStr() string {
	return time.Now().Format(schedTimeLayout)
}

func parseSchedTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	// 兼容 datetime-local 的 'T' 分隔与缺省秒
	s = strings.Replace(s, "T", " ", 1)
	for _, layout := range []string{schedTimeLayout, "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// parseTimeOfDay 解析 HH:MM 或 HH:MM:SS，返回 时/分/秒
func parseTimeOfDay(s string) (int, int, int, bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return 0, 0, 0, false
	}
	h, e1 := strconv.Atoi(parts[0])
	m, e2 := strconv.Atoi(parts[1])
	sec := 0
	if len(parts) >= 3 {
		sec, _ = strconv.Atoi(parts[2])
	}
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, 0, false
	}
	return h, m, sec, true
}

// schedLocalTime 构造本地时刻，并绕开夏令时「不存在的本地时间」。
//
// time.Date 遇到春季调表跳过的 02:00–02:59 时会把它规范化到 03:xx（02:30 变成
// 03:30），与用户设的时间悄悄错开一小时。发现时/分被改写就顺延到当天 03:00，
// 并落一条带「夏令时跳过」的日志，便于事后解释「今天为什么晚了半小时」。
func schedLocalTime(y int, mon time.Month, d, h, m, s int) time.Time {
	cand := time.Date(y, mon, d, h, m, s, 0, time.Local)
	if cand.Hour() == h && cand.Minute() == m {
		return cand
	}
	logger.W("[schedule] %s 的 %02d:%02d 处于夏令时空档，顺延到 03:00（夏令时跳过）",
		cand.Format("2006-01-02"), h, m)
	return time.Date(y, mon, d, 3, 0, 0, 0, time.Local)
}

// schedCatchupWindow 关机期间错过的调度点，最多回补这么久以内的。
//
// 本地应用夜间关机是常态：完全不补等于早上 9 点的日报永久消失；全补则会在
// 开机瞬间把一周的日报连跑 7 次（还可能是下单/重启类动作）。7 天是竞品里
// Claude Desktop 的同口径，且现有执行路径天然只补一次——跑完用「当前时刻」
// 重算 next_run，中间错过的点自动跳过，不需要额外记数。
const schedCatchupWindow = 7 * 24 * time.Hour

// computeNextRun 在原始调度计算外再套一层有效期。
//
// 单独包一层而不是往每个 case 里塞判断：once/interval/daily/weekly/monthly/cron
// 六个分支各有早退，逐个加会漏，而且「超出有效期」是横切规则，不该散在调度算法里。
func computeNextRun(t *db.ScheduledTask, fromStr string) string {
	from, ok := parseSchedTime(fromStr)
	if !ok {
		from = time.Now()
	}
	// 起点不早于生效时间：拨到 validFrom 前一秒，让原始逻辑「严格晚于 from」
	// 有机会取到生效当天那个点（生效首日时刻已过则顺延到下一周期）。
	if vf, ok := parseSchedTime(t.ValidFrom); ok && vf.After(from) {
		from = vf.Add(-time.Second)
		fromStr = from.Format(schedTimeLayout)
	}
	next := computeNextRunRaw(t, fromStr)
	if next == "" {
		return ""
	}
	if vu, ok := parseSchedTime(t.ValidUntil); ok {
		if at, ok := parseSchedTime(next); ok && at.After(vu) {
			return ""
		}
	}
	return next
}

// computeNextRunRaw 根据调度规则计算严格晚于 from 的下一次运行时间；无有效时间返回 ""
func computeNextRunRaw(t *db.ScheduledTask, fromStr string) string {
	from, ok := parseSchedTime(fromStr)
	if !ok {
		from = time.Now()
	}
	switch t.ScheduleKind {
	case "once":
		at, ok := parseSchedTime(t.RunAt)
		if !ok || !at.After(from) {
			return ""
		}
		return at.Format(schedTimeLayout)

	case "interval":
		if t.IntervalSec < 5 {
			return ""
		}
		return from.Add(time.Duration(t.IntervalSec) * time.Second).Format(schedTimeLayout)

	case "daily":
		h, m, s, ok := parseTimeOfDay(t.TimeOfDay)
		if !ok {
			return ""
		}
		cand := schedLocalTime(from.Year(), from.Month(), from.Day(), h, m, s)
		if !cand.After(from) {
			// 按「次日日期 + 原始时分」重新构造，而不是在已顺延的 03:00 上加一天：
			// 否则夏令时那天之后的下一次会永久偏成 03:00。
			nd := from.AddDate(0, 0, 1)
			cand = schedLocalTime(nd.Year(), nd.Month(), nd.Day(), h, m, s)
		}
		return cand.Format(schedTimeLayout)

	case "weekly":
		h, m, s, ok := parseTimeOfDay(t.TimeOfDay)
		if !ok {
			return ""
		}
		days := parseWeekdays(t.Weekdays)
		if len(days) == 0 {
			return ""
		}
		// 从今天起最多向后找 7 天
		for i := 0; i < 8; i++ {
			day := from.AddDate(0, 0, i)
			wd := int(day.Weekday()) // 0=Sun..6=Sat
			if !days[wd] {
				continue
			}
			cand := schedLocalTime(day.Year(), day.Month(), day.Day(), h, m, s)
			if cand.After(from) {
				return cand.Format(schedTimeLayout)
			}
		}
		return ""

	case "monthly":
		h, m, s, ok := parseTimeOfDay(t.TimeOfDay)
		if !ok {
			return ""
		}
		// 日号显式取自 DayOfMonth：旧实现每次都用 from.Day()，1/31 的任务在
		// 2/28 跑过一次后就永久漂到 28 号。0 = 老数据，沿用旧的创建日口径。
		// -1 = 该月最后一天；1..31 在小月钳到月末，保证「每月都跑」。
		dom := t.DayOfMonth
		if dom == 0 {
			dom = from.Day()
		}
		for i := 0; i < 13; i++ {
			y, mo := from.Year(), int(from.Month())+i
			y += (mo - 1) / 12
			mo = (mo-1)%12 + 1
			lastDay := daysInMonth(y, time.Month(mo))
			d := dom
			if d < 0 {
				d = lastDay
			} else if d > lastDay {
				d = lastDay
			}
			cand := schedLocalTime(y, time.Month(mo), d, h, m, s)
			if cand.After(from) {
				return cand.Format(schedTimeLayout)
			}
		}
		return ""

	case "cron":
		at, ok := cronNext(t.CronExpr, from)
		if !ok {
			return ""
		}
		return at.Format(schedTimeLayout)
	}
	return ""
}

// daysInMonth 返回给定年月的天数（处理闰年与月末越界）
func daysInMonth(year int, month time.Month) int {
	switch month {
	case time.January, time.March, time.May, time.July, time.August, time.October, time.December:
		return 31
	case time.April, time.June, time.September, time.November:
		return 30
	case time.February:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	}
	return 30
}

func parseWeekdays(csv string) map[int]bool {
	out := map[int]bool{}
	for _, p := range strings.Split(csv, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if n, err := strconv.Atoi(p); err == nil {
			switch {
			case n == 7:
				// 用户/前端常用 7 表示周日，与 0 等价。旧实现只收 0-6，
				// 「每周星期天」会被静默丢弃且排不出下一次。
				out[0] = true
			case n >= 0 && n <= 6:
				out[n] = true
			}
		}
	}
	return out
}

// ---- 标准 5 段 cron（分 时 日 月 周）------------------------------------
//
// 不引第三方 cron 库：runner 已经用 next_run 字符串 + time.Timer 做好了等待、
// 去重和错过补跑，这里只需要「给表达式 + 起点，算出下一次绝对时间」。引入
// 完整调度库反而要处理它自带的 Ticker/Job 生命周期，还多一份时区语义。
//
// 支持 *、单值、a-b、逗号列表、*/n、a-b/n、a/n，以及 JAN..DEC / SUN..SAT
// 三字母名与 @hourly/@daily/@weekly/@monthly/@yearly 宏。日与周都受限时按
// Vixie cron 的「或」语义（任一命中即触发）；只要有一个是 * 就按「与」。
const cronMaxYears = 5

type cronField struct {
	bits uint64 // 下标即取值，最大 dow=7 < 64
	star bool   // 原字段就是 "*" 或 "?"，用于日/周「或」语义的判定
}

type cronSpec struct {
	minute cronField
	hour   cronField
	dom    cronField
	month  cronField
	dow    cronField
}

var cronMonthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}
var cronDayNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}
var cronMacros = map[string]string{
	"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
	"@monthly": "0 0 1 * *", "@weekly": "0 0 * * 0",
	"@daily": "0 0 * * *", "@midnight": "0 0 * * *",
	"@hourly": "0 * * * *",
}

func (f cronField) has(v int) bool {
	return v >= 0 && v < 64 && f.bits&(uint64(1)<<uint(v)) != 0
}

// cronNum 解析单段里的一个数字，兼容三字母名。7 在「周」字段表示周日。
func cronNum(s string, names map[string]int, min, max int) (int, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if n, ok := names[s]; ok {
		return n, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < min || n > max {
		return 0, false
	}
	return n, true
}

func setCronValue(f *cronField, v, max int) {
	if v < 0 || v >= 64 {
		return
	}
	f.bits |= uint64(1) << uint(v)
	if max == 7 && v == 7 {
		f.bits |= 1 // 7 = 周日，与 0 等价
	}
}

func parseCronField(raw string, min, max int, names map[string]int) (cronField, error) {
	s := strings.TrimSpace(raw)
	var out cronField
	if s == "" {
		return out, fmt.Errorf("空字段")
	}
	out.star = s == "*" || s == "?"
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return cronField{}, fmt.Errorf("字段含空列表项: %q", s)
		}
		step := 1
		base := part
		hasStep := strings.Contains(part, "/")
		if hasStep {
			seg := strings.SplitN(part, "/", 2)
			base = seg[0]
			n, err := strconv.Atoi(strings.TrimSpace(seg[1]))
			if err != nil || n <= 0 {
				return cronField{}, fmt.Errorf("步长无效: %q", part)
			}
			step = n
		}
		lo, hi := min, max
		switch {
		case base == "*" || base == "?":
			// 全范围
		case strings.Contains(base, "-"):
			seg := strings.SplitN(base, "-", 2)
			l, ok1 := cronNum(seg[0], names, min, max)
			h, ok2 := cronNum(seg[1], names, min, max)
			if !ok1 || !ok2 || l > h {
				return cronField{}, fmt.Errorf("范围无效: %q", part)
			}
			lo, hi = l, h
		default:
			v, ok := cronNum(base, names, min, max)
			if !ok {
				return cronField{}, fmt.Errorf("取值无效: %q", part)
			}
			lo = v
			if !hasStep {
				hi = v // "5/10" 表示从 5 到上限每 10；"5" 只是单点
			}
		}
		for v := lo; v <= hi; v += step {
			setCronValue(&out, v, max)
		}
	}
	if out.bits == 0 {
		return cronField{}, fmt.Errorf("字段无有效取值: %q", s)
	}
	return out, nil
}

func parseCronExpr(expr string) (cronSpec, error) {
	var spec cronSpec
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return spec, fmt.Errorf("cron 表达式不能为空")
	}
	if len(expr) > 200 {
		return spec, fmt.Errorf("cron 表达式过长（上限 200 字符）")
	}
	if strings.HasPrefix(expr, "@") {
		macro, ok := cronMacros[strings.ToLower(expr)]
		if !ok {
			return spec, fmt.Errorf("未知的 cron 宏: %s", expr)
		}
		expr = macro
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return spec, fmt.Errorf("cron 需要 5 段（分 时 日 月 周），实际 %d 段", len(fields))
	}
	var err error
	if spec.minute, err = parseCronField(fields[0], 0, 59, nil); err != nil {
		return spec, fmt.Errorf("分钟: %w", err)
	}
	if spec.hour, err = parseCronField(fields[1], 0, 23, nil); err != nil {
		return spec, fmt.Errorf("小时: %w", err)
	}
	if spec.dom, err = parseCronField(fields[2], 1, 31, nil); err != nil {
		return spec, fmt.Errorf("日: %w", err)
	}
	if spec.month, err = parseCronField(fields[3], 1, 12, cronMonthNames); err != nil {
		return spec, fmt.Errorf("月: %w", err)
	}
	if spec.dow, err = parseCronField(fields[4], 0, 7, cronDayNames); err != nil {
		return spec, fmt.Errorf("周: %w", err)
	}
	return spec, nil
}

// dayMatches 复刻 Vixie cron 的日/周规则：两者都写了具体值时取「或」，
// 否则按「与」（* 天然全命中）。否则 "0 0 1 * 1" 会被误解成「1 号且周一」。
func (s cronSpec) dayMatches(t time.Time) bool {
	dom := s.dom.has(t.Day())
	dow := s.dow.has(int(t.Weekday()))
	if s.dom.star || s.dow.star {
		return dom && dow
	}
	return dom || dow
}

// cronNextFromSpec 按日历日推进（不是 time.Add(1min)）：夏令时切换那天不会把
// 同一小时跑两遍，也不会因为 Add 跳过不存在的本地时刻。上限 5 年，用于挡住
// "0 0 31 2 *" 这种永远匹配不上的表达式。
func cronNextFromSpec(s cronSpec, from time.Time) (time.Time, bool) {
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.Local)
	for d := 0; d <= cronMaxYears*366; d++ {
		day := start.AddDate(0, 0, d)
		if !s.month.has(int(day.Month())) || !s.dayMatches(day) {
			continue
		}
		for h := 0; h < 24; h++ {
			if !s.hour.has(h) {
				continue
			}
			for mi := 0; mi < 60; mi++ {
				if !s.minute.has(mi) {
					continue
				}
				cand := time.Date(day.Year(), day.Month(), day.Day(), h, mi, 0, 0, time.Local)
				if cand.After(from) {
					return cand, true
				}
			}
		}
	}
	return time.Time{}, false
}

func cronNext(expr string, from time.Time) (time.Time, bool) {
	s, err := parseCronExpr(expr)
	if err != nil {
		return time.Time{}, false
	}
	return cronNextFromSpec(s, from)
}

// validateCronExpr 保存前校验：语法合法且 5 年内至少能算出一次执行时间。
// 不校验就会让任务以「保存成功」的姿态静默停用（computeNextRun 返回 ""）。
func validateCronExpr(expr string) error {
	s, err := parseCronExpr(expr)
	if err != nil {
		return err
	}
	if _, ok := cronNextFromSpec(s, time.Now()); !ok {
		return fmt.Errorf("该 cron 表达式在 %d 年内没有匹配时间，请检查日期组合", cronMaxYears)
	}
	return nil
}

// StartScheduleRunner 启动定时任务调度器。
// 采用「精确定时器」而非固定 10s 轮询：每次执行后计算最近的 next_run，
// 用 time.Timer 精确 sleep 到该时刻（秒级精度，不再有最多 10s 的延迟触发），
// 任务被增删改/启停时用 schedWake 立即唤醒重排。这正是调度库内部的核心机制，
// 但无需引入额外依赖，且与进程内状态天然一致。
func (a *AppService) StartScheduleRunner() {
	a.schedWake = make(chan struct{}, 1)
	a.StartModule(module.Schedule, func(quit <-chan struct{}) {
		// 历史补齐放在常驻循环内部、scheduleLoop 之前执行，而不是留在这里的调用方线程上。
		//
		// 时序没有变化：补齐依然早于第一次扫描到期任务，所以「重启后第一次定时执行
		// 被跳过」那类问题不会回来；变化的是它不再占用 ServiceStartup 的同步路径。
		// Wails v3 要等所有 ServiceStartup 返回才 Run 窗口（见 lifecycle.go 的打点注释），
		// 而这个函数内部是「每个 AI 任务 4 次库操作 + 合并历史会话」的遍历，
		// 任务与历史会话一多就是纯粹的启动延迟。
		//
		// 补齐本身幂等，所以「关掉模块再启用」重新跑一遍没有额外代价；
		// 反而是必要的——停用期间新建的 AI 任务也要有空间。
		a.ensureAllAISpaces()
		a.scheduleLoop(quit)
	})
}

// ensureAllAISpaces 启动时幂等补齐 AI 任务的专属空间，并把历史会话收敛成一条。
//
// 不做这一步，升级后的旧任务重启后仍看不到自己的闹钟空间，得等下一次执行或手动
// 编辑任务才出现——用户会以为「改了没生效」。
//
// 空间幂等由 db 层按 task_id 保证；旧共享空间只在其会话全属于同一任务时被原地认领。
// 收拢会话是「一个任务一条会话」的必要一步：旧口径每个运行点开一条，
// 一个跑了几天的任务会在侧栏里攒出一串同名兄弟。合并本身幂等（0/1 条时不动库），
// 所以每次启动都调一次没有额外代价。
func (a *AppService) ensureAllAISpaces() {
	if a.EnsureScheduleSpaceFn == nil || a.DB == nil {
		return
	}
	tasks, err := a.DB.ListScheduledTasks()
	if err != nil {
		logger.W("QuickDock: 启动补齐定时任务空间失败: %v", err)
		return
	}
	for i := range tasks {
		t := tasks[i]
		if t.Action != "ai" {
			continue
		}
		a.EnsureScheduleSpaceFn(t.ID, t.Name, t.CreatedAt)
		if _, merr := a.DB.MergeScheduledConversations(t.ID); merr != nil {
			logger.W("QuickDock: 合并定时任务历史会话失败 task=%s: %v", t.ID, merr)
		}
		// 并掉的会话 id 会留在历史结果串里（早期版本每条运行一条会话），
		// 统一改成主会话的 id，运行历史里的「查看会话」才不会跳到已删的会话上。
		if c, cerr := a.DB.FindScheduledConversation(t.ID); cerr == nil && c != nil {
			if _, nerr := a.DB.NormalizeScheduledRunConvRefs(t.ID, c.ID); nerr != nil {
				logger.W("QuickDock: 修正运行历史的会话引用失败 task=%s: %v", t.ID, nerr)
			}
		}
	}
}

// wakeScheduler 非阻塞唤醒调度循环，使其立即重新计算并扫描到期任务
func (a *AppService) wakeScheduler() {
	if a.schedWake == nil {
		return
	}
	select {
	case a.schedWake <- struct{}{}:
	default:
	}
}

// RescheduleAfterRestore 定时任务从回收站恢复后重排下次运行时间。
//
// 墓碑存的是「删除那一刻」的整行快照，next_run 通常是早已过去的时间点。
// 原样写回会被下一轮 checkScheduledTasks 判成到期而在恢复瞬间补跑一次——
// 用户只是把任务找回来，不代表要它现在执行（更别说可能是一次性之外的向下单/重启类动作）。
// 因此这里统一按当前时刻重算下一次；已过期的才会被重排，未到期的不动。
func (a *AppService) RescheduleAfterRestore(id string) {
	id = strings.TrimSpace(id)
	if a.DB == nil || id == "" {
		return
	}
	t, err := a.DB.GetScheduledTask(id)
	if err != nil || t == nil {
		return
	}
	// AI 任务的空间在删除时也一并进了回收站（或用户单独删过），恢复任务后立刻补回来：
	// 不补的话要等下一次到点执行才出现，用户会以为「恢复了但侧栏什么都没有」。
	if t.Action == "ai" && a.EnsureScheduleSpaceFn != nil {
		a.EnsureScheduleSpaceFn(t.ID, t.Name, t.CreatedAt)
	}
	now := nowStr()
	if t.NextRun != "" && t.NextRun > now {
		a.wakeScheduler() // 还没到点，快照仍然有效，只需让调度器知道它回来了
		return
	}
	next := computeNextRun(t, now)
	if err := a.DB.SetTaskEnabled(t.ID, t.Enabled, next); err != nil {
		logger.W("QuickDock: 恢复定时任务后重排失败 (id=%s): %v", id, err)
	}
	a.wakeScheduler()
}

func (a *AppService) scheduleLoop(quit <-chan struct{}) {
	defer logger.RecoverPanic("schedule runner")
	// 首轮延迟 3 秒，但等待要可被停止信号打断（关掉模块应立即退出）。
	select {
	case <-quit:
		return
	case <-time.After(3 * time.Second):
	}
	for {
		a.checkScheduledTasks()
		dur := a.nextScheduleWait()
		timer := time.NewTimer(dur)
		select {
		case <-quit:
			timer.Stop()
			return
		case <-timer.C:
		case <-a.schedWake:
			timer.Stop()
		}
	}
}

// nextScheduleWait 计算距离「最近的已排期任务」还需等待的时长；
// 无任务或全为空时返回保守兜底间隔（1 分钟），靠 schedWake 在变更时即时唤醒。
func (a *AppService) nextScheduleWait() time.Duration {
	if a.DB == nil {
		return time.Minute
	}
	tasks, err := a.DB.ListEnabledWithNextRun()
	if err != nil || len(tasks) == 0 {
		return time.Minute
	}
	minDur := 24 * time.Hour
	for i := range tasks {
		t, ok := parseSchedTime(tasks[i].NextRun)
		if !ok {
			continue
		}
		d := time.Until(t)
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

// checkScheduledTasks 执行所有到期任务并重新排期
func (a *AppService) checkScheduledTasks() {
	if a.DB == nil {
		return
	}
	now := nowStr()
	tasks, err := a.DB.ListDueTasks(now)
	if err != nil {
		logger.W("QuickDock: 定时任务查询失败: %v", err)
		return
	}
	for i := range tasks {
		t := &tasks[i]

		// 先过闸门：关机期间堆下来的过期任务、还没到生效时间的任务、
		// 以及已经过了有效期的任务，都不该真的执行一次。
		if skip, stop, note := scheduleGate(t, now); skip {
			a.handleSkippedTask(t, now, note, stop)
			continue
		}

		// inflight 标记：慢任务（http 阻塞 30s / command·open 挂起）在 SetTaskRunResult 重排前，
		// 可能被下一轮调度循环再次选为「到期」并启动第二个重叠协程。LoadOrStore 原子保证同一时刻
		// 仅一个执行协程通过，避免重复执行与重复通知（参照 monitor_checker 的 monitorInflight）。
		if _, loaded := a.schedInflight.LoadOrStore(t.ID, struct{}{}); loaded {
			continue
		}
		// 纳入 taskWG：这些协程写回执行结果时会访问 DB，退出流程必须等它们
		// 收尾才能真正 Close（见 waitForSchedulers）。Add 必须在启动前调用，
		// 否则协程可能先 Done 于 Add。
		a.taskWG.Add(1)
		go func(t *db.ScheduledTask) {
			defer a.taskWG.Done()
			defer a.schedInflight.Delete(t.ID)
			defer func() {
				if r := recover(); r != nil {
					logger.E("QuickDock: schedule runner panic: %v", r)
				}
			}()
			startedAt := time.Now()
			status, result := a.executeTask(t)
			// 失败重试（仅定时触发生效）：手动「立即运行」走 RunScheduledTaskNow
			// 的同步路径，用户就在屏幕前，失败了再点一次即可，不该让 RPC 挂着等重试。
			//
			// 重试期间 schedInflight 一直持有，所以不会与下一个调度点重叠——
			// 这正是重试最危险的地方：一个慢任务失败后重试，同时又到了下一轮，
			// 两次执行撞在一起（HTTP 双发、命令双跑）。代价是短间隔任务的节拍
			// 会被跳过几次，这比重复副作用安全。
			attempts := 1
			for status != "ok" && attempts <= t.RetryCount {
				if !a.waitBeforeRetry(t, attempts) {
					break
				}
				attempts++
				status, result = a.executeTask(t)
				if status == "ok" {
					logger.I("[schedule] 任务「%s」第 %d 次重试成功", t.Name, attempts)
				} else {
					logger.W("[schedule] 任务「%s」第 %d 次重试仍失败: %s",
						t.Name, attempts, logger.Trunc(result, 200))
				}
			}
			// 结果里带上尝试次数：否则「同一时刻只留一条记录」会让用户以为
			// 重试根本没发生，或者反过来以为只跑了一遍就成功了。
			if attempts > 1 {
				note := fmt.Sprintf("共尝试 %d 次", attempts)
				if r := strings.TrimSpace(result); r != "" {
					result = r + "（" + note + "）"
				} else {
					result = note
				}
			}
			durationMs := time.Since(startedAt).Milliseconds()
			// 执行结果原先只写进 DB 的 run result 字段，日志里毫无痕迹——
			// 用户问「定时任务怎么没执行」时无法判断是没触发还是触发了但失败。
			if status == "ok" {
				logger.I("[schedule] 任务「%s」执行成功 耗时=%v", t.Name, time.Since(startedAt).Round(time.Millisecond))
			} else {
				logger.W("[schedule] 任务「%s」执行失败 status=%s 耗时=%v: %s",
					t.Name, status, time.Since(startedAt).Round(time.Millisecond), logger.Trunc(result, 200))
			}

			// 计算下次运行时间与启用状态：用「任务完成时刻」而非循环开头的陈旧 now，
			// 否则慢任务（HTTP 阻塞 30s / command·open 挂起）执行耗时 ≥ 间隔时，写入的
			// next_run 早已过去，下一轮立即再次命中 → 以「尽可能快」的频率反复执行而非按间隔节拍。
			nextRun := computeNextRun(t, nowStr())
			enabled := t.Enabled
			if t.ScheduleKind == "once" || nextRun == "" {
				// 一次性任务或无法再排期 → 自动停用
				nextRun = ""
				enabled = false
			}
			if err := a.DB.SetTaskRunResult(t.ID, now, status, result, nextRun, enabled); err != nil {
				logger.W("QuickDock: 定时任务结果写入失败 (id=%s): %v", t.ID, err)
			}
			// 追加一条执行历史（含耗时），供「运行历史」回看逐次执行情况
			if err := a.DB.InsertScheduleRun(t.ID, t.Name, status, result, durationMs); err != nil {
				logger.W("QuickDock: 定时任务运行历史写入失败 (id=%s): %v", t.ID, err)
			}
			a.emitScheduleRunUpdated(t, status, result, now)

			// 执行结果按 t.Notify 推送给系统通知 + 已配置机器人（结果/耗时统一拼进消息体）
			a.notifyScheduleRun(t, status, result, durationMs)
		}(t)
	}
}

// scheduleGate 判断一条「已到期」的任务该不该真的执行。
// 返回 (跳过本次, 永久停用, 原因)。
//
// 注意 next_run 是关机前写入的最后一个调度点：应用正常运行时它最多过期一分钟，
// 所以「过期」几乎只可能来自关机/休眠。这也正是回补窗口能安全放在这里的原因。
func scheduleGate(t *db.ScheduledTask, now string) (bool, bool, string) {
	nowT, ok := parseSchedTime(now)
	if !ok {
		return false, false, ""
	}
	if vu, ok := parseSchedTime(t.ValidUntil); ok && nowT.After(vu) {
		return true, true, "已过有效期，任务自动停用"
	}
	if vf, ok := parseSchedTime(t.ValidFrom); ok && nowT.Before(vf) {
		return true, false, "尚未到生效时间，本次跳过"
	}
	if due, ok := parseSchedTime(t.NextRun); ok && nowT.Sub(due) > schedCatchupWindow {
		return true, false, "错过时间超过 7 天，未补跑"
	}
	return false, false, ""
}

// handleSkippedTask 把「为什么没跑」写进运行历史，并把任务重排到未来。
//
// 不写 last_run/last_status/last_result：跳过不是一次执行，覆盖掉上一次真实结果
// 会让任务卡上显示的信息凭空倒退。SetTaskRunResult 一并改 next_run 与 enabled，
// 所以这里传的是任务快照里的原值。
func (a *AppService) handleSkippedTask(t *db.ScheduledTask, now, note string, stop bool) {
	next := ""
	// stop=true 是「已过有效期，永久停用」：SetTaskRunResult 按传入值写 enabled，
	// 这里不置 false 的话任务卡会一直显示「已启用」，却再也没有下一次调度。
	enabled := !stop
	if !stop {
		next = computeNextRun(t, now)
		// 只有真的排不出下一次才停用。原来额外判了 kind=="once"：
		// 「尚未到生效时间」的一次性任务已经算出了未来的 next，却被它一并禁掉，
		// 任务从此再也不会跑（生效时间到了也没人再叫醒它）。
		if next == "" {
			enabled = false
		}
	}
	if err := a.DB.SetTaskRunResult(t.ID, t.LastRun, t.LastStatus, t.LastResult, next, enabled); err != nil {
		logger.W("QuickDock: 跳过定时任务后重排失败 (id=%s): %v", t.ID, err)
	}
	// status 用 skipped 而不是 fail：历史里它能和「跑了但失败」区分开，
	// 否则用户会以为任务出错，其实是电脑关机。
	if err := a.DB.InsertScheduleRun(t.ID, t.Name, "skipped", note, 0); err != nil {
		logger.W("QuickDock: 跳过记录写入失败 (id=%s): %v", t.ID, err)
	}
	a.emitScheduleRunUpdated(t, "skipped", note, now)
	logger.I("[schedule] 任务「%s」跳过：%s", t.Name, note)
}

// ScheduleRunUpdatedEvent 一次运行收尾后通知前端刷新。
//
// 为什么必须有：后端跑完只写库，界面上三处（任务卡的运行结果、运行历史弹窗、
// AI 页的空间/会话列表）都停在各自上次拉取的快照。尤其 AI 是异步后台跑的，
// 用户点完「立即运行」再打开历史，看到的仍是执行前的那一份——数据明明在库里，
// 却像「没跑过」/「只跑了一次」。事件只负责提醒刷新，数据仍以 DB 为准。
const ScheduleRunUpdatedEvent = "schedule:run-updated"

// emitScheduleRunUpdated 广播一次运行的结果。
// Wails 事件没人监听就丢，所以每个界面都要自己有兜底（打开时重新拉一次），
// 这里不保证送达，只负责「界面正开着时立刻可见」。
func (a *AppService) emitScheduleRunUpdated(t *db.ScheduledTask, status, result, runAt string) {
	if a.app == nil {
		return
	}
	a.app.Event.Emit(ScheduleRunUpdatedEvent, map[string]any{
		"taskId":   t.ID,
		"taskName": t.Name,
		"status":   status,
		"result":   result,
		"convId":   schedConvIDFromResult(result),
		"runAt":    runAt,
	})
}

// schedConvIDFromResult 从 executeAITask 的结果串里取出会话 id，供前端直接跳转。
// 用固定前缀解析而不是再加一列：schedule_runs 的快照/回收站/CSV 都已经按字符串
// 处理 result，加列要动的地方多得多。
func schedConvIDFromResult(result string) string {
	const marker = "会话 "
	i := strings.Index(result, marker)
	if i < 0 {
		return ""
	}
	s := result[i+len(marker):]
	if j := strings.Index(s, " · "); j >= 0 {
		s = s[:j]
	}
	return strings.TrimSpace(s)
}

// hasNotifyChannel 判断某个通知渠道是否被勾选。
// 空值按「两个都要」处理 —— 与 db 层 normalizeNotifyChannels 同一口径，
// 老库刚补列、或调用方漏传时都不会静默吞掉通知。
func hasNotifyChannel(csv, want string) bool {
	if strings.TrimSpace(csv) == "" {
		return true
	}
	for _, p := range strings.Split(csv, ",") {
		if strings.TrimSpace(p) == want {
			return true
		}
	}
	return false
}

// schedRetryDelay 两次尝试之间的间隔。
//
// 15 秒足够越过「DNS 抖动 / 上游 502 / 文件被临时占用」这类瞬时问题，
// 又短到不会让一次重试拖过整段合理等待。注意这期间 schedInflight 是持有的：
// 间隔短到 5 秒的任务在重试期间会跳掉几个节拍，这是有意的（宁可少跑一次，
// 也不让两次执行叠在一起）。
const schedRetryDelay = 15 * time.Second

// waitBeforeRetry 在两次尝试之间等待，返回 false 表示应放弃重试。
//
// 放弃条件是「应用正在退出」：退出流程要等 taskWG 收尾，这里还睡 15 秒
// 会让关窗口看起来卡住；而且那时 DB 已开始关闭，重试的写回只会全部失败。
func (a *AppService) waitBeforeRetry(t *db.ScheduledTask, attempt int) bool {
	logger.I("[schedule] 任务「%s」第 %d 次失败，%v 后重试", t.Name, attempt, schedRetryDelay)
	timer := time.NewTimer(schedRetryDelay)
	defer timer.Stop()
	select {
	case <-a.schedulerQuit:
		return false
	case <-timer.C:
		return true
	}
}

// notifyScheduleRun 定时任务执行后，按 t.Notify 总开关与 t.NotifyChannels 渠道推送结果。
//
// 把原来散在自动/手动两条执行路径里的重复通知逻辑收口到一处：二者都曾各自拼 title、
// 各自调 Notifier / sendWebhookNotify，一旦一处改了另一处忘了，就出现「手动跑有通知、
// 到点跑没通知」之类的漂移。结果（含失败原因）与耗时统一在这里拼进消息体，
// 确保机器人收到的消息一定带「执行结果」。
func (a *AppService) notifyScheduleRun(t *db.ScheduledTask, status, result string, durationMs int64) {
	if !t.Notify {
		return
	}
	// 通知策略只管「主动打扰」的两个外发渠道；通知中心是被动留档，
	// 定时任务恰恰是「没人盯着的时候发生的事」，成功也该能事后查到。
	// 老库补列默认 always，升级后不会突然收不到通知。
	policy := normalizeNotifyPolicy(t.NotifyPolicy)
	// canceled 是用户手动点的，不是需要「主动打扰」的异常：不推外部渠道，
	// 但通知中心照常留档（事后仍能查到这次取消）。
	pushExternal := status != "canceled" && (policy == "always" || (policy == "failed" && status != "ok"))
	icon := "✅"
	if status == "canceled" {
		icon = "⏹"
	} else if status != "ok" {
		icon = "⚠️"
	}
	title := icon + " 定时任务：" + t.Name

	// 结果 + 耗时明确拼进 body：机器人消息一定带「执行结果」，而不是只看到任务名。
	res := strings.TrimSpace(result)
	resultText := res
	if resultText == "" {
		resultText = status // 结果为空兜底，至少给个 ok/fail
	}
	durationText := "—"
	if durationMs > 0 {
		durationText = (time.Duration(durationMs) * time.Millisecond).String()
	}
	var b strings.Builder
	b.WriteString("结果：")
	b.WriteString(resultText)
	b.WriteString("\n耗时：")
	b.WriteString(durationText)

	// 分渠道：系统通知与机器人各自可关。此前是一个 notify 布尔同时决定两者，
	// 于是「只想在桌面看到、不想往手机机器人推」这种最普通的诉求无处表达。
	if pushExternal && hasNotifyChannel(t.NotifyChannels, "system") && a.Notifier != nil {
		_ = a.Notifier.SendNotification(notifications.NotificationOptions{
			ID:    "schedtask-" + t.ID + "-" + time.Now().Format("150405"),
			Title: title,
			Body:  b.String(),
		})
	}
	if pushExternal && hasNotifyChannel(t.NotifyChannels, "webhook") {
		a.sendWebhookNotify(title, b.String())
	}
	// 进通知中心：定时任务是「没人盯着的时候发生的事」，正是最需要事后留档的一类。
	level := "success"
	if status != "ok" {
		level = "warn"
	}
	PushNotificationI18n(a, "schedule", level, title, b.String(), "schedule", t.ID, NotifyI18n{
		Title: []NotifyPart{NotifyKey("ncScheduleTitle", map[string]interface{}{"icon": icon, "name": t.Name})},
		Body: []NotifyPart{NotifyKey("ncScheduleBody", map[string]interface{}{
			"result": resultText, "duration": durationText,
		})},
	})
}

// executeTask 执行单个任务，返回 (status, result)
// status: "ok" | "fail"
func (a *AppService) executeTask(t *db.ScheduledTask) (string, string) {
	return a.executeTaskContext(context.Background(), t)
}

// executeTaskContext 是 executeTask 的可取消版本。定时触发走 context.Background()
// （无人值守不能被取消）；手动「立即执行」传可取消 ctx，让 UI 的取消按钮能真正
// 终止命令/HTTP 动作。AI 动作自己有独立通道，取消仅对命令/HTTP 生效。
func (a *AppService) executeTaskContext(ctx context.Context, t *db.ScheduledTask) (string, string) {
	switch t.Action {
	case "app", "dir", "url":
		if err := platform.ShellOpen(t.Target, t.WorkingDir); err != nil {
			return "fail", "打开失败：" + err.Error()
		}
		return "ok", "已打开：" + t.Target

	case "command":
		out := platform.RunCommandCaptureContext(ctx, t.Target, t.WorkingDir, schedCommandTimeout)
		if out.Canceled {
			return "canceled", "已取消：命令执行被手动终止"
		}
		return a.commandOutcome(t, out)

	case "script":
		// 同步等待脚本结束：定时任务的契约是「一次执行产出一个 status + 摘要」，
		// 异步返回会让重试逻辑、失败通知、执行历史全部失去依据。
		if a.RunScheduledScriptFn == nil {
			return "fail", "脚本服务未就绪（这是构建问题，不是配置问题）"
		}
		status, summary, err := a.RunScheduledScriptFn(ctx, t.Target, "cron")
		if err != nil {
			if status == "" {
				status = "fail"
			}
			return status, summary
		}
		return status, summary

	case "http":
		return a.executeHTTPContext(ctx, t)

	case "todo":
		return a.executeRecurringTodo(t)

	case "ai":
		return a.executeAITask(t)
	}
	return "fail", "未知的动作类型：" + t.Action
}

// executeCommandTask 执行命令类任务：等进程结束，捕获 stdout/stderr 与退出码，
// 把「输出摘要 + 退出码」作为执行结果——与 HTTP 动作的「状态码 + 正文预览」
// 同一契约。于是 ls / dir / git status 的输出会进任务卡、运行历史和机器人
// 通知，而不是只看到一句「命令已执行」。
//
// 与旧「即发即忘」的差异：命令要等到结束（最长 schedCommandTimeout）才产出
// 结果。启动 GUI/常驻程序的场景请用「打开软件」动作，那里本就是即发即忘。
func (a *AppService) executeCommandTask(t *db.ScheduledTask) (string, string) {
	out := platform.RunCommandCapture(t.Target, t.WorkingDir, schedCommandTimeout)
	return a.commandOutcome(t, out)
}

// commandOutcome 把命令执行结果压成 (status, 单行摘要)，供可取消与不可取消
// 两条执行路径共用——结果口径必须一致，否则同一条命令手动跑和定时跑会在
// 运行历史里显示成两种文案。
func (a *AppService) commandOutcome(t *db.ScheduledTask, out platform.CommandOutcome) (string, string) {
	if out.Err != nil {
		return "fail", "命令执行失败：" + out.Err.Error()
	}
	if out.Canceled {
		return "canceled", "已取消：命令执行被手动终止"
	}
	// 输出摘要：优先 stdout（ls/dir 的正常输出走 stdout），为空退回 stderr
	// （失败原因通常在 stderr）。压成单行——撑坏三种消费面没有任何好处。
	text := flattenResult(out.Stdout)
	if text == "" {
		text = flattenResult(out.Stderr)
	}
	switch {
	case out.TimedOut:
		if text != "" {
			return "ok", fmt.Sprintf("命令已执行，%d 秒内未退出（仍在运行）· %s", int(schedCommandTimeout.Seconds()), text)
		}
		return "ok", fmt.Sprintf("命令已执行，%d 秒内未退出（仍在运行）：%s", int(schedCommandTimeout.Seconds()), t.Target)
	case out.ExitCode != 0:
		if text != "" {
			return "fail", fmt.Sprintf("命令执行失败（退出码 %d）· %s", out.ExitCode, text)
		}
		return "fail", fmt.Sprintf("命令执行失败（退出码 %d）：%s", out.ExitCode, t.Target)
	default:
		if text != "" {
			return "ok", fmt.Sprintf("命令已执行（退出码 %d）· %s", out.ExitCode, text)
		}
		return "ok", "命令已执行：" + t.Target
	}
}

// flattenResult 把可能多行/超长的输出压成单行摘要：空白折叠为单个空格，
// 按 rune 截断（不切坏中文）。空结果（纯空白）返回 ""，调用方据此回退到
// 「命令已执行：<目标>」这类不带输出的文案。
func flattenResult(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > schedResultMaxRunes {
		return string(r[:schedResultMaxRunes]) + "…（已截断）"
	}
	return s
}

// executeRecurringTodo 由重复待办触发时「推进原待办」，不再生成新实例。
//
// 旧实现每次 CreateTodo 一条新实例：模板自身既不隐藏、due 也不推进，于是模板
// 永远停在旧日期（天天显示逾期），列表每天再 +1 条，勾完次日又冒出一条同名新条目。
// 现在列表里始终只有一条：到点把 due_date 推到今天、状态拉回未完成；用户勾选完成
// 后，次日调度会把它重新置为未完成。原待办的 recurrence 配置原样保留。
func (a *AppService) executeRecurringTodo(t *db.ScheduledTask) (string, string) {
	var p struct {
		TodoID string `json:"todoId"`
	}
	if err := json.Unmarshal([]byte(t.Target), &p); err != nil {
		return "fail", "解析待办负载失败：" + err.Error()
	}
	if strings.TrimSpace(p.TodoID) == "" {
		return "fail", "待办负载缺少 todoId"
	}
	orig, err := a.DB.GetTodo(p.TodoID)
	if err != nil || orig == nil {
		// 待办已被删除（且调度记录没被一并清掉）时不再反复重试，记一条跳过即可。
		return "skipped", "原待办已不存在，本次跳过"
	}
	today := time.Now().Format("2006-01-02")
	if orig.DueDate == today {
		// 同日重复触发（例如关机后补跑、手动立即运行）不该开新一轮，两种状态都要拦：
		// - 已是今天的未完成状态：再推进一次只会刷新 reminder_sent，没有意义；
		// - 今天刚勾完完成：推进会把完成状态抹掉（用户上午勾完、中午点一次「立即运行」，
		//   待办又变回未完成）。本轮实例已收尾，等下次调度跨到新的一天再重置。
		// completed_at 是 RFC3339（含时区），取本地日期段比对；为空或脏数据解析失败时
		// 按「今天完成的」处理——宁可少推进一次，也不要把勾完的待办同日复活。
		completedToday := true
		if ct, err := time.Parse(time.RFC3339, orig.CompletedAt); err == nil {
			completedToday = ct.Format("2006-01-02") == today
		}
		if orig.Status != "done" {
			return "skipped", "待办已是今天的未完成状态，无需重复推进"
		}
		if completedToday {
			return "skipped", "待办今天已完成，本轮不再推进"
		}
	}
	reminder := orig.ReminderTime
	sent := orig.ReminderSent
	if reminder != "" {
		// reminder_time 是绝对时刻，跨天就失效。本次推到触发时刻并标记已发送：
		// 这一轮提醒由定时任务自身的通知发出，避免提醒器 10 秒后再弹一次。
		reminder = time.Now().Format(schedTimeLayout)
		sent = true
	}
	if err := a.DB.AdvanceRecurringTodo(orig.ID, today, reminder, sent); err != nil {
		return "fail", "推进重复待办失败：" + err.Error()
	}
	return "ok", "已重置为今天的待办：" + orig.Title
}

// syncTodoSchedule 根据待办的 recurrence 配置同步对应的调度记录。
// 调度记录 ID 固定为 "recur-<todoId>"，便于幂等 upsert 与删除。
func (a *AppService) syncTodoSchedule(m *db.Todo) {
	if a.DB == nil {
		return
	}
	schedID := "recur-" + m.ID
	var rc struct {
		Kind       string `json:"kind"`
		TimeOfDay  string `json:"timeOfDay"`
		Weekdays   string `json:"weekdays"`
		DayOfMonth int    `json:"dayOfMonth"` // monthly 的原始日号（新数据才有）
	}
	if m.Recurrence != "" {
		_ = json.Unmarshal([]byte(m.Recurrence), &rc)
	}
	if rc.Kind == "" || rc.Kind == "none" {
		_ = a.DB.DeleteScheduledTask(schedID)
		return
	}
	if rc.TimeOfDay == "" {
		rc.TimeOfDay = "09:00"
	}
	payload, _ := json.Marshal(map[string]string{
		"todoId":   m.ID,
		"title":    m.Title,
		"priority": m.Priority,
		"dueDate":  m.DueDate,
		"note":     m.Note,
	})
	nextRun := computeNextRun(&db.ScheduledTask{
		ScheduleKind: rc.Kind,
		TimeOfDay:    rc.TimeOfDay,
		Weekdays:     rc.Weekdays,
		DayOfMonth:   rc.DayOfMonth,
		RunAt:        nowStr(),
	}, nowStr())
	enabled := true
	if rc.Kind == "weekly" && len(parseWeekdays(rc.Weekdays)) == 0 {
		// 每周但没有任何有效星期：旧实现会写一条 Enabled=true 且 NextRun="" 的任务，
		// 界面上是「已启用」、实际永远不会跑。这里明确停用（前端保存前也会拦住）。
		enabled = false
		nextRun = ""
		logger.W("QuickDock: 重复待办「%s」缺少有效星期，调度未启用", m.Title)
	}

	st := &db.ScheduledTask{
		ID:           schedID,
		Name:         m.Title,
		Action:       "todo",
		Target:       string(payload),
		ScheduleKind: rc.Kind,
		TimeOfDay:    rc.TimeOfDay,
		Weekdays:     rc.Weekdays,
		DayOfMonth:   rc.DayOfMonth,
		// 待办到点是「没人盯着也要提醒」的场景：默认发一条系统通知（正文带执行结果），
		// 不再依赖用户在排期页给这条内部任务单独开通知。
		Notify:         true,
		NotifyChannels: "system",
		Enabled:        enabled,
		NextRun:        nextRun,
	}
	if existing, err := a.DB.GetScheduledTask(schedID); err == nil {
		st.Sort = existing.Sort
		st.CreatedAt = existing.CreatedAt
		_ = a.DB.UpdateScheduledTask(st)
	} else {
		_, _ = a.DB.CreateScheduledTask(st)
	}
}

// SyncTodoSchedule 导出转发：供 services/todo 门面在新建/更新待办后同步重复调度记录。
func (a *AppService) SyncTodoSchedule(m *db.Todo) {
	a.syncTodoSchedule(m)
}

// executeHTTP 发起 HTTP 请求（curl 能力），返回状态码与简要正文
func (a *AppService) executeHTTP(t *db.ScheduledTask) (string, string) {
	return a.executeHTTPContext(context.Background(), t)
}

// executeHTTPContext 是 executeHTTP 的可取消版本：ctx 取消时 client.Do 立即
// 返回 context.Canceled，收尾文案与命令取消对齐（status=canceled）。
func (a *AppService) executeHTTPContext(ctx context.Context, t *db.ScheduledTask) (string, string) {
	method := strings.ToUpper(strings.TrimSpace(t.HTTPMethod))
	if method == "" {
		method = "GET"
	}
	var bodyReader io.Reader
	if t.HTTPBody != "" {
		bodyReader = strings.NewReader(t.HTTPBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.Target, bodyReader)
	if err != nil {
		return "fail", "请求构建失败：" + err.Error()
	}
	// 解析 headers：每行 "Key: Value"
	for _, line := range strings.Split(t.HTTPHeaders, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if key != "" {
			req.Header.Set(key, val)
		}
	}

	client := scheduleHTTPClient
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return "canceled", "已取消：HTTP 请求被手动终止"
		}
		return "fail", "请求失败：" + err.Error()
	}
	defer resp.Body.Close()
	// 只读取前 200 字节用于结果预览
	preview, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	previewStr := strings.TrimSpace(string(preview))
	summary := fmt.Sprintf("HTTP %d", resp.StatusCode)
	if previewStr != "" {
		summary += " · " + previewStr
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return "ok", summary
	}
	return "fail", summary
}
