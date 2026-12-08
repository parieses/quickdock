// Package monitor 网站监控服务
// 承载原 AppService 的监控 CRUD/统计领域方法（创建/启停/日志/统计）。
// 常驻检测循环（monitor_checker.go）保留在宿主，本门面仅做配置与手动触发。
package monitor

import (
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/validators"
	"quickdock/services"
)

// MonitorService 承载监控领域方法。
// App 回指宿主 AppService：DB 为宿主导出字段；检测循环唤醒/单次检测经宿主转发。
type MonitorService struct {
	App *services.AppService
}

// NewMonitorService 创建监控门面服务，App 为宿主服务引用。
func NewMonitorService(app *services.AppService) *MonitorService {
	return &MonitorService{App: app}
}

// dbOK 检查宿主 DB 是否就绪（原 AppService.dbOK 的包内副本）
func (s *MonitorService) dbOK() *services.ApiResult {
	return services.CheckDB(s.App.DB)
}

// validateContentMatch 在保存前预编译校验正则，尽早暴露非法模式
func validateContentMatch(m db.Monitor) *services.ApiResult {
	// changed 模式不含模式串：它比的是相邻两次的正文摘要，不需要关键字。
	if m.ContentMatchType == "changed" {
		return nil
	}
	if m.ContentMatchType == "regex" && m.ContentMatchPattern != "" {
		if _, err := regexp.Compile(m.ContentMatchPattern); err != nil {
			return services.FailMsg("正则语法错误：" + err.Error())
		}
	}
	return nil
}

// validateMonitorTarget 保存前校验探测目标，按 kind 分支。
//
// http 用原来的 URL 校验；其余五类不校验 URL（那列根本不参与探测），
// 而是校验各自的目标格式——错填的 host:port 不会在保存时报错，只会让这条监控
// 每轮都「连接失败」，用户看到的是"服务挂了"而不是"地址写错了"。
// DNS/ping 复用 services 导出的校验函数，保证保存期与运行期规则完全一致。
func validateMonitorTarget(m db.Monitor) *services.ApiResult {
	switch strings.ToLower(strings.TrimSpace(m.Kind)) {
	case "", db.MonitorKindHTTP:
		if err := validators.ValidateURL(strings.TrimSpace(m.URL)); err != nil {
			return services.Fail(err)
		}
	case db.MonitorKindTCP:
		target := strings.TrimSpace(m.Target)
		if target == "" {
			return services.FailMsg("TCP 探活需要填目标，如 127.0.0.1:3306（只填端口则默认本机）")
		}
		if !strings.Contains(target, ":") {
			target = "127.0.0.1:" + target
		}
		host, port, err := net.SplitHostPort(target)
		if err != nil || host == "" {
			return services.FailMsg("TCP 探活目标格式不对，应形如 127.0.0.1:3306")
		}
		if n, e := strconv.Atoi(port); e != nil || n <= 0 || n > 65535 {
			return services.FailMsg("TCP 探活端口无效：" + port)
		}
	case db.MonitorKindProcess:
		if strings.TrimSpace(m.Target) == "" {
			return services.FailMsg("进程探活需要填进程名，如 mysqld 或 nginx")
		}
	case db.MonitorKindCmd:
		if strings.TrimSpace(m.Target) == "" {
			return services.FailMsg("命令探活需要填要执行的命令")
		}
	case db.MonitorKindDNS:
		if err := services.ValidateDNSTarget(m.Target); err != nil {
			return services.Fail(err)
		}
	case db.MonitorKindPing:
		if err := services.ValidatePingTarget(m.Target); err != nil {
			return services.Fail(err)
		}
	default:
		return services.FailMsg("未知的探测类型：" + m.Kind)
	}
	return nil
}

// CreateMonitor 新建监控
func (s *MonitorService) CreateMonitor(m db.Monitor) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if v := validateContentMatch(m); v != nil {
		return v
	}
	if v := validateMonitorTarget(m); v != nil {
		return v
	}
	created, err := s.App.DB.CreateMonitor(&m)
	if err != nil {
		return services.Fail(err)
	}
	s.App.WakeMonitorChecker()
	return services.Ok(created)
}

// ListMonitors 列出全部监控
func (s *MonitorService) ListMonitors() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	ms, err := s.App.DB.ListMonitors()
	return services.Wrap(ms, err)
}

// UpdateMonitor 更新监控配置
func (s *MonitorService) UpdateMonitor(m db.Monitor) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if m.ID == "" {
		return services.FailMsg("监控 ID 不能为空")
	}
	if v := validateContentMatch(m); v != nil {
		return v
	}
	if v := validateMonitorTarget(m); v != nil {
		return v
	}
	if err := s.App.DB.UpdateMonitor(&m); err != nil {
		return services.Fail(err)
	}
	s.App.WakeMonitorChecker()
	return services.Ok(nil)
}

