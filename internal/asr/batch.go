package asr

// 后台批量转写队列：把选中的语音文件逐个转成同名 .txt，串行执行避免多进程抢内存。
//
// 任务状态常驻进程内存（不落库）：切换页面、关掉面板都不影响正在跑的队列；
// 每次状态变化向前端推整表快照 quickdock:asr:batch，量与下载页相当，且队列最多保留 200 条。
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"quickdock/internal/fsutil"
)

const (
	batchStatusPending   = "pending"
	batchStatusRunning   = "running"
	batchStatusDone      = "done"
	batchStatusFailed    = "failed"
	batchStatusCancelled = "cancelled"

	batchMaxJobs      = 200
	batchMaxFileBytes = 200 << 20
	batchConvertWait  = 3 * time.Minute
)

// AudioConverter 把非 WAV 音频转成 16kHz/16bit/mono WAV，返回临时 wav 路径与清理函数。
// 由 services/env 注入（它知道环境管理托管的 FFmpeg 装在哪），避免 internal/asr 反向依赖 internal/env。
type AudioConverter func(ctx context.Context, src string) (wavPath string, cleanup func(), err error)

// BatchJob 队列中的一条转写任务。
type BatchJob struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	StartedAt  int64  `json:"startedAt"`
	EndedAt    int64  `json:"endedAt"`
	DurationMs int64  `json:"durationMs"`
}

// BatchManager 串行转写队列。
type BatchManager struct {
	engine      *Engine
	mu          sync.Mutex
	jobs        []*BatchJob
	queue       []*BatchJob
	active      *BatchJob
	cancel      context.CancelFunc
	workerOn    bool
	seq         atomic.Uint64
	onUpdate    func([]BatchJob)
	converter   AudioConverter
	transcriber func(ctx context.Context, src string) (string, error)
}

// DefaultBatch 宿主单例队列，与 Default 引擎共用资产。
var DefaultBatch = NewBatchManager(Default)

// NewBatchManager 创建队列；引擎共用 asr.Default 的资产与常驻服务。
func NewBatchManager(engine *Engine) *BatchManager {
	return &BatchManager{engine: engine}
}

// SetUpdateCallback 注册状态快照回调（前端事件推流）。
func (m *BatchManager) SetUpdateCallback(fn func([]BatchJob)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUpdate = fn
}

// SetAudioConverter 注入 FFmpeg 转码器；nil 表示只支持 WAV。
func (m *BatchManager) SetAudioConverter(fn AudioConverter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.converter = fn
}

// SetTranscriber 替换单条识别实现；默认走 Engine.TranscribeFile（CLI）。
func (m *BatchManager) SetTranscriber(fn func(ctx context.Context, src string) (string, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.transcriber = fn
}

func (m *BatchManager) snapshotLocked() []BatchJob {
	out := make([]BatchJob, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, *j)
	}
	return out
}

func (m *BatchManager) emitLocked() {
	if m.onUpdate != nil {
		m.onUpdate(m.snapshotLocked())
	}
}

func (m *BatchManager) pruneLocked() {
	if len(m.jobs) <= batchMaxJobs {
		return
	}
	kept := make([]*BatchJob, 0, batchMaxJobs)
	for _, j := range m.jobs {
		if len(kept) < batchMaxJobs || !isTerminal(j.Status) {
			kept = append(kept, j)
		}
	}
	m.jobs = kept
}

func isTerminal(status string) bool {
	return status == batchStatusDone || status == batchStatusFailed || status == batchStatusCancelled
}

// List 返回当前任务快照（新任务在前，便于直接渲染）。
func (m *BatchManager) List() []BatchJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]BatchJob, 0, len(m.jobs))
	for i := len(m.jobs) - 1; i >= 0; i-- {
		out = append(out, *m.jobs[i])
	}
	return out
}

// TargetOf 返回某条任务的目标 txt 路径，供「打开结果」使用。
func (m *BatchManager) TargetOf(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.ID == id {
			return j.Target, true
		}
	}
	return "", false
}

