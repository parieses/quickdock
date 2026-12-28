package services

import (
	"quickdock/internal/platform"
)

// ===== 应用启动器 =====

// ScanInstalledApps 扫描已安装应用（缓存，首次调用后复用）
func (a *AppService) ScanInstalledApps() *ApiResult {
	apps, err := platform.GetCachedApps()
	return wrap(apps, err)
}

// ResetInstalledAppsCache 清除应用缓存（下次搜索时重新扫描）
func (a *AppService) ResetInstalledAppsCache() *ApiResult {
	platform.ResetAppsCache()
	return Ok(nil)
}

// LaunchInstalledApp 启动指定路径的应用
func (a *AppService) LaunchInstalledApp(path string) *ApiResult {
	if path == "" {
		return FailMsg("应用路径不能为空")
	}
	if err := platform.LaunchApp(path); err != nil {
		return Fail(err)
	}
	return Ok(nil)
}

// GetFileIcon 提取任意 exe/.lnk 的图标（data URL，走 platform 的磁盘缓存）。
// 总览 1×1 快捷方式卡的路径由用户自选，不一定在开始菜单扫描列表里，不能只靠 ScanInstalledApps 匹配。
// 取不到返回空串，前端按「无图标」回退默认图标。
func (a *AppService) GetFileIcon(path string) *ApiResult {
	if path == "" {
		return Ok("")
	}
	return Ok(platform.ExtractIconBase64(path))
}
