//go:build windows

package aitools

import (
	"syscall"
	"unsafe"
)

// windowProcessName 返回窗口所属进程名（含 .exe），取不到返回空串。
// window_list 用它帮模型区分「两个同名记事本窗口」这类歧义。
//
// 本文件是平台差异文件（R12）：业务文件不 import syscall，这里可以。
var (
	procUser32Window = syscall.NewLazyDLL("user32.dll")
	procKernel32Win  = syscall.NewLazyDLL("kernel32.dll")

	procGetWindowThreadProcessIdAI = procUser32Window.NewProc("GetWindowThreadProcessId")
	procToolhelpSnapshotAI         = procKernel32Win.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstWAI          = procKernel32Win.NewProc("Process32FirstW")
	procProcess32NextWAI           = procKernel32Win.NewProc("Process32NextW")
	procCloseHandleAI              = procKernel32Win.NewProc("CloseHandle")
)

// toolhelpProcessEntry 对应 Win32 PROCESSENTRY32W（Process32FirstW/NextW 用）。
type toolhelpProcessEntry struct {
	Size            uint32
	CntUsage        uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

const th32csSnapProcessAI = 0x00000002

func windowProcessName(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	var pid uint32
	procGetWindowThreadProcessIdAI.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return ""
	}
	snapshot, _, _ := procToolhelpSnapshotAI.Call(th32csSnapProcessAI, uintptr(pid))
	if snapshot == 0 || snapshot == ^uintptr(0) {
		return ""
	}
	defer procCloseHandleAI.Call(snapshot)

	var entry toolhelpProcessEntry
	entry.Size = uint32(unsafe.Sizeof(entry))
	ret, _, _ := procProcess32FirstWAI.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	for ret != 0 {
		if entry.ProcessID == pid {
			return syscall.UTF16ToString(entry.ExeFile[:])
		}
		ret, _, _ = procProcess32NextWAI.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	return ""
}
