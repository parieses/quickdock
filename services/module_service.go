package services

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"

	"quickdock/internal/env"
	"quickdock/internal/logger"
	"quickdock/internal/module"
)

// ModuleDisabledKey app_state 里存「被关掉的模块 id 数组」。
//
// 存「关掉的」而不是「开着的」：新增模块天然是启用态，老库不需要迁移，
// 也不会因为少一个键就被判定成「全部关闭」——那会让升级后的老用户
// 打开应用发现所有后台功能都死了。
//
// 导出是因为诊断包要读它：排查「为什么没有抓取」时，第一件事就是看
// 用户是不是自己关掉了模块。
const ModuleDisabledKey = "module.disabled"

// moduleBootOrder 启动顺序。**不能按 module.All() 的顺序来**：
//
// 脚本运行时必须排在定时任务之前。它启动时会先把上次退出遗留的
// status='running' 记录收成失败，而并发闸门是「同一脚本同时只跑一个」。
// 顺序反过来的话，一个到点的脚本任务可能先撞上那条永远不会结束的旧记录，
// 被判「正在运行中」而跳过——表现是「重启后第一次定时执行总是被跳过」，
// 且没有任何报错。
var moduleBootOrder = []module.ID{
	module.Script,
	module.Schedule,
	module.Monitor,
	module.Reminder,
	module.BookmarkHealth,
	module.Feed,
	module.Env,
	module.Update,
}

// ModuleService 模块级启停的门面。
//
// 与 useNavPrefs 的分工：那个只管侧栏图标显不显示，是纯前端偏好；
// 这个管后台循环跑不跑，写库、跨设备一致、并且真的会停。
// 两者可以不一致——用户完全可能「留着页面但关掉后台抓取」。
type ModuleService struct {
	app *AppService

	// mu 串行化开关操作：连点两下「关闭」会让 StopModule 与 start 交错，
	// 出现「库里记着关、循环还在跑」的错位。StartModule 本身幂等，这一层
	// 保证的是「落库 + 启停」这两步的原子性观感。
	mu sync.Mutex
}

func NewModuleService(app *AppService) *ModuleService {
	return &ModuleService{app: app}
}

// ModuleState 一个模块的对外状态。
//
// 不下发文案：LabelKey / DescKey / Impacts 与 ID 一一对应，前端按 ID 查字典
// 即可，省得每次改文案都要动后端。
type ModuleState struct {
	ID      string   `json:"id"`
	Enabled bool     `json:"enabled"`
	Running bool     `json:"running"`
	Network bool     `json:"network"`
	Pages   []string `json:"pages"`
}

// List 返回全部模块的当前状态。
func (s *ModuleService) List() *ApiResult {
	disabled := s.disabledSet()
	all := module.All()
	out := make([]ModuleState, 0, len(all))
	for _, spec := range all {
		out = append(out, ModuleState{
			ID:      string(spec.ID),
			Enabled: !disabled[spec.ID],
			Running: s.app.ModuleRunning(spec.ID),
			Network: spec.Network,
			Pages:   spec.Pages,
		})
	}
	return Ok(out)
}

// SetEnabled 打开/关闭一个模块，并立即生效（不需要重启应用）。
func (s *ModuleService) SetEnabled(id string, enabled bool) *ApiResult {
	mid := module.ID(id)
	if !module.Valid(mid) {
		return FailMsg("未知模块：" + id)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	set := s.disabledSet()
	if enabled {
		delete(set, mid)
	} else {
		set[mid] = true
	}
	if err := s.persistDisabled(set); err != nil {
		return Fail(err)
	}

	if enabled {
		s.start(mid)
	} else {
		s.app.StopModule(mid)
	}
	logger.I("[module] 模块 %s 已%s", id, map[bool]string{true: "启用", false: "停用"}[enabled])
	s.emitChanged(mid, enabled)

	return Ok(ModuleState{
		ID:      id,
		Enabled: enabled,
		Running: s.app.ModuleRunning(mid),
	})
}

// StartEnabled 按持久化配置拉起所有启用的模块。ServiceStartup 里调一次。
func (s *ModuleService) StartEnabled() {
	disabled := s.disabledSet()
	for _, id := range moduleBootOrder {
		if disabled[id] {
			continue
		}
		s.start(id)
	}
}

// start 按模块 id 调对应的启动入口。所有入口都必须幂等——
// 它们内部统一走 AppService.StartModule，重复调用不会起第二个循环。
func (s *ModuleService) start(id module.ID) {
	a := s.app
	switch id {
	case module.Feed:
		if a.StartFeedSchedulerFn != nil {
			a.StartFeedSchedulerFn()
		}
	case module.BookmarkHealth:
		if a.StartBookmarkHealthFn != nil {
			a.StartBookmarkHealthFn()
		}
	case module.Monitor:
		a.StartMonitorChecker()
	case module.Schedule:
		a.StartScheduleRunner()
	case module.Reminder:
		a.StartReminderScheduler()
	case module.Script:
		if a.StartScriptRuntimeFn != nil {
			a.StartScriptRuntimeFn()
		}
	case module.Update:
		if a.StartUpdateCheckerFn != nil {
			a.StartUpdateCheckerFn()
		}
	case module.Env:
		// 环境管理的上游版本巡检。关掉之后环境管理仍可用，只是版本清单
		// 退回内置推荐列表（可能滞后），所以它是个可以放心关的低频模块。
		a.StartModule(module.Env, env.StartVersionRefresher)
	}
}

// disabledSet 读持久化的停用集合。任何异常都按「没有停用」处理：
// 一份坏掉的偏好不该让用户的后台功能凭空消失。
func (s *ModuleService) disabledSet() map[module.ID]bool {
	out := make(map[module.ID]bool, 8)
	if s.app.DB == nil {
		return out
	}
	raw, err := s.app.DB.GetSetting(ModuleDisabledKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return out
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		logger.W("[module] 停用清单解析失败，按全启用处理: %v", err)
		return out
	}
	for _, id := range ids {
		out[module.ID(id)] = true
	}
	return out
}

// persistDisabled 写回停用集合。排序后落库，便于肉眼比对与 diff。
func (s *ModuleService) persistDisabled(set map[module.ID]bool) error {
	if s.app.DB == nil {
		return nil
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, string(id))
	}
	sort.Strings(ids)
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return s.app.DB.SetSetting(ModuleDisabledKey, string(data))
}

// emitChanged 通知前端刷新（设置页与页面提示条共用同一个事件）。
func (s *ModuleService) emitChanged(id module.ID, enabled bool) {
	if app := s.app.App(); app != nil {
		app.Event.Emit("quickdock:module:changed", map[string]any{
			"id":      string(id),
			"enabled": enabled,
		})
	}
}
