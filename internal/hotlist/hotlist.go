// Package hotlist 总览「热搜榜」卡片的数据源客户端。
//
// 三个源都是平台自己的公开 JSON 端点，免 key：
//   - 抖音热点  https://www.iesdouyin.com/web/api/v2/hotsearch/billboard/word/
//   - 知乎热榜  https://api.zhihu.com/topstory/hot-list
//   - 百度热搜  https://top.baidu.com/api/board?platform=wise&tab=realtime
//
// 原型里选的微博没有进这批源：weibo.com/ajax/side/hotSearch 对无 Cookie 的
// 客户端一律返回 {"error":"Forbidden"}（2026-12-25 实测），移动端容器接口也是
// 302 跳验证；第三方聚合接口（vvhan / tenapi / oioweb）实测要么空响应要么 502，
// 不适合当默认数据源。抖音热点的词榜是三者里最稳定的公开端点，顶替微博的位置。
//
// 每个源独立缓存 10 分钟：卡片上的「刷新」按钮频繁点击也不会打爆对方接口；
// 缓存期内重复请求直接返回内存副本。
package hotlist

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sync"
	"time"

	"quickdock/internal/publicapi"
)

// Source 三类热搜源 id。空串或未知值按 douyin 处理（NormalizeSource）。
const (
	SourceDouyin = "douyin"
	SourceZhihu  = "zhihu"
	SourceBaidu  = "baidu"
)

// Sources 卡片上的源切换顺序（与前端 HOT_SOURCES 对应）。
var Sources = []string{SourceDouyin, SourceZhihu, SourceBaidu}

