package services

import (
	"fmt"
	"strconv"
	"strings"

	"quickdock/internal/platform"
)

// hotkeySetting 热键设置定义（用于工厂函数）
// 注意：HotkeyConfig 类型定义在 types.go 中
type hotkeySetting struct {
	key          string // 数据库键名
	defaultMod   int    // 默认修饰键
	defaultVK    int    // 默认虚拟键码
	defaultLabel string // 默认标签
}

// 热键设置定义
var hotkeySettings = []hotkeySetting{
	{"hotkey", 2, 32, "Ctrl+Space"},                    // 主热键
	{"clipboard_hotkey", 2, 0xC0, "Ctrl+`"},            // 剪贴板热键
	{"palette_hotkey", 2, 0x4B, "Ctrl+K"},              // 命令面板热键
	{"screenshot_hotkey", 0, 0x70, "F1"},               // 截图热键（无修饰键，故 modifiers 为 0）
	{"ssh_hotkey", 3, 0x53, "Ctrl+Alt+S"},              // SSH 终端窗口热键（S=SSH）
	{"editor_hotkey", 3, 0x45, "Ctrl+Alt+E"},           // 编辑器窗口热键（E=Editor，与 N/S 同族）
	{"lock_hotkey", 3, 0x4C, "Ctrl+Alt+L"},             // 启动锁热键（L=Lock）
	{"record_gif_hotkey", 7, 0x52, "Ctrl+Alt+Shift+R"}, // GIF 录屏热键（R=Record）
	{"record_mp4_hotkey", 7, 0x4D, "Ctrl+Alt+Shift+M"}, // MP4 录屏热键（M=MP4）
}

// ===== 热键配置 =====
//
// 九个主热键的键名与默认组合只写在 hotkeySettings 表里；下面 18 个导出方法
// 仅作 Wails 绑定兼容薄包装（前端仍按原方法名调用），默认值不再各抄一遍。

func hotkeySettingByKey(key string) (hotkeySetting, bool) {
	for _, s := range hotkeySettings {
		if s.key == key {
			return s, true
		}
	}
	return hotkeySetting{}, false
}

func (a *AppService) getHotkeyBySetting(key string) *ApiResult {
	s, ok := hotkeySettingByKey(key)
	if !ok {
		return FailMsg("未知热键: " + key)
	}
	return a.getHotkeyConfigByKey(s.key, s.defaultMod, s.defaultVK, s.defaultLabel)
}

func (a *AppService) setHotkeyBySetting(key string, modifiers, vk int) *ApiResult {
	if _, ok := hotkeySettingByKey(key); !ok {
		return FailMsg("未知热键: " + key)
	}
	return a.setHotkeyConfigByKey(key, modifiers, vk)
}

// GetHotkeyConfig 获取主热键配置
func (a *AppService) GetHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("hotkey")
}

// SetHotkeyConfig 设置主热键配置
func (a *AppService) SetHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("hotkey", modifiers, vk)
}

// GetClipboardHotkeyConfig 获取剪贴板热键配置
func (a *AppService) GetClipboardHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("clipboard_hotkey")
}

// SetClipboardHotkeyConfig 设置剪贴板热键配置
func (a *AppService) SetClipboardHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("clipboard_hotkey", modifiers, vk)
}

// GetPaletteHotkeyConfig 获取命令面板热键配置
func (a *AppService) GetPaletteHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("palette_hotkey")
}

// SetPaletteHotkeyConfig 设置命令面板热键配置
func (a *AppService) SetPaletteHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("palette_hotkey", modifiers, vk)
}

// GetSshHotkeyConfig 获取 SSH 终端窗口热键配置
func (a *AppService) GetSshHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("ssh_hotkey")
}

// SetSshHotkeyConfig 设置 SSH 终端窗口热键配置
func (a *AppService) SetSshHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("ssh_hotkey", modifiers, vk)
}

