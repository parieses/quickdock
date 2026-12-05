// Package dashboard 总览页的聚合门面。
//
// 为什么需要它：总览首屏原本由前端并发打 11 次 IPC（待办 / 脚本 / 监控 / 环境 /
// 端口 / 收藏 / Git / AI / 活动……），每次调用都要单独解包、单独兜错，且任何一处
// 漏 catch 都会把整页拖进永久 loading。这里把它收敛成一次调用：后端 fan-out 九路，
// 800ms 内回多少给多少，每路自带错误位——前端只解一次 unwrap，各卡依旧独立降级。
//
// 九路是「数据域」而不是「卡片数」：今天/接下来/最近活动复用同一批数据，邮件与
// 置物架保留各自的事件驱动加载（它们有长连接与本地拖拽状态，不适合塞进快照）。
package dashboard

import (
	"sync"
	"time"

	"quickdock/internal/db"
	"quickdock/services"
	aisvc "quickdock/services/ai"
	gitsvc "quickdock/services/git"
	monitorsvc "quickdock/services/monitor"
)

const (
	// snapshotTimeout 是首屏预算，不是数据刷新周期：宁可先给一张部分空白的卡，
	// 也不能让 Git status / 端口枚举这类慢调用把整个首屏卡死。
	snapshotTimeout = 800 * time.Millisecond
	// cacheTTL 内直接复用上次结果。EnvList 要读注册表与版本目录、端口枚举要跑
	// netstat + tasklist，两者都可能超过 800ms；没有缓存就会每隔一次首屏被误报失败。
	cacheTTL        = 15 * time.Second
	monitorDaySec   = 24 * 60 * 60
	monitorLogCap   = 8
	monitorLogLimit = 1000
	gitStatusCap    = 12
	aiUsageDays     = 7
)

// DashboardPart 单路结果：Data 与 Error 互斥（Error 非空时 Data 为 nil）。
// 不用 *ApiResult：九路都在一次返回里，再用 code 会让前端多解一层。
type DashboardPart struct {
	Data  interface{} `json:"data"`
	Error string      `json:"error,omitempty"`
	// Stale 表示用的是上次成功结果（本轮超时），不是失败；前端可照常显示。
	Stale bool `json:"stale,omitempty"`
}

// DashboardSnapshot 九路快照。字段顺序即总览卡片的数据依赖顺序。
type DashboardSnapshot struct {
	Todos    DashboardPart `json:"todos"`
	Scripts  DashboardPart `json:"scripts"`
	Monitors DashboardPart `json:"monitors"`
	Env      DashboardPart `json:"env"`
	Ports    DashboardPart `json:"ports"`
	Items    DashboardPart `json:"items"`
	Git      DashboardPart `json:"git"`
	AI       DashboardPart `json:"ai"`
	Activity DashboardPart `json:"activity"`
}

// DashboardService 只做编排：每个域的取数仍走各自门面，不复制查询逻辑。
type DashboardService struct {
	App     *services.AppService
	Todo    interface{ ListTodos() *services.ApiResult }
	Script  interface{ ListScripts() *services.ApiResult }
	Monitor *monitorsvc.MonitorService
	Env     interface {
		EnvList() *services.ApiResult
		EnvEverythingStatus() *services.ApiResult
	}
	DSH      interface{ DSHStatus() *services.ApiResult }
	Port     interface{ ListListeningPorts() *services.ApiResult }
	Git      *gitsvc.GitService
	AI       *aisvc.AIService
	Activity interface {
		ListScheduledTasks() *services.ApiResult
		GetAllScheduleRuns(int) *services.ApiResult
	}

	// 慢源的最近一次成功结果：超时了也别把已知数据说成「加载失败」。
	cacheMu  sync.RWMutex
	cache    map[int]cachedPart
	inflight map[int]bool
}

type cachedPart struct {
	part DashboardPart
	at   time.Time
}

// NewDashboardService 注入已创建的领域门面（复用 MCP 服务同样的「同一实例」约定）。
func NewDashboardService(
	app *services.AppService,
	todo interface{ ListTodos() *services.ApiResult },
	script interface{ ListScripts() *services.ApiResult },
	monitor *monitorsvc.MonitorService,
	env interface {
		EnvList() *services.ApiResult
		EnvEverythingStatus() *services.ApiResult
	},
	dsh interface{ DSHStatus() *services.ApiResult },
	port interface{ ListListeningPorts() *services.ApiResult },
	git *gitsvc.GitService,
	ai *aisvc.AIService,
	activity interface {
		ListScheduledTasks() *services.ApiResult
		GetAllScheduleRuns(int) *services.ApiResult
	},
) *DashboardService {
	return &DashboardService{
		App: app, Todo: todo, Script: script, Monitor: monitor,
		Env: env, DSH: dsh, Port: port, Git: git, AI: ai, Activity: activity,
		cache: make(map[int]cachedPart), inflight: make(map[int]bool),
	}
}

