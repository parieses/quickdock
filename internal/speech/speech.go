package speech

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"quickdock/internal/logger"
)

const stopWait = 2 * time.Second

// 系统 TTS 朗读：由宿主进程调用 Windows System.Speech，
// 不依赖 WebView2 的 speechSynthesis（全局 --mute-audio 会静音）。
var (
	ErrUnsupported = errors.New("系统朗读目前仅支持 Windows")
	ErrNotSpeaking = errors.New("当前没有在朗读")
)

const maxSpeakRunes = 8000

// Voice 系统已安装的朗读音色。
type Voice struct {
	Name    string `json:"name"`
	Culture string `json:"culture"`
	Gender  string `json:"gender"`
}

// Engine 单例朗读状态：全局同一时刻只有一段声音。
type Engine struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	speaking bool
	done     chan struct{}
	/** 每轮朗读递增：旧朗读的结束回调若迟到，不得清掉新一轮的前端状态 */
	gen   uint64
	onEnd func(error)
}

var Default = &Engine{}

// SetEndCallback 注册朗读结束回调（err 非 nil 表示系统朗读失败），供门面同步前端状态。
func (e *Engine) SetEndCallback(fn func(error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onEnd = fn
}

func (e *Engine) IsSpeaking() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.speaking
}

// Stop 取消当前朗读并等待子进程退出，超时不强等（进程组随 ctx 取消终止）。
func (e *Engine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	done := e.done
	// 主动停止/被新一轮顶替：让旧朗读的结束回调失效，避免它的 voice:done
	// 在下一轮启动期间清掉前端刚设置的 speakingId。
	e.gen++
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(stopWait):
			logger.W("system TTS stop: 等待子进程退出超时，不再阻塞")
		}
	}
}

var (
	codeBlockRe  = regexp.MustCompile("(?s)```.*?```")
	mdLinkRe     = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	urlRe        = regexp.MustCompile(`https?://\S+`)
	htmlTagRe    = regexp.MustCompile(`<[^>]+>`)
	mdMarksRe    = regexp.MustCompile("(?m)^\\s*(#{1,6}|>|[-*+])\\s*")
	inlineCodeRe = regexp.MustCompile("`+")
	emphasisRe   = regexp.MustCompile(`\*{1,3}|_{1,3}|~~`)
	spaceRe      = regexp.MustCompile(`\s+`)
)

// CleanForSpeech 去掉代码块、链接地址与 Markdown 标记，保留可朗读的正文。
func CleanForSpeech(s string) string {
	s = codeBlockRe.ReplaceAllString(s, " ")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = urlRe.ReplaceAllString(s, "")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = mdMarksRe.ReplaceAllString(s, "")
	s = inlineCodeRe.ReplaceAllString(s, "")
	s = emphasisRe.ReplaceAllString(s, "")
	s = spaceRe.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxSpeakRunes {
		s = string([]rune(s)[:maxSpeakRunes]) + "……"
	}
	return s
}
