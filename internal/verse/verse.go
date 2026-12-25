// Package verse 总览「每日一言」与「今日诗词」两张卡的数据源客户端。
//
//   - 每日一言：Hitokoto 一言 https://v1.hitokoto.cn/（免 key、开放接口）。
//     取文学(d) / 诗词(i) / 哲学(k) 三类，与卡片的「每日一言」定位一致；
//     请求参数 c 可重复多次，服务端在并集里随机。
//   - 今日诗词：https://v1.jinrishici.com/all.json（免 key）。官方的
//     token 接口一天只返回同一句、还得持久化 token，「换一首」按钮就没意义了；
//     all.json 每次随机返回一句带出处的话，正好匹配卡片的交互。
//
// 各自缓存 60 秒、失败负缓存 2 分钟、同 key 并发合并；卡片「换一条/换一首」
// 传 force=true 绕过缓存，否则 60 秒内按钮会永远返回同一句。
package verse

import (
	"fmt"
	"strings"
	"time"

	"quickdock/internal/publicapi"
)

// Quote 一句一言。Text 是正文，From 出处（如书名 / 站点），Author 作者，
// 都可能为空，前端按「有则显示」处理。
type Quote struct {
	Text   string `json:"text"`
	From   string `json:"from,omitempty"`
	Author string `json:"author,omitempty"`
}

// Poem 一句诗词。Content 是诗句本体（all.json 每次一句），Origin 是诗题
// （可能是「牧童 / 令牧童答钟弱翁」这种「题 / 又名」双题），Author 作者。
type Poem struct {
	Content string `json:"content"`
	Origin  string `json:"origin,omitempty"`
	Author  string `json:"author,omitempty"`
}

const (
	quoteTTL    = 60 * time.Second
	poemTTL     = 60 * time.Second
	negCacheTTL = 2 * time.Minute
)

var (
	qCache = publicapi.NewCachedFetch[Quote](quoteTTL, negCacheTTL)
	pCache = publicapi.NewCachedFetch[Poem](poemTTL, negCacheTTL)
)

// FetchQuote 取一句每日一言。force=true 供「换一条」即时重拉。
func FetchQuote(force bool) (Quote, error) {
	return qCache.Get("quote", force, func() (Quote, error) {
		var resp struct {
			Hitokoto string `json:"hitokoto"`
			From     string `json:"from"`
			FromWho  string `json:"from_who"`
		}
		if err := publicapi.GetJSON(
			"https://v1.hitokoto.cn/?c=d&c=i&c=k&encode=json",
			&resp, "", nil,
		); err != nil {
			return Quote{}, fmt.Errorf("每日一言: %w", err)
		}
		if strings.TrimSpace(resp.Hitokoto) == "" {
			return Quote{}, fmt.Errorf("每日一言: 返回为空")
		}
		return Quote{Text: resp.Hitokoto, From: resp.From, Author: resp.FromWho}, nil
	})
}

// FetchPoem 取一句今日诗词。force=true 供「换一首」即时重拉。
func FetchPoem(force bool) (Poem, error) {
	return pCache.Get("poem", force, func() (Poem, error) {
		var resp struct {
			Content  string `json:"content"`
			Origin   string `json:"origin"`
			Author   string `json:"author"`
			Category string `json:"category"`
		}
		if err := publicapi.GetJSON(
			"https://v1.jinrishici.com/all.json",
			&resp, "", nil,
		); err != nil {
			return Poem{}, fmt.Errorf("今日诗词: %w", err)
		}
		if strings.TrimSpace(resp.Content) == "" {
			return Poem{}, fmt.Errorf("今日诗词: 返回为空")
		}
		return Poem{Content: resp.Content, Origin: resp.Origin, Author: resp.Author}, nil
	})
}
