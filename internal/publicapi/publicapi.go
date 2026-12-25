// Package publicapi 免 key 公共数据接口的统一抓取入口：热搜榜、每日一言、
// 今日诗词、holiday-cn 假期表都从这里发请求。
//
// 为什么统一放在这里而不是各包自己写 HTTP：这些接口和天气一样不能走 WebView2 的
// fetch（WebView2 跟随 WinINET 系统代理，用户机器上常见「ProxyEnable=1 但本地代理
// 端口没起」，前端所有外部请求都会超时）。Go 侧统一「先直连、机器上确实配了代理
// 再补一次代理兜底」的顺序，与 internal/weather 的实测结论一致：国内直连可达的源
// （fastly.jsdelivr.net、api.zhihu.com 等）1s 内返回；配了代理的机器走兜底那一跳。
package publicapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"quickdock/internal/env"
	"quickdock/internal/httpget"
)

const (
	// perCallTimeout 单次请求超时。这些接口都是轻量 JSON，2.5s 不够就说明网络有问题，
	// 卡片会显示失败态让用户手动重试，不值得让页面等更久。
	perCallTimeout = 2500 * time.Millisecond
	// totalTimeout 一次调用（直连 + 可选的代理兜底）的总预算。
	totalTimeout = 6 * time.Second
	// maxBodyBytes 响应体上限。热搜/假期表最大也就几百 KB，256KB 足够。
	maxBodyBytes = 256 << 10
)

// browsersUA 带浏览器样子的 UA。部分接口（知乎 / 百度）会对非浏览器 UA 返回
// 403 或空响应，伪装成普通浏览器请求是这类公开 JSON 端点的惯例。
const browsersUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"

// directHTTP 显式不走代理（Transport.Proxy 为 nil 时不会读环境变量），
// 与 internal/weather 的客户端同参数：TLS 与响应头超时必须小于 client Timeout，
// 否则日志看不出卡在哪一步。
var directHTTP = &http.Client{
	Timeout: perCallTimeout,
	Transport: &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   2 * time.Second,
		ResponseHeaderTimeout: 2 * time.Second,
	},
}

// proxyHTTP 走环境变量 / WinINET 系统代理，只在直连彻底不通时兜底。
var proxyHTTP = &http.Client{Timeout: perCallTimeout, Transport: env.ProxyTransport()}

// GetJSON 直连优先抓 JSON，机器上配了代理时再补一次代理兜底。
// ua 留空时用浏览器 UA（绝大多数公共接口都要求看起来像浏览器）。
// headers 可选（如 Referer）。错误统一包一层便于日志定位来源。
func GetJSON(rawURL string, out any, ua string, headers map[string]string) error {
	ctx, cancel := context.WithTimeout(context.Background(), totalTimeout)
	defer cancel()

	if strings.TrimSpace(ua) == "" {
		ua = browsersUA
	}

	clients := []*http.Client{directHTTP}
	if env.HasProxy() {
		clients = append(clients, proxyHTTP)
	}

	err := httpget.GetJSON(ctx, rawURL, out, httpget.Options{
		Clients:   clients,
		UserAgent: ua,
		Headers:   headers,
		MaxBytes:  maxBodyBytes,
	})
	if err != nil {
		return fmt.Errorf("公共接口不可达（直连与代理均未成功）: %w", err)
	}
	return nil
}
