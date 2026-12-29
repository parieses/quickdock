package ai

import (
	"context"
	"strings"
	"sync"

	"quickdock/internal/asr"
	"quickdock/internal/logger"
	"quickdock/internal/speech"
	"quickdock/services"
)

const (
	voiceStreamModeKey   = "qd_ai_voice_stream_mode"
	voiceFinalizeModeKey = "qd_ai_voice_finalize"
)

type voiceCapabilities struct {
	STT              bool           `json:"stt"`
	TTS              bool           `json:"tts"`
	Voices           []speech.Voice `json:"voices"`
	EdgeVoices       []speech.Voice `json:"edgeVoices"`
	HasChineseVoice  bool           `json:"hasChineseVoice"`
	MaxSeconds       int            `json:"maxSeconds"`
	Recording        bool           `json:"recording"`
	StreamModelReady bool           `json:"streamModelReady"`
	StreamMode       bool           `json:"streamMode"`
}

type voiceLiveEvent struct {
	Text    string `json:"text"`
	Done    bool   `json:"done"`
	Partial bool   `json:"partial"` // true = 逐字流式临时结果；false = 分段累积或定稿
	Segment int    `json:"segment"`
	Stream  bool   `json:"stream"` // 本次录音是否走真流式链路
}

// voiceLiveSession 统一两种实时会话的收尾/取消，避免门面为流式再多一套全局变量。
type voiceLiveHandle struct {
	stream *asr.StreamSession
	live   *asr.LiveSession
}

func (s *voiceLiveHandle) Finish() (string, error) {
	if s.stream != nil {
		return s.stream.Finish()
	}
	if s.live != nil {
		return s.live.Finish()
	}
	return "", nil
}

// Feed 把 PCM 分片交给当前实时会话；服务启动期间由 PCMRelay 暂存并补送。
func (s *voiceLiveHandle) Feed(chunk []byte) {
	if s.stream != nil {
		s.stream.FeedPCM(chunk)
	} else if s.live != nil {
		s.live.FeedPCM(chunk)
	}
}

func (s *voiceLiveHandle) Cancel() {
	if s.stream != nil {
		s.stream.Cancel()
	}
	if s.live != nil {
		s.live.Cancel()
	}
}

var (
	voiceLiveMu      sync.Mutex
	voiceLiveSession *voiceLiveHandle
	voiceLiveGen     uint64
)

func (a *AIService) emitVoiceLive(text string, done, partial, stream bool, segment int) {
	if a.App == nil || a.App.App() == nil {
		return
	}
	a.App.App().Event.Emit("quickdock:voice:live", voiceLiveEvent{
		Text: text, Done: done, Partial: partial, Segment: segment, Stream: stream,
	})
}

