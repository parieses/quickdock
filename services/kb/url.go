package kb

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"quickdock/internal/textutil"
	"quickdock/services"
)

// 网页入库（AddKBUrl）：抓正文 → 拼成一份 Markdown → 复用 AddKBText 落盘入索引。
//
// 为什么落成 .md 文件而不是直接写 kb_chunks：知识库的整条流水线（指纹、状态机、
// 增量重建、文件消失检测）都建立在「一份源 = 磁盘上一个文件」这个前提上。
// 绕开它直接塞分块，就等于给知识库加第二种源类型，改一次搜索就得考虑两条路径。
// 落成 md 后，网页剪藏与本地文档在系统里完全同构。
//
// 不引入 readability 之类的库：正文提取只需要「去掉脚本/导航/页眉页脚 + 保留块级
// 换行」，暴力的规则在中文站点上反而更稳（readability 依赖大量 DOM 打分，
// 对没有 <article> 的页面经常整篇丢掉）。真正的清洗留给模型与分块器。
const (
	// 6MB 是响应体上限：再大基本是压缩包/视频索引页，正文不会那么长。
	kbURLMaxBytes = 6 << 20
	// 正文保留 20 万字符（约 15 万汉字）。单篇再长会让一次 embed 请求爆 token，
	// 也超出「一篇文档 = 一个检索单元」的合理边界。
	kbURLMaxRunes = 200_000
	kbURLTimeout  = 30 * time.Second
)

// 这些标签整棵跳过：它们的文本不是文章正文。
var kbSkipTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "iframe": true, "svg": true,
	"canvas": true, "template": true, "nav": true, "header": true, "footer": true,
	"aside": true, "form": true, "button": true, "select": true, "input": true,
	"textarea": true, "video": true, "audio": true,
}

// 块级标签前后各补一个换行：全文拼成一行会让分块器按字符硬切，
// 段落边界全丢，检索命中后展示的片段也就没有可读性。
var kbBlockTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true,
	"li": true, "ul": true, "ol": true, "dl": true, "dt": true, "dd": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"br": true, "hr": true, "tr": true, "table": true, "thead": true, "tbody": true,
	"blockquote": true, "pre": true, "code": true, "figure": true, "figcaption": true,
}

// AddKBUrl 把网页正文收进知识库。libraryID 为空时落到默认库。
func (s *KBService) AddKBUrl(libraryID, rawURL string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return services.FailMsg("网址为空")
	}
	// 只输 example.com 也能用：补 https 而不是报错。
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := neturl.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return services.FailMsg("只支持 http / https 网址")
	}

	title, text, err := fetchPageText(raw)
	if err != nil {
		return services.Fail(err)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return services.FailMsg("这个页面没有可提取的正文（可能需要登录，或是纯前端渲染的页面）")
	}

	// 标题空时用域名兜底：AddKBText 的默认名是「剪藏」，一屏全是剪藏就没法认。
	name := title
	if strings.TrimSpace(name) == "" {
		name = u.Host
	}

	// 把来源与抓取时间写进正文头部：知识库是只读的文本索引，没有别的字段
	// 记录「这段内容来自哪个 URL」，而这是引用时最需要回溯的一条信息。
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n> 来源：%s\n> 抓取于：%s\n\n", name, raw, time.Now().Format("2006-01-02 15:04"))
	b.WriteString(text)
	b.WriteString("\n")

	return s.AddKBText(libraryID, name, b.String())
}

// fetchPageText 抓一个页面并返回（标题，正文）。
//
// 只处理 HTML 与纯文本：PDF/图片链接直接报错让用户按文件导入，
// 走各自已有的解析器，别在这里造第二套。
func fetchPageText(raw string) (string, string, error) {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return "", "", err
	}
	// 带一套浏览器头：不少站点对无 UA 的请求直接 403，而用户看到的只是
	// 「抓取失败」，无从判断是被反爬挡了。
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "+
		"(KHTML, like Gecko) Chrome/125.0 Safari/537.36 QuickDock-KB/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	client := &http.Client{Timeout: kbURLTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("抓取失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("页面返回 HTTP %d", resp.StatusCode)
	}

	body, rerr := io.ReadAll(io.LimitReader(resp.Body, kbURLMaxBytes))
	if rerr != nil && len(body) == 0 {
		return "", "", fmt.Errorf("读取响应失败：%v", rerr)
	}

	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	if ctype != "" && !strings.Contains(ctype, "html") && !strings.Contains(ctype, "xml") &&
		!strings.HasPrefix(strings.TrimSpace(strings.Split(ctype, ";")[0]), "text/") {
		return "", "", fmt.Errorf("这个链接返回的是 %s，只能收录网页或纯文本；"+
			"文档请用「添加文件」导入", strings.Split(ctype, ";")[0])
	}

	// 纯文本直接就是正文。
	if strings.HasPrefix(strings.TrimSpace(strings.Split(ctype, ";")[0]), "text/plain") {
		return firstLineTitle(string(body)), clipRunes(string(body), kbURLMaxRunes), nil
	}

	// 编码转换不能省：不少中文站点仍是 GBK/GB18030，按 UTF-8 读会得到一整页乱码，
	// 而乱码入库后检索永远命中不了，用户也看不出是哪一步坏的。
	r, cerr := charset.NewReader(bytes.NewReader(body), resp.Header.Get("Content-Type"))
	if cerr != nil {
		r = bytes.NewReader(body)
	}
	root, perr := xhtml.Parse(r)
	if perr != nil {
		// 解析不了但内容是文本：总比空手而归强（有些站点返回 HTML 壳里包 JSON）。
		return firstLineTitle(string(body)), clipRunes(string(body), kbURLMaxRunes), nil
	}

	var sb strings.Builder
	walkKbText(root, &sb)
	return pageTitle(root), clipRunes(normalizeKbText(sb.String()), kbURLMaxRunes), nil
}

