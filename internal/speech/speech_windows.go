//go:build windows

package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"quickdock/internal/logger"
)

const speakScript = `$ErrorActionPreference = 'Stop'
$text = [System.IO.File]::ReadAllText($env:QD_SPEECH_TEXT, [System.Text.Encoding]::UTF8)
if ([string]::IsNullOrWhiteSpace($text)) { exit 0 }
Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
try {
  if ($env:QD_SPEECH_VOICE) { $s.SelectVoice($env:QD_SPEECH_VOICE) }
  $rate = 0
  if ([int]::TryParse($env:QD_SPEECH_RATE, [ref]$rate)) { $s.Rate = $rate }
  $s.Speak($text)
} finally { $s.Dispose() }
`

const voicesScript = `Add-Type -AssemblyName System.Speech
$s = New-Object System.Speech.Synthesis.SpeechSynthesizer
$out = @()
foreach ($v in $s.GetInstalledVoices()) {
  if (-not $v.Enabled) { continue }
  $i = $v.VoiceInfo
  $out += [pscustomobject]@{ name = $i.Name; culture = $i.Culture.ToString(); gender = $i.Gender.ToString() }
}
$s.Dispose()
$out | ConvertTo-Json -Compress
`

func Supported() bool { return true }

// ListVoices 枚举系统已启用的 SAPI 音色。
func ListVoices() ([]Voice, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-Command", voicesScript)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("枚举系统音色失败: %w", err)
	}
	s := strings.TrimSpace(string(out))
	if s == "" || s == "null" {
		return nil, nil
	}
	if !strings.HasPrefix(s, "[") {
		s = "[" + s + "]"
	}
	var voices []Voice
	if err := json.Unmarshal([]byte(s), &voices); err != nil {
		return nil, fmt.Errorf("解析音色列表失败: %w", err)
	}
	return voices, nil
}

// Speak 用系统语音朗读文本；文本经临时文件传给 PowerShell，不进命令行与日志。
// 新朗读会先取消旧朗读。
func (e *Engine) Speak(parent context.Context, text, voice string, rate int) error {
	rawRunes := utf8.RuneCountInString(text)
	text = CleanForSpeech(text)
	if text == "" {
		logger.I("system TTS skipped: no speakable text (raw=%d runes)", rawRunes)
		// 先 Stop() 递增 gen 让旧轮回调失效，再只对当前轮回调一次结束：
		// 否则正在朗读 A 时来一条空文本 B，会误清前端状态且旧回调可重复触发。
		e.Stop()
		e.mu.Lock()
		fn := e.onEnd
		e.mu.Unlock()
		if fn != nil {
			fn(nil)
		}
		return nil
	}
	if v, ok := strings.CutPrefix(voice, edgeVoicePrefix); ok {
		return e.speakEdgeVoice(parent, text, v, rate)
	}
	e.Stop()

	tmp, err := os.CreateTemp("", "qd-speak-*.txt")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}

	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-Command", speakScript)
	cmd.Env = append(os.Environ(),
		"QD_SPEECH_TEXT="+name,
		"QD_SPEECH_VOICE="+voice,
		fmt.Sprintf("QD_SPEECH_RATE=%d", rate),
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	e.mu.Lock()
	e.gen++
	gen := e.gen
	e.cancel = cancel
	e.done = done
	e.speaking = true
	e.mu.Unlock()

	// 临时文本文件必须等 PowerShell 读完再删：原来在 Speak() 上 defer 删除，
	// 子进程还没启动文件就没了，朗读脚本读不到文本、静默无声。
	started := time.Now()
	if err := cmd.Start(); err != nil {
		_ = os.Remove(name)
		cancel()
		e.mu.Lock()
		if e.done == done {
			e.speaking = false
			e.cancel = nil
			e.done = nil
		}
		var fn func(error)
		if e.gen == gen {
			fn = e.onEnd
		}
		e.mu.Unlock()
		close(done)
		if fn != nil {
			fn(err)
		}
		return fmt.Errorf("启动系统朗读失败: %w", err)
	}

	logger.I("system TTS started: pid=%d runes=%d voice=%q rate=%d", cmd.Process.Pid, utf8.RuneCountInString(text), voice, rate)
	go func() {
		err := cmd.Wait()
		_ = os.Remove(name)
		cancel()
		if err == nil && ctx.Err() == nil {
			logger.I("system TTS done: pid=%d elapsed=%s", cmd.Process.Pid, time.Since(started))
		}
		if err != nil {
			// Stop()/父 context 取消会让 Windows 上的 PowerShell 以 exit status 1
			// 退出且 stderr 为空：这是主动停止，不是系统朗读失败，别记 WARN 也别弹错。
			if ctx.Err() != nil {
				logger.I("system TTS canceled: pid=%d elapsed=%s", cmd.Process.Pid, time.Since(started))
				err = nil
			} else {
				detail := strings.TrimSpace(stderr.String())
				if len(detail) > 300 {
					detail = detail[:300]
				}
				logger.W("system TTS failed: %v; stderr=%s", err, detail)
				if detail != "" {
					err = fmt.Errorf("%w (%s)", err, detail)
				}
			}
		}
		e.mu.Lock()
		if e.done == done {
			e.speaking = false
			e.cancel = nil
			e.done = nil
		}
		var fn func(error)
		if e.gen == gen {
			fn = e.onEnd
		}
		e.mu.Unlock()
		close(done)
		if fn != nil {
			fn(err)
		}
	}()
	return nil
}
