// Package websearch 网页搜索：给 AI 一个「发现来源」的能力。
//
// 为什么单独成包：web_fetch / web_links / web_head 只能打开**已知** URL，
// 模型没法自己找资料——它要么凭训练记忆编造来源，要么只能问用户「网址是啥」。
// web_search 补的就是这一环：搜 → 拿到 URL 列表 → web_fetch 读正文。
//
// 引擎选择：首选 Bing 网页版（国内网络可达、免 key、免计费），失败再依次尝试
// DuckDuckGo 的 html / lite 端点。刻意不走 Bing/Google 官方 API——都要 key 和
// 计费配置，一旦默认引擎带门槛，这个能力对没配置的用户就等于不存在。
// 三个端点全挂时错误文案提示检查网络/代理；应用里并没有「搜索端点」设置，
// 早期注释里让用户去 AI 设置配 SearXNG 的说法是错的，已一并改掉。
//
// 叶子包：不 import internal 下其它包，错误文案留调用点拼。
package websearch

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"
)

// Result 一条搜索结果。
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

const (
	// searchTimeout 单个引擎的单次请求超时。三个引擎串行兜底，
	// 每个 12s → 最坏 36s，已经超过用户愿意等 AI 一轮的耐心，故压到 6s。
	searchTimeout = 6 * time.Second
	// searchMaxBytes 响应体上限。
	searchMaxBytes = 2 << 20
	// searchUA DDG 对无 UA 请求直接拒绝；伪装成普通浏览器（与 web_fetch 同策略，
	// 末尾带 QuickDock 标识）。
	searchUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36 QuickDock-AI"
)

// Search 搜索并返回最多 count 条结果。
//
// 依次尝试 bing（国内可达、标题+摘要全）、ddg html、ddg lite；全部失败时把
// 三个引擎各自的错误一起回给调用方，避免只看到最后一个错误而误以为只挂了一个。
// 错误可能是网络不通，也可能是反爬挑战——后者靠响应特征识别并给出可操作文案。
// 每个引擎一次请求，串行兜底不并发：并发会把三个请求都打出去，对反爬引擎反而
// 更容易触发验证。
func Search(ctx context.Context, query string, count int) ([]Result, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("query 不能为空")
	}
	if count <= 0 {
		count = 10
	}
	if count > 20 {
		count = 20
	}

	var errs []string
	for _, engine := range []struct {
		name  string
		parse func(body []byte) []Result
	}{
		{"bing", parseBingResults},
		{"html", parseHTMLResults},
		{"lite", parseLiteResults},
	} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body, err := fetchSearchPage(ctx, engine.name, query)
		if err != nil {
			errs = append(errs, engine.name+": "+err.Error())
			continue
		}
		// 反爬特征只适用于 DDG：Bing 正常页里也带 "challenge"（挑战玩法/脚本），
		// 一并检查会把好结果误判成验证码页。
		if engine.name != "bing" {
			if note := antiBotNote(body); note != "" {
				errs = append(errs, engine.name+": "+note)
				continue
			}
		}
		results := engine.parse(body)
		if len(results) == 0 {
			errs = append(errs, engine.name+": 返回了页面但没有解析出结果（可能是页面结构变化）")
			continue
		}
		if len(results) > count {
			results = results[:count]
		}
		return results, nil
	}
	if len(errs) == 0 {
		return nil, fmt.Errorf("没有可用的搜索通道")
	}
	return nil, fmt.Errorf("已尝试 Bing / DuckDuckGo html / DuckDuckGo lite 均失败：%s；请检查网络或代理设置", strings.Join(errs, " | "))
}

// fetchSearchPage 抓一个搜索端点的 HTML。
func fetchSearchPage(ctx context.Context, engine, query string) ([]byte, error) {
	var target string
	switch engine {
	case "bing":
		// cn.bing.com 在国内直连可达；setlang=zh-cn 让中文查询返回中文结果。
		target = "https://cn.bing.com/search?q=" + url.QueryEscape(query) + "&setlang=zh-cn"
	case "html":
		target = "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
	case "lite":
		target = "https://lite.duckduckgo.com/lite/?q=" + url.QueryEscape(query)
	default:
		return nil, fmt.Errorf("未知搜索引擎 %q", engine)
	}

	cctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", searchUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("搜索请求失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("搜索端点返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, searchMaxBytes))
	if err != nil {
		return nil, fmt.Errorf("读取搜索结果失败：%v", err)
	}
	return body, nil
}

// antiBotNote 识别 DDG 的反爬挑战页。命中时给可操作的建议，
// 而不是让模型对着「HTTP 403」原地重试。
func antiBotNote(body []byte) string {
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "anomaly") || strings.Contains(lower, "challenge") ||
		strings.Contains(lower, "captcha") {
		return "搜索引擎触发了反爬验证。可以稍后再试，或检查本机代理 / 网络设置；已知网址可以直接让 web_fetch 打开"
	}
	return ""
}

// —— HTML 解析 ——

