//go:build windows

package sysutil

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// ListProcesses 列出本机全部进程（PID / 名称 / 常驻内存）。
// 走 CreateToolhelp32Snapshot 原生枚举，与 SnapshotProcRows 共用同一份快照，
// 内存字段取自 K32GetProcessMemoryInfo。tasklist 子进程改用并发快照（详见 README）。
func ListProcesses() ([]ProcessInfo, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	procs := make([]ProcessInfo, 0, 256)
	var pmc processMemoryCounters
	pmc.Size = uint32(unsafe.Sizeof(pmc))
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	err = windows.Process32First(snap, &pe)
	for err == nil {
		if pid := int(pe.ProcessID); pid > 0 {
			mem, _ := procUsageWinWith(pid, &pmc)
			procs = append(procs, ProcessInfo{
				PID:      pid,
				Name:     peExeToName(pe.ExeFile),
				MemBytes: mem,
			})
		}
		err = windows.Process32Next(snap, &pe)
	}
	return procs, nil
}

// SnapshotProcRows 返回本机全部进程（PID/名称/常驻内存）的轻量列表，一次快照即拿到全部。
// 走 CreateToolhelp32Snapshot 原生枚举（vs ListProcesses 走 tasklist 子进程），
// 给 isRunning / PID 提取这类「只需 PID + 名称」场景准备；attachUsage 走 procSnapshot 不走这条。
func SnapshotProcRows() ([]ProcessInfo, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	rows := make([]ProcessInfo, 0, 256)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	err = windows.Process32First(snap, &pe)
	for err == nil {
		if pid := int(pe.ProcessID); pid > 0 {
			rows = append(rows, ProcessInfo{PID: pid, Name: peExeToName(pe.ExeFile)})
		}
		err = windows.Process32Next(snap, &pe)
	}
	return rows, nil
}

// peExeToName 把 ProcessEntry32.ExeFile [MAX_PATH]uint16（UTF-16，可能含末 NULL）转为 Go string。
// 直接用 unsafe 解读 ExeFile 内存，等价于 C 的 wcslen，减少一行 COPYRIGHT 类型转换。
func peExeToName(exeFile [windows.MAX_PATH]uint16) string {
	name := windows.UTF16PtrToString((*uint16)(unsafe.Pointer(&exeFile[0])))
	// 修剪末尾 NULL 终止符
	if len(name) > 0 && name[len(name)-1] == 0 {
		name = name[:len(name)-1]
	}
	return name
}
