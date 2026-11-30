//go:build windows

package platform

// 鼠标键盘模拟（computer use 工具链用）。
//
// 点击 / 滚轮走 mouse_event（相对标志，不用 ABSOLUTE——多显示器归一化的坑多）；
// 文本输入走 SendInput + KEYEVENTF_UNICODE（按 UTF-16 码元注入，中文与任何
// 键盘布局都安全，keybd_event 做不到）；组合键走 keybd_event（与
// commands_windows.go 的 sendWinArrow 同一范式）。
//
// 这些入口都有真实副作用（真实移动用户的鼠标、真的打字），调用方必须先过
// 审批闸门——这里的函数不做任何二次确认，也不做坐标合法性校验以外的防护。

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"
)

// mouse_event / SendInput 标志位
const (
	mouseEventFLeftDown   = 0x0002
	mouseEventFLeftUp     = 0x0004
	mouseEventFRightDown  = 0x0008
	mouseEventFRightUp    = 0x0010
	mouseEventFMiddleDown = 0x0020
	mouseEventFMiddleUp   = 0x0040
	mouseEventFWheel      = 0x0800
	// keybd_event / SendInput 共用：按 Unicode 码元注入扫描码
	keyEventFUnicode = 0x0004
	// 滚轮一格的增量（WHEEL_DELTA）
	wheelDelta = 120
)

// 虚拟键码（commands_windows.go 已有 vkLWin 等，这里补本文件用到的）。
const (
	vkReturn  = 0x0D
	vkShift   = 0x10
	vkControl = 0x11
)

var (
	procSetCursorPos = modUser32.NewProc("SetCursorPos")
	procMouseEvent   = modUser32.NewProc("mouse_event")
	procSendInput    = modUser32.NewProc("SendInput")
)

// keyboardInput 对应 Win32 INPUT（INPUT_KEYBOARD 形态，x64）。
//
// C 的 INPUT 是 { DWORD type; union { MOUSEINPUT; KEYBDINPUT; HARDWAREINPUT } }，
// union 在 x64 上按 8 字节对齐：type 之后有 4 字节填充，KEYBDINPUT 的
// dwExtraInfo（指针）落在 offset 24；而 union 的实际大小取最大的 MOUSEINPUT
// （40 字节）。SendInput 会校验 cbSize 等于 sizeof(INPUT)，结构体不满 40 字节
// 直接失败——所以末尾必须补齐到 40。
type keyboardInput struct {
	Type        uint32 // INPUT_KEYBOARD = 1
	_           uint32 // union 8 字节对齐产生的填充
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	DwTime      uint32
	_           uint32 // 对齐到 dwExtraInfo 的 8 字节边界
	DwExtraInfo uintptr
	_           [8]byte // 补齐 union 实际大小（MOUSEINPUT，40 字节）
}

const inputKeyboard = 1

// Click 把鼠标移到屏幕坐标 (x, y)（物理像素，虚拟桌面坐标系，可为负）
// 并点击一次。button 取 left / right / middle。
// ctx 取消时不执行（用户已点停止 / 工具已超时）。
func Click(ctx context.Context, x, y int, button string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	down, up, ok := mouseFlags(button)
	if !ok {
		return fmt.Errorf("不支持的鼠标按键 %q（支持 left / right / middle）", button)
	}
	if err := moveCursor(x, y); err != nil {
		return err
	}
	procMouseEvent.Call(down, 0, 0, 0, 0)
	time.Sleep(20 * time.Millisecond)
	if err := ctx.Err(); err != nil {
		return err
	}
	procMouseEvent.Call(up, 0, 0, 0, 0)
	return nil
}

// Scroll 把鼠标移到 (x, y) 后滚动滚轮。direction 取 up / down，
// amount 是格数（1 格 ≈ 一条滚轮刻度），超出 1~10 会截断。
func Scroll(ctx context.Context, x, y int, direction string, amount int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "up":
	case "down":
	case "":
		direction = "down"
	default:
		return fmt.Errorf("不支持的滚动方向 %q（支持 up / down）", direction)
	}
	if amount <= 0 {
		amount = 1
	}
	if amount > 10 {
		amount = 10
	}
	if err := moveCursor(x, y); err != nil {
		return err
	}
	delta := wheelDelta * amount
	if strings.EqualFold(strings.TrimSpace(direction), "down") {
		delta = -delta
	}
	procMouseEvent.Call(mouseEventFWheel, 0, 0, uintptr(uint32(int32(delta))), 0)
	return nil
}

// TypeText 用 KEYEVENTF_UNICODE 逐码元注入文本：中文、Emoji 与任何键盘布局都安全。
// 换行发 VK_RETURN；字符间 8ms 节流，防止部分应用（游戏/远程桌面/输入法全开时）
// 丢键。文本较长时总耗时线性增长，调用方应限制长度。
// ctx 在每个字符间检查：停止 / 超时立刻中止，不把剩余文本继续灌给用户的输入框。
func TypeText(ctx context.Context, s string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	for _, r := range s {
		if r == '\n' {
			ke := modUser32.NewProc("keybd_event")
			ke.Call(uintptr(vkReturn), 0, 0, 0)
			time.Sleep(8 * time.Millisecond)
			ke.Call(uintptr(vkReturn), 0, keyEventFKeyUp, 0)
			time.Sleep(8 * time.Millisecond)
			continue
		}
		for _, u := range utf16Encode(r) {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("输入被中止（已注入部分文本）: %w", err)
			}
			if err := sendUnicodeChar(u); err != nil {
				return err
			}
			time.Sleep(8 * time.Millisecond)
		}
	}
	return nil
}

