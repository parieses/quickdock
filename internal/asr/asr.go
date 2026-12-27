package asr

// 离线语音转文字引擎（sherpa-onnx + SenseVoice-Small-int8）。
//
// 与 internal/ocr 同构：运行时与模型按需下载到 <dataDir>/runtime/asr/，
// 识别通过独立子进程 sherpa-onnx-offline.exe 完成，不引入 cgo、不调用云端接口。
// 资产落盘后全程离线，音频只作为临时 wav 文件传给本机 CLI。
import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"quickdock/internal/platform"
)

const (
	// RuntimeVersion 托管的 sherpa-onnx 便携包版本。
	RuntimeVersion = "2.0.3"
	// ModelName 展示给用户的模型名称。
	ModelName = "SenseVoice-Small-int8"
	// StreamModelName 逐字流式预览用的中文流式模型名称。
	StreamModelName = "Streaming-Zipformer-CTC-zh-int8"
	// DisplayVersion 环境管理侧栏的单版本语义标识。
	DisplayVersion = "1"

	exeName        = "sherpa-onnx-offline.exe"
	unixExeName    = "sherpa-onnx-offline"
	streamExeName  = "sherpa-onnx-online-websocket-server.exe"
	modelFile      = "model.int8.onnx"
	tokensFile     = "tokens.txt"
	runtimeArchive = "sherpa-onnx-v" + RuntimeVersion + "-win-x64-shared-MD-Release.tar.bz2"
)

var (
	// ErrUnsupportedPlatform 当前平台没有预编译的 sherpa-onnx CLI 便携包。
	ErrUnsupportedPlatform = errors.New("离线语音转文字目前仅支持 Windows x64")
	// ErrNotReady 运行时或模型尚未准备完成。
	ErrNotReady = errors.New("离线语音转文字尚未就绪，请先在环境管理中准备运行时与模型")
	// ErrBusy 已有一次准备任务在跑。
	ErrBusy = errors.New("正在准备离线语音转文字，请稍候")
	// ErrAlreadyRecording 已有录音在进行，麦克风是独占设备。
	ErrAlreadyRecording = errors.New("已在录音中")
	// ErrNotRecording 当前没有录音会话。
	ErrNotRecording = errors.New("当前未在录音")
)

// Progress 资产准备进度，经门面映射到 quickdock:env:progress。
type Progress struct {
	Active  bool   `json:"active"`
	Stage   string `json:"stage"` // download | extract | done | error
	Message string `json:"message"`
	Written int64  `json:"written"`
	Total   int64  `json:"total"`
	ErrMsg  string `json:"errMsg"`
}

// Status 环境管理面板展示的状态快照。
type Status struct {
	Version          string   `json:"version"`
	ModelName        string   `json:"modelName"`
	StreamModelName  string   `json:"streamModelName"`
	RuntimeReady     bool     `json:"runtimeReady"`
	ModelReady       bool     `json:"modelReady"`
	StreamModelReady bool     `json:"streamModelReady"`
	Ready            bool     `json:"ready"`
	Supported        bool     `json:"supported"`
	BaseDir          string   `json:"baseDir"`
	RuntimeDir       string   `json:"runtimeDir"`
	ModelDir         string   `json:"modelDir"`
	StreamModelDir   string   `json:"streamModelDir"`
	ExePath          string   `json:"exePath"`
	Download         Progress `json:"download"`
}

// Engine 管理资产目录与准备任务。
type Engine struct {
	baseDir    string
	mu         sync.Mutex
	busy       bool
	streamBusy bool
	dl         Progress
	client     *http.Client
	onProg     func(Progress)
}

// Default 宿主单例。构造函数不碰网络也不建目录，状态全由目录探测得出。
var Default = New(filepath.Join(platform.DefaultDataDir(), "runtime", "asr"))

func New(baseDir string) *Engine {
	return &Engine{baseDir: baseDir, client: &http.Client{}}
}

// SetTransport 注入宿主提供的系统代理感知 http.RoundTripper（env.ProxyTransport），
// 使下载跟随系统代理设置，而不是由本包自行指定代理或镜像。
// 放在此处注入是为了避免 internal/asr 反向依赖 internal/env 造成包循环。
func (e *Engine) SetTransport(rt http.RoundTripper) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.client.Transport = rt
}

// SetProgressCallback 注册进度回调；nil 表示取消订阅。
func (e *Engine) SetProgressCallback(fn func(Progress)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onProg = fn
}

