//go:build linux

package sysutil

import (
	"os"
	"strconv"
	"strings"
)

// CurrentProcessMemory 在 Linux 上读 /proc/self：statm 第 2 列是驻留页数，
// status 里的 VmHWM 是峰值工作集。私有提交与内核池没有直接等价字段，
// 保持 0（前端显示 0 B）。
func CurrentProcessMemory() ProcessMemory {
	var pm ProcessMemory
	if data, err := os.ReadFile("/proc/self/statm"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) >= 2 {
			if pages, perr := strconv.ParseInt(fields[1], 10, 64); perr == nil {
				pm.WorkingSet = pages * int64(os.Getpagesize())
			}
		}
	}
	if data, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if !strings.HasPrefix(line, "VmHWM:") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, perr := strconv.ParseInt(fields[1], 10, 64); perr == nil {
					pm.PeakWorkingSet = kb * 1024
				}
			}
			break
		}
	}
	return pm
}
