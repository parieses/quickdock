// Package ocr 为 QuickDock 提供内建的文字识别能力。
//
// 两条引擎路径对上层只有一个接口：
//   - native：Windows.Media.Ocr（WinRT），免下载、随系统语言包，仅 Windows；
//   - paddle：go-ocr + PaddleOCR ONNX，离线、中英文，首次需下载约 178MB 模型。
//
// 刻意不依赖 ocr-tool 插件：插件随时可能被用户删除，内建能力必须自洽。
// 模型与设置落在 <dataDir>/runtime/ocr/，与环境管理里其它运行时同根（RuntimeRoot），
// 不占用插件的 plugin-data 目录。
package ocr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"quickdock/internal/platform"
)

// EngineID 引擎标识，落 settings.json，值稳定不变。
type EngineID string

const (
	EngineNative EngineID = "native"
	EnginePaddle EngineID = "paddle"

	ocrVersion = "1"
)

func (e EngineID) Valid() bool { return e == EngineNative || e == EnginePaddle }

// Line 单行识别结果。Box 为 [x1,y1,x2,y2] 原图像素坐标；
// 原生引擎拿不到坐标框，此时 Box 全 0、Score 为 1。
type Line struct {
	Text  string  `json:"text"`
	Box   [4]int  `json:"box"`
	Score float32 `json:"score"`
}

