package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"

	"quickdock/internal/platform"
	"quickdock/services"
)

// HeapProfileResult 一次性堆快照的落盘结果。
type HeapProfileResult struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// TakeHeapProfile 抓取当前进程的 Go 堆快照（pprof heap profile）到数据目录 diag 子目录。
//
// 与 CPU 采样不同，堆快照是「此刻存活对象 + 累计分配样本」的一次性快照，
// 写完即结束，不常驻、不需要停止。用于定位 HeapObjects / 堆占用来源：
//
//	go tool pprof -top -inuse_objects heap-profile-*.pprof
//	go tool pprof -top -alloc_objects heap-profile-*.pprof   // 累计分配（churn）
//
// 注意：pprof.Lookup("heap").WriteTo 会短暂 STW（毫秒级），只在用户主动点击时触发，
// 不做轮询。
func (s *DiagService) TakeHeapProfile() *services.ApiResult {
	dir := filepath.Join(platform.DefaultDataDir(), "diag")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return services.Fail(fmt.Errorf("创建堆快照目录失败: %w", err))
	}
	f, err := os.CreateTemp(dir, "heap-profile-*.pprof")
	if err != nil {
		return services.Fail(fmt.Errorf("创建堆快照文件失败: %w", err))
	}
	path := f.Name()
	if err := pprof.Lookup("heap").WriteTo(f, 0); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return services.Fail(fmt.Errorf("写入堆快照失败: %w", err))
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return services.Fail(fmt.Errorf("刷新堆快照失败: %w", err))
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return services.Fail(fmt.Errorf("关闭堆快照文件失败: %w", err))
	}
	info, err := os.Stat(path)
	if err != nil {
		return services.Fail(fmt.Errorf("读取堆快照文件状态失败: %w", err))
	}
	return services.Ok(HeapProfileResult{Path: path, Size: info.Size()})
}
