package plugin

import (
	"encoding/json"

	"quickdock/internal/plugin"
	"quickdock/services"
)

// 运行期权限撤销：用户装完插件后可以不卸载就关掉某类能力。
//
// 与 manifest.permissions 的关系：manifest 是**上限**，撤销只能往下收——
// SetPluginPermRevoked 拒绝撤销未声明的能力，更不可能凭空授权。
// 判定统一在 internal/plugin.Manager.checkPermission，native/web/goja 三条通路
// 都走那里，前端页面只是把这份状态呈现出来。
//
// 持久化在 settings 表的 plugin_revoked_perms（内部键，前端 GetValue/SetValue 不允许碰）。
// 进程启动后由 RestorePermRevocations 灌回 Manager，崩了也不丢。

const pluginRevokedPermsKey = "plugin_revoked_perms"

// PluginPermState 单个插件的权限状态，供管理页「权限」面板展示。
type PluginPermState struct {
	PluginID string   `json:"pluginId"`
	Declared []string `json:"declared"` // manifest 声明的能力类别
	Revoked  []string `json:"revoked"`  // 用户撤销的类别（Declared 的子集）
}

// declaredPerms 从 manifest 提取声明了哪些类别。
func declaredPerms(p plugin.Permissions) []string {
	out := make([]string, 0, 7)
	if p.Network.Granted() {
		out = append(out, plugin.PermNetwork)
	}
	if p.Filesystem.Granted() {
		out = append(out, plugin.PermFilesystem)
	}
	if p.Clipboard {
		out = append(out, plugin.PermClipboard)
	}
	if p.Shell.Granted() {
		out = append(out, plugin.PermShell)
	}
	if p.Process.Granted() {
		out = append(out, plugin.PermProcess)
	}
	if p.ProcessKill.Granted() {
		out = append(out, plugin.PermProcessKill)
	}
	if p.MCP.Granted() {
		out = append(out, plugin.PermMCP)
	}
	return out
}

// loadRevokedPerms 读全量撤销表；坏数据按空表处理（fail-closed 的反向：
// 撤销表坏了只会恢复权限，不会误撤；manifest 的判定仍然是唯一授权来源）。
func (p *PluginService) loadRevokedPerms() map[string][]string {
	out := map[string][]string{}
	if p.App.DB == nil {
		return out
	}
	raw, err := p.App.DB.GetSetting(pluginRevokedPermsKey)
	if err != nil || raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (p *PluginService) saveRevokedPerms(all map[string][]string) {
	if p.App.DB == nil {
		return
	}
	b, err := json.Marshal(all)
	if err != nil {
		return
	}
	_ = p.App.DB.SetSetting(pluginRevokedPermsKey, string(b))
}

// RestorePermRevocations 启动时把撤销表灌回 Manager。由 ServiceStartup 在
// Host API 注入之后、插件加载之前调用（顺序错了会出现「插件已跑起来才发现被撤销」）。
func (p *PluginService) RestorePermRevocations() {
	if p.App.PluginMgr == nil {
		return
	}
	p.App.PluginMgr.ApplyRevokedPerms(p.loadRevokedPerms())
}

// GetPluginPermState 返回某插件的权限声明与撤销状态。
func (p *PluginService) GetPluginPermState(pluginID string) *services.ApiResult {
	if p.App.PluginMgr == nil {
		return services.FailMsg("插件管理器未初始化")
	}
	inst := p.App.PluginMgr.GetPlugin(pluginID)
	if inst == nil {
		return services.FailMsg("插件不存在：" + pluginID)
	}
	return services.Ok(PluginPermState{
		PluginID: pluginID,
		Declared: declaredPerms(inst.Manifest.Permissions),
		Revoked:  p.App.PluginMgr.RevokedPerms(pluginID),
	})
}

// ListPluginPermStates 管理页一次拿到所有插件的权限状态，省掉逐个 RPC。
func (p *PluginService) ListPluginPermStates() *services.ApiResult {
	if p.App.PluginMgr == nil {
		return services.FailMsg("插件管理器未初始化")
	}
	out := []PluginPermState{}
	for _, info := range p.App.PluginMgr.ListPlugins() {
		inst := p.App.PluginMgr.GetPlugin(info.ID)
		if inst == nil {
			continue
		}
		out = append(out, PluginPermState{
			PluginID: info.ID,
			Declared: declaredPerms(inst.Manifest.Permissions),
			Revoked:  p.App.PluginMgr.RevokedPerms(info.ID),
		})
	}
	return services.Ok(out)
}

// SetPluginPermRevoked 撤销 / 恢复某插件某类能力（立即生效，重启后保持）。
func (p *PluginService) SetPluginPermRevoked(pluginID, category string, revoked bool) *services.ApiResult {
	if p.App.PluginMgr == nil {
		return services.FailMsg("插件管理器未初始化")
	}
	if !plugin.IsValidPermCategory(category) {
		return services.FailMsg("未知的权限类别：" + category)
	}
	if err := p.App.PluginMgr.SetPermRevoked(pluginID, category, revoked); err != nil {
		return services.Fail(err)
	}
	all := p.loadRevokedPerms()
	if revoked {
		list := all[pluginID]
		found := false
		for _, c := range list {
			if c == category {
				found = true
				break
			}
		}
		if !found {
			all[pluginID] = append(list, category)
		}
	} else {
		next := make([]string, 0, len(all[pluginID]))
		for _, c := range all[pluginID] {
			if c != category {
				next = append(next, c)
			}
		}
		if len(next) == 0 {
			delete(all, pluginID)
		} else {
			all[pluginID] = next
		}
	}
	p.saveRevokedPerms(all)
	return services.OkMsg(nil, map[bool]string{true: "已撤销", false: "已恢复"}[revoked]+" "+category)
}