// walkKbText 深度优先收集可见文本；块级元素充当段落边界。
func walkKbText(n *xhtml.Node, b *strings.Builder) {
	if n.Type == xhtml.ElementNode && kbSkipTags[n.Data] {
		return
	}
	switch n.Type {
	case xhtml.TextNode:
		t := strings.Join(strings.Fields(n.Data), " ")
		if t != "" {
			b.WriteString(t)
		}
		return
	case xhtml.ElementNode:
		if kbBlockTags[n.Data] {
			b.WriteString("\n")
		}
	}

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkKbText(c, b)
	}

	if n.Type == xhtml.ElementNode && kbBlockTags[n.Data] {
		b.WriteString("\n")
	}
}

// normalizeKbText 压掉多余空行：DOM 遍历会留下大量 "文本\n\n\n下一页" 的空段，
// 直接入库会让分块器切出一堆只有空白的块。
func normalizeKbText(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, ln := range lines {
		ln = strings.TrimSpace(strings.ReplaceAll(ln, "\t", " "))
		if ln == "" {
			// 连续多个空行只保留一个：段落之间需要呼吸，但不要空出半屏。
			if blank || len(out) == 0 {
				continue
			}
			blank = true
			out = append(out, "")
			continue
		}
		blank = false
		out = append(out, ln)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// pageTitle 依次取 document.title、og:title、首个 h1，都拿不到就返回空串
// （调用方用域名兜底）。
func pageTitle(root *xhtml.Node) string {
	if t := findTitleNode(root); t != "" {
		return t
	}
	if t := findMeta(root, "og:title"); t != "" {
		return t
	}
	return findFirstH1(root)
}

func findTitleNode(n *xhtml.Node) string {
	if n.Type == xhtml.ElementNode && n.Data == "title" {
		var sb strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.TextNode {
				sb.WriteString(c.Data)
			}
		}
		return strings.Join(strings.Fields(sb.String()), " ")
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if t := findTitleNode(c); t != "" {
			return t
		}
	}
	return ""
}

func findMeta(n *xhtml.Node, property string) string {
	if n.Type == xhtml.ElementNode && n.Data == "meta" {
		var key, content string
		for _, a := range n.Attr {
			switch strings.ToLower(a.Key) {
			case "property", "name":
				key = strings.ToLower(a.Val)
			case "content":
				content = a.Val
			}
		}
		if key == property && content != "" {
			return strings.Join(strings.Fields(content), " ")
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if t := findMeta(c, property); t != "" {
			return t
		}
	}
	return ""
}

func findFirstH1(n *xhtml.Node) string {
	if n.Type == xhtml.ElementNode && n.Data == "h1" {
		var sb strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.TextNode {
				sb.WriteString(c.Data)
			}
		}
		return strings.Join(strings.Fields(sb.String()), " ")
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if t := findFirstH1(c); t != "" {
			return t
		}
	}
	return ""
}

// firstLineTitle 给纯文本用：第一行短的非空文本当标题，否则返回空串。
func firstLineTitle(s string) string {
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		return clipRunes(ln, 80)
	}
	return ""
}

// clipRunes 按字符截断，不按字节：中文按字节切会切出半个字。
// 截断原语共用 textutil；这里只接业务提示语并去掉截断处的尾随空白。
func clipRunes(s string, max int) string {
	cut := textutil.TruncateRunesWithSuffix(s, max, "")
	if cut == s {
		return s
	}
	return strings.TrimSpace(cut) + "\n\n…（正文过长，已截断）"
}
