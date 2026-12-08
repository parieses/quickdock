// Package feed 是 RSS / Atom 订阅的门面：源的 CRUD、条目读取、抓取与关键词推送。
//
// 为什么独立成包：抓取循环与监控检查器一样是常驻后台任务，但语义完全不同
// （订阅没有 up/down，只有「拉到新条目」），塞进 monitor 会让两边的状态机互相污染。
package feed

import (
	"net/url"
	"strings"

	"quickdock/internal/db"
	"quickdock/services"
)

// FeedService 订阅门面。只依赖宿主的 AppService（DB / 通知），不反向被宿主 import。
type FeedService struct {
	App *services.AppService
}

func NewFeedService(app *services.AppService) *FeedService { return &FeedService{App: app} }

func (s *FeedService) dbOK() *services.ApiResult { return services.CheckDB(s.App.DB) }

// 具名返回体：Wails 绑定生成器只对方法签名里出现的具名类型生成 TS 接口。
// 直接返切片会退化成 any，前端就得自己维护一份镜像类型。
type FeedSourceList struct {
	Sources []db.FeedSource `json:"sources"`
}
type FeedEntryList struct {
	Entries []db.FeedEntry `json:"entries"`
}
type FeedCounts struct {
	Sources int `json:"sources"`
	Unread  int `json:"unread"`
}

func normalizeFeedURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return "", &url.Error{Op: "parse", URL: raw, Err: errBadFeedScheme}
	}
	return raw, nil
}

type badFeedSchemeError struct{}

func (badFeedSchemeError) Error() string { return "订阅地址必须是 http 或 https URL" }

var errBadFeedScheme = badFeedSchemeError{}

func (s *FeedService) ListFeedSources() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	list, err := s.App.DB.ListFeedSources()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(&FeedSourceList{Sources: list})
}

func (s *FeedService) CreateFeedSource(name, rawURL, kind, keywords string, intervalMin int) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	u, err := normalizeFeedURL(rawURL)
	if err != nil {
		return services.Fail(err)
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "rss" && kind != "atom" {
		kind = "auto"
	}
	src := &db.FeedSource{
		Name: strings.TrimSpace(name), URL: u, Kind: kind,
		Enabled: true, IntervalMin: intervalMin, Keywords: strings.TrimSpace(keywords),
	}
	if err := s.App.DB.UpsertFeedSource(src); err != nil {
		return services.Fail(err)
	}
	return services.Ok(src)
}

func (s *FeedService) UpdateFeedSource(id, name, rawURL, kind, keywords string, intervalMin int, enabled bool) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	src, err := s.App.DB.GetFeedSource(id)
	if err != nil || src == nil {
		return services.FailMsg("订阅源不存在")
	}
	u, err := normalizeFeedURL(rawURL)
	if err != nil {
		return services.Fail(err)
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "rss" && kind != "atom" {
		kind = "auto"
	}
	src.Name, src.URL, src.Kind = strings.TrimSpace(name), u, kind
	src.Keywords, src.IntervalMin, src.Enabled = strings.TrimSpace(keywords), intervalMin, enabled
	if err := s.App.DB.UpsertFeedSource(src); err != nil {
		return services.Fail(err)
	}
	return services.Ok(src)
}

func (s *FeedService) DeleteFeedSource(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.DeleteFeedSource(id); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

func (s *FeedService) SetFeedSourceEnabled(id string, enabled bool) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.SetFeedSourceEnabled(id, enabled); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

func (s *FeedService) ListFeedEntries(sourceID string, unreadOnly bool, limit int) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	list, err := s.App.DB.ListFeedEntries(sourceID, unreadOnly, limit)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(&FeedEntryList{Entries: list})
}

func (s *FeedService) MarkFeedEntryRead(id string, read bool) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.SetFeedEntryFlag(id, "read", read); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

func (s *FeedService) MarkFeedEntryStarred(id string, starred bool) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.SetFeedEntryFlag(id, "starred", starred); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

func (s *FeedService) FeedCounts() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	sources, err := s.App.DB.ListFeedSources()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(&FeedCounts{Sources: len(sources), Unread: s.App.DB.UnreadFeedCount()})
}
