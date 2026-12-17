package diag

import (
	"runtime"
	"time"

	"quickdock/internal/ocr"
	"quickdock/internal/sysutil"
	"quickdock/services"
)

// ProcessMemory 当前进程内存读数（Windows 来自 PROCESS_MEMORY_COUNTERS，
// 其它平台只填平台直接支持的项）。
type ProcessMemory struct {
	WorkingSet     int64 `json:"workingSet"`
	PeakWorkingSet int64 `json:"peakWorkingSet"`
	PrivateBytes   int64 `json:"privateBytes"`
	PagedPool      int64 `json:"pagedPool"`
	NonPagedPool   int64 `json:"nonPagedPool"`
}

// GoMemory Go 运行时堆读数（runtime.MemStats 的常用子集）。
type GoMemory struct {
	HeapAlloc    uint64 `json:"heapAlloc"`
	HeapInuse    uint64 `json:"heapInuse"`
	HeapReleased uint64 `json:"heapReleased"`
	HeapSys      uint64 `json:"heapSys"`
	StackInuse   uint64 `json:"stackInuse"`
	HeapObjects  uint64 `json:"heapObjects"`
	Sys          uint64 `json:"sys"`
	NextGC       uint64 `json:"nextGC"`
	NumGC        uint32 `json:"numGC"`
}

// OCRMemory OCR 引擎加载状态。
type OCRMemory struct {
	Engine      string `json:"engine"`
	Loaded      bool   `json:"loaded"`
	ModelsReady bool   `json:"modelsReady"`
	Downloading bool   `json:"downloading"`
}

// WindowStats 应用窗口计数（可见 / 已创建，含插件独立窗口）。
type WindowStats struct {
	Visible int `json:"visible"`
	Created int `json:"created"`
}

// MemorySnapshot 诊断页「内存」一次采样的宿主侧读数。
// WebView 渲染进程的 JS 堆与前端缓存统计在页面侧采集，与这里合并展示。
type MemorySnapshot struct {
	CollectedAt string        `json:"collectedAt"`
	Process     ProcessMemory `json:"process"`
	Go          GoMemory      `json:"go"`
	OCR         OCRMemory     `json:"ocr"`
	Windows     WindowStats   `json:"windows"`
}

// GetMemorySnapshot 读取当前进程内存、Go 堆、OCR 加载状态与窗口计数。
//
// 只做轻量读取：ReadMemStats + K32GetProcessMemoryInfo + 内存字段 + 窗口可见性；
// 不触发 OCR 的原生引擎 PowerShell 探测（见 ocr.MemoryStatus 的说明），
// 前端诊断页可按 2 秒轮询。
func (s *DiagService) GetMemorySnapshot() *services.ApiResult {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	pm := sysutil.CurrentProcessMemory()
	ost := ocr.Default.MemoryStatus()
	var wins WindowStats
	if s.WindowStatsFn != nil {
		wins = s.WindowStatsFn()
	}
	return services.Ok(MemorySnapshot{
		CollectedAt: time.Now().Format(time.RFC3339),
		Process: ProcessMemory{
			WorkingSet:     pm.WorkingSet,
			PeakWorkingSet: pm.PeakWorkingSet,
			PrivateBytes:   pm.PrivateBytes,
			PagedPool:      pm.PagedPool,
			NonPagedPool:   pm.NonPagedPool,
		},
		Go: GoMemory{
			HeapAlloc:    ms.HeapAlloc,
			HeapInuse:    ms.HeapInuse,
			HeapReleased: ms.HeapReleased,
			HeapSys:      ms.HeapSys,
			StackInuse:   ms.StackInuse,
			HeapObjects:  ms.HeapObjects,
			Sys:          ms.Sys,
			NextGC:       ms.NextGC,
			NumGC:        ms.NumGC,
		},
		OCR: OCRMemory{
			Engine:      string(ost.Current),
			Loaded:      ost.EngineLoaded,
			ModelsReady: ost.ModelsReady,
			Downloading: ost.Downloading,
		},
		Windows: wins,
	})
}
