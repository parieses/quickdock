//go:build windows

package speech

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/sysutil"
)

// WinRT MediaPlayer 直接播放 MP3，无需外部解码器；进程被 ctx 取消即停止出声。
const edgePlayScript = `$ErrorActionPreference = 'Stop'
$ms = [Windows.Media.Core.MediaSource,Windows.Media.Core,ContentType=WindowsRuntime]::CreateFromUri(([Uri]$env:QD_EDGE_MP3).AbsoluteUri)
$player = New-Object Windows.Media.Playback.MediaPlayer
try {
  $player.Source = $ms
  $player.Play()
  $sw = [Diagnostics.Stopwatch]::StartNew()
  $seenPlaying = $false
  while ($sw.Elapsed.TotalSeconds -lt 600) {
    $st = $player.PlaybackSession.PlaybackState
    if ($st -eq 'Playing') { $seenPlaying = $true }
    elseif ($seenPlaying -and ($st -eq 'Ended' -or $st -eq 'Paused' -or $st -eq 'None')) { break }
    elseif ($st -eq 'None' -and $sw.Elapsed.TotalSeconds -gt 5) { break }
    Start-Sleep -Milliseconds 100
  }
} finally { $player.Dispose() }
`

func playEdgeAudio(parent context.Context, path string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := sysutil.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-Command", edgePlayScript)
	cmd.Env = append(cmd.Env, "QD_EDGE_MP3="+path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动音频播放失败: %w", err)
	}
	logger.I("system TTS edge play: pid=%d", cmd.Process.Pid)
	err := cmd.Wait()
	if err != nil && ctx.Err() != nil {
		logger.I("system TTS edge canceled: elapsed=%s", time.Since(started))
		return nil
	}
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 300 {
			detail = detail[:300]
		}
		logger.W("system TTS edge play failed: %v; stderr=%s", err, detail)
		return fmt.Errorf("播放 Edge 朗读音频失败: %w (%s)", err, detail)
	}
	logger.I("system TTS edge play done: elapsed=%s", time.Since(started))
	return nil
}
