package mcp

// 批量核对工具：一次调用内并发查完监控与环境，只回异常与结论。
//
// 存在的理由：单查工具（monitor_list / env_list）会把几十上百条正常记录全塞进
// 模型上下文，而「批量核对」真正要看的往往只有异常那几条。把并发采集与过滤
// 放在 Go 这一侧，模型一次往返就能拿到结论，不新增脚本执行权限。

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"quickdock/internal/db"
	envengine "quickdock/internal/env"
	mcpsrv "quickdock/internal/mcp"
)

// aiBatchTemplatesKey 保存的只读批查模板：名称 → 要核对的域列表。
// 用 qd_ 前缀走 app_state，与审批规则同一处存放。
const aiBatchTemplatesKey = "qd_ai_batch_templates"

var batchDomains = map[string]bool{"monitor": true, "env": true}

func registerBatchTools(s *MCPService, r *toolRegistrar) {
	r.add(func(args map[string]any) (any, error) {
		return runBatchHealthCheck(s, args)
	}, mcpsrv.LevelRead, "batch_health_check",
		"批量核对监控与环境运行状态：一次并发查完，只返回异常项（挂掉/停用的监控、未运行的服务）与各域总数，正常项不占篇幅。"+
			"回答「整体巡检一下」「有哪些服务或监控不正常」先用这个，需要某一条的详情再调 monitor_list / env_status。\n"+
			"可保存并重跑固定的核对范围：domains 选 monitor/env 子集（默认全查），saveAs 保存为模板，template 按名重跑，"+
			"listTemplates 列出模板，deleteTemplate 删除模板",
		[]string{},
		map[string]any{
			"domains":        mcpsrv.Str("可选：要核对的域，monitor / env；不传则全查"),
			"saveAs":         mcpsrv.Str("可选：把当前 domains 保存为这个模板名"),
			"template":       mcpsrv.Str("可选：按模板名重跑（domains 以模板为准）"),
			"listTemplates":  mcpsrv.Str("可选：传 true 列出已保存的模板"),
			"deleteTemplate": mcpsrv.Str("可选：删除指定模板名"),
		})
}

// runBatchHealthCheck 解析模板与域，再并发采集选定域。
func runBatchHealthCheck(s *MCPService, args map[string]any) (any, error) {
	tpls := loadBatchTemplates(s)
	if batchBool(args, "listTemplates") {
		return map[string]any{"templates": batchTemplateNames(tpls)}, nil
	}
	if name := strings.TrimSpace(mcpsrv.Arg(args, "deleteTemplate")); name != "" {
		if _, ok := tpls[name]; !ok {
			return nil, fmt.Errorf("找不到批量核对模板 %q（可用：%s）", name, strings.Join(batchTemplateNames(tpls), "、"))
		}
		delete(tpls, name)
		if err := saveBatchTemplates(s, tpls); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": name}, nil
	}

	domains, err := parseBatchDomains(args["domains"])
	if err != nil {
		return nil, err
	}
	if name := strings.TrimSpace(mcpsrv.Arg(args, "template")); name != "" {
		saved, ok := tpls[name]
		if !ok {
			return nil, fmt.Errorf("找不到批量核对模板 %q（可用：%s）", name, strings.Join(batchTemplateNames(tpls), "、"))
		}
		domains = batchDomainSet(saved)
	}
	if saveAs := strings.TrimSpace(mcpsrv.Arg(args, "saveAs")); saveAs != "" {
		tpls[saveAs] = batchDomainList(domains)
		if err := saveBatchTemplates(s, tpls); err != nil {
			return nil, err
		}
	}

	var mon, env map[string]any
	var wg sync.WaitGroup
	if domains["monitor"] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mon = batchMonitorIssues(s)
		}()
	}
	if domains["env"] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env = batchEnvIssues(s)
		}()
	}
	wg.Wait()
	out := map[string]any{}
	if domains["monitor"] {
		out["monitors"] = mon
	}
	if domains["env"] {
		out["env"] = env
	}
	return out, nil
}

func batchBool(args map[string]any, key string) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	}
	return false
}