// bingLinkRe Bing 结果链接：<h2><a href="...">标题</a></h2>。
// 摘要在同一条 <li class="b_algo"> 里的 <p>（class 名每季都在变，只认标签）。
var bingLinkRe = regexp.MustCompile(`(?s)<h2[^>]*>\s*<a[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
var bingSnippetRe = regexp.MustCompile(`(?s)<p[^>]*>(.*?)</p>`)

// decodeBingLink 处理 Bing 的 /ck/a?u=a1<base64url> 跳转包装；直链原样返回。
// 不解包就会把 bing.com/ck/a 这种中转地址交给模型，WebFetch 再撞一次反爬。
func decodeBingLink(href string) string {
	href = strings.TrimSpace(stripTags(href))
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if u.Host != "" && strings.HasSuffix(strings.ToLower(u.Host), "bing.com") && u.Path == "/ck/a" {
		raw := u.Query().Get("u")
		if strings.HasPrefix(raw, "a1") {
			if decoded, derr := base64.RawURLEncoding.DecodeString(raw[2:]); derr == nil {
				return string(decoded)
			}
		}
		return ""
	}
	if u.Host == "" {
		return ""
	}
	return u.String()
}

// ddgHTMLLinkRe html 端点的结果链接：class="result__a"，href 是 DDG 跳转包装。
var ddgHTMLLinkRe = regexp.MustCompile(`(?s)<a[^>]+class="result__a"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)

// ddgHTMLSnippetRe html 端点的结果摘要。
var ddgHTMLSnippetRe = regexp.MustCompile(`(?s)<a[^>]+class="result__snippet"[^>]*>(.*?)</a>`)

// ddgLiteLinkRe lite 端点的结果链接（href 是真实地址或 DDG 跳转）。
var ddgLiteLinkRe = regexp.MustCompile(`(?s)<a[^>]+href="([^"]+)"[^>]*class=['"]result-link['"][^>]*>(.*?)</a>`)

// ddgLiteSnippetRe lite 端点的结果摘要。
var ddgLiteSnippetRe = regexp.MustCompile(`(?s)<td[^>]*class=['"]result-snippet['"][^>]*>(.*?)</td>`)

// stripTags 去掉 HTML 标签并还原实体。
func stripTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '<':
			depth++
		case r == '>':
			if depth > 0 {
				depth--
			}
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(xhtml.UnescapeString(b.String()))
}

// decodeDDGLink 还原 DDG 的跳转包装链接（//duckduckgo.com/l/?uddg=<编码后的真实地址>）。
// 不是跳转包装的地址原样返回。
func decodeDDGLink(href string) string {
	href = strings.TrimSpace(stripTags(href))
	if href == "" {
		return ""
	}
	// 相对协议/相对路径统一补全。
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if u.Host != "" && strings.HasSuffix(strings.ToLower(u.Host), "duckduckgo.com") &&
		u.Path == "/l/" {
		if real := u.Query().Get("uddg"); real != "" {
			if decoded, derr := url.QueryUnescape(real); derr == nil {
				return decoded
			}
		}
		return ""
	}
	if u.Host == "" {
		// 相对地址（极少出现）：没有 base 可用，丢弃而不是给模型一个打不开的链接。
		return ""
	}
	return u.String()
}

// pairUp 把「链接列表 + 摘要列表」按下标配对（摘要可能比链接少）。
func pairUp(links [][2]string, snippets []string) []Result {
	out := make([]Result, 0, len(links))
	for i, l := range links {
		u := decodeDDGLink(l[0])
		title := stripTags(l[1])
		if u == "" || title == "" {
			continue
		}
		r := Result{Title: title, URL: u}
		if i < len(snippets) {
			r.Snippet = stripTags(snippets[i])
		}
		out = append(out, r)
	}
	return out
}

// parseBingResults 按 <li class="b_algo"> 分块解析 Bing 结果页。
// 不写一个大正则跨块匹配：某条缺摘要时大正则会把下一条的标题当摘要。
func parseBingResults(body []byte) []Result {
	page := string(body)
	blocks := strings.Split(page, `<li class="b_algo"`)
	out := make([]Result, 0, len(blocks))
	for _, block := range blocks[1:] {
		m := bingLinkRe.FindStringSubmatch(block)
		if m == nil {
			continue
		}
		u := decodeBingLink(m[1])
		title := stripTags(m[2])
		if u == "" || title == "" {
			continue
		}
		r := Result{Title: title, URL: u}
		if s := bingSnippetRe.FindStringSubmatch(block); s != nil {
			r.Snippet = stripTags(s[1])
		}
		out = append(out, r)
	}
	return out
}

// parseHTMLResults 解析 html 端点的结果页。
func parseHTMLResults(body []byte) []Result {
	links := make([][2]string, 0, 16)
	for _, m := range ddgHTMLLinkRe.FindAllStringSubmatch(string(body), -1) {
		links = append(links, [2]string{m[1], m[2]})
	}
	snippets := make([]string, 0, len(links))
	for _, m := range ddgHTMLSnippetRe.FindAllStringSubmatch(string(body), -1) {
		snippets = append(snippets, m[1])
	}
	return pairUp(links, snippets)
}

// parseLiteResults 解析 lite 端点的结果页。
func parseLiteResults(body []byte) []Result {
	links := make([][2]string, 0, 16)
	for _, m := range ddgLiteLinkRe.FindAllStringSubmatch(string(body), -1) {
		links = append(links, [2]string{m[1], m[2]})
	}
	snippets := make([]string, 0, len(links))
	for _, m := range ddgLiteSnippetRe.FindAllStringSubmatch(string(body), -1) {
		snippets = append(snippets, m[1])
	}
	return pairUp(links, snippets)
}