// GetEditorHotkeyConfig 获取编辑器窗口热键配置
func (a *AppService) GetEditorHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("editor_hotkey")
}

// SetEditorHotkeyConfig 设置编辑器窗口热键配置
func (a *AppService) SetEditorHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("editor_hotkey", modifiers, vk)
}

// GetScreenshotHotkeyConfig 获取截图热键配置（默认 F1，无修饰键）
func (a *AppService) GetScreenshotHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("screenshot_hotkey")
}

// SetScreenshotHotkeyConfig 设置截图热键配置
func (a *AppService) SetScreenshotHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("screenshot_hotkey", modifiers, vk)
}

// GetLockHotkeyConfig 获取启动锁热键配置（默认 Ctrl+Alt+L）
func (a *AppService) GetLockHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("lock_hotkey")
}

// SetLockHotkeyConfig 设置启动锁热键配置
func (a *AppService) SetLockHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("lock_hotkey", modifiers, vk)
}

// GetRecordGifHotkeyConfig 获取 GIF 录屏热键配置（默认 Ctrl+Alt+Shift+R）
func (a *AppService) GetRecordGifHotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("record_gif_hotkey")
}

// SetRecordGifHotkeyConfig 设置 GIF 录屏热键配置
func (a *AppService) SetRecordGifHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("record_gif_hotkey", modifiers, vk)
}

// GetRecordMp4HotkeyConfig 获取 MP4 录屏热键配置（默认 Ctrl+Alt+Shift+M）
func (a *AppService) GetRecordMp4HotkeyConfig() *ApiResult {
	return a.getHotkeyBySetting("record_mp4_hotkey")
}

// SetRecordMp4HotkeyConfig 设置 MP4 录屏热键配置
func (a *AppService) SetRecordMp4HotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyBySetting("record_mp4_hotkey", modifiers, vk)
}

// getHotkeyConfigByKey 通用热键配置获取（按显式默认值读取，供窗口管理等入口复用）
func (a *AppService) getHotkeyConfigByKey(key string, defaultMod, defaultVK int, defaultLabel string) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	raw, err := a.DB.GetSetting(key)
	if err != nil || raw == "" {
		return Ok(&HotkeyConfig{Modifiers: defaultMod, VK: defaultVK, Label: defaultLabel})
	}
	var cfg HotkeyConfig
	_, err = fmt.Sscanf(raw, "%d,%d", &cfg.Modifiers, &cfg.VK)
	if err != nil {
		// 解析失败，返回默认值
		return Ok(&HotkeyConfig{Modifiers: defaultMod, VK: defaultVK, Label: defaultLabel})
	}
	cfg.Label = hotkeyLabel(cfg.Modifiers, cfg.VK)
	return Ok(&cfg)
}

// setHotkeyConfigByKey 通用热键配置设置（工厂函数）
func (a *AppService) setHotkeyConfigByKey(key string, modifiers, vk int) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	val := fmt.Sprintf("%d,%d", modifiers, vk)
	if err := a.DB.SetSetting(key, val); err != nil {
		return Fail(err)
	}
	return Ok(nil)
}

// ===== 辅助函数 =====

