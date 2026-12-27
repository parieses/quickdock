package env

// 环境管理 · 离线语音转文字后台批量任务门面。
//
// 队列本体在 internal/asr/batch.go：串行转写、写同名 txt、状态快照经 quickdock:asr:batch 推送。
// 这里只做参数校验、FFmpeg 探测注入与「打开结果文件」等宿主能力。
import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"quickdock/internal/asr"
	envengine "quickdock/internal/env"
	"quickdock/internal/platform"
	"quickdock/services"
)

// initASRBatch 把批量队列的状态推送与音频转码器接入宿主。
func initASRBatch(app *services.AppService) {
	asr.DefaultBatch.SetUpdateCallback(func(jobs []asr.BatchJob) {
		if app.App() == nil {
			return
		}
		app.App().Event.Emit("quickdock:asr:batch", jobs)
	})
	// 动态查找 FFmpeg：用户在环境管理装好 FFmpeg 后无需重启就能转 mp3/m4a 等格式。
	asr.DefaultBatch.SetAudioConverter(func(ctx context.Context, src string) (string, func(), error) {
		ffmpeg := findASRFFmpeg()
		if ffmpeg == "" {
			return "", nil, errors.New("未找到 FFmpeg，无法转换非 WAV 音频；可在环境管理中安装 FFmpeg，或改用 WAV 文件")
		}
		return asr.ConvertWithFFmpeg(ffmpeg)(ctx, src)
	})
}

// findASRFFmpeg 优先取环境管理托管的便携 FFmpeg，其次取系统 PATH 里的 ffmpeg。
func findASRFFmpeg() string {
	exe := "ffmpeg"
	if runtime.GOOS == "windows" {
		exe = "ffmpeg.exe"
	}
	for _, inst := range envengine.NewFFmpegRuntime().InstalledVersions() {
		if inst.Scope != "portable" {
			continue
		}
		p := filepath.Join(inst.Path, "bin", exe)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return p
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

// EnvASRBatchAdd 把一组语音文件加入后台转写队列，逐个生成同名 .txt。
// pathsJSON 为 JSON 字符串数组；outDir 为空时输出到各源文件所在目录。
func (s *EnvironmentService) EnvASRBatchAdd(pathsJSON, outDir string) *services.ApiResult {
	_, jobs, err := asr.DefaultBatch.Enqueue(pathsJSON, outDir)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(jobs)
}

// EnvASRBatchList 返回当前后台任务快照（新任务在前）。
func (s *EnvironmentService) EnvASRBatchList() *services.ApiResult {
	return services.Ok(asr.DefaultBatch.List())
}

// EnvASRBatchCancel 取消排队中或正在运行的指定任务；idsJSON 为 JSON 字符串数组。
func (s *EnvironmentService) EnvASRBatchCancel(idsJSON string) *services.ApiResult {
	ids, err := parseASRBatchIDs(idsJSON)
	if err != nil {
		return services.Fail(err)
	}
	asr.DefaultBatch.Cancel(ids)
	return services.Ok(asr.DefaultBatch.List())
}

// EnvASRBatchRemove 删除指定的已结束任务记录。
func (s *EnvironmentService) EnvASRBatchRemove(idsJSON string) *services.ApiResult {
	ids, err := parseASRBatchIDs(idsJSON)
	if err != nil {
		return services.Fail(err)
	}
	asr.DefaultBatch.Remove(ids)
	return services.Ok(asr.DefaultBatch.List())
}

// EnvASRBatchClear 清空所有已结束任务记录，不影响排队与运行中的任务。
func (s *EnvironmentService) EnvASRBatchClear() *services.ApiResult {
	asr.DefaultBatch.Clear()
	return services.Ok(asr.DefaultBatch.List())
}

// EnvASRBatchOpen 在默认程序中打开某条任务生成的 txt 文件。
func (s *EnvironmentService) EnvASRBatchOpen(id string) *services.ApiResult {
	target, ok := asr.DefaultBatch.TargetOf(id)
	if !ok {
		return services.FailMsg("找不到这条转写任务")
	}
	if err := platform.ShellOpen(target, ""); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// EnvASRFFmpegReady 是否已具备 FFmpeg（决定能否批量转 mp3/m4a 等非 WAV 音频）。
func (s *EnvironmentService) EnvASRFFmpegReady() *services.ApiResult {
	return services.Ok(findASRFFmpeg() != "")
}

func parseASRBatchIDs(s string) ([]string, error) {
	var ids []string
	if err := json.Unmarshal([]byte(s), &ids); err != nil {
		return nil, err
	}
	return ids, nil
}
