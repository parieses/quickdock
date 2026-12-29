package speech

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"quickdock/internal/logger"
)

// Edge TTS（微软 Edge 大声朗读的在线接口）：免费、无需 Key，但不属官方公开 API，
// 服务端鉴权变更（如 Sec-MS-GEC v1→v2）会导致失效。音色名以 "edge:" 前缀触发本引擎。

const (
	edgeVoicePrefix  = "edge:"
	edgeBaseURL      = "speech.platform.bing.com/consumer/speech/synthesize/readaloud"
	edgeWSSURL       = "wss://" + edgeBaseURL + "/edge/v1?TrustedClientToken=" + TRUSTED_CLIENT_TOKEN
	edgeVoicesURL    = "https://" + edgeBaseURL + "/voices/list?trustedclienttoken=" + TRUSTED_CLIENT_TOKEN
	edgeChromiumVer  = "143.0.3650.75"
	edgeGECVersion   = "2-" + edgeChromiumVer
	edgeDefaultVoice = "zh-CN-XiaoxiaoNeural"
)

const edgeSpeechConfig = `{"context":{"synthesis":{"audio":{"metadataoptions":{"sentenceBoundaryEnabled":"false","wordBoundaryEnabled":"false"},"outputFormat":"audio-24khz-48kbitrate-mono-mp3"}}}}`

var edgeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0"

type edgeVoiceItem struct {
	ShortName string `json:"ShortName"`
	Gender    string `json:"Gender"`
	Locale    string `json:"Locale"`
}

var (
	edgeVoiceMu    sync.Mutex
	edgeVoiceList  []Voice
	edgeVoiceUntil time.Time
)

// EdgeVoices 返回 Edge 在线音色（中文全量 + 常用英文），结果缓存 6 小时。
func EdgeVoices() ([]Voice, error) {
	edgeVoiceMu.Lock()
	if time.Now().Before(edgeVoiceUntil) && len(edgeVoiceList) > 0 {
		out := edgeVoiceList
		edgeVoiceMu.Unlock()
		return out, nil
	}
	edgeVoiceMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, edgeVoicesURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", edgeUA)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取 Edge 音色列表失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("获取 Edge 音色列表失败: HTTP %d", resp.StatusCode)
	}
	var raw []edgeVoiceItem
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 2<<20)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("解析 Edge 音色列表失败: %w", err)
	}
	var out []Voice
	for _, v := range raw {
		if v.ShortName == "" {
			continue
		}
		locale := v.Locale
		if !strings.HasPrefix(locale, "zh") && locale != "en-US" && locale != "en-GB" {
			continue
		}
		out = append(out, Voice{Name: v.ShortName, Culture: locale, Gender: v.Gender})
	}
	sort.SliceStable(out, func(i, j int) bool {
		zi := strings.HasPrefix(out[i].Culture, "zh")
		zj := strings.HasPrefix(out[j].Culture, "zh")
		if zi != zj {
			return zi
		}
		return out[i].Name < out[j].Name
	})
	if len(out) == 0 {
		return nil, fmt.Errorf("Edge 音色列表为空")
	}
	edgeVoiceMu.Lock()
	edgeVoiceList = out
	edgeVoiceUntil = time.Now().Add(6 * time.Hour)
	edgeVoiceMu.Unlock()
	return out, nil
}

func edgeReqID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%032x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func edgeTimestamp() string {
	return time.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT+0000 (Coordinated Universal Time)") + "Z"
}

func edgeHeaders() http.Header {
	h := http.Header{}
	h.Set("Origin", "chrome-extension://jdiccldimpdaibmpdkjnbmckianbfold")
	h.Set("Pragma", "no-cache")
	h.Set("Cache-Control", "no-cache")
	h.Set("Accept-Encoding", "gzip, deflate, br, zstd")
	h.Set("Accept-Language", "en-US,en;q=0.9")
	h.Set("User-Agent", edgeUA)
	h.Set("Sec-CH-UA", `" Not;A Brand";v="99", "Microsoft Edge";v="143", "Chromium";v="143"`)
	h.Set("Sec-CH-UA-Mobile", "?0")
	h.Set("Sec-CH-UA-Platform", `"Windows"`)
	h.Set("Sec-WebSocket-Version", "13")
	h.Set("Cookie", "muid="+edgeReqID()+";")
	return h
}

var edgeXMLReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "'", "&apos;", "\"", "&quot;")

// synthesizeEdge 通过 Edge 在线接口把文本合成 MP3；偶发断流重试一次。
func synthesizeEdge(parent context.Context, text, voice string, rate int) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		audio, err := synthesizeEdgeOnce(parent, text, voice, rate)
		if err == nil {
			return audio, nil
		}
		lastErr = err
		if parent.Err() != nil {
			break
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-parent.Done():
			timer.Stop()
			return nil, parent.Err()
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func synthesizeEdgeOnce(parent context.Context, text, voice string, rate int) ([]byte, error) {
	if voice == "" {
		voice = edgeDefaultVoice
	}
	ratePct := rate * 5 // 前端 -10..10 映射到 -50%..+50%
	rateStr := fmt.Sprintf("%+d%%", ratePct)
	ssml := "<speak version='1.0' xmlns='http://www.w3.org/2001/10/synthesis' xml:lang='en-US'>" +
		"<voice name='" + edgeXMLReplacer.Replace(voice) + "'>" +
		"<prosody pitch='+0Hz' rate='" + rateStr + "' volume='+0%'>" +
		edgeXMLReplacer.Replace(text) +
		"</prosody></voice></speak>"

	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	reqID := edgeReqID()
	u := fmt.Sprintf("%s&Sec-MS-GEC=%s&Sec-MS-GEC-Version=%s&ConnectionId=%s",
		edgeWSSURL, generateSecMSGec(), edgeGECVersion, reqID)
	conn, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: edgeHeaders()})
	if err != nil {
		return nil, fmt.Errorf("连接 Edge 朗读服务失败: %w", err)
	}
	defer conn.CloseNow()

	ts := edgeTimestamp()
	config := fmt.Sprintf("X-Timestamp:%s\r\nContent-Type:application/json; charset=utf-8\r\nPath:speech.config\r\n\r\n%s\r\n", ts, edgeSpeechConfig)
	if err := conn.Write(ctx, websocket.MessageText, []byte(config)); err != nil {
		return nil, fmt.Errorf("发送 Edge 朗读配置失败: %w", err)
	}
	ssmlFrame := fmt.Sprintf("X-RequestId:%s\r\nContent-Type:application/ssml+xml\r\nX-Timestamp:%sZ\r\nPath:ssml\r\n\r\n%s",
		reqID, ts, ssml)
	if err := conn.Write(ctx, websocket.MessageText, []byte(ssmlFrame)); err != nil {
		return nil, fmt.Errorf("发送 Edge 朗读文本失败: %w", err)
	}

	var audio []byte
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return nil, fmt.Errorf("接收 Edge 朗读音频失败: %w", err)
		}
		if typ == websocket.MessageText {
			if strings.Contains(string(data), "Path:turn.end") {
				break
			}
			continue
		}
		// 二进制帧：前 2 字节大端是头长度，头后是 MP3 分片。
		if len(data) < 2 {
			continue
		}
		headLen := int(data[0])<<8 | int(data[1])
		if headLen+2 > len(data) {
			continue
		}
		audio = append(audio, data[2+headLen:]...)
	}
	if len(audio) == 0 {
		return nil, fmt.Errorf("Edge 朗读服务未返回音频")
	}
	return audio, nil
}

// speakEdge 合成 MP3 后交给平台播放器，播放结束/取消时删除临时文件。
func speakEdge(parent context.Context, text, voice string, rate int) error {
	audio, err := synthesizeEdge(parent, text, voice, rate)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "qd-edge-*.mp3")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(audio); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	defer os.Remove(name)
	logger.I("system TTS edge: voice=%s bytes=%d", voice, len(audio))
	return playEdgeAudio(parent, name)
}

// speakEdgeVoice 与 Windows SAPI 路径共用 Engine 的停止/代际/结束回调状态机。
func (e *Engine) speakEdgeVoice(parent context.Context, text, voice string, rate int) error {
	e.Stop()
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	e.mu.Lock()
	e.gen++
	gen := e.gen
	e.cancel = cancel
	e.done = done
	e.speaking = true
	e.mu.Unlock()
	go func() {
		err := speakEdge(ctx, text, voice, rate)
		cancel()
		if err != nil && ctx.Err() != nil {
			err = nil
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
