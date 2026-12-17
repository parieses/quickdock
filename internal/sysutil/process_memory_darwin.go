//go:build darwin

package sysutil

import "syscall"

// CurrentProcessMemory 在 macOS 上经 getrusage 取最大常驻集（ru_maxrss 单位为字节）。
// macOS 没有 O(1) 的当前工作集字段；这里把峰值同时填进 WorkingSet，至少能量级
// 参考（诊断页会标注为近似值）。
func CurrentProcessMemory() ProcessMemory {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return ProcessMemory{}
	}
	return ProcessMemory{
		WorkingSet:     int64(ru.Maxrss),
		PeakWorkingSet: int64(ru.Maxrss),
	}
}