// parseBatchDomains 支持数组与逗号分隔字符串；空表示全查。
func parseBatchDomains(raw any) (map[string]bool, error) {
	out := map[string]bool{}
	var items []string
	switch v := raw.(type) {
	case nil:
	case string:
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				items = append(items, s)
			}
		}
	case []any:
		for _, it := range v {
			if s, ok := it.(string); ok {
				items = append(items, strings.TrimSpace(s))
			}
		}
	case []string:
		items = append(items, v...)
	default:
		return nil, fmt.Errorf("domains 格式不对：请用 monitor / env 数组或逗号分隔字符串")
	}
	for _, d := range items {
		d = strings.ToLower(strings.TrimSpace(d))
		if !batchDomains[d] {
			return nil, fmt.Errorf("未知的核对域 %q，可用：monitor、env", d)
		}
		out[d] = true
	}
	if len(out) == 0 {
		out["monitor"], out["env"] = true, true
	}
	return out, nil
}

func batchDomainSet(list []string) map[string]bool {
	out := map[string]bool{}
	for _, d := range list {
		d = strings.ToLower(strings.TrimSpace(d))
		if batchDomains[d] {
			out[d] = true
		}
	}
	if len(out) == 0 {
		out["monitor"], out["env"] = true, true
	}
	return out
}

func batchDomainList(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

func loadBatchTemplates(s *MCPService) map[string][]string {
	out := map[string][]string{}
	if s == nil || s.App == nil || s.App.DB == nil {
		return out
	}
	raw, err := s.App.DB.GetSetting(aiBatchTemplatesKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func saveBatchTemplates(s *MCPService, tpls map[string][]string) error {
	if s == nil || s.App == nil || s.App.DB == nil {
		return fmt.Errorf("数据库未就绪，无法保存模板")
	}
	raw, err := json.Marshal(tpls)
	if err != nil {
		return err
	}
	return s.App.DB.SetSetting(aiBatchTemplatesKey, string(raw))
}

func batchTemplateNames(tpls map[string][]string) []string {
	names := make([]string, 0, len(tpls))
	for name := range tpls {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// batchMonitorIssues 异常口径与 monitor_list 的 onlyAbnormal 一致：up 且启用算正常。
func batchMonitorIssues(s *MCPService) map[string]any {
	if s.Monitor == nil {
		return map[string]any{"error": "监控服务未初始化"}
	}
	res := s.Monitor.ListMonitors()
	if res.Code != 0 {
		return map[string]any{"error": res.Msg}
	}
	list, _ := res.Data.([]db.Monitor)
	issues := make([]map[string]any, 0)
	for _, m := range list {
		if m.LastStatus == "up" && m.Enabled {
			continue
		}
		row := map[string]any{
			"id":      m.ID,
			"name":    m.Name,
			"status":  m.LastStatus,
			"enabled": m.Enabled,
		}
		if m.LastError != "" {
			row["lastError"] = mcpsrv.TruncateRunes(m.LastError, 200)
		}
		if m.MaintenanceUntil > 0 {
			row["maintenanceUntil"] = m.MaintenanceUntil
		}
		if m.CertExpiresAt > 0 {
			row["certExpiresAt"] = m.CertExpiresAt
		}
		issues = append(issues, row)
	}
	return map[string]any{"total": len(list), "abnormal": len(issues), "issues": issues}
}

// batchEnvIssues 只核对「装了且支持服务」的运行时：没装或不支持服务不算异常。
func batchEnvIssues(s *MCPService) map[string]any {
	if s.App == nil || s.App.Env == nil {
		return map[string]any{"error": errEnvUninitialized.Error()}
	}
	list := s.App.Env.List()
	issues := make([]map[string]any, 0)
	checked := 0
	for _, rt := range list {
		if !rt.HasService || len(rt.Installed) == 0 {
			continue
		}
		checked++
		st, err := s.App.Env.Status(envengine.Runtime(rt.ID), rt.Installed[0].Version)
		if err == nil && st.Running {
			continue
		}
		row := map[string]any{"id": rt.ID, "name": rt.Name, "running": false}
		if err != nil {
			row["error"] = err.Error()
		}
		issues = append(issues, row)
	}
	return map[string]any{"total": len(list), "checked": checked, "abnormal": len(issues), "issues": issues}
}
