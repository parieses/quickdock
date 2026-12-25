//go:build !windows

package system

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

var (
	resUnixMu        sync.Mutex
	resUnixPrevIdle  uint64
	resUnixPrevTotal uint64
	resUnixPrevOK    bool
	resUnixLastCPU   float64
)

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func sampleLinuxCPU() float64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return resUnixLastCPU
	}
	line := strings.SplitN(string(b), "\n", 2)[0]
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return resUnixLastCPU
	}
	var total uint64
	for _, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			continue
		}
		total += v
	}
	idle, _ := strconv.ParseUint(fields[4], 10, 64) // idle 后紧跟 iowait
	if len(fields) > 5 {
		if iowait, err := strconv.ParseUint(fields[5], 10, 64); err == nil {
			idle += iowait
		}
	}

	resUnixMu.Lock()
	defer resUnixMu.Unlock()
	if !resUnixPrevOK {
		resUnixPrevIdle, resUnixPrevTotal, resUnixPrevOK = idle, total, true
		if total > 0 && idle <= total {
			resUnixLastCPU = clampPct(float64(total-idle) / float64(total) * 100)
		}
		return resUnixLastCPU
	}
	dTotal := total - resUnixPrevTotal
	dIdle := idle - resUnixPrevIdle
	resUnixPrevIdle, resUnixPrevTotal = idle, total
	if dTotal > 0 && dIdle <= dTotal {
		resUnixLastCPU = clampPct(float64(dTotal-dIdle) / float64(dTotal) * 100)
	}
	return resUnixLastCPU
}

func parseLinuxMem(out *ResourceStats) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return
	}
	vals := make(map[string]uint64, 8)
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		if key != "MemTotal" && key != "MemAvailable" && key != "MemFree" && key != "Buffers" && key != "Cached" {
			continue
		}
		if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
			vals[key] = v * 1024 // kB → B
		}
	}
	total := vals["MemTotal"]
	if total == 0 {
		return
	}
	avail, ok := vals["MemAvailable"]
	if !ok {
		avail = vals["MemFree"] + vals["Buffers"] + vals["Cached"]
	}
	out.MemTotal = int64(total)
	if avail < total {
		out.MemUsed = int64(total - avail)
	}
}

func readResourceStats() ResourceStats {
	out := ResourceStats{CPUCores: runtime.NumCPU(), Disks: []ResourceDisk{}}
	if runtime.GOOS != "linux" {
		return out // 仅 Linux 侧实现读 /proc；其他 unix 平台交给前端显示「不支持」
	}
	out.Supported = true
	out.CPUPercent = sampleLinuxCPU()
	parseLinuxMem(&out)

	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil && st.Blocks > 0 {
		total := uint64(st.Blocks) * uint64(st.Bsize)
		free := uint64(st.Bfree) * uint64(st.Bsize)
		used := total
		if free < total {
			used = total - free
		}
		out.Disks = append(out.Disks, ResourceDisk{Mount: "/", Used: int64(used), Total: int64(total)})
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if sec, err := strconv.ParseFloat(f[0], 64); err == nil {
				out.UptimeSec = int64(sec)
			}
		}
	}
	return out
}
