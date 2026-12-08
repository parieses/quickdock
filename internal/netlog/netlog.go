// Package netlog 记录「QuickDock 自己的后台模块都连了哪些域名」。
//
// 存在的理由：定位写着「全离线」，而代码里有十几处网络出口（RSS 抓取、
// 死链探测、监控探针、更新检查…）。用户无法验证某个后台请求是否正在外发，
// 就只能选择相信——把信任变成可见状态，比再写一段说明文档有用。
//
// 刻意只在内存里留最近 512 条、不落盘：
//   - 落盘会让这个面板本身变成一个新的泄露面（谁连过哪个内网地址）；
//   - 历史曲线对「我现在被谁连出去了」这个问题没有增量的回答能力。
//
// 覆盖范围只限「后台自主发起」的四类。AI 对话、下载器、OCR 模型下载都是
// 用户显式点击才发起的，把它们混进来会让统计变成噪音，也会让用户误以为
// 应用在偷偷联网。
package netlog

import (
	"net/http"
	"sort"
	"sync"
	"time"
)

// Domain 功能域。取值与 module.ID 一致，前端据此把「禁用联网」接回模块开关。
type Domain string

const (
	Feed           Domain = "feed"
	BookmarkHealth Domain = "bookmarkHealth"
	Monitor        Domain = "monitor"
	Update         Domain = "update"
	// Env 环境管理的版本列表 / 资源摘要 / 源体检这类只读元数据请求。
	// 不包括下载安装包：那是用户点出来的、流量以 MB 计，混进来会让
	// 「后台模块外发」里出现几十 MB 的字节数，用户会以为在后台偷跑下载。
	Env Domain = "env"
)

// ringSize 环形缓冲容量。四类模块的请求频率都很低（分钟级），
// 512 条足够覆盖最近几小时，再多也没有排查价值。
const ringSize = 512

// Entry 一次请求。
type Entry struct {
	Domain Domain
	Host   string // 不含端口
	At     time.Time
	Status int
	Err    string
	Bytes  int64
}

// Agg 按「域 + 主机」聚合后的展示行。
type Agg struct {
	Domain     Domain `json:"domain"`
	Host       string `json:"host"`
	Count      int    `json:"count"`
	LastAt     string `json:"lastAt"`
	LastStatus int    `json:"lastStatus"`
	LastError  string `json:"lastError"`
	Bytes      int64  `json:"bytes"`
}

var (
	mu    sync.Mutex
	buf   [ringSize]Entry
	next  int
	count int
)

func record(e Entry) {
	mu.Lock()
	buf[next] = e
	next = (next + 1) % ringSize
	if count < ringSize {
		count++
	}
	mu.Unlock()
}

// Snapshot 返回按「域 + 主机」聚合的视图，次数多的排前面。
func Snapshot() []Agg {
	mu.Lock()
	items := make([]Entry, 0, count)
	for i := 0; i < count; i++ {
		// 从最旧的一条开始读，这样同一主机的 LastAt 自然落在最后一条上。
		idx := (next - count + i + ringSize) % ringSize
		items = append(items, buf[idx])
	}
	mu.Unlock()

	type key struct {
		domain Domain
		host   string
	}
	agg := make(map[key]*Agg, len(items))
	order := make([]key, 0, len(items))
	for _, e := range items {
		k := key{e.Domain, e.Host}
		cur, ok := agg[k]
		if !ok {
			cur = &Agg{Domain: e.Domain, Host: e.Host}
			agg[k] = cur
			order = append(order, k)
		}
		cur.Count++
		cur.LastAt = e.At.Format("2006-01-02 15:04:05")
		cur.LastStatus = e.Status
		cur.LastError = e.Err
		cur.Bytes += e.Bytes
	}

	out := make([]Agg, 0, len(order))
	for _, k := range order {
		out = append(out, *agg[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		return out[i].Count > out[j].Count
	})
	return out
}

// Clear 清空记录。用户点「清空」时用：让「从现在起它还连不连」变得可验证。
func Clear() {
	mu.Lock()
	next, count = 0, 0
	buf = [ringSize]Entry{}
	mu.Unlock()
}

// recorder 包在 RoundTripper 外面记录一次请求。
type recorder struct {
	domain Domain
	inner  http.RoundTripper
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := r.inner.RoundTrip(req)
	host := ""
	if req.URL != nil {
		host = req.URL.Hostname()
	}
	e := Entry{Domain: r.domain, Host: host, At: start}
	if err != nil {
		e.Err = err.Error()
	} else if resp != nil {
		e.Status = resp.StatusCode
		if resp.ContentLength > 0 {
			e.Bytes = resp.ContentLength
		}
	}
	record(e)
	return resp, err
}

// Wrap 给一个 Transport 加上记录。各模块只包一次即可——
// 重复包同一层会记两遍，面板上的次数会翻倍。
func Wrap(domain Domain, rt http.RoundTripper) http.RoundTripper {
	if rt == nil {
		rt = http.DefaultTransport
	}
	return &recorder{domain: domain, inner: rt}
}
