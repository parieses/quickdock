// Package netactivity 网络活动面板的数据来源。
//
// 两块数据，语义不同，不要混：
//   - Snapshot：QuickDock **自己**的后台外发，域名是准确的（请求发起时就知道 host）；
//   - Connections：**整机**此刻的连接快照，只能看到 IP 与端口，看不到 URL。
//
// 前者回答「你有没有偷偷联网」，后者回答「这台机器上还有谁在联网」。
package netactivity

import (
	"errors"
	"net"

	"quickdock/internal/netlog"
	"quickdock/internal/netstat"
	"quickdock/services"
)

// Service 网络活动门面。
type NetActivityService struct {
	App *services.AppService
}

func NewNetActivityService(app *services.AppService) *NetActivityService {
	return &NetActivityService{App: app}
}

// Snapshot QuickDock 后台模块的外发记录（按域 + 主机聚合，次数多的在前）。
func (s *NetActivityService) Snapshot() *services.ApiResult {
	return services.Ok(map[string]any{"entries": netlog.Snapshot()})
}

// Clear 清空记录。
//
// 存在的意义不是「清理磁盘」（本来就不落盘），而是让用户可以做一次
// 可验证的实验：清空 → 等一会儿 → 看还有没有新记录。
func (s *NetActivityService) Clear() *services.ApiResult {
	netlog.Clear()
	return services.Ok(nil)
}

// Connections 整机连接快照。
//
// includeSystem 为 false 时滤掉两类噪音：PID 0/4 的内核与 System 连接
// （HTTP.sys 会把大量流量归到 PID 4，对用户没有指认价值），以及本机回环连接
// （自己连自己，开着几十条，淹没有意义的行）。
func (s *NetActivityService) Connections(includeSystem bool) *services.ApiResult {
	all, err := netstat.Snapshot()
	if err != nil {
		if errors.Is(err, netstat.ErrUnsupported) {
			// 用 Ok + unsupported 而不是 Fail：前端要能显示「本平台不支持」
			// 这句说明，而不是弹一个看起来像故障的错误。
			return services.Ok(map[string]any{
				"connections": []netstat.Conn{},
				"unsupported": true,
				"total":       0,
			})
		}
		return services.Fail(err)
	}
	out := all
	if !includeSystem {
		out = filterNoise(all)
	}
	return services.Ok(map[string]any{
		"connections": out,
		"unsupported": false,
		"total":       len(all),
		"hidden":      len(all) - len(out),
	})
}

// filterNoise 去掉内核连接与本机回环。
func filterNoise(in []netstat.Conn) []netstat.Conn {
	out := make([]netstat.Conn, 0, len(in))
	for _, c := range in {
		if c.PID == 0 || c.PID == 4 {
			continue
		}
		// 只看远端：本地是回环但远端是公网（很少见）要保留，
		// 反过来（远端回环）就是纯本机通信。
		if c.Remote != "" && isLoopback(c.Remote) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func isLoopback(addr string) bool {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
