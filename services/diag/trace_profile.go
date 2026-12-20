package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/trace"
	"sync"
	"time"

	"quickdock/internal/platform"
	"quickdock/services"
)

// trace 采样时长：执行追踪记录每个 goroutine 的阻塞/调度/GC 事件，开销远高于
// CPU 采样，因此刻意比 CPU profile 短——默认 10 秒、上限 30 秒即可覆盖一次卡顿复现。
const (
	defaultTraceSeconds = 10
	maxTraceSeconds     = 30
)

type traceProfileState struct {
	mu        sync.Mutex
	file      *os.File
	path      string
	startedAt time.Time
	maxTime   time.Duration
	timer     *time.Timer
	last      TraceResult
}

// TraceStatus 当前执行追踪采样状态。文件仅保存于 QuickDock 数据目录的 diag 子目录。
type TraceStatus struct {
	Active           bool   `json:"active"`
	Path             string `json:"path"`
	StartedAt        string `json:"startedAt"`
	ElapsedSeconds   int    `json:"elapsedSeconds"`
	MaxSeconds       int    `json:"maxSeconds"`
	LastDurationSecs int    `json:"lastDurationSeconds"`
	LastSize         int64  `json:"lastSize"`
}

// TraceResult 已完成的 trace 摘要。
type TraceResult struct {
	Path         string `json:"path"`
	DurationSecs int    `json:"durationSeconds"`
	Size         int64  `json:"size"`
}

// StartTrace 开始当前进程的执行追踪（runtime/trace）。单次最长 30 秒，超时自动停止。
//
// trace 与 CPU 采样可共存：Go 在追踪期间会顺带纳入 CPU 样本，不冲突。
// 但 trace 本身是全局单例，同时只能有一个——由 traceProfileState.mu 保证。
func (s *DiagService) StartTrace(durationSeconds int) *services.ApiResult {
	if s.traceProfile == nil {
		return services.FailMsg("执行追踪器尚未初始化")
	}
	if durationSeconds <= 0 {
		durationSeconds = defaultTraceSeconds
	}
	if durationSeconds < 5 {
		durationSeconds = 5
	}
	if durationSeconds > maxTraceSeconds {
		durationSeconds = maxTraceSeconds
	}

	st := s.traceProfile
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.file != nil {
		return services.FailMsg("执行追踪已经在运行")
	}

	dir := filepath.Join(platform.DefaultDataDir(), "diag")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return services.Fail(fmt.Errorf("创建追踪目录失败: %w", err))
	}
	f, err := os.CreateTemp(dir, "trace-*.out")
	if err != nil {
		return services.Fail(fmt.Errorf("创建追踪文件失败: %w", err))
	}
	if err := trace.Start(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return services.Fail(fmt.Errorf("启动执行追踪失败: %w", err))
	}

	st.file = f
	st.path = f.Name()
	st.startedAt = time.Now()
	st.maxTime = time.Duration(durationSeconds) * time.Second
	st.timer = time.AfterFunc(st.maxTime, func() {
		_, _ = st.stop()
	})
	return services.Ok(st.statusLocked())
}

// StopTrace 停止追踪并刷新文件。未在采样时调用也安全。
func (s *DiagService) StopTrace() *services.ApiResult {
	if s.traceProfile == nil {
		return services.Ok(TraceResult{})
	}
	result, err := s.traceProfile.stop()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(result)
}

// GetTraceStatus 查询追踪状态及最近一次完成文件的摘要。
func (s *DiagService) GetTraceStatus() *services.ApiResult {
	if s.traceProfile == nil {
		return services.Ok(TraceStatus{})
	}
	st := s.traceProfile
	st.mu.Lock()
	defer st.mu.Unlock()
	return services.Ok(st.statusLocked())
}

func (st *traceProfileState) statusLocked() TraceStatus {
	status := TraceStatus{}
	if st.file != nil {
		status.Active = true
		status.Path = st.path
		status.StartedAt = st.startedAt.Format(time.RFC3339)
		status.ElapsedSeconds = int(time.Since(st.startedAt).Seconds())
		status.MaxSeconds = int(st.maxTime.Seconds())
	}
	if st.last.Path != "" {
		if !status.Active {
			status.Path = st.last.Path
		}
		status.LastDurationSecs = st.last.DurationSecs
		status.LastSize = st.last.Size
	}
	return status
}

func (st *traceProfileState) stop() (TraceResult, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.file == nil {
		return st.last, nil
	}
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	file := st.file
	path := st.path
	duration := int(time.Since(st.startedAt).Seconds())
	st.file = nil
	st.path = ""
	st.startedAt = time.Time{}
	st.maxTime = 0

	trace.Stop()
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return TraceResult{}, fmt.Errorf("刷新追踪文件失败: %w", err)
	}
	if err := file.Close(); err != nil {
		return TraceResult{}, fmt.Errorf("关闭追踪文件失败: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return TraceResult{}, fmt.Errorf("读取追踪文件状态失败: %w", err)
	}
	st.last = TraceResult{Path: path, DurationSecs: duration, Size: info.Size()}
	return st.last, nil
}