// Enqueue 把一组语音文件加入后台队列。pathsJSON 为 JSON 字符串数组，outDir 为空时输出到各源文件目录。
// 返回新增任务数与当前快照；未就绪或格式不支持时直接返回错误。
func (m *BatchManager) Enqueue(pathsJSON, outDir string) (int, []BatchJob, error) {
	if !m.engine.Ready() {
		return 0, nil, ErrNotReady
	}
	var paths []string
	if err := json.Unmarshal([]byte(pathsJSON), &paths); err != nil {
		return 0, nil, fmt.Errorf("文件列表格式无效: %w", err)
	}
	if len(paths) == 0 {
		return 0, nil, errors.New("请先选择语音文件")
	}
	outDir = strings.TrimSpace(outDir)
	if outDir != "" {
		outDir = filepath.Clean(outDir)
		fi, err := os.Stat(outDir)
		if err != nil || !fi.IsDir() {
			return 0, nil, fmt.Errorf("输出目录不存在: %s", outDir)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	converter := m.converter

	// 同批去重、与在跑/排队中的任务去重，并预占目标 txt 名避免覆盖已有文件。
	inQueue := make(map[string]bool, len(m.queue))
	if m.active != nil {
		inQueue[strings.ToLower(m.active.Source)] = true
	}
	for _, j := range m.queue {
		inQueue[strings.ToLower(j.Source)] = true
	}
	reserved := make(map[string]bool)
	for _, j := range m.jobs {
		if isTerminal(j.Status) {
			continue
		}
		reserved[strings.ToLower(j.Target)] = true
	}

	added := 0
	for _, raw := range paths {
		src := strings.TrimSpace(raw)
		if src == "" {
			continue
		}
		fi, err := os.Stat(src)
		if err != nil || fi.IsDir() {
			return added, m.snapshotLocked(), fmt.Errorf("找不到音频文件: %s", src)
		}
		if fi.Size() == 0 || fi.Size() > batchMaxFileBytes {
			return added, m.snapshotLocked(), fmt.Errorf("音频文件无效或超过 %dMB: %s", batchMaxFileBytes>>20, filepath.Base(src))
		}
		ext := strings.ToLower(filepath.Ext(src))
		if ext != ".wav" && converter == nil {
			return added, m.snapshotLocked(), fmt.Errorf("仅支持 WAV 音频（其它格式需先安装 FFmpeg）: %s", filepath.Base(src))
		}
		if !SupportedAudioExt(ext) {
			return added, m.snapshotLocked(), fmt.Errorf("不支持的音频格式 %s: %s", ext, filepath.Base(src))
		}
		key := strings.ToLower(filepath.Clean(src))
		if inQueue[key] {
			continue
		}
		inQueue[key] = true

		dir := outDir
		if dir == "" {
			dir = filepath.Dir(src)
		}
		target := uniqueTxtPath(dir, strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)), reserved)
		reserved[strings.ToLower(target)] = true

		id := fmt.Sprintf("asr_%d_%d", time.Now().UnixMilli(), m.seq.Add(1))
		job := &BatchJob{
			ID:     id,
			Name:   filepath.Base(src),
			Source: filepath.Clean(src),
			Target: target,
			Status: batchStatusPending,
		}
		m.jobs = append(m.jobs, job)
		m.queue = append(m.queue, job)
		added++
	}
	if added == 0 {
		return 0, m.snapshotLocked(), nil
	}
	m.pruneLocked()
	m.emitLocked()
	m.startWorkerLocked()
	return added, m.snapshotLocked(), nil
}

// SupportedAudioExt 返回后台批量转写支持的音频扩展名。
func SupportedAudioExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".wav", ".mp3", ".m4a", ".aac", ".flac", ".ogg", ".opus", ".wma", ".webm", ".mp4", ".mkv":
		return true
	}
	return false
}

