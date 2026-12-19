// Package linkcheck 书签 / 网页条目的存活探测。
//
// 只做一件事：给一个 URL，回一个可持久化的状态码。判定口径刻意保守——
// 只有明确的「服务端说没有」才叫死链，反爬与限流单独成一类，否则整库收藏
// 会被误报成一片红（大量站点对程序请求返回 403）。
package linkcheck

import (
	"bytes"
	"context"
	"crypto/fips140"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"quickdock/internal/netlog"
)

// Status 探测结果分类。前端按这几种上色，不再自己判 HTTP 码。
type Status string

const (
	StatusOK      Status = "ok"      // 2xx
	StatusMoved   Status = "moved"   // 发生了跨域/跨路径跳转，原始地址实际已失效
	StatusBroken  Status = "broken"  // 404 / 410：确实是死链
	StatusBlocked Status = "blocked" // 401 / 403 / 429 / 451：反爬或需登录
	StatusError   Status = "error"   // 5xx、DNS 失败、连接被拒
	StatusTimeout Status = "timeout" // 超时
)

// Result 一次探测的结果，字段与 item_health 表列一一对应。
type Result struct {
	Status      Status
	Code        int
	FinalURL    string
	Err         string
	ContentHash string
}

// timeout 单次探测上限。10 秒是「慢站点也能救回来」与「上千条不至于跑一小时」的折中。
const timeout = 10 * time.Second

// hashLimit 只摘要正文前 256 KB。
//
// 判断「页面内容变没变」不需要全文：头部包含标题、导航与主体开头，改版必然命中。
// 全量读会为了几百条收藏拉出几百 MB 流量。
const hashLimit = 256 << 10

// digestRunes 参与摘要的正文文本上限（字符，不是字节：UTF-8 中文一字符三字节，
// 按字节截断会把一个汉字切成两半，摘要随编码位置漂移）。
const digestRunes = 64 << 10

// 需要整块剥掉的噪声标签：脚本、样式、无脚本回退内容。
//
// 以前用三个正则（噪声块 → 注释 → 标签）对整份响应体反复做 ReplaceAllString：
// 每趟都拷贝一份 256KB 字符串，加 strings.Fields/[]rune 再来两份。实测一轮书签
// 全量检查（556 条）累计分配 1.2GB，占整进程 53 分钟全部堆分配的 47%。
// 现在按字节单趟扫描，边扫边写规范化后的正文，不再产生整份副本。
var noiseTags = [][]byte{[]byte("script"), []byte("style"), []byte("noscript")}

// textDigest 计算「可读正文」的摘要，而不是原始 HTML 的摘要。
//
// 直接对响应体做 sha256 会在每一轮都命中「内容已变化」：现代页面的 head 里
// 有 CSRF token、nonce、内联 JSON 与构建时随机生成的 class 名，每次请求都不同。
// 实测一份 556 条的收藏里有 201 条每轮都报变化，通知中心被瞬间刷满——
// 这种告警等于没有，还会把真变化埋掉。
//
// 所以先剥脚本/样式/注释，再去掉全部标签只留文本节点，折叠空白后取前 64K 字符。
// 代价是「只改了图片或链接、正文没动」不再算变化（本来也不该叫内容变化），
// 换来的是「正文真的换了文字才报」。纯 JS 渲染、剥完没有文本的页面返回空串，
// 调用方按「没有基线」处理，不会误报。
func textDigest(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	// 规范化只留文本，通常远小于原文；给一个保守的初始容量，避免大页面白占几十 KB
	initCap := len(body) / 8
	if initCap > 16<<10 {
		initCap = 16 << 10
	}
	out := make([]byte, 0, initCap+16)
	pendingSpace, runes := false, 0
	i := 0
	for i < len(body) {
		if body[i] == '<' {
			if next, ok := skipMarkup(body, i); ok {
				if len(out) > 0 {
					pendingSpace = true
				}
				i = next
				continue
			}
			// 没找到闭合 '>' 的 '<' 按普通文本保留（与旧正则 <[^>]*> 不匹配时一致）
		}
		r, size := utf8.DecodeRune(body[i:])
		if r == utf8.RuneError && size == 1 {
			// 旧实现先转 []rune，非法字节会被换成 U+FFFD；摘要口径保持一致
			r = utf8.RuneError
		}
		i += size
		if unicode.IsSpace(r) {
			if len(out) > 0 {
				pendingSpace = true
			}
			continue
		}
		if pendingSpace {
			out = append(out, ' ')
			pendingSpace = false
			// 分隔空格也算进 digestRunes 上限：旧口径是对 join 后的整串 r[:digestRunes] 截断
			runes++
			if runes >= digestRunes {
				break
			}
		}
		out = utf8.AppendRune(out, r)
		runes++
		if runes >= digestRunes {
			break
		}
	}
	// 文本太少说明只是个骨架（SPA 首屏、跳转页、纯图页）：不给基线，
	// 否则它们每轮都算「变了」——正是这条通知最没有信息量的来源。
	if runes < 16 {
		return ""
	}
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:])
}

