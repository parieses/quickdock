package services

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"

	"quickdock/internal/platform"
)

// ConsumeDeepLink 取走一条待处理的 quickdock:// 深链结果。
//
// data: {"page":..., "id":..., "ask":...} 或 nil
//
// 为什么是「前端来取」：深链有两条到达路径——运行期由浏览器/其它程序唤起
// （此时前端早已就绪，Emit 一条提醒即可），以及首启命令行里就带着链接
// （此时窗口刚建、前端可能还没挂载，Emit 会丢）。把结果放在一个待消费槽里，
// 前端挂载后主动来取一次，两条路径就统一了：后端不关心「谁在听」。
//
// 只返回一次：取走即清空。同一条链接重复触发跳转会让用户莫名其妙回到某页。
func (a *AppService) ConsumeDeepLink() *ApiResult {
	if a.TakePendingDeepLink == nil {
		return Ok(nil)
	}
	raw := strings.TrimSpace(a.TakePendingDeepLink())
	if raw == "" {
		return Ok(nil)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		// 载荷是我们自己 Marshal 的，解不出来说明内部有 bug：报错比静默 nil 好查。
		return Fail(err)
	}
	return Ok(payload)
}

// URLProtocolStatus 查询 quickdock:// 协议在本机的注册状态。
//
// data: {registered:bool, supported:bool, exe:string}
func (a *AppService) URLProtocolStatus() *ApiResult {
	exe, err := os.Executable()
	if err != nil {
		return Fail(err)
	}
	return Ok(map[string]any{
		"registered": platform.URLProtocolRegistered(exe),
		"supported":  runtime.GOOS == "windows",
		"exe":        exe,
	})
}

// SetURLProtocol 开启/关闭 quickdock:// 协议注册（用户态，免管理员）。
//
// 返回最新状态而不是 nil：开关的显示状态必须来自注册表真实值，
// 前端自己反过来改状态会在失败时骗人。
func (a *AppService) SetURLProtocol(enabled bool) *ApiResult {
	exe, err := os.Executable()
	if err != nil {
		return Fail(err)
	}
	if enabled {
		err = platform.RegisterURLProtocol(exe)
	} else {
		err = platform.UnregisterURLProtocol()
	}
	if err != nil {
		return Fail(err)
	}
	return a.URLProtocolStatus()
}

// ContextMenuStatus 查询 Windows 资源管理器右键菜单在本机的注册状态。
//
// data: {registered:bool, supported:bool, exe:string}
func (a *AppService) ContextMenuStatus() *ApiResult {
	exe, err := os.Executable()
	if err != nil {
		return Fail(err)
	}
	return Ok(map[string]any{
		"registered": platform.ContextMenuRegistered(exe),
		"supported":  runtime.GOOS == "windows",
		"exe":        exe,
	})
}

// SetContextMenu 开启/关闭资源管理器右键菜单（HKCU，用户态免管理员）。
//
// 返回最新状态而不是 nil：开关显示必须来自注册表真实值。
func (a *AppService) SetContextMenu(enabled bool) *ApiResult {
	exe, err := os.Executable()
	if err != nil {
		return Fail(err)
	}
	if enabled {
		err = platform.RegisterContextMenu(exe)
	} else {
		err = platform.UnregisterContextMenu()
	}
	if err != nil {
		return Fail(err)
	}
	return a.ContextMenuStatus()
}
