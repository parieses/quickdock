//go:build !windows

package aitools

// 非 Windows 占位：进程名查询依赖 Win32 toolhelp。
func windowProcessName(hwnd uintptr) string { return "" }