// Item 一条热搜。Hot 是展示用的热度串（如「523 万热度」），源不给就留空。
type Item struct {
	Rank  int    `json:"rank"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Hot   string `json:"hot,omitempty"`
}

const (
	cacheTTL = 10 * time.Minute
	// limit 每个源最多取多少条。卡片分页在本地切，这里取 50 足够翻两页。
	limit = 50
)

type cacheEntry struct {
	items []Item
	at    time.Time
}

var (
	cacheMu sync.Mutex
	cache   = map[string]cacheEntry{}
)

// NormalizeSource 把外部传来的源 id 收敛到已知值，未知一律回落 douyin。
func NormalizeSource(s string) string {
	switch s {
	case SourceZhihu, SourceBaidu:
		return s
	default:
		return SourceDouyin
	}
}

// Fetch 取指定源的热搜榜（带 10 分钟缓存）。失败返回错误，调用方按失败态渲染。
func Fetch(source string) ([]Item, error) {
	src := NormalizeSource(source)

	cacheMu.Lock()
	if c, ok := cache[src]; ok && time.Since(c.at) < cacheTTL {
		items := c.items
		cacheMu.Unlock()
		return items, nil
	}
	cacheMu.Unlock()

	var items []Item
	var err error
	switch src {
	case SourceZhihu:
		items, err = fetchZhihu()
	case SourceBaidu:
		items, err = fetchBaidu()
	default:
		items, err = fetchDouyin()
	}
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("热搜数据为空")
	}

	cacheMu.Lock()
	cache[src] = cacheEntry{items: items, at: time.Now()}
	cacheMu.Unlock()
	return items, nil
}

func fetchDouyin() ([]Item, error) {
	var resp struct {
		WordList []struct {
			Word string `json:"word"`
			// HotValue 实测是数字（抖音返回 12345678.0 这种），用 json.Number
			// 接住再原样转串，避免 int/float 断言翻车。
			HotValue json.Number `json:"hot_value"`
		} `json:"word_list"`
	}
	// 抖音这个端点对 UA 敏感：桌面 Chrome UA 稳定返回 200（2026-12-25 实测）。
	if err := publicapi.GetJSON(
		"https://www.iesdouyin.com/web/api/v2/hotsearch/billboard/word/",
		&resp, "", nil,
	); err != nil {
		return nil, fmt.Errorf("抖音热搜: %w", err)
	}
	out := make([]Item, 0, limit)
	for i, w := range resp.WordList {
		if i >= limit {
			break
		}
		if w.Word == "" {
			continue
		}
		// 搜索页地址直接用词条拼：抖音没有公开的「热点详情页」固定 URL。
		out = append(out, Item{
			Rank:  len(out) + 1,
			Title: w.Word,
			URL:   "https://www.douyin.com/search/" + url.PathEscape(w.Word),
			Hot:   w.HotValue.String(),
		})
	}
	return out, nil
}

func fetchZhihu() ([]Item, error) {
	var resp struct {
		Data []struct {
			DetailText string `json:"detail_text"`
			Target     struct {
				Title string `json:"title"`
				ID    int64  `json:"id"`
			} `json:"target"`
		} `json:"data"`
	}
	if err := publicapi.GetJSON(
		fmt.Sprintf("https://api.zhihu.com/topstory/hot-list?limit=%d", limit),
		&resp, "", nil,
	); err != nil {
		return nil, fmt.Errorf("知乎热榜: %w", err)
	}
	out := make([]Item, 0, limit)
	for _, d := range resp.Data {
		if len(out) >= limit {
			break
		}
		if d.Target.Title == "" {
			continue
		}
		out = append(out, Item{
			Rank:  len(out) + 1,
			Title: d.Target.Title,
			// api.zhihu.com/questions/… 是客户端接口地址，网页版要换成 www 域。
			URL: fmt.Sprintf("https://www.zhihu.com/question/%d", d.Target.ID),
			Hot: d.DetailText,
		})
	}
	return out, nil
}

func fetchBaidu() ([]Item, error) {
	// 返回结构是 cards[].content[]，tabTextList 卡的 content[0] 里再嵌一层
	// content[] 才是条目（2026-12-25 实测）。条目字段：word / url / isTop /
	// index / hotTag（「热」「新」这类角标），没有热度数值。
	// content 元素的形态会变（有的版本直接是条目），所以先按 RawMessage 收下，
	// 每条先试「单条目」再试「嵌套组」，两种都接住。
	var resp struct {
		Data struct {
			Cards []struct {
				Content []json.RawMessage `json:"content"`
			} `json:"cards"`
		} `json:"data"`
	}
	if err := publicapi.GetJSON(
		"https://top.baidu.com/api/board?platform=wise&tab=realtime",
		&resp, "", nil,
	); err != nil {
		return nil, fmt.Errorf("百度热搜: %w", err)
	}
	var rows []baiduRow
	appendRow := func(r baiduRow) {
		if r.Word == "" || len(rows) >= limit {
			return
		}
		rows = append(rows, r)
	}
	for _, card := range resp.Data.Cards {
		for _, raw := range card.Content {
			var single baiduRow
			if err := json.Unmarshal(raw, &single); err == nil && single.Word != "" {
				appendRow(single)
				continue
			}
			var group struct {
				Content []baiduRow `json:"content"`
			}
			if err := json.Unmarshal(raw, &group); err != nil {
				continue
			}
			for _, r := range group.Content {
				appendRow(r)
			}
		}
	}
	out := make([]Item, 0, len(rows))
	for _, it := range rows {
		hot := it.HotTag
		if it.IsTop {
			// 置顶条没有名次，展示时补「置顶」角标，名次仍按顺序编。
			if hot == "" {
				hot = "置顶"
			} else {
				hot = "置顶 · " + hot
			}
		}
		out = append(out, Item{Rank: len(out) + 1, Title: it.Word, URL: it.URL, Hot: hot})
	}
	return out, nil
}

// baiduRow 一条百度热搜。字段缺失（desc/hotScore 等）时为零值，不参与展示。
type baiduRow struct {
	Word   string `json:"word"`
	URL    string `json:"url"`
	IsTop  bool   `json:"isTop"`
	HotTag string `json:"hotTag"`
}

// jsonAny 百度 content 里既有「嵌套一层 content 的组」，也有直接是条目的
// 结构，用一个宽容的中间结构把两种形态都接住，字段缺失时零值跳过。
type jsonAny struct {
	Row     baiduRow `json:"-"`
	Content []struct {
		Word   string `json:"word"`
		URL    string `json:"url"`
		IsTop  bool   `json:"isTop"`
		HotTag string `json:"hotTag"`
	} `json:"content"`
}