// cachedPart 读最近一次成功结果；cacheTTL 内算新鲜，返回时清掉 stale 标记。
func (s *DashboardService) cachedPart(i int) (DashboardPart, bool) {
	s.cacheMu.RLock()
	c, ok := s.cache[i]
	s.cacheMu.RUnlock()
	if !ok || c.part.Error != "" {
		return DashboardPart{}, false
	}
	if time.Since(c.at) <= cacheTTL {
		return c.part, true
	}
	return c.part, false // 过期仍可兜底，但标 stale
}

func (s *DashboardService) remember(i int, p DashboardPart) {
	if p.Error != "" {
		return // 失败不入缓存，别把一次偶发错误固化 15 秒
	}
	s.cacheMu.Lock()
	s.cache[i] = cachedPart{part: p, at: time.Now()}
	s.cacheMu.Unlock()
}

type snapshotResult struct {
	index int
	part  DashboardPart
}

// DashboardSnapshot 一次返回九路结果，整体最多等 snapshotTimeout。
// 超时后未完成的路标 "timeout"，前端按各路 Error 决定降级，不再有一处失败拖垮整页。
func (s *DashboardService) DashboardSnapshot() *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return services.FailMsg("database not initialized")
	}

	sources := []func() (interface{}, string){
		func() (interface{}, string) { return unwrapPart(s.Todo.ListTodos()) },
		func() (interface{}, string) { return unwrapPart(s.Script.ListScripts()) },
		s.monitorPart,
		s.envPart,
		func() (interface{}, string) { return unwrapPart(s.Port.ListListeningPorts()) },
		func() (interface{}, string) { return unwrapPart(s.App.GetMostUsedItems(6)) },
		s.gitPart,
		s.aiPart,
		s.activityPart,
	}

	parts := make([]DashboardPart, len(sources))
	done := make([]bool, len(sources))
	results := make(chan snapshotResult, len(sources))
	waiting := 0
	for i, fetch := range sources {
		// 热缓存直接命中，不再发一遍 netstat / 注册表扫描。
		if cached, ok := s.cachedPart(i); ok {
			parts[i], done[i] = cached, true
			continue
		}
		s.cacheMu.Lock()
		if s.inflight[i] {
			s.cacheMu.Unlock()
			continue // 上一轮还在补，别再起一个 netstat/tasklist 叠上去
		}
		s.inflight[i] = true
		s.cacheMu.Unlock()
		waiting++

		i, fetch := i, fetch
		go func() {
			defer func() {
				s.cacheMu.Lock()
				delete(s.inflight, i)
				s.cacheMu.Unlock()
			}()
			data, errMsg := fetch()
			part := DashboardPart{Data: data, Error: errMsg}
			s.remember(i, part)
			// 即使主协程已经超时返回，缓冲区也足够放下这一条，不阻塞后台补全。
			results <- snapshotResult{index: i, part: part}
		}()
	}

	timer := time.NewTimer(snapshotTimeout)
	defer timer.Stop()
	// 只等真正发出去的请求；九路全命中缓存时没有结果可收，不能在这里干等。
	for n := 0; n < waiting; n++ {
		select {
		case r := <-results:
			parts[r.index] = r.part
			done[r.index] = true
		case <-timer.C:
			for i := range parts {
				if done[i] {
					continue
				}
				// 有上次成功值就照常显示（标 stale）；首次还没有值就报 loading，
				// 让前端稍后重试——超时不是「加载失败」，不该把已知状态涂红。
				if cached, ok := s.cachedPart(i); ok {
					cached.Stale = true
					parts[i] = cached
				} else {
					parts[i] = DashboardPart{Error: "loading"}
				}
			}
			return services.Ok(DashboardSnapshot{
				Todos: parts[0], Scripts: parts[1], Monitors: parts[2], Env: parts[3],
				Ports: parts[4], Items: parts[5], Git: parts[6], AI: parts[7], Activity: parts[8],
			})
		}
	}
	return services.Ok(DashboardSnapshot{
		Todos: parts[0], Scripts: parts[1], Monitors: parts[2], Env: parts[3],
		Ports: parts[4], Items: parts[5], Git: parts[6], AI: parts[7], Activity: parts[8],
	})
}

