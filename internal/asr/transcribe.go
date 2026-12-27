package asr

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	maxWavBytes    = 50 << 20
	transcribeWait = 2 * time.Minute
)

var senseVoiceTagRe = regexp.MustCompile(`<\|[^|]+\|>`)

// CleanText 去掉 SenseVoice 富文本标签（语种/情绪/事件），保留转写正文与标点。
func CleanText(s string) string {
	return strings.TrimSpace(senseVoiceTagRe.ReplaceAllString(s, ""))
}

// TranscribeFile 用本机 sherpa-onnx-offline CLI 识别一段 16kHz/16bit/mono WAV。
// 音频不出本机，CLI 以独立子进程运行，超时即杀进程。
func (e *Engine) TranscribeFile(ctx context.Context, wavPath string) (string, error) {
	if !Supported() {
		return "", ErrUnsupportedPlatform
	}
	if !e.Ready() {
		return "", ErrNotReady
	}
	wavPath = strings.TrimSpace(wavPath)
	if !strings.EqualFold(filepath.Ext(wavPath), ".wav") {
		return "", errors.New("仅支持 WAV 音频文件")
	}
	fi, err := os.Stat(wavPath)
	if err != nil {
		return "", fmt.Errorf("读取音频失败: %w", err)
	}
	if fi.IsDir() || fi.Size() == 0 || fi.Size() > maxWavBytes {
		return "", fmt.Errorf("音频文件无效或超过 %dMB", maxWavBytes>>20)
	}
	absWav, err := filepath.Abs(wavPath)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, transcribeWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.ExePath(),
		"--tokens="+e.TokensPath(),
		"--sense-voice-model="+e.ModelPath(),
		"--num-threads=4",
		"--sense-voice-use-itn=1",
		absWav,
	)
	cmd.Dir = filepath.Join(e.RuntimeDir(), "bin")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("识别超时（已超过 %s）", transcribeWait)
		}
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 400 {
			detail = detail[:400]
		}
		if detail != "" {
			return "", fmt.Errorf("离线识别失败: %w (%s)", err, detail)
		}
		return "", fmt.Errorf("离线识别失败: %w", err)
	}
	text, err := parseCLIText(stdout.String())
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 400 {
			detail = detail[:400]
		}
		if detail != "" {
			return "", fmt.Errorf("%w (%s)", err, detail)
		}
		return "", err
	}
	return text, nil
}

// TranscribeWAV 识别内存中的 WAV 字节：优先走常驻离线 WebSocket 服务（模型只加载一次），
// 不可用时回退到 CLI 子进程。供录音按钮链路使用，音频不进 WebView 桥、不进剪贴板或数据库。
func (e *Engine) TranscribeWAV(ctx context.Context, wav []byte) (string, error) {
	if len(wav) <= 44 {
		return "", errors.New("录音内容为空")
	}
	if text, err := e.transcribeResident(ctx, wav); err == nil && strings.TrimSpace(text) != "" {
		return text, nil
	}
	tmp, err := os.CreateTemp("", "qd-voice-*.wav")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(wav); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return e.TranscribeFile(ctx, name)
}

// transcribeResident 把 WAV 中的 16kHz/16bit/mono PCM 按 8B 头 + float32 发给常驻离线服务。
func (e *Engine) transcribeResident(ctx context.Context, wav []byte) (string, error) {
	if !Supported() || !e.Ready() {
		return "", ErrNotReady
	}
	pcm, err := wavPCM(wav)
	if err != nil {
		return "", err
	}
	if len(pcm) < 2 {
		return "", errors.New("录音内容为空")
	}
	conn, err := offlineResident.dial(e, ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	payload := make([]byte, 8+len(pcm)/2*4)
	binary.LittleEndian.PutUint32(payload[0:4], captureSampleRate)
	binary.LittleEndian.PutUint32(payload[4:8], uint32(len(pcm)/2*4))
	for i := 0; i < len(pcm)/2; i++ {
		v := float32(int16(binary.LittleEndian.Uint16(pcm[i*2:i*2+2]))) / 32768.0
		binary.LittleEndian.PutUint32(payload[8+i*4:12+i*4], math.Float32bits(v))
	}
	writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	const chunk = 16384
	for off := 0; off < len(payload); off += chunk {
		end := off + chunk
		if end > len(payload) {
			end = len(payload)
		}
		if err := conn.Write(writeCtx, websocket.MessageBinary, payload[off:end]); err != nil {
			return "", fmt.Errorf("发送定稿音频失败: %w", err)
		}
	}
	_, raw, err := conn.Read(writeCtx)
	if err != nil {
		return "", fmt.Errorf("读取定稿结果失败: %w", err)
	}
	text, err := parseCLIText(string(raw))
	if err != nil {
		return "", err
	}
	return CleanText(text), nil
}

// wavPCM 提取标准 RIFF/WAVE 中的 data 块，仅接受 16kHz/16bit/mono。
func wavPCM(wav []byte) ([]byte, error) {
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, errors.New("无效的 WAV 头")
	}
	if binary.LittleEndian.Uint16(wav[34:36]) != 16 ||
		binary.LittleEndian.Uint16(wav[22:24]) != 1 ||
		binary.LittleEndian.Uint32(wav[24:28]) != captureSampleRate {
		return nil, errors.New("WAV 格式与常驻服务不匹配")
	}
	for off := 12; off+8 <= len(wav); {
		id := string(wav[off : off+4])
		size := int(binary.LittleEndian.Uint32(wav[off+4 : off+8]))
		start := off + 8
		if start > len(wav) {
			break
		}
		if start+size > len(wav) {
			size = len(wav) - start
		}
		if id == "data" {
			return wav[start : start+size], nil
		}
		off = start + size + (size % 2)
	}
	return nil, errors.New("WAV 缺少 data 块")
}

// parseCLIText 兼容 sherpa-onnx-offline 的 JSON 行与旧式 `text:` 输出。
func parseCLIText(out string) (string, error) {
	var texts []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "{") {
			var obj struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(line), &obj); err == nil && strings.TrimSpace(obj.Text) != "" {
				texts = append(texts, CleanText(obj.Text))
			}
			continue
		}
		if i := strings.Index(line, `"text"`); i >= 0 {
			rest := strings.TrimSpace(line[i+len(`"text"`):])
			rest = strings.TrimPrefix(rest, ":")
			rest = strings.TrimSpace(rest)
			var s string
			if json.Unmarshal([]byte(rest), &s) == nil && strings.TrimSpace(s) != "" {
				texts = append(texts, CleanText(s))
			}
			continue
		}
		if strings.HasPrefix(line, "text:") {
			if s := CleanText(strings.TrimPrefix(line, "text:")); s != "" {
				texts = append(texts, s)
			}
		}
	}
	if len(texts) == 0 {
		return "", errors.New("离线识别未返回文本")
	}
	return strings.Join(texts, "\n"), nil
}
