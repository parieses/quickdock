// Package dashfeed 总览「轻量小组件」的外部数据门面：热搜榜、每日一言、
// 今日诗词、下一个假期。
//
// 这四张卡的数据全部来自免 key 的公共开源接口（平台端点 / holiday-cn），
// 抓取与缓存都在 internal 里（hotlist / verse / holidaycn），本包只做薄门面：
// 收源 id → 调引擎 → 包 ApiResult。没有后台常驻循环——这些卡片是打开总览页
// 才看的，前端按需来取即可，常驻轮询白打请求。
//
// 与天气（services/weather 的快照 + 后台定时刷新）不同：天气是开机第一眼、
// 全页面都在用的信息；这四张是可选组件，前端拿不到时各自显示失败态 + 重试，
// 不值得为它们在宿主里挂常驻 goroutine。
package dashfeed

import (
	"time"

	"quickdock/internal/holidaycn"
	"quickdock/internal/hotlist"
	"quickdock/internal/verse"
	"quickdock/services"
)

// DashFeedService 总览轻量数据卡的 Wails 绑定门面。
type DashFeedService struct {
	app *services.AppService
}

// NewDashFeedService 构造门面。app 仅用于保持与服务宿主一致的生命周期签名。
func NewDashFeedService(app *services.AppService) *DashFeedService {
	return &DashFeedService{app: app}
}

// HotList 取一个源的热搜榜。source 取 hotlist.Source* 常量，未知值回落抖音；
// force=true 供卡片手动刷新即时重拉。
func (s *DashFeedService) HotList(source string, force bool) *services.ApiResult {
	items, err := hotlist.Fetch(source, force)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(items)
}

// Quote 取一句每日一言。force=true 供「换一条」即时重拉。
func (s *DashFeedService) Quote(force bool) *services.ApiResult {
	q, err := verse.FetchQuote(force)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(q)
}

// Poem 取一句今日诗词。force=true 供「换一首」即时重拉。
func (s *DashFeedService) Poem(force bool) *services.ApiResult {
	p, err := verse.FetchPoem(force)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(p)
}

// NextHoliday 计算下一个假期视图（ holiday-cn 数据，跨年取两年份文件）。
func (s *DashFeedService) NextHoliday(force bool) *services.ApiResult {
	info, err := holidaycn.Fetch(time.Now(), force)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(info)
}
