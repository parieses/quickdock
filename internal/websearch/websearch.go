// Package websearch 网页搜索：给 AI 一个「发现来源」的能力。
//
// 为什么单独成包：web_fetch / web_links / web_head 只能打开**已知** URL，
// 模型没法自己找资料——它要么凭训练记忆编造来源，要么只能问用户「网址是啥」。
// web_search 补的就是这一环：搜 → 拿到 URL 列表 → web_fetch 读正文。
//
// 引擎选择：首选 DuckDuckGo 的 HTML 端点（免 key、免计费、无配额谈判）。
// 刻意不做 Bing/Google 官方 API——都要 key 和计费配置，一旦默认引擎带门槛，
// 这个能力对没配置的用户就等于不存在。DDG 反爬收紧（403/challenge）时
// 错误文案会引导用户自建 SearXNG 并配置端点（见 Search 的错误说明）。
//
// 叶子包：不 import internal 下其它包，错误文案留调用点拼。
package websearch

import (
	"context"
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
	// searchTimeout 单次搜索的总超时。
	searchTimeout = 12 * time.Second
	// searchMaxBytes 响应体上限。
	searchMaxBytes = 2 << 20
	// searchUA DDG 对无 UA 请求直接拒绝；伪装成普通浏览器（与 web_fetch 同策略，
	// 末尾带 QuickDock 标识）。
	searchUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36 QuickDock-AI"
)

// Search 搜索并返回最多 count 条结果。
//
// 依次尝试 html 端点（信息全：标题+摘要）与 lite 端点（反爬更宽松、无摘要格式化）；
// 两端都失败时返回最后一个错误。错误可能是网络不通，也可能是 DDG 的反爬挑战
// ——后者靠响应特征识别并给出可操作的文案。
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

	var lastErr error
	for _, engine := range []struct {
		name  string
		parse func(body []byte) []Result
	}{
		{"html", parseHTMLResults},
		{"lite", parseLiteResults},
	} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body, err := fetchSearchPage(ctx, engine.name, query)
		if err != nil {
			lastErr = err
			continue
		}
		if note := antiBotNote(body); note != "" {
			lastErr = fmt.Errorf("%s", note)
			continue
		}
		results := engine.parse(body)
		if len(results) == 0 {
			lastErr = fmt.Errorf("搜索引擎返回了页面但没有解析出结果（可能是页面结构变化）")
			continue
		}
		if len(results) > count {
			results = results[:count]
		}
		return results, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的搜索通道")
	}
	return nil, lastErr
}

// fetchSearchPage 抓一个搜索端点的 HTML。
func fetchSearchPage(ctx context.Context, engine, query string) ([]byte, error) {
	var target string
	switch engine {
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
		return "搜索引擎触发了反爬验证。可以稍后再试；如果持续出现，建议自建一个 SearXNG 实例并在 AI 设置里配置搜索端点"
	}
	return ""
}

// —— HTML 解析 ——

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
