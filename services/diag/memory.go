package diag

import (
	"runtime/metrics"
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

// WindowModule 一个会创建独立 WebView 窗口的模块（诊断页「窗口模块」）。
// 每个已创建窗口对应一个 WebView2 渲染进程；任务管理器里它们同名（WebView2: 应用名），
// 靠这份清单才能把同名进程对上模块。Count > 0 表示聚合行（如插件独立窗口的数量）。
type WindowModule struct {
	ID      string `json:"id"` // main / clipboard / palette / note / ssh / editor / winmgr / plugin
	Created bool   `json:"created"`
	Visible bool   `json:"visible"`
	Count   int    `json:"count,omitempty"`
}

// MemorySnapshot 诊断页「内存」一次采样的宿主侧读数。
// WebView 渲染进程的 JS 堆与前端缓存统计在页面侧采集，与这里合并展示。
type MemorySnapshot struct {
	CollectedAt string         `json:"collectedAt"`
	Process     ProcessMemory  `json:"process"`
	Go          GoMemory       `json:"go"`
	OCR         OCRMemory      `json:"ocr"`
	Windows     WindowStats    `json:"windows"`
	Modules     []WindowModule `json:"modules"`
}

// readGoMemory 从 runtime/metrics 读等价于 runtime.ReadMemStats 的字段。
//
// 不用 runtime.ReadMemStats：它是 stop-the-world（stopTheWorld(stwReadMemStats)），
// 每次调用都会暂停整个 Go 运行时（包括 Wails 的消息分发 / IPC / 事件推送）。
// 诊断面板每 2 秒轮询一次，等于每 2 秒强行暂停整个进程一次，用户点关闭 /
// 切页时正好撞上就表现为卡顿。runtime/metrics.Read 不走 STW，数值与
// MemStats 同源（gcController / memstats 内部计数器），足够展示。
func readGoMemory() GoMemory {
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/gc/heap/objects:objects"},
		{Name: "/gc/heap/goal:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(samples)
	u := func(i int) uint64 {
		if f := samples[i].Value; f.Kind() == metrics.KindUint64 {
			return f.Uint64()
		}
		return 0
	}
	objects, unused, free := u(0), u(1), u(2)
	return GoMemory{
		HeapAlloc:    objects,
		HeapInuse:    objects + unused,
		HeapReleased: u(3),
		HeapSys:      objects + unused + free,
		StackInuse:   u(4),
		HeapObjects:  u(6),
		Sys:          u(5),
		NextGC:       u(7),
		NumGC:        uint32(u(8)),
	}
}

// GetMemorySnapshot 读取当前进程内存、Go 堆、OCR 加载状态与窗口计数。
//
// 只做轻量读取：runtime/metrics（无 STW）+ K32GetProcessMemoryInfo + 内存字段 +
// 窗口可见性；不触发 OCR 的原生引擎 PowerShell 探测（见 ocr.MemoryStatus 的说明），
// 前端诊断页可按 2 秒轮询。
func (s *DiagService) GetMemorySnapshot() *services.ApiResult {
	pm := sysutil.CurrentProcessMemory()
	ost := ocr.Default.MemoryStatus()
	var wins WindowStats
	if s.WindowStatsFn != nil {
		wins = s.WindowStatsFn()
	}
	var mods []WindowModule
	if s.WindowModulesFn != nil {
		mods = s.WindowModulesFn()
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
		Go: readGoMemory(),
		OCR: OCRMemory{
			Engine:      string(ost.Current),
			Loaded:      ost.EngineLoaded,
			ModelsReady: ost.ModelsReady,
			Downloading: ost.Downloading,
		},
		Windows: wins,
		Modules: mods,
	})
}
