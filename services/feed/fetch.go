package feed

import (
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/netlog"
	"quickdock/services"
)

const (
	feedFetchTimeout  = 20 * time.Second
	feedMaxBody       = 4 << 20
	feedMaxPushPerRun = 3
)

var (
	// Transport 挂一层 netlog：这是最典型的一条「后台自主联网」，
	// 网络活动面板要能如实显示它连了哪些站点。
	feedClient  = &http.Client{Timeout: feedFetchTimeout, Transport: netlog.Wrap(netlog.Feed, nil)}
	feedTagRe   = regexp.MustCompile(`<[^>]*>`)
	feedSpaceRe = regexp.MustCompile(`\s+`)
)

type parsedEntry struct {
	GUID      string
	Title     string
	URL       string
	Summary   string
	Published string
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
}

type rssFeed struct {
	XMLName xml.Name `xml:"rss"`
	Channel struct {
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
}

type atomEntry struct {
	Title     string     `xml:"title"`
	ID        string     `xml:"id"`
	Updated   string     `xml:"updated"`
	Published string     `xml:"published"`
	Summary   string     `xml:"summary"`
	Content   string     `xml:"content"`
	Links     []atomLink `xml:"link"`
}

type atomFeed struct {
	XMLName xml.Name    `xml:"feed"`
	Entries []atomEntry `xml:"entry"`
}

func cleanFeedText(s string) string {
	s = feedTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(feedSpaceRe.ReplaceAllString(s, " "))
}

// parseFeed 按 kind 提示优先尝试 RSS / Atom，解析失败再试另一种。
// 很多源自称 RSS 实际吐 Atom，硬按扩展名分派会让一半订阅不可用。
func parseFeed(body []byte, kind string) ([]parsedEntry, error) {
	var out []parsedEntry
	tryRSS := func() {
		var f rssFeed
		if xml.Unmarshal(body, &f) != nil || len(f.Channel.Items) == 0 {
			return
		}
		for _, it := range f.Channel.Items {
			guid := strings.TrimSpace(it.GUID)
			if guid == "" {
				guid = strings.TrimSpace(it.Link)
			}
			if guid == "" {
				guid = cleanFeedText(it.Title)
			}
			if guid == "" {
				continue
			}
			out = append(out, parsedEntry{
				GUID: guid, Title: cleanFeedText(it.Title), URL: strings.TrimSpace(it.Link),
				Summary: cleanFeedText(it.Description), Published: strings.TrimSpace(it.PubDate),
			})
		}
	}
	tryAtom := func() {
		var f atomFeed
		if xml.Unmarshal(body, &f) != nil || len(f.Entries) == 0 {
			return
		}
		for _, it := range f.Entries {
			guid := strings.TrimSpace(it.ID)
			link := ""
			for _, l := range it.Links {
				if l.Href != "" && (l.Rel == "" || l.Rel == "alternate") {
					link = l.Href
					break
				}
			}
			if guid == "" {
				guid = link
			}
			if guid == "" {
				guid = cleanFeedText(it.Title)
			}
			if guid == "" {
				continue
			}
			summary := cleanFeedText(it.Summary)
			if summary == "" {
				summary = cleanFeedText(it.Content)
			}
			published := strings.TrimSpace(it.Published)
			if published == "" {
				published = strings.TrimSpace(it.Updated)
			}
			out = append(out, parsedEntry{
				GUID: guid, Title: cleanFeedText(it.Title), URL: link,
				Summary: summary, Published: published,
			})
		}
	}
	if kind == "rss" {
		tryRSS()
		if len(out) == 0 {
			tryAtom()
		}
	} else {
		tryAtom()
		if len(out) == 0 {
			tryRSS()
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("无法解析为 RSS 或 Atom（ root 元素或条目格式不认识）")
	}
	return out, nil
}

// fetchSource 抓一个源、入库新条目并按关键词推送。返回新增条数。
func (s *FeedService) fetchSource(src *db.FeedSource) (int, error) {
	req, err := http.NewRequest(http.MethodGet, src.URL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "QuickDock-Feed/1.0")
	if src.ETag != "" {
		req.Header.Set("If-None-Match", src.ETag)
	}
	if src.LastModified != "" {
		req.Header.Set("If-Modified-Since", src.LastModified)
	}
	resp, err := feedClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		if e := s.App.DB.UpdateFeedFetch(src.ID, nowFeedStr(), src.ETag, src.LastModified, ""); e != nil {
			logger.W("[feed] 更新抓取状态失败: %v", e)
		}
		return 0, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, feedMaxBody))
	if err != nil {
		return 0, err
	}
	entries, err := parseFeed(body, src.Kind)
	if err != nil {
		return 0, err
	}

	now := nowFeedStr()
	keywords := splitKeywords(src.Keywords)
	newCount := 0
	pushed := 0
	for _, e := range entries {
		row := &db.FeedEntry{
			SourceID: src.ID, GUID: e.GUID, Title: e.Title, URL: e.URL,
			Summary: e.Summary, PublishedAt: e.Published, FetchedAt: now,
		}
		inserted, e2 := s.App.DB.InsertFeedEntry(row)
		if e2 != nil {
			logger.W("[feed] 写入条目失败: %v", e2)
			continue
		}
		if !inserted {
			continue
		}
		newCount++
		if pushed < feedMaxPushPerRun && keywordHit(keywords, e.Title+" "+e.Summary) {
			pushed++
			title := "📰 " + e.Title
			bodyText := src.Name + "\n" + e.URL
			s.App.NotifyDesktop("feed-"+row.ID, title, bodyText)
			_ = s.App.SendWebhookMessage(title, bodyText, "")
			services.PushNotificationI18n(s.App, "feed", "info", title, bodyText, "feed", row.ID, services.NotifyI18n{
				Title: []services.NotifyPart{services.NotifyKey("ncFeedTitle", map[string]interface{}{"title": e.Title})},
				Body:  []services.NotifyPart{services.NotifyKey("ncFeedBody", map[string]interface{}{"source": src.Name, "url": e.URL})},
			})
		}
	}
	etag, lastModified := resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	if err := s.App.DB.UpdateFeedFetch(src.ID, now, etag, lastModified, ""); err != nil {
		logger.W("[feed] 更新抓取状态失败: %v", err)
	}
	return newCount, nil
}

func nowFeedStr() string { return time.Now().Format("2006-01-02 15:04:05") }

func splitKeywords(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\n' || r == '\t'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func keywordHit(keywords []string, text string) bool {
	if len(keywords) == 0 {
		return false
	}
	lower := strings.ToLower(text)
	for _, k := range keywords {
		if strings.Contains(lower, strings.ToLower(k)) {
			return true
		}
	}
	return false
}

// RefreshFeed 手动抓取一个源，返回新增条目数。
func (s *FeedService) RefreshFeed(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	src, err := s.App.DB.GetFeedSource(id)
	if err != nil || src == nil {
		return services.FailMsg("订阅源不存在")
	}
	n, err := s.fetchSource(src)
	if err != nil {
		if e := s.App.DB.UpdateFeedFetch(src.ID, nowFeedStr(), src.ETag, src.LastModified, err.Error()); e != nil {
			logger.W("[feed] 记录抓取失败失败: %v", e)
		}
		return services.Fail(err)
	}
	return services.Ok(n)
}