// DeleteMonitor 删除监控及其日志
func (s *MonitorService) DeleteMonitor(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.DeleteMonitor(id); err != nil {
		return services.Fail(err)
	}
	s.App.WakeMonitorChecker()
	return services.Ok(nil)
}

// SoftDeleteMonitor 软删：进回收站，可恢复。
func (s *MonitorService) SoftDeleteMonitor(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if strings.TrimSpace(id) == "" {
		return services.Fail(fmt.Errorf("参数不合法：id 不能为空"))
	}
	if err := s.App.DB.SoftDeleteMonitor(id); err != nil {
		return services.Fail(err)
	}
	s.App.WakeMonitorChecker()
	return services.Ok(nil)
}

// RestoreMonitor 从回收站恢复。
func (s *MonitorService) RestoreMonitor(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if strings.TrimSpace(id) == "" {
		return services.Fail(fmt.Errorf("参数不合法：id 不能为空"))
	}
	if err := s.App.DB.RestoreMonitor(id); err != nil {
		return services.Fail(err)
	}
	s.App.WakeMonitorChecker()
	return services.Ok(nil)
}

// ListDeletedMonitors 回收站列表。
func (s *MonitorService) ListDeletedMonitors() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	list, err := s.App.DB.ListDeletedMonitors()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(list)
}

// SetMonitorSort 拖拽排序。
func (s *MonitorService) SetMonitorSort(id string, sort int) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if strings.TrimSpace(id) == "" {
		return services.Fail(fmt.Errorf("参数不合法：id 不能为空"))
	}
	if err := s.App.DB.SetMonitorSort(id, sort); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// SetMonitorMaintenance 维护窗口：until=0 取消。
func (s *MonitorService) SetMonitorMaintenance(id string, until int64) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if strings.TrimSpace(id) == "" {
		return services.Fail(fmt.Errorf("参数不合法：id 不能为空"))
	}
	if err := s.App.DB.SetMonitorMaintenance(id, until); err != nil {
		return services.Fail(err)
	}
	s.App.WakeMonitorChecker()
	return services.Ok(nil)
}

// SetMonitorMute 告警静默：until=0 取消。
//
// 与 SetMonitorMaintenance 的区别必须记在名字旁边，否则很容易被当成同一个开关：
// 维护窗口 = 暂停探测（不写日志，图上留缺口）；静默 = 照常探测、照常记日志，
// 只是不弹气泡、不发 Webhook —— 凌晨备份那类「隔几分钟抖一下」的噪音应该用这个。
func (s *MonitorService) SetMonitorMute(id string, until int64) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if strings.TrimSpace(id) == "" {
		return services.Fail(fmt.Errorf("参数不合法：id 不能为空"))
	}
	if err := s.App.DB.SetMonitorMute(id, until); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// SetMonitorEnabled 启用/停用监控
func (s *MonitorService) SetMonitorEnabled(id string, enabled bool) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.SetMonitorEnabled(id, enabled); err != nil {
		return services.Fail(err)
	}
	s.App.WakeMonitorChecker()
	return services.Ok(nil)
}

// CheckMonitorNow 立即手动检测一次（不影响下次调度）
func (s *MonitorService) CheckMonitorNow(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	m, err := s.App.DB.GetMonitor(id)
	if err != nil {
		return services.Fail(err)
	}
	// 停用的监控不该"点了立即检测、结果什么都没说"：探针内部会直接返回空状态，
	// 前端把空串当错误显示，用户只看到一条空白错误条。
	if !m.Enabled {
		return services.FailMsg("该监控已停用，未执行检测")
	}
	status, summary := s.App.CheckOneMonitor(m)
	if status == "" {
		return services.FailMsg("检测未执行（监控已停用或数据不可用）")
	}
	if status != "up" {
		return services.FailMsg(summary)
	}
	return services.OkMsg(summary, summary)
}

// GetMonitorLogs 返回某监控最近 limit 条检测日志
func (s *MonitorService) GetMonitorLogs(id string, limit int) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	logs, err := s.App.DB.GetMonitorLogs(id, limit)
	return services.Wrap(logs, err)
}

// GetMonitorLogsSince 返回某监控 checked_ts >= sinceTs 的检测日志（时间范围切换用）
func (s *MonitorService) GetMonitorLogsSince(id string, sinceTs, limit int64) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	logs, err := s.App.DB.GetMonitorLogsSince(id, sinceTs, limit)
	return services.Wrap(logs, err)
}

// ClearMonitorLogs 清空某监控的检测日志
func (s *MonitorService) ClearMonitorLogs(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.ClearMonitorLogs(id); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// ListMonitorStats 汇总所有监控近 24h 在线率等指标
func (s *MonitorService) ListMonitorStats() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	stats, err := s.App.DB.ListMonitorStats()
	return services.Wrap(stats, err)
}