func (a *AIService) voiceSetting(key string) string {
	if a.App == nil || a.App.DB == nil {
		return ""
	}
	v, err := a.App.DB.GetValue(key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// voiceStreamEnabled 流式模型就绪且用户没有显式关闭时启用逐字流式预览。
func (a *AIService) voiceStreamEnabled() bool {
	return asr.Default.StreamModelReady() && a.voiceSetting(voiceStreamModeKey) != "0"
}

func takeVoiceLiveSession() *voiceLiveHandle {
	voiceLiveMu.Lock()
	defer voiceLiveMu.Unlock()
	s := voiceLiveSession
	voiceLiveSession = nil
	return s
}

func bumpVoiceLiveGen() {
	voiceLiveMu.Lock()
	voiceLiveGen++
	voiceLiveMu.Unlock()
}

// AIVoiceCapabilities 报告本地语音输入与系统朗读的可用能力，前端据此决定按钮显隐。
// 常驻识别服务按需预热：只在真正开始录音时拉起，避免仅打开设置页就占用模型内存。
func (a *AIService) AIVoiceCapabilities() *services.ApiResult {
	voices, _ := speech.ListVoices()
	edgeVoices, _ := speech.EdgeVoices()
	hasZH := false
	for _, v := range voices {
		if strings.HasPrefix(strings.ToLower(v.Culture), "zh") {
			hasZH = true
			break
		}
	}
	return services.Ok(voiceCapabilities{
		STT:              asr.Supported() && asr.CaptureSupported() && asr.Default.Ready(),
		TTS:              speech.Supported(),
		Voices:           voices,
		EdgeVoices:       edgeVoices,
		HasChineseVoice:  hasZH,
		MaxSeconds:       asr.MaxRecordSeconds(),
		Recording:        asr.DefaultRecorder.IsRecording(),
		StreamModelReady: asr.Default.StreamModelReady(),
		StreamMode:       a.voiceStreamEnabled(),
	})
}

// AIVoiceListVoices 列出 Windows 系统已安装的朗读音色。
func (a *AIService) AIVoiceListVoices() *services.ApiResult {
	voices, err := speech.ListVoices()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(voices)
}

// AIVoiceSpeak 用系统 TTS 朗读文本；新朗读自动停止旧朗读。
func (a *AIService) AIVoiceSpeak(text, voice string, rate int) *services.ApiResult {
	if !speech.Supported() {
		return services.Fail(speech.ErrUnsupported)
	}
	if rate < -10 {
		rate = -10
	} else if rate > 10 {
		rate = 10
	}
	if err := speech.Default.Speak(context.Background(), text, voice, rate); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// AIVoiceStopSpeaking 立即停止朗读并静音。
func (a *AIService) AIVoiceStopSpeaking() *services.ApiResult {
	speech.Default.Stop()
	return services.Ok(nil)
}

// AIVoiceRecordStart 打开麦克风开始录音（全局单例，最长 60 秒）。
// 同步启动采集以便按钮立刻反馈；常驻本地识别服务在后台拉起：
// 流式模型就绪时走逐字 partial 预览，否则走 SenseVoice 按句分段，
// 两层都不可用时自动退回「说完再转写」，不影响按钮可用性。
func (a *AIService) AIVoiceRecordStart() *services.ApiResult {
	if s := takeVoiceLiveSession(); s != nil {
		s.Cancel()
	}
	bumpVoiceLiveGen()
	if err := asr.DefaultRecorder.Start(); err != nil {
		return services.Fail(err)
	}
	asr.Default.Warmup()
	if !asr.Default.Ready() {
		return services.Ok(nil)
	}
	// 服务启动（模型加载）需要 1~3 秒，期间先暂存 PCM，就绪后按序补送，
	// 避免用户第一句话只进最终定稿、不进逐字预览。
	relay := asr.NewPCMRelay()
	asr.DefaultRecorder.SetPCMHook(relay.Feed)
	voiceLiveMu.Lock()
	gen := voiceLiveGen
	voiceLiveMu.Unlock()

	streamMode := a.voiceStreamEnabled()
	a.emitVoiceLive("", false, false, streamMode, 0)
	go func() {
		var sess *voiceLiveHandle
		if streamMode {
			stream, err := asr.StartStreamLive(context.Background(), asr.Default, func(text string) {
				a.emitVoiceLive(text, false, true, true, 0)
			})
			if err == nil {
				sess = &voiceLiveHandle{stream: stream}
			} else {
				logger.W("AI voice stream unavailable, fallback to segmented live: %v", err)
			}
		}
		if sess == nil {
			// 真流式没起来而退回分段时，纠正预览条的流式标记。
			a.emitVoiceLive("", false, false, false, 0)
			live, err := asr.StartLive(context.Background(), asr.Default, func(text string) {
				a.emitVoiceLive(text, false, false, false, 0)
			})
			if err != nil {
				logger.W("AI voice live unavailable, fallback to batch: %v", err)
				relay.Clear()
				return
			}
			sess = &voiceLiveHandle{live: live}
		}
		voiceLiveMu.Lock()
		if voiceLiveGen != gen || !asr.DefaultRecorder.IsRecording() {
			voiceLiveMu.Unlock()
			relay.Clear()
			sess.Cancel()
			return
		}
		voiceLiveSession = sess
		voiceLiveMu.Unlock()
		relay.Attach(sess.Feed)
	}()
	return services.Ok(nil)
}

// AIVoiceRecordStop 停止录音并转写，返回文本供前端插入输入框。
// 流式链路默认用 SenseVoice 对整段音频定稿（带标点、数字规整），
// 可在设置里切成「纯流式定稿」省掉最后一次识别；实时链路未就绪时降级为整段 WAV 识别。
// 音频只在宿主内存 + 临时 WAV 文件中流转，转写完立即删除。
func (a *AIService) AIVoiceRecordStop() *services.ApiResult {
	bumpVoiceLiveGen()
	if !asr.Default.Ready() {
		_, _ = asr.DefaultRecorder.Stop()
		if s := takeVoiceLiveSession(); s != nil {
			s.Cancel()
		}
		return services.Fail(asr.ErrNotReady)
	}
	wav, err := asr.DefaultRecorder.Stop()
	if err != nil {
		if s := takeVoiceLiveSession(); s != nil {
			s.Cancel()
		}
		return services.Fail(err)
	}
	if s := takeVoiceLiveSession(); s != nil {
		// 流式收尾与 SenseVoice 定稿并行，少等一次串行识别。
		type finalizeResult struct {
			text string
			err  error
		}
		var finalCh chan finalizeResult
		if s.stream != nil && a.voiceSetting(voiceFinalizeModeKey) != "stream" {
			finalCh = make(chan finalizeResult, 1)
			go func() {
				final, ferr := asr.Default.TranscribeWAV(context.Background(), wav)
				finalCh <- finalizeResult{text: strings.TrimSpace(final), err: ferr}
			}()
		}
		text, liveErr := s.Finish()
		if liveErr != nil {
			logger.W("AI voice live finish: %v", liveErr)
		}
		// 流式 CTC 不带标点与数字规整，默认交给 SenseVoice 对整段做定稿。
		if finalCh != nil {
			res := <-finalCh
			if res.err == nil {
				if res.text != "" {
					text = res.text
				}
			} else {
				logger.W("AI voice SenseVoice finalize failed, keep stream text: %v", res.err)
			}
		}
		if text != "" {
			a.emitVoiceLive(text, true, false, s.stream != nil, 0)
			return services.Ok(text)
		}
	}
	text, err := asr.Default.TranscribeWAV(context.Background(), wav)
	if err != nil {
		return services.Fail(err)
	}
	a.emitVoiceLive(text, true, false, false, 0)
	return services.Ok(text)
}

// AIVoiceRecordCancel 取消录音并丢弃音频。
func (a *AIService) AIVoiceRecordCancel() *services.ApiResult {
	bumpVoiceLiveGen()
	if err := asr.DefaultRecorder.Cancel(); err != nil {
		return services.Fail(err)
	}
	if s := takeVoiceLiveSession(); s != nil {
		s.Cancel()
	}
	a.emitVoiceLive("", true, false, false, 0)
	return services.Ok(nil)
}
