package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sync"
	"time"

	"quickdock/internal/platform"
	"quickdock/services"
)

const (
	defaultCPUProfileSeconds = 30
	maxCPUProfileSeconds     = 120
)

type cpuProfileState struct {
	mu        sync.Mutex
	file      *os.File
	path      string
	startedAt time.Time
	maxTime   time.Duration
	timer     *time.Timer
	last      CPUProfileResult
}

// CPUProfileStatus 当前 CPU 采样状态。profile 文件仅保存于 QuickDock 数据目录的 diag 子目录。
type CPUProfileStatus struct {
	Active           bool   `json:"active"`
	Path             string `json:"path"`
	StartedAt        string `json:"startedAt"`
	ElapsedSeconds   int    `json:"elapsedSeconds"`
	MaxSeconds       int    `json:"maxSeconds"`
	LastDurationSecs int    `json:"lastDurationSeconds"`
	LastSize         int64  `json:"lastSize"`
}

// CPUProfileResult 已完成的 CPU profile 摘要。
type CPUProfileResult struct {
	Path         string `json:"path"`
	DurationSecs int    `json:"durationSeconds"`
	Size         int64  `json:"size"`
}

// StartCPUProfile 开始当前进程的 CPU 采样。单次最长两分钟，超时自动停止。
func (s *DiagService) StartCPUProfile(durationSeconds int) *services.ApiResult {
	if s.cpuProfile == nil {
		return services.FailMsg("CPU profiler 尚未初始化")
	}
	if durationSeconds <= 0 {
		durationSeconds = defaultCPUProfileSeconds
	}
	if durationSeconds < 10 {
		durationSeconds = 10
	}
	if durationSeconds > maxCPUProfileSeconds {
		durationSeconds = maxCPUProfileSeconds
	}

	st := s.cpuProfile
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.file != nil {
		return services.FailMsg("CPU 采样已经在运行")
	}

	dir := filepath.Join(platform.DefaultDataDir(), "diag")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return services.Fail(fmt.Errorf("创建 CPU profile 目录失败: %w", err))
	}
	f, err := os.CreateTemp(dir, "cpu-profile-*.pprof")
	if err != nil {
		return services.Fail(fmt.Errorf("创建 CPU profile 文件失败: %w", err))
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return services.Fail(fmt.Errorf("启动 CPU 采样失败: %w", err))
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

// StopCPUProfile 停止采样并刷新 profile 文件。未在采样时调用也安全。
func (s *DiagService) StopCPUProfile() *services.ApiResult {
	if s.cpuProfile == nil {
		return services.Ok(CPUProfileResult{})
	}
	result, err := s.cpuProfile.stop()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(result)
}

// GetCPUProfileStatus 查询采样状态及最近一次完成文件的摘要。
func (s *DiagService) GetCPUProfileStatus() *services.ApiResult {
	if s.cpuProfile == nil {
		return services.Ok(CPUProfileStatus{})
	}
	st := s.cpuProfile
	st.mu.Lock()
	defer st.mu.Unlock()
	return services.Ok(st.statusLocked())
}

func (st *cpuProfileState) statusLocked() CPUProfileStatus {
	status := CPUProfileStatus{}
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

func (st *cpuProfileState) stop() (CPUProfileResult, error) {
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

	pprof.StopCPUProfile()
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return CPUProfileResult{}, fmt.Errorf("刷新 CPU profile 失败: %w", err)
	}
	if err := file.Close(); err != nil {
		return CPUProfileResult{}, fmt.Errorf("关闭 CPU profile 文件失败: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return CPUProfileResult{}, fmt.Errorf("读取 CPU profile 文件状态失败: %w", err)
	}
	st.last = CPUProfileResult{Path: path, DurationSecs: duration, Size: info.Size()}
	return st.last, nil
}
