//go:build windows

package env

import (
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// killProcessesByExe 终止镜像路径精确等于 exePath 的所有进程，返回终止数量。
//
// Windows 上运行中的 exe 被内核锁住，覆盖/删除都会报 "being used by another process"；
// 更新 frpc 这类单版本运行时必须先解除占用。只按完整路径匹配（大小写不敏感），
// 不误杀其他目录或系统 PATH 上的同名程序；复用 sql_windows.go 里的进程快照与 killPID。
func killProcessesByExe(exePath string) int {
	want := strings.ToLower(filepath.Clean(exePath))
	base := strings.ToLower(filepath.Base(exePath))
	h, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if h == 0 || h == ^uintptr(0) {
		return 0
	}
	defer windows.CloseHandle(windows.Handle(h))

	var pe processEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if r, _, _ := procProcess32First.Call(h, uintptr(unsafe.Pointer(&pe))); r == 0 {
		return 0
	}
	n := 0
	for {
		name := windows.UTF16ToString(pe.szExeFile[:])
		if strings.EqualFold(name, base) {
			if p, err := processExePathWin(int(pe.th32ProcessID)); err == nil &&
				strings.ToLower(filepath.Clean(p)) == want {
				killPID(int(pe.th32ProcessID))
				n++
			}
		}
		if r, _, _ := procProcess32Next.Call(h, uintptr(unsafe.Pointer(&pe))); r == 0 {
			break
		}
	}
	return n
}
