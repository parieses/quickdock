//go:build windows

package system

import (
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	resKernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemTimes       = resKernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = resKernel32.NewProc("GlobalMemoryStatusEx")
	procGetTickCount64       = resKernel32.NewProc("GetTickCount64")
)

// memoryStatusEx 对应 MEMORYSTATUSEX（x/sys/windows 未导出，按 Win32 布局手写）。
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

var (
	resCPUMu     sync.Mutex
	resPrevIdle  uint64
	resPrevTotal uint64
	resPrevOK    bool
	resLastCPU   float64
)

func filetimeTicks(ft windows.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// sampleCPUPercent 返回自上次调用以来的 CPU 占用；首次无基线时退回开机以来均值，
// 避免刚开始轮询先画一个假的 0。
func sampleCPUPercent() float64 {
	var idle, kernel, user windows.Filetime
	if r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	); r == 0 {
		return resLastCPU
	}
	idleT := filetimeTicks(idle)
	total := filetimeTicks(kernel) + filetimeTicks(user) // kernel 含 idle

	resCPUMu.Lock()
	defer resCPUMu.Unlock()
	if !resPrevOK {
		resPrevIdle, resPrevTotal, resPrevOK = idleT, total, true
		if total > 0 && idleT <= total {
			resLastCPU = clampPct(float64(total-idleT) / float64(total) * 100)
		}
		return resLastCPU
	}
	dTotal := total - resPrevTotal
	dIdle := idleT - resPrevIdle
	resPrevIdle, resPrevTotal = idleT, total
	if dTotal > 0 && dIdle <= dTotal {
		resLastCPU = clampPct(float64(dTotal-dIdle) / float64(dTotal) * 100)
	}
	return resLastCPU
}

// Win32 GetDriveType 返回值（x/sys/windows 未导出这些常量）。
const (
	driveRemovable = 2 // DRIVE_REMOVABLE
	driveFixed     = 3 // DRIVE_FIXED
)

// listDisks 枚举本机固定盘与有介质的可移动盘；跳过光驱 / 网络盘（网络 I/O 在 5 秒轮询里可能卡顿）。
func listDisks() []ResourceDisk {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return []ResourceDisk{}
	}
	out := make([]ResourceDisk, 0, 4)
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		mount := string(rune('A'+i)) + ":"
		ptr, err := windows.UTF16PtrFromString(mount + `\`)
		if err != nil {
			continue
		}
		if t := windows.GetDriveType(ptr); t != driveFixed && t != driveRemovable {
			continue
		}
		var freeAvail, total, totalFree uint64
		if err := windows.GetDiskFreeSpaceEx(ptr, &freeAvail, &total, &totalFree); err != nil || total == 0 {
			continue
		}
		used := total
		if totalFree < total {
			used = total - totalFree
		}
		out = append(out, ResourceDisk{Mount: mount, Used: int64(used), Total: int64(total)})
	}
	return out
}

func readResourceStats() ResourceStats {
	out := ResourceStats{Supported: true, CPUCores: runtime.NumCPU(), Disks: []ResourceDisk{}}
	out.CPUPercent = sampleCPUPercent()

	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		out.MemTotal = int64(ms.TotalPhys)
		if ms.AvailPhys < ms.TotalPhys {
			out.MemUsed = int64(ms.TotalPhys - ms.AvailPhys)
		}
	}

	out.Disks = listDisks()

	if ms64, _, _ := procGetTickCount64.Call(); ms64 != 0 {
		out.UptimeSec = int64(ms64) / 1000
	}
	return out
}