// skipMarkup 从 body[i]=='<' 处识别并跳过一段标记：注释、噪声块或普通标签。
// 返回跳过后的下标；ok 为 false 表示不是可识别的标记（'<' 按字面文本处理）。
func skipMarkup(body []byte, i int) (int, bool) {
	// HTML 注释 <!-- ... -->（非贪婪，到第一个 --> 为止）
	if bytes.HasPrefix(body[i:], []byte("<!--")) {
		if j := bytes.Index(body[i+4:], []byte("-->")); j >= 0 {
			return i + 4 + j + 3, true
		}
		// 未闭合的注释退回按普通标签处理（旧正则顺序下的实际行为）
	}
	// 噪声块 <script|style|noscript ...> ... </name>：整块跳过，内容不进摘要
	if next, ok := skipNoiseBlock(body, i); ok {
		return next, true
	}
	// 普通标签 <...>（可跨行，到第一个 '>'）
	if j := bytes.IndexByte(body[i+1:], '>'); j >= 0 {
		return i + 1 + j + 1, true
	}
	return i, false
}

// skipNoiseBlock 识别 <script|style|noscript ...> ... </对应标签>。
// 只有闭合标签存在时才整块跳过；否则返回 false，让开标签按普通标签剥掉、
// 内容仍按文本参与摘要（与旧正则非贪婪匹配失败时的行为一致）。
func skipNoiseBlock(body []byte, i int) (int, bool) {
	for _, name := range noiseTags {
		j := i + 1 + len(name)
		if j > len(body) || !bytes.EqualFold(body[i+1:j], name) {
			continue
		}
		// 标签名后必须紧跟空白、'>' 或 '/'，避免把 <scripture> 误认成 <script>
		if j < len(body) {
			switch body[j] {
			case ' ', '\t', '\r', '\n', '\f', '/', '>':
			default:
				continue
			}
		}
		gt := bytes.IndexByte(body[j:], '>')
		if gt < 0 {
			return 0, false
		}
		contentStart := j + gt + 1
		closeTag := make([]byte, 0, len(name)+3)
		closeTag = append(closeTag, '<', '/')
		closeTag = append(closeTag, name...)
		closeTag = append(closeTag, '>')
		if k := indexFold(body[contentStart:], closeTag); k >= 0 {
			return contentStart + k + len(closeTag), true
		}
		// 没有闭合标签：按普通标签处理，内容仍按文本参与摘要
		return 0, false
	}
	return 0, false
}

// indexFold 大小写不敏感地查找 sep 在 b 中首次出现的位置（只对 ASCII 标记用）。
func indexFold(b, sep []byte) int {
	for off := 0; off+len(sep) <= len(b); {
		k := bytes.IndexByte(b[off:], sep[0])
		if k < 0 {
			return -1
		}
		idx := off + k
		if idx+len(sep) <= len(b) && bytes.EqualFold(b[idx:idx+len(sep)], sep) {
			return idx
		}
		off = idx + 1
	}
	return -1
}

// userAgent 用真实浏览器 UA。
//
// 用 Go 默认 UA 会被大量站点直接 403（Cloudflare、各类 WAF），
// 结果就是把好链接全标成「反爬」。这里声明自己是普通浏览器，不做任何隐藏。
const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Check 探测单个 URL。deep 为真时顺带算正文摘要（供「内容已变化」判断）。
//
// 只发 GET 不发 HEAD：不少站点（含 GitHub 部分路径）对 HEAD 回 405/403，
// 会凭空造出一批「死链」。GET 拿到的状态码才是用户点开链接时看到的结果。
func Check(ctx context.Context, rawURL string, deep bool) Result {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Result{Status: StatusError, Err: "不是有效的 http/https 地址"}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Result{Status: StatusError, Err: err.Error()}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := clientFor(u).Do(req)
	if err != nil {
		return classifyErr(ctx, err)
	}
	defer resp.Body.Close()

	res := Result{Code: resp.StatusCode, FinalURL: resp.Request.URL.String()}

	if deep {
		// 摘要口径见 textDigest：只算可读正文，不算原始 HTML。
		if body, e := io.ReadAll(io.LimitReader(resp.Body, hashLimit)); e == nil {
			res.ContentHash = textDigest(body)
		}
	} else {
		// 不读正文也要把连接收干净，否则连接池里全是半截连接
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	}

	res.Status = classifyCode(resp.StatusCode)
	if res.Status == StatusOK && isMoved(u, resp.Request.URL) {
		res.Status = StatusMoved
	}
	return res
}

// checkRedirect 限制总重定向次数：超过 8 跳且不是正常跟到终点，按失败处理。
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 8 {
		return http.ErrUseLastResponse
	}
	return nil
}

