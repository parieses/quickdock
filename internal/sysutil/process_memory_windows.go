//go:build windows

package sysutil

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// CurrentProcessMemory 取当前进程的工作集 / 峰值 / 私有提交 / 池配额。
//
// 走 K32GetProcessMemoryInfo（usage_windows.go 里已绑定），对当前进程句柄
// 不需要额外权限；调用失败返回零值，让诊断页显示 0 而不是报错。
func CurrentProcessMemory() ProcessMemory {
	h, err := windows.GetCurrentProcess()
	if err != nil {
		return ProcessMemory{}
	}
	var pmc processMemoryCounters
	pmc.Size = uint32(unsafe.Sizeof(pmc))
	if r, _, _ := procK32GetProcessMemoryInfo.Call(uintptr(h),
		uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.Size)); r == 0 {
		return ProcessMemory{}
	}
	return ProcessMemory{
		WorkingSet:     int64(pmc.WorkingSetSize),
		PeakWorkingSet: int64(pmc.PeakWorkingSetSize),
		PrivateBytes:   int64(pmc.PagefileUsage),
		PagedPool:      int64(pmc.QuotaPagedPoolUsage),
		NonPagedPool:   int64(pmc.QuotaNonPagedPoolUsage),
	}
}