// MonitorManifest 监控项的导出/导入文件结构。
//
// 只带配置字段，运行态（last_status / consecutive_down / cert_expires_at /
// deleted_at / maintenance_until / mute_until / sort / created_at）一律不带：
// 换一台机器导入时，那些值要么是另一台机器的历史，要么是「已静默到某时刻」
// 这类过期意图，照搬到新环境只会让新监控一进来就状态错乱。
//
// version 留给将来兼容：现在只有 1，读到不认识的版本直接拒绝而不是猜。
type MonitorManifest struct {
	Version    int          `json:"version"`
	ExportedAt string       `json:"exportedAt"`
	Monitors   []db.Monitor `json:"monitors"`
}

// stripMonitorRuntime 抹掉运行态字段，只留「用户配置」。
func stripMonitorRuntime(m db.Monitor) db.Monitor {
	m.ID = ""
	m.LastStatus = ""
	m.LastCheckedAt = ""
	m.LastCheckedTs = 0
	m.LastLatencyMs = 0
	m.LastStatusCode = 0
	m.LastError = ""
	m.CertExpiresAt = 0
	m.LastCertWarned = 0
	m.ConsecutiveDown = 0
	m.Sort = 0
	m.CreatedAt = ""
	m.DeletedAt = ""
	m.MaintenanceUntil = 0
	m.MuteUntil = 0
	m.ContentHash = ""
	m.ContentChangedAt = 0
	return m
}

// MonitorsExport 导出全部监控项（不含回收站里的）。
func (s *MonitorService) MonitorsExport() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	list, err := s.App.DB.ListMonitors()
	if err != nil {
		return services.Fail(err)
	}
	out := make([]db.Monitor, 0, len(list))
	for _, m := range list {
		out = append(out, stripMonitorRuntime(m))
	}
	return services.Ok(MonitorManifest{
		Version:    1,
		ExportedAt: time.Now().Format(time.RFC3339),
		Monitors:   out,
	})
}

// MonitorsImport 导入监控项。同 (name, kind, url|target) 的条目跳过，不重复建。
//
// 逐条校验、逐条落库，单条失败不影响其它条目：导入一份几十条的文件，
// 因为其中一条 URL 写错就整体回滚，用户只能一个个猜哪条有问题。
// 返回 created / skipped / 失败明细，让页面能说清「进了几条、跳了几条、为什么」。
func (s *MonitorService) MonitorsImport(payload string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	var mf MonitorManifest
	if err := json.Unmarshal([]byte(payload), &mf); err != nil {
		return services.FailMsg("导入文件格式错误，不是有效的监控清单")
	}
	if mf.Version != 0 && mf.Version != 1 {
		return services.FailMsg(fmt.Sprintf("不支持的文件版本 %d", mf.Version))
	}
	if len(mf.Monitors) == 0 {
		return services.FailMsg("文件里没有监控项")
	}
	existing, err := s.App.DB.ListMonitors()
	if err != nil {
		return services.Fail(err)
	}
	// 指纹用 name + kind + 目标：同一个人在两台机器上可能有同名但不同目标的监控，
	// 那种不该被当成重复。
	seen := make(map[string]bool, len(existing))
	for _, m := range existing {
		seen[monitorFingerprint(m)] = true
	}
	var created, skipped int
	var failed []string
	for _, raw := range mf.Monitors {
		m := stripMonitorRuntime(raw)
		if strings.TrimSpace(m.Name) == "" {
			failed = append(failed, "（未命名条目）")
			continue
		}
		if v := validateContentMatch(m); v != nil {
			failed = append(failed, m.Name+": "+v.Msg)
			continue
		}
		if v := validateMonitorTarget(m); v != nil {
			failed = append(failed, m.Name+": "+v.Msg)
			continue
		}
		if fp := monitorFingerprint(m); seen[fp] {
			skipped++
			continue
		}
		if _, err := s.App.DB.CreateMonitor(&m); err != nil {
			failed = append(failed, m.Name+": "+err.Error())
			continue
		}
		created++
	}
	if created > 0 {
		s.App.WakeMonitorChecker()
	}
	return services.Ok(map[string]any{
		"created": created,
		"skipped": skipped,
		"failed":  failed,
	})
}

// monitorFingerprint 监控项的重复判定键。
func monitorFingerprint(m db.Monitor) string {
	target := strings.TrimSpace(m.URL)
	if strings.ToLower(strings.TrimSpace(m.Kind)) != "" && strings.ToLower(strings.TrimSpace(m.Kind)) != db.MonitorKindHTTP {
		target = strings.TrimSpace(m.Target)
	}
	return strings.TrimSpace(m.Name) + "\x00" + strings.ToLower(strings.TrimSpace(m.Kind)) + "\x00" + target
}
