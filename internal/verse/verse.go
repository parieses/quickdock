// Package verse 总览「每日一言」与「今日诗词」两张卡的数据源客户端。
//
//   - 每日一言：Hitokoto 一言 https://v1.hitokoto.cn/（免 key、开放接口）。
//     取文学(d) / 诗词(i) / 哲学(k) 三类，与卡片的「每日一言」定位一致；
//     请求参数 c 可重复多次，服务端在并集里随机。
//   - 今日诗词：https://v1.jinrishici.com/all.json（免 key）。官方的
//     token 接口一天只返回同一句、还得持久化 token，「换一首」按钮就没意义了；
//     all.json 每次随机返回一句带出处的话，正好匹配卡片的交互。
//
// 各自缓存 60 秒：卡片频繁点「换一条」也不会变成对公共接口的连点。
package verse

import (
	"fmt"
	"strings"
	"sync"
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

const quoteTTL = 60 * time.Second
const poemTTL = 60 * time.Second

var (
	qMu       sync.Mutex
	qCache    Quote
	qCachedAt time.Time

	pMu       sync.Mutex
	pCache    Poem
	pCachedAt time.Time
)

// FetchQuote 取一句每日一言（带 60s 缓存）。
func FetchQuote() (Quote, error) {
	qMu.Lock()
	q := qCache
	fresh := time.Since(qCachedAt) < quoteTTL
	qMu.Unlock()
	if fresh && q.Text != "" {
		return q, nil
	}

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

	q = Quote{Text: resp.Hitokoto, From: resp.From, Author: resp.FromWho}
	qMu.Lock()
	qCache = q
	qCachedAt = time.Now()
	qMu.Unlock()
	return q, nil
}

// FetchPoem 取一句今日诗词（带 60s 缓存）。
func FetchPoem() (Poem, error) {
	pMu.Lock()
	p := pCache
	fresh := time.Since(pCachedAt) < poemTTL
	pMu.Unlock()
	if fresh && p.Content != "" {
		return p, nil
	}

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

	p = Poem{Content: resp.Content, Origin: resp.Origin, Author: resp.Author}
	pMu.Lock()
	pCache = p
	pCachedAt = time.Now()
	pMu.Unlock()
	return p, nil
}