// unwrapPart 把领域门面的 ApiResult 收敛成「数据 + 错误串」；Fail 已在各自服务里记日志。
func unwrapPart(r *services.ApiResult) (interface{}, string) {
	if r == nil {
		return nil, "no result"
	}
	if r.Code != 0 {
		return nil, r.Msg
	}
	return r.Data, ""
}

// monitorPart 监控域：清单 + 24h 在线率 + 启用项的热力条日志。
// 日志仍逐监控取（范围切换由前端直接传 sinceTs 给 GetMonitorLogsSince），
// 这里只在首屏补一份 24h 默认视图。
func (s *DashboardService) monitorPart() (interface{}, string) {
	raw, errMsg := unwrapPart(s.Monitor.ListMonitors())
	if errMsg != "" {
		return nil, errMsg
	}
	monitors, _ := raw.([]db.Monitor)

	stats, statErr := unwrapPart(s.Monitor.ListMonitorStats())
	if statErr != "" {
		stats = nil
	}

	logs := make(map[string][]db.MonitorLog)
	var mu sync.Mutex
	var wg sync.WaitGroup
	since := time.Now().Unix() - monitorDaySec
	// 先截出要查的清单：在 goroutine 里读 len(logs) 会和写入竞争。
	targets := make([]string, 0, monitorLogCap)
	for _, m := range monitors {
		if m.Enabled {
			targets = append(targets, m.ID)
			if len(targets) >= monitorLogCap {
				break
			}
		}
	}
	for _, id := range targets {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			data, e := unwrapPart(s.Monitor.GetMonitorLogsSince(id, since, monitorLogLimit))
			if e != "" {
				return
			}
			if rows, ok := data.([]db.MonitorLog); ok {
				mu.Lock()
				logs[id] = rows
				mu.Unlock()
			}
		}(id)
	}
	wg.Wait()
	return map[string]interface{}{
		"monitors": monitors,
		"stats":    stats,
		"logs":     logs,
	}, ""
}

// envPart 常驻服务域：EnvList 是主路；Everything 未启用时本来就会失败，按软失败处理。
func (s *DashboardService) envPart() (interface{}, string) {
	runtimes, errMsg := unwrapPart(s.Env.EnvList())
	if errMsg != "" {
		return nil, errMsg
	}
	everything, _ := unwrapPart(s.Env.EnvEverythingStatus())
	dsh, _ := unwrapPart(s.DSH.DSHStatus())
	return map[string]interface{}{
		"runtimes":   runtimes,
		"everything": everything,
		"dsh":        dsh,
	}, ""
}

// gitPart 先取仓库清单，再并发查状态；单仓失败也带 path 返回，行仍可点开。
func (s *DashboardService) gitPart() (interface{}, string) {
	raw, errMsg := unwrapPart(s.Git.GitListRepos())
	if errMsg != "" {
		return nil, errMsg
	}
	repos, _ := raw.([]gitsvc.RepoRef)
	statuses := make(map[string]interface{})
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, r := range repos {
		if i >= gitStatusCap {
			break
		}
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			st, _ := unwrapPart(s.Git.GitRepoStatus(path))
			mu.Lock()
			statuses[path] = st
			mu.Unlock()
		}(r.Path)
	}
	wg.Wait()
	return map[string]interface{}{"repos": repos, "statuses": statuses}, ""
}

// aiPart 只回「是否配过模型 + 七日用量」，不把带 Key 的档案清单带到总览。
func (s *DashboardService) aiPart() (interface{}, string) {
	profilesRaw, profileErr := unwrapPart(s.AI.AIListProfiles())
	configured := false
	if profileErr == "" {
		if res, ok := profilesRaw.(aisvc.AIProfilesResult); ok {
			configured = len(res.Profiles) > 0
		}
	}
	usage, usageErr := unwrapPart(s.AI.AIUsageStats(aiUsageDays))
	if usageErr != "" {
		return nil, usageErr
	}
	return map[string]interface{}{"configured": configured, "usage": usage}, ""
}

// activityPart 活动域：定时任务清单 + 执行历史（「接下来」和「近 7 天」共用）。
func (s *DashboardService) activityPart() (interface{}, string) {
	tasks, errMsg := unwrapPart(s.Activity.ListScheduledTasks())
	if errMsg != "" {
		return nil, errMsg
	}
	runs, runErr := unwrapPart(s.Activity.GetAllScheduleRuns(1000))
	if runErr != "" {
		return nil, runErr
	}
	return map[string]interface{}{"tasks": tasks, "runs": runs}, ""
}