func (e *Engine) emit(p Progress) {
	e.mu.Lock()
	e.dl = p
	fn := e.onProg
	e.mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

func (e *Engine) BaseDir() string    { return e.baseDir }
func (e *Engine) RuntimeDir() string { return filepath.Join(e.baseDir, "runtime") }
func (e *Engine) ModelDir() string   { return filepath.Join(e.baseDir, "models") }

func (e *Engine) ExePath() string {
	name := exeName
	if runtime.GOOS != "windows" {
		name = unixExeName
	}
	return filepath.Join(e.RuntimeDir(), "bin", name)
}

func (e *Engine) ModelPath() string  { return filepath.Join(e.ModelDir(), modelFile) }
func (e *Engine) TokensPath() string { return filepath.Join(e.ModelDir(), tokensFile) }

// StreamModelDir 流式模型独立目录，与 SenseVoice 模型分开，互不覆盖。
func (e *Engine) StreamModelDir() string { return filepath.Join(e.ModelDir(), "stream") }
func (e *Engine) StreamModelPath() string {
	return filepath.Join(e.StreamModelDir(), modelFile)
}
func (e *Engine) StreamTokensPath() string {
	return filepath.Join(e.StreamModelDir(), tokensFile)
}
func (e *Engine) StreamExePath() string {
	return filepath.Join(e.RuntimeDir(), "bin", streamExeName)
}

// Supported 是否有对应平台的预编译 CLI 包。
func Supported() bool { return runtime.GOOS == "windows" && runtime.GOARCH == "amd64" }

func isFileNonEmpty(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir() && fi.Size() > 0
}

func (e *Engine) RuntimeReady() bool { return isFileNonEmpty(e.ExePath()) }
func (e *Engine) ModelReady() bool {
	return isFileNonEmpty(e.ModelPath()) && isFileNonEmpty(e.TokensPath())
}
func (e *Engine) StreamModelReady() bool {
	return isFileNonEmpty(e.StreamModelPath()) && isFileNonEmpty(e.StreamTokensPath())
}
func (e *Engine) Ready() bool { return e.RuntimeReady() && e.ModelReady() }

func (e *Engine) isBusy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.busy || e.streamBusy
}

// Status 返回当前资产状态与最近一次准备进度。
func (e *Engine) Status() Status {
	e.mu.Lock()
	dl := e.dl
	e.mu.Unlock()
	return Status{
		Version:          RuntimeVersion,
		ModelName:        ModelName,
		StreamModelName:  StreamModelName,
		RuntimeReady:     e.RuntimeReady(),
		ModelReady:       e.ModelReady(),
		StreamModelReady: e.StreamModelReady(),
		Ready:            e.Ready(),
		Supported:        Supported(),
		BaseDir:          e.baseDir,
		RuntimeDir:       e.RuntimeDir(),
		ModelDir:         e.ModelDir(),
		StreamModelDir:   e.StreamModelDir(),
		ExePath:          e.ExePath(),
		Download:         dl,
	}
}

// Prepare 异步补齐 sherpa-onnx CLI 与 SenseVoice int8 模型；已落盘资产直接跳过。
// 返回 false 表示已有一轮准备在进行中。
func (e *Engine) Prepare() bool {
	e.mu.Lock()
	if e.busy {
		e.mu.Unlock()
		return false
	}
	e.busy = true
	dl := Progress{Active: true, Stage: "download", Message: "正在准备离线语音转文字"}
	e.dl = dl
	e.mu.Unlock()
	e.emit(dl)

	go func() {
		defer func() {
			e.mu.Lock()
			e.busy = false
			e.mu.Unlock()
		}()
		err := e.prepareSync()
		if err != nil {
			e.emit(Progress{Active: false, Stage: "error", ErrMsg: err.Error(), Message: err.Error()})
			return
		}
		e.emit(Progress{Active: false, Stage: "done", Message: "离线语音转文字已就绪"})
	}()
	return true
}

func (e *Engine) prepareSync() error {
	if !Supported() {
		return ErrUnsupportedPlatform
	}
	if err := e.prepareRuntime(); err != nil {
		return fmt.Errorf("准备 sherpa-onnx 运行时失败: %w", err)
	}
	if err := e.prepareModel(); err != nil {
		return fmt.Errorf("准备 SenseVoice 模型失败: %w", err)
	}
	return nil
}

// DeleteRuntime 删除 sherpa-onnx 运行时目录；模型保留。
func (e *Engine) DeleteRuntime() error {
	if e.isBusy() {
		return ErrBusy
	}
	return os.RemoveAll(e.RuntimeDir())
}

// DeleteModels 删除模型目录（SenseVoice 约 229MB + 流式模型约 155MB）；运行时保留。
func (e *Engine) DeleteModels() error {
	if e.isBusy() {
		return ErrBusy
	}
	return os.RemoveAll(e.ModelDir())
}

// DeleteStreamModel 只删除流式模型目录，保留 SenseVoice 与运行时。
func (e *Engine) DeleteStreamModel() error {
	if e.isBusy() {
		return ErrBusy
	}
	return os.RemoveAll(e.StreamModelDir())
}

// DeleteAll 清理整个资产目录，供环境管理「删除」入口使用。
func (e *Engine) DeleteAll() error {
	if e.isBusy() {
		return ErrBusy
	}
	return os.RemoveAll(e.baseDir)
}