// sendUnicodeChar 通过 SendInput 发一个 UTF-16 码元（按下 + 抬起一次提交）。
func sendUnicodeChar(u uint16) error {
	down := keyboardInput{Type: inputKeyboard, WScan: u, DwFlags: keyEventFUnicode}
	up := down
	up.DwFlags = keyEventFUnicode | keyEventFKeyUp
	seq := []keyboardInput{down, up}
	ret, _, _ := procSendInput.Call(
		2,
		unsafe.Sizeof(keyboardInput{}),
		uintptr(unsafe.Pointer(&seq[0])),
	)
	if ret != 2 {
		return fmt.Errorf("SendInput 注入字符失败（返回 %d）", ret)
	}
	return nil
}

// vkModifiers 修饰键的虚拟键码集合（KeyPress 判「主键 vs 修饰键」用）。
var vkModifiers = map[uint16]bool{
	vkControl: true, vkShift: true, 0x12: true, // VK_MENU (Alt)
	vkLWin: true, 0x5C: true, // VK_LWIN / VK_RWIN
}

// keyNameHint 错误提示里列出的可按键名（模型据此纠正）。
const keyNameHint = "字母 a-z、数字 0-9、f1-f24、enter/esc/tab/space/backspace/delete/insert/home/end/" +
	"pageup/pagedown/up/down/left/right，修饰键 ctrl/shift/alt/win"

// vkNames 键名 → 虚拟键码（KeyPress 用）。
var vkNames = map[string]uint16{}

func init() {
	for i := 0; i < 26; i++ {
		vkNames[string(rune('a'+i))] = uint16(0x41 + i)
	}
	for i := 0; i < 10; i++ {
		vkNames[string(rune('0'+i))] = uint16(0x30 + i)
	}
	for i := 1; i <= 24; i++ {
		vkNames[fmt.Sprintf("f%d", i)] = uint16(0x70 + i - 1) // VK_F1 = 0x70
	}
	for _, e := range []struct {
		name string
		vk   uint16
	}{
		{"enter", 0x0D}, {"return", 0x0D},
		{"esc", 0x1B}, {"escape", 0x1B},
		{"tab", 0x09}, {"space", 0x20},
		{"backspace", 0x08}, {"delete", 0x2E}, {"del", 0x2E},
		{"insert", 0x2D}, {"home", 0x24}, {"end", 0x23},
		{"pageup", 0x21}, {"pgup", 0x21}, {"pagedown", 0x22}, {"pgdn", 0x22},
		{"up", 0x26}, {"down", 0x28}, {"left", 0x25}, {"right", 0x27},
		{"ctrl", 0x11}, {"control", 0x11}, {"shift", 0x10},
		{"alt", 0x12}, {"menu", 0x12},
		{"win", vkLWin}, {"meta", vkLWin}, {"cmd", vkLWin},
	} {
		vkNames[e.name] = e.vk
	}
}

// KeyPress 按下一组键。keys 里允许至多一个非修饰键，其余必须是修饰键
// （如 ["ctrl","shift","esc"]）。顺序：修饰键按下 → 主键按下抬起 → 修饰键逆序抬起。
// ctx 取消时不执行。
func KeyPress(ctx context.Context, keys []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(keys) == 0 {
		return fmt.Errorf("keys 不能为空")
	}
	var mods []uint16
	var main uint16
	mainSet := false
	for _, k := range keys {
		name := strings.ToLower(strings.TrimSpace(k))
		if name == "" {
			continue
		}
		vk, ok := vkNames[name]
		if !ok {
			return fmt.Errorf("不认识的键名 %q（支持：%s）", k, keyNameHint)
		}
		if vkModifiers[vk] {
			mods = append(mods, vk)
			continue
		}
		if mainSet {
			return fmt.Errorf("一次只能按一个主键：%q 之外还有别的非修饰键，需要连按请拆成多次调用", k)
		}
		main = vk
		mainSet = true
	}
	ke := modUser32.NewProc("keybd_event")
	for _, vk := range mods {
		ke.Call(uintptr(vk), 0, 0, 0)
		time.Sleep(15 * time.Millisecond)
	}
	if mainSet {
		ke.Call(uintptr(main), 0, 0, 0)
		time.Sleep(15 * time.Millisecond)
		ke.Call(uintptr(main), 0, keyEventFKeyUp, 0)
		time.Sleep(15 * time.Millisecond)
	}
	for i := len(mods) - 1; i >= 0; i-- {
		ke.Call(uintptr(mods[i]), 0, keyEventFKeyUp, 0)
	}
	return nil
}

// utf16Encode 把一个 rune 转成 UTF-16 码元（代理对拆两个）。
func utf16Encode(r rune) []uint16 {
	return utf16.Encode([]rune{r})
}

// moveCursor 移动鼠标光标。坐标是物理像素，负值（主屏左侧的显示器）合法。
func moveCursor(x, y int) error {
	r, _, _ := procSetCursorPos.Call(
		uintptr(uint32(int32(x))),
		uintptr(uint32(int32(y))),
	)
	if r == 0 {
		return fmt.Errorf("SetCursorPos(%d,%d) 失败", x, y)
	}
	return nil
}

// mouseFlags 把按钮名翻成 mouse_event 的按下/抬起标志对。
func mouseFlags(button string) (down, up uintptr, ok bool) {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "left", "":
		return mouseEventFLeftDown, mouseEventFLeftUp, true
	case "right":
		return mouseEventFRightDown, mouseEventFRightUp, true
	case "middle":
		return mouseEventFMiddleDown, mouseEventFMiddleUp, true
	}
	return 0, 0, false
}