// httpClient 复用连接、限制重定向，用于普通域名站点（证书链验证走缓存）。
//
// 不设 Transport 超时，超时统一由 context 控制（同一份配置同时管 DNS、连接、
// 读取三段），避免两个超时互相遮盖导致「到底卡在哪一段」说不清。
var httpClient = &http.Client{
	// 挂 netlog：书签死链探测是用户最容易感知为「后台偷偷联网」的一条，
	// 每小时一遍全量请求，面板上必须能看到它连了哪些站点。
	Transport:     netlog.Wrap(netlog.BookmarkHealth, newCheckTransport()),
	CheckRedirect: checkRedirect,
}

// ipHostClient 用于 IP 直连的地址：TLS 库对 IP 不做 SNI，VerifyConnection 拿不到
// 主机名，不能套用按主机名缓存的验证（否则无从校验 IP SAN），退回标准完整校验。
var ipHostClient = &http.Client{
	Transport:     netlog.Wrap(netlog.BookmarkHealth, newIPCheckTransport()),
	CheckRedirect: checkRedirect,
}

// newCheckTransport 给书签检查单独建一份传输配置（不污染全局 http.DefaultTransport）：
//   - 同一主机可能在 6 个 worker 里同时被查，默认每主机只留 2 条空闲连接，
//     多出来的连接每次都要重新握手，因此放宽到与并发一致；
//   - 证书链验证按 (主机名, 叶子证书) 记忆化，见 certcache.go。FIPS 模式下
//     标准库还会做额外的链过滤，这时不接管校验，退回默认完整验证。
func newCheckTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 6
	if !fips140.Enabled() {
		tr.TLSClientConfig = &tls.Config{
			// 不跳过校验：标准库的校验挪到 VerifyConnection 里手动做等价验证
			InsecureSkipVerify: true,
			VerifyConnection:   bookmarkVerifier.verify,
			ClientSessionCache: tls.NewLRUClientSessionCache(512),
		}
	}
	return tr
}

// newIPCheckTransport 给 IP 直连地址用的标准校验传输（不接管证书验证）。
func newIPCheckTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = 6
	return tr
}

// clientFor 按目标主机选择传输：域名站点走证书验证缓存，IP 直连走标准校验。
func clientFor(u *url.URL) *http.Client {
	if net.ParseIP(u.Hostname()) != nil {
		return ipHostClient
	}
	return httpClient
}

func classifyCode(code int) Status {
	switch {
	case code >= 200 && code < 300:
		return StatusOK
	case code == http.StatusUnauthorized, code == http.StatusForbidden,
		code == http.StatusTooManyRequests, code == http.StatusUnavailableForLegalReasons:
		return StatusBlocked
	case code == http.StatusNotFound, code == http.StatusGone:
		return StatusBroken
	case code >= 400 && code < 500:
		return StatusError
	case code >= 500:
		return StatusError
	default:
		// 3xx 且未跟到终点（重定向次数超限或 Location 缺失）
		return StatusError
	}
}

func classifyErr(ctx context.Context, err error) Result {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{Status: StatusTimeout, Err: "请求超时"}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return Result{Status: StatusTimeout, Err: "连接超时"}
	}
	msg := err.Error()
	// 只保留可读的那一段：Go 的 url.Error 会把完整 URL 和操作名都拼进去，
	// 存库后前端列表里一行能占到两屏。
	if i := strings.LastIndex(msg, ": "); i >= 0 && i+2 < len(msg) {
		msg = msg[i+2:]
	}
	return Result{Status: StatusError, Err: msg}
}

// isMoved 判断是否发生了「有意义」的跳转。
//
// 仅协议升级 / 补 www / 补尾斜杠（http→https、a.com→www.a.com、a.com→a.com/）
// 不算——那是站点常规做法，收藏依旧有效。只有主机或路径真的变了才提示用户更新地址。
func isMoved(orig, final *url.URL) bool {
	if orig == nil || final == nil {
		return false
	}
	a := strings.TrimPrefix(strings.TrimPrefix(orig.Host, "www."), "m.")
	b := strings.TrimPrefix(strings.TrimPrefix(final.Host, "www."), "m.")
	if a != b {
		return true
	}
	return strings.TrimSuffix(orig.Path, "/") != strings.TrimSuffix(final.Path, "/")
}

// Label 状态的中文短标签。放引擎侧是因为前端 i18n 需要 key 而不是中文，
// 这里只用于日志与导出。
func (s Status) Label() string {
	switch s {
	case StatusOK:
		return "正常"
	case StatusMoved:
		return "地址已变"
	case StatusBroken:
		return "死链"
	case StatusBlocked:
		return "无法访问"
	case StatusTimeout:
		return "超时"
	default:
		return "异常"
	}
}

func (r Result) String() string {
	return fmt.Sprintf("%s(%d)", r.Status.Label(), r.Code)
}
