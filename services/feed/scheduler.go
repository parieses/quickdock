package feed

import (
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/module"
)

// StartScheduler 启动订阅抓取循环：启动后 30 秒跑一遍，之后每分钟扫一次到期源。
// 每个源按自己的 interval_min 判断，抓取是串行的——源数量通常个位数，
// 串行反而避免同时打爆同一个站点。循环纳入 AppService.schedWG。
//
// 走 StartModule：这样「设置里关掉订阅抓取」能真正停掉循环，
// 而不是只把侧栏图标藏起来、后台继续每分钟联网。
func (s *FeedService) StartScheduler() {
	s.App.StartModule(module.Feed, func(quit <-chan struct{}) {
		first := time.NewTimer(30 * time.Second)
		defer first.Stop()
		select {
		case <-quit:
			return
		case <-first.C:
		}
		s.runDue()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
				s.runDue()
			}
		}
	})
}

func (s *FeedService) runDue() {
	if s.App.DB == nil {
		return
	}
	sources, err := s.App.DB.ListFeedSources()
	if err != nil {
		logger.W("[feed] 读取订阅源失败: %v", err)
		return
	}
	now := time.Now().Unix()
	for i := range sources {
		src := &sources[i]
		if !src.Enabled {
			continue
		}
		period := int64(src.IntervalMin) * 60
		if period < 300 {
			period = 3600
		}
		if src.LastFetchTS > 0 && now-src.LastFetchTS < period {
			continue
		}
		if _, err := s.fetchSource(src); err != nil {
			logger.W("[feed] 抓取「%s」失败: %v", src.Name, err)
			if e := s.App.DB.UpdateFeedFetch(src.ID, nowFeedStr(), src.ETag, src.LastModified, err.Error()); e != nil {
				logger.W("[feed] 记录抓取失败失败: %v", e)
			}
		}
	}
}