// Result 统一的识别结果。
type Result struct {
	Text      string `json:"text"`
	Lines     []Line `json:"lines"`
	Engine    string `json:"engine"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	LineCount int    `json:"lineCount"`
	ElapsedMs int64  `json:"elapsedMs"`
	Note      string `json:"note,omitempty"`
}

// AssetProgress 单个模型文件的下载进度。
type AssetProgress struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Done int64  `json:"done"`
	OK   bool   `json:"ok"`
}

// DownloadProgress 模型下载快照，供环境管理页渲染进度。
type DownloadProgress struct {
	Active  bool            `json:"active"`
	Current int             `json:"current"`
	Total   int             `json:"total"`
	Files   []AssetProgress `json:"files"`
	ErrMsg  string          `json:"errMsg"`
}

// EngineStatus 单个引擎的可用性。
type EngineStatus struct {
	ID        EngineID `json:"id"`
	Name      string   `json:"name"`
	Available bool     `json:"available"`
	Detail    string   `json:"detail"`
}

// Status 环境管理页与 AI 工具门控共用的综合状态。
type Status struct {
	Version      string           `json:"version"`
	Current      EngineID         `json:"current"`
	Engines      []EngineStatus   `json:"engines"`
	ModelDir     string           `json:"modelDir"`
	ModelsReady  bool             `json:"modelsReady"`
	CurrentReady bool             `json:"currentReady"`
	EngineLoaded bool             `json:"engineLoaded"`
	Download     DownloadProgress `json:"download"`
}

// Manager 全局单例持有当前引擎与 Paddle 引擎实例。
// Paddle 引擎非并发安全，识别全程持锁串行（与 ocr-tool 插件同策略）。
type Manager struct {
	mu         sync.Mutex
	current    EngineID
	paddle     *paddleEngine
	download   DownloadProgress
	onProgress func(DownloadProgress)
}

// Default 宿主、环境管理、AI 工具共用同一个实例——配置只此一份。
var Default = NewManager()

func NewManager() *Manager {
	ensureMigrated()
	m := &Manager{current: EngineNative}
	m.loadSettings()
	return m
}

// ensureMigrated 把早期版本留在 <dataDir>/ocr 的数据搬到 runtime/ocr。
// 整目录 rename 而不是复制：同盘原子、不重下 178MB；失败就放弃，后续按需重下。
var migrateOnce sync.Once

func ensureMigrated() {
	migrateOnce.Do(func() {
		legacy := filepath.Join(platform.DefaultDataDir(), "ocr")
		if _, err := os.Stat(legacy); err != nil {
			return
		}
		root := ocrRootPath()
		if _, err := os.Stat(root); err == nil {
			return
		}
		if err := os.MkdirAll(filepath.Dir(root), 0755); err != nil {
			return
		}
		if err := os.Rename(legacy, root); err == nil {
			return
		}
		// 整目录改名失败多半是旧目录里的 DLL 还被上一个实例载入着；退一步按文件搬，
		// 搬不动的留给「准备模型」重下，不能因为一次迁移失败就让用户重下 178MB。
		if err := copyTree(legacy, root); err != nil {
			return
		}
		_ = os.RemoveAll(legacy)
	})
}

// ocrRootPath 只算路径，不触发迁移——迁移自身要用它，不能互相递归。
func ocrRootPath() string { return filepath.Join(platform.DefaultDataDir(), "runtime", "ocr") }

func ocrRoot() string {
	ensureMigrated()
	return ocrRootPath()
}

func settingsFile() string { return filepath.Join(ocrRoot(), "settings.json") }

// ModelDir 模型与 onnxruntime 动态库的落盘目录。
func ModelDir() string { return filepath.Join(ocrRoot(), "models") }

// ModelsReady 供环境管理适配器上报「已安装版本」：只有 Paddle 模型齐备才算装过东西，
// 系统原生引擎随主程序分发，不产生任何安装记录。
func ModelsReady() bool { return allAssetsPresent(ModelDir()) }

func (m *Manager) loadSettings() {
	data, err := os.ReadFile(settingsFile())
	if err != nil {
		return
	}
	var s struct {
		Version string `json:"version"`
		Engine  string `json:"engine"`
	}
	if json.Unmarshal(data, &s) != nil || !EngineID(s.Engine).Valid() {
		return
	}
	m.current = EngineID(s.Engine)
}

func (m *Manager) saveSettingsLocked() error {
	if err := os.MkdirAll(ocrRoot(), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(map[string]string{
		"version": ocrVersion,
		"engine":  string(m.current),
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(settingsFile(), data, 0644)
}

// SetProgressCallback 设置下载进度回调（环境管理门面用它推 quickdock:env:progress）。
func (m *Manager) SetProgressCallback(cb func(DownloadProgress)) {
	m.mu.Lock()
	m.onProgress = cb
	m.mu.Unlock()
}

func (m *Manager) emitProgressLocked() {
	m.onProgress(m.download)
}

// MemoryStatus 内存诊断用的轻量状态快照。
//
// 与 Status() 的区别：Status 会触发 nativeAvailable()（可能起 PowerShell 探测
// 系统 OCR 语言包，缓存 30 秒）；诊断页每 2 秒刷新一次，不能反复拉子进程。
// 这里只读内存里的字段与几个模型文件的 Stat。
type MemoryStatus struct {
	Current      EngineID `json:"current"`
	EngineLoaded bool     `json:"engineLoaded"`
	ModelsReady  bool     `json:"modelsReady"`
	Downloading  bool     `json:"downloading"`
}

// MemoryStatus 返回当前 OCR 引擎与模型加载状态（不触发外部探测）。
func (m *Manager) MemoryStatus() MemoryStatus {
	m.mu.Lock()
	cur := m.current
	downloading := m.download.Active
	p := m.paddle
	m.mu.Unlock()
	return MemoryStatus{
		Current:      cur,
		EngineLoaded: p != nil && p.isLoaded(),
		ModelsReady:  allAssetsPresent(ModelDir()),
		Downloading:  downloading,
	}
}

// Current 返回当前选中的引擎。
func (m *Manager) Current() EngineID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}

// SetEngine 切换引擎。Paddle 首次使用前仍需 Prepare 下载模型。
func (m *Manager) SetEngine(id EngineID) error {
	if !id.Valid() {
		return fmt.Errorf("未知引擎 %q（可选 native / paddle）", id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current = id
	return m.saveSettingsLocked()
}

// Status 汇总两引擎可用性、模型状态与下载进度。
func (m *Manager) Status() Status {
	nativeOK, nativeDetail := nativeAvailable()
	modelsOK := ModelsReady()
	current := m.Current()
	st := Status{
		Version:     ocrVersion,
		Current:     current,
		ModelDir:    ModelDir(),
		ModelsReady: modelsOK,
		// 原生引擎无需「加载模型」，语言包探测通过即可用；Paddle 只认模型是否齐备
		// （引擎实例懒加载，模型齐备就能识别）。EngineLoaded 仍保留给 Paddle 调试状态。
		CurrentReady: current == EngineNative && nativeOK || current == EnginePaddle && modelsOK,
		Engines: []EngineStatus{
			{ID: EngineNative, Name: "系统原生", Available: nativeOK, Detail: nativeDetail},
			{ID: EnginePaddle, Name: "PaddleOCR ONNX", Available: modelsOK, Detail: paddleDetail(modelsOK)},
		},
	}
	m.mu.Lock()
	st.Download = m.download
	if m.paddle != nil {
		st.EngineLoaded = m.paddle.loaded
	}
	m.mu.Unlock()
	return st
}

func paddleDetail(ready bool) string {
	if ready {
		return "模型已就绪，离线识别中英文"
	}
	return "首次使用需下载约 178MB 模型（ModelScope）"
}

// Recognize 按当前引擎识别图片。context 取消会中断原生引擎的 PowerShell 与模型下载。
func (m *Manager) Recognize(ctx context.Context, imgPath string) (Result, error) {
	if _, err := os.Stat(imgPath); err != nil {
		return Result{}, fmt.Errorf("读取图片失败: %w", err)
	}
	engine := m.Current()
	start := time.Now()
	var res Result
	var err error
	switch engine {
	case EngineNative:
		res, err = nativeRecognize(ctx, imgPath)
	case EnginePaddle:
		if !allAssetsPresent(ModelDir()) {
			return Result{}, errors.New("PaddleOCR 模型未就绪：请先在环境管理页点「准备模型」")
		}
		m.mu.Lock()
		if m.paddle == nil {
			m.paddle = newPaddleEngine()
		}
		p := m.paddle
		m.mu.Unlock()
		res, err = p.recognize(imgPath)
	default:
		return Result{}, fmt.Errorf("未知引擎 %q", engine)
	}
	if err != nil {
		return Result{}, err
	}
	res.Engine = string(engine)
	if res.ElapsedMs == 0 {
		res.ElapsedMs = time.Since(start).Milliseconds()
	}
	if res.LineCount == 0 {
		res.LineCount = len(res.Lines)
	}
	return res, nil
}

// Prepare 异步下载 PaddleOCR 模型（立即返回，进度经回调推送）。
// 重复调用在下载中时直接返回 false，不会起第二个下载线程。
func (m *Manager) Prepare() bool {
	m.mu.Lock()
	if m.download.Active {
		m.mu.Unlock()
		return false
	}
	m.download = DownloadProgress{Active: true, Total: len(requiredAssets())}
	m.download.Files = make([]AssetProgress, len(requiredAssets()))
	for i, a := range requiredAssets() {
		m.download.Files[i].Name = filepath.Base(a.repoRel)
	}
	m.emitProgressLocked()
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.download.Active = false
			m.emitProgressLocked()
			m.mu.Unlock()
		}()
		// 先把已加载的引擎卸掉：onnxruntime.dll 被载入后是无法覆盖的，
		// 边用边下只会在 rename 那一步拿到 Access is denied。
		m.mu.Lock()
		if m.paddle != nil {
			m.paddle.reset()
		}
		m.mu.Unlock()
		if err := downloadAll(ModelDir(), func(i int, p AssetProgress) {
			m.mu.Lock()
			m.download.Files[i] = p
			m.emitProgressLocked()
			m.mu.Unlock()
		}); err != nil {
			m.mu.Lock()
			m.download.ErrMsg = err.Error()
			m.emitProgressLocked()
			m.mu.Unlock()
			return
		}
		// 新模型落盘后让引擎下次识别重新加载，避免继续用旧权重。
		m.mu.Lock()
		if m.paddle != nil {
			m.paddle.reset()
		}
		m.download.ErrMsg = ""
		m.emitProgressLocked()
		m.mu.Unlock()
	}()
	return true
}

// ReleaseSoon 请求在 d 之后释放已加载的 PaddleOCR 会话（期间若又有识别会自动重新计时）。
// 供剪贴板后台 OCR 在队列排空后调用：一批识别做完就尽快把内存还回去。
func (m *Manager) ReleaseSoon(d time.Duration) {
	m.mu.Lock()
	p := m.paddle
	m.mu.Unlock()
	if p != nil {
		p.idleReleaseSoon(d)
	}
}

// Unload 立即销毁已加载的 PaddleOCR 会话，把 onnxruntime 占用的内存还给系统。
// 只影响内存里的会话，不动模型文件与设置；下次识别会按需重新加载（首次约数秒）。
func (m *Manager) Unload() {
	m.mu.Lock()
	p := m.paddle
	m.mu.Unlock()
	if p != nil {
		p.reset()
	}
}

// DeleteModels 删除模型目录（178MB 回收）。正在下载时拒绝，避免边删边写。
func (m *Manager) DeleteModels() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.download.Active {
		return errors.New("模型正在下载，请等下载结束再删除")
	}
	if m.paddle != nil {
		m.paddle.reset()
	}
	return os.RemoveAll(ModelDir())
}

// OpenModelDir 在文件管理器里打开模型目录，便于用户自行核对/清理。
func OpenModelDir() error {
	dir := ModelDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return platform.ShellOpen(dir, "")
}