// uniqueTxtPath 在 dir 下找不冲突的 <base>.txt；reserved 防止同批撞名。
func uniqueTxtPath(dir, base string, reserved map[string]bool) string {
	candidate := filepath.Join(dir, base+".txt")
	if !reserved[strings.ToLower(candidate)] && !fileExists(candidate) {
		return candidate
	}
	for i := 2; i < 1000; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s_%d.txt", base, i))
		if !reserved[strings.ToLower(candidate)] && !fileExists(candidate) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s_%d.txt", base, time.Now().UnixNano()))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Cancel 取消排队中与正在运行的指定任务；返回受影响条数。
func (m *BatchManager) Cancel(ids []string) int {
	if len(ids) == 0 {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	n := 0
	kept := make([]*BatchJob, 0, len(m.queue))
	for _, j := range m.queue {
		if want[j.ID] {
			j.Status = batchStatusCancelled
			j.EndedAt = time.Now().UnixMilli()
			n++
			continue
		}
		kept = append(kept, j)
	}
	m.queue = kept
	if m.active != nil && want[m.active.ID] {
		m.active.Status = batchStatusCancelled
		m.active.EndedAt = time.Now().UnixMilli()
		if m.cancel != nil {
			m.cancel()
		}
		n++
	}
	if n > 0 {
		m.emitLocked()
	}
	return n
}

// Clear 清除已结束的任务记录，不影响排队与正在运行的任务。
func (m *BatchManager) Clear() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := make([]*BatchJob, 0, len(m.jobs))
	n := 0
	for _, j := range m.jobs {
		if isTerminal(j.Status) {
			n++
			continue
		}
		kept = append(kept, j)
	}
	m.jobs = kept
	if n > 0 {
		m.emitLocked()
	}
	return n
}

// Remove 删除指定终态任务；运行中的任务请先 Cancel。
func (m *BatchManager) Remove(ids []string) int {
	if len(ids) == 0 {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	kept := make([]*BatchJob, 0, len(m.jobs))
	n := 0
	for _, j := range m.jobs {
		if want[j.ID] && isTerminal(j.Status) {
			n++
			continue
		}
		kept = append(kept, j)
	}
	m.jobs = kept
	if n > 0 {
		m.emitLocked()
	}
	return n
}

func (m *BatchManager) startWorkerLocked() {
	if m.workerOn {
		return
	}
	m.workerOn = true
	go m.worker()
}

func (m *BatchManager) worker() {
	for {
		m.mu.Lock()
		if len(m.queue) == 0 {
			m.workerOn = false
			m.mu.Unlock()
			return
		}
		job := m.queue[0]
		m.queue = m.queue[1:]
		if job.Status == batchStatusCancelled {
			m.mu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		job.Status = batchStatusRunning
		job.StartedAt = time.Now().UnixMilli()
		m.active = job
		m.cancel = cancel
		m.emitLocked()
		m.mu.Unlock()

		m.runJob(ctx, job)

		m.mu.Lock()
		m.active = nil
		m.cancel = nil
		m.emitLocked()
		m.mu.Unlock()
		cancel()
	}
}

func (m *BatchManager) runJob(ctx context.Context, job *BatchJob) {
	start := time.Now()
	text, err := m.transcribeJob(ctx, job.Source)
	if err != nil {
		m.finishJob(job, batchStatusFailed, err.Error(), start)
		return
	}
	if ctx.Err() != nil {
		m.finishJob(job, batchStatusCancelled, "", start)
		return
	}
	content := strings.TrimSpace(CleanText(text))
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if err := fsutil.WriteFileAtomic(job.Target, []byte(content), 0644); err != nil {
		m.finishJob(job, batchStatusFailed, "写入 txt 失败: "+err.Error(), start)
		return
	}
	m.finishJob(job, batchStatusDone, "", start)
}

func (m *BatchManager) finishJob(job *BatchJob, status, errMsg string, start time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Cancel 可能已把状态标记为 cancelled，不要把取消后的子进程退出覆写成失败。
	if job.Status == batchStatusCancelled {
		return
	}
	job.Status = status
	job.Error = errMsg
	job.EndedAt = time.Now().UnixMilli()
	job.DurationMs = time.Since(start).Milliseconds()
	m.emitLocked()
}

func (m *BatchManager) transcribeJob(ctx context.Context, src string) (string, error) {
	m.mu.Lock()
	transcriber := m.transcriber
	m.mu.Unlock()
	if transcriber != nil {
		return transcriber(ctx, src)
	}
	ext := strings.ToLower(filepath.Ext(src))
	if ext == ".wav" {
		return m.engine.TranscribeFile(ctx, src)
	}
	m.mu.Lock()
	converter := m.converter
	m.mu.Unlock()
	if converter == nil {
		return "", errors.New("仅支持 WAV 音频（其它格式需先安装 FFmpeg）")
	}
	wav, cleanup, err := converter(ctx, src)
	if err != nil {
		return "", err
	}
	if cleanup != nil {
		defer cleanup()
	}
	return m.engine.TranscribeFile(ctx, wav)
}

// ConvertWithFFmpeg 返回 AudioConverter：用指定 ffmpeg 可执行文件把音频转成 16kHz/16bit/mono WAV。
// 仅用于 services/env 装配，便于单测直接注入自定义转换器。
func ConvertWithFFmpeg(ffmpegPath string) AudioConverter {
	return func(ctx context.Context, src string) (string, func(), error) {
		tmp, err := os.CreateTemp("", "qd-asr-batch-*.wav")
		if err != nil {
			return "", nil, err
		}
		wav := tmp.Name()
		_ = tmp.Close()
		cleanup := func() { _ = os.Remove(wav) }

		cctx, cancel := context.WithTimeout(ctx, batchConvertWait)
		defer cancel()
		cmd := exec.CommandContext(cctx, ffmpegPath,
			"-y", "-hide_banner", "-loglevel", "error",
			"-i", src, "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-f", "wav", wav,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			cleanup()
			if cctx.Err() != nil {
				return "", nil, fmt.Errorf("音频转换超时（已超过 %s）", batchConvertWait)
			}
			detail := strings.TrimSpace(string(out))
			if len(detail) > 300 {
				detail = detail[:300]
			}
			if detail != "" {
				return "", nil, fmt.Errorf("音频转换失败: %s", detail)
			}
			return "", nil, fmt.Errorf("音频转换失败: %w", err)
		}
		return wav, cleanup, nil
	}
}
