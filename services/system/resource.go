package system

import (
	"time"

	"quickdock/services"
)

// ResourceDisk 单个磁盘分区的占用（字节）。Windows 为本机固定盘 / 可移动盘符（C:、D:…），
// Linux 为根分区 /。
type ResourceDisk struct {
	Mount string `json:"mount"`
	Used  int64  `json:"used"`
	Total int64  `json:"total"`
}

// ResourceStats 宿主当前资源读数（总览「系统资源」卡轮询用）。
// CPU 为两次调用之间的平均占用（首次为开机以来均值），100 = 占满全部逻辑核。
// 内存/磁盘为字节；Disks 列出本机所有本地磁盘分区。
type ResourceStats struct {
	Supported  bool           `json:"supported"`
	CPUPercent float64        `json:"cpuPercent"`
	CPUCores   int            `json:"cpuCores"`
	MemUsed    int64          `json:"memUsed"`
	MemTotal   int64          `json:"memTotal"`
	Disks      []ResourceDisk `json:"disks"`
	UptimeSec  int64          `json:"uptimeSec"`
	UpdatedAt  string         `json:"updatedAt"`
}

// GetResourceStats 返回宿主 CPU / 内存 / 磁盘占用，供总览卡片 5 秒轮询。
// 只读瞬时值，不落盘、不发外网；平台不支持时 Supported=false。
func (s *SystemService) GetResourceStats() *services.ApiResult {
	st := readResourceStats()
	st.UpdatedAt = time.Now().Format(time.RFC3339)
	return services.Ok(st)
}