// hotkeyLabel 根据修饰键和虚拟键码生成标签
//
// 修饰键顺序固定为 Ctrl→Alt→Shift→Win，与前端（HotkeySettings 的
// toLabel）、以及 tray.go 里 "Ctrl+Alt+S" 这类常量写法保持一致。反过来的话
// Ctrl+Alt+N 会显示成 "Alt+Ctrl+N"，同一个键在不同页面写法不同。
func hotkeyLabel(modifiers, vk int) string {
	var parts []string
	if modifiers&2 != 0 {
		parts = append(parts, "Ctrl")
	}
	if modifiers&1 != 0 {
		parts = append(parts, "Alt")
	}
	if modifiers&4 != 0 {
		parts = append(parts, "Shift")
	}
	if modifiers&8 != 0 {
		parts = append(parts, "Win")
	}
	key := platform.VKToKeyName(vk)
	if key == "" {
		key = fmt.Sprintf("VK_%d", vk)
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

// ===== 窗口管理热键配置 =====
//
// 窗口管理有 15 个动作（左/右/上/下/四分/居中/最大化/还原/最小化/置顶/移屏），
// 每个动作在 DB 中各存一条 "modifiers,vk"。为避免过度膨胀，前端按 key 调统一的
// Get/Set 方法（默认值由各动作在前端传入），后端复用 getHotkeyConfigByKey 工厂。

// winmgrActionKeys 窗口管理动作的固定键名集合。
//
// 这两个方法收的是「前端传来的 key」，不校验就等于把任意 app_state 键交给前端写
// （配合 SetSetting 的白名单也只是一层兜底，不该靠它来兜）。与 tray.go 的
// winmgrActions 表、SettingsWinmgr.vue 的 items 三处保持一致。
var winmgrActionKeys = map[string]bool{
	"winmgr_left": true, "winmgr_right": true, "winmgr_top": true, "winmgr_bottom": true,
	"winmgr_tl": true, "winmgr_tr": true, "winmgr_bl": true, "winmgr_br": true,
	"winmgr_center": true, "winmgr_maximize": true, "winmgr_restore": true,
	"winmgr_minimize": true, "winmgr_topmost": true,
	"winmgr_monitor_prev": true, "winmgr_monitor_next": true,
}

// GetWinmgrHotkeyConfig 读取某个窗口管理动作的热键配置。
// defMod/defVK 为该动作的默认热键；未配置或解析失败时回退默认值。
func (a *AppService) GetWinmgrHotkeyConfig(key string, defMod, defVK int) *ApiResult {
	if !winmgrActionKeys[key] {
		return FailMsg("未知的窗口管理动作: " + key)
	}
	return a.getHotkeyConfigByKey(key, defMod, defVK, "")
}

// SetWinmgrHotkeyConfig 保存某个窗口管理动作的热键配置。
func (a *AppService) SetWinmgrHotkeyConfig(key string, modifiers, vk int) *ApiResult {
	if !winmgrActionKeys[key] {
		return FailMsg("未知的窗口管理动作: " + key)
	}
	return a.setHotkeyConfigByKey(key, modifiers, vk)
}

// GetWinmgrRatio 读取分屏比例（左/右分屏时左占百分比，默认 50）。
func (a *AppService) GetWinmgrRatio() *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	ratio := 50
	if raw, err := a.DB.GetSetting("winmgr_ratio"); err == nil && raw != "" {
		if v, e := strconv.Atoi(raw); e == nil && v >= 10 && v <= 90 {
			ratio = v
		}
	}
	return Ok(ratio)
}

// SetWinmgrRatio 保存分屏比例（约束在 10~90）。
func (a *AppService) SetWinmgrRatio(ratio int) *ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if ratio < 10 {
		ratio = 10
	}
	if ratio > 90 {
		ratio = 90
	}
	if err := a.DB.SetSetting("winmgr_ratio", strconv.Itoa(ratio)); err != nil {
		return Fail(err)
	}
	return Ok(nil)
}

// GetWinmgrFloatHotkeyConfig 读取窗口管理浮层热键配置（默认 Ctrl+Alt+W）。
func (a *AppService) GetWinmgrFloatHotkeyConfig() *ApiResult {
	return a.getHotkeyConfigByKey("winmgr_float_hotkey", 3, 0x57, "")
}

// SetWinmgrFloatHotkeyConfig 保存窗口管理浮层热键配置。
func (a *AppService) SetWinmgrFloatHotkeyConfig(modifiers, vk int) *ApiResult {
	return a.setHotkeyConfigByKey("winmgr_float_hotkey", modifiers, vk)
}
