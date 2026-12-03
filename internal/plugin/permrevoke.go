package plugin

import "fmt"

// 用户装后撤销的能力类别（与 manifest.permissions 的 JSON 键一致）。
// 枚举收在 internal：services 不能凭空传任意字符串进来，否则拼错的类别
// 会「撤销成功」但运行期不生效，用户以为关掉了其实没有。
const (
	PermNetwork     = "network"
	PermFilesystem  = "filesystem"
	PermClipboard   = "clipboard"
	PermShell       = "shell"
	PermProcess     = "process"
	PermProcessKill = "processKill"
	PermMCP         = "mcp"
)

var permCategories = map[string]bool{
	PermNetwork: true, PermFilesystem: true, PermClipboard: true,
	PermShell: true, PermProcess: true, PermProcessKill: true, PermMCP: true,
}

func validPermCategory(c string) bool { return permCategories[c] }

// categoryOfMethod 把 Host API 方法名映射到权限类别。与 checkPermission 的 switch
// 保持同源：新增带权限的方法时必须同步这里，否则撤销会漏掉那条通路（fail-open）。
func categoryOfMethod(method string) string {
	switch {
	case method == "http.get" || method == "http.post":
		return PermNetwork
	case method == "host.clipboard.read" || method == "host.clipboard.write":
		return PermClipboard
	case method == "host.dialog.open" || method == "host.dialog.save" ||
		len(method) > len("host.fs.") && method[:len("host.fs.")] == "host.fs.":
		return PermFilesystem
	case method == "host.shell.open":
		return PermShell
	case method == "host.process.exec":
		return PermProcess
	case method == "host.process.kill":
		return PermProcessKill
	case method == "host.mcp.call":
		return PermMCP
	}
	return ""
}

// SetPermRevoked 设置/清除某插件某类能力的撤销标记。
// 只允许撤销 manifest 已声明的能力：不能靠这个接口给插件扩权。
func (m *Manager) SetPermRevoked(pluginID, category string, revoked bool) error {
	if !validPermCategory(category) {
		return fmt.Errorf("未知的权限类别: %q", category)
	}
	inst := m.GetPlugin(pluginID)
	if inst == nil {
		return fmt.Errorf("插件不存在: %s", pluginID)
	}
	p := inst.Manifest.Permissions
	declared := false
	switch category {
	case PermNetwork:
		declared = p.Network.Granted()
	case PermFilesystem:
		declared = p.Filesystem.Granted()
	case PermClipboard:
		declared = p.Clipboard
	case PermShell:
		declared = p.Shell.Granted()
	case PermProcess:
		declared = p.Process.Granted()
	case PermProcessKill:
		declared = p.ProcessKill.Granted()
	case PermMCP:
		declared = p.MCP.Granted()
	}
	if revoked && !declared {
		return fmt.Errorf("插件 %q 没有声明 %s 能力，无需撤销（也不能借此扩权）", pluginID, category)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if revoked {
		if m.revokedPerms[pluginID] == nil {
			m.revokedPerms[pluginID] = map[string]bool{}
		}
		m.revokedPerms[pluginID][category] = true
	} else if m.revokedPerms[pluginID] != nil {
		delete(m.revokedPerms[pluginID], category)
		if len(m.revokedPerms[pluginID]) == 0 {
			delete(m.revokedPerms, pluginID)
		}
	}
	return nil
}

// RevokedPerms 返回某插件被撤销的能力类别列表（供服务层下发前端展示）。
func (m *Manager) RevokedPerms(pluginID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.revokedPerms[pluginID]))
	for c, on := range m.revokedPerms[pluginID] {
		if on {
			out = append(out, c)
		}
	}
	return out
}

// isPermRevoked 在 checkPermission 里统一调用。禁止直接读 map——
// 与 plugins map 共用同一把锁，保证 SetPermRevoked 与权限判定不会撕裂。
func (m *Manager) isPermRevoked(pluginID, method string) bool {
	cat := categoryOfMethod(method)
	if cat == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.revokedPerms[pluginID][cat]
}

// AllRevokedPerms 服务层启动恢复用：一次性拿到全量撤销表，避免逐插件查询。
func (m *Manager) AllRevokedPerms() map[string][]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string][]string, len(m.revokedPerms))
	for id, cats := range m.revokedPerms {
		list := make([]string, 0, len(cats))
		for c, on := range cats {
			if on {
				list = append(list, c)
			}
		}
		out[id] = list
	}
	return out
}

// ApplyRevokedPerms 启动恢复：服务层从 app_state 读出持久化覆盖，整表灌入。
// 不逐条 SetPermRevoked：那条会查 manifest，而启动期插件可能还没加载完。
func (m *Manager) ApplyRevokedPerms(all map[string][]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revokedPerms = make(map[string]map[string]bool, len(all))
	for id, cats := range all {
		for _, c := range cats {
			if validPermCategory(c) {
				if m.revokedPerms[id] == nil {
					m.revokedPerms[id] = map[string]bool{}
				}
				m.revokedPerms[id][c] = true
			}
		}
	}
}

// 供 services 层按类别名校验（不暴露整张表）。
func IsValidPermCategory(c string) bool { return validPermCategory(c) }
