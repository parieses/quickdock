package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/platform"
	"quickdock/services"
)

// AIFetchModelsRequest 拉取模型列表的入参。
//
// 直接带上 provider / baseURL / apiKey 而不是只给 profileID，是为了支持
// 用户刚在编辑框里填好 BaseURL+Key、尚未保存 就想看模型的场景——
// 此时库里还没有这份配置。ID 用于「Key 是回填掩码」时回退到库里解密后的 Key。
type AIFetchModelsRequest struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	BaseURL  string `json:"baseURL"`
	APIKey   string `json:"apiKey"`
}

// AIModelCaps 拉取模型列表时顺带读到的模型能力（窗口 / 输出上限）。
type AIModelCaps struct {
	ContextWindow int    `json:"contextWindow,omitempty"`
	MaxOutput     int    `json:"maxOutput,omitempty"`
	Source        string `json:"source,omitempty"`
}

// AIFetchModelsResult 拉取结果。
type AIFetchModelsResult struct {
	Models []string               `json:"models"`
	Caps   map[string]AIModelCaps `json:"caps,omitempty"`
}

// AIFetchModels 拉取指定档案可用的模型列表（OpenAI 兼容的 GET /models）。
//
// 为什么放在后端而不是前端直连：
//   - API Key 存的是 DPAPI 密文，前端只拿到掩码；由后端代发请求，明文 Key 不出后端。
//   - 不同服务商的模型列表端点不一致（Azure 走 /openai/models），统一在这里处理。
//
// 覆盖范围：OpenAI / DeepSeek / Kimi / 通义等兼容接口都是 GET {base}/models；
// Azure 走 GET {base}/openai/models?api-version=...；Ollama 的 /v1/models 同样兼容。
func (a *AIService) AIFetchModels(req AIFetchModelsRequest) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}

	provider := req.Provider
	baseURL := req.BaseURL
	apiKey := strings.TrimSpace(req.APIKey)

	// 回填的档案：Key 是掩码（含 ***）或空时，取库里该档案解密后的 Key。
	var stored *aiProfileStored
	if req.ID != "" {
		profiles := a.loadAIProfiles()
		for i := range profiles {
			if profiles[i].ID == req.ID {
				stored = &profiles[i]
				break
			}
		}
	}
	if stored != nil {
		if provider == "" {
			provider = stored.Provider
		}
		if baseURL == "" {
			baseURL = stored.BaseURL
		}
		if apiKey == "" || strings.Contains(apiKey, "***") {
			apiKey = stored.APIKey
			if apiKey != "" {
				dec, e := platform.DecryptSecret(apiKey)
				if e != nil {
					return services.Fail(fmt.Errorf("API Key 解密失败，请重新输入: %w", e))
				}
				apiKey = dec
			}
		}
	}

	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return services.FailMsg("请先填写 Base URL")
	}
	if apiKey == "" && profileNeedsKey(AIProfile{Provider: provider, BaseURL: baseURL}) {
		return services.FailMsg("请先填写 API Key")
	}

	// Azure 的模型列表不在 /v1 下；其余兼容接口统一 {base}/models。
	modelsURL := baseURL + "/models"
	if provider == "azure" {
		modelsURL = baseURL + "/openai/models?api-version=2024-02-15-preview"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return services.Fail(err)
	}
	httpReq.Header.Set("Accept", "application/json")
	// 本地 Ollama / 免鉴权网关：无 Key 时不发空 Bearer（部分网关会因空 token 直接 401）。
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := a.aiHTTPClient.Do(httpReq)
	if err != nil {
		return services.Fail(fmt.Errorf("网络错误: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
		if r := []rune(msg); len(r) > 200 {
			msg = string(r[:200])
		}
		return services.Fail(fmt.Errorf("%s", msg))
	}

	// 兼容两种返回：OpenAI 风格的 {data:[{id}]}，以及少数网关的 {models:[...]}。
	// 顺带读各网关常见的窗口字段；标准 OpenAI /v1/models 只回 id，读不到就留空。
	var parsed struct {
		Data []struct {
			ID            string    `json:"id"`
			Name          string    `json:"name"`
			ContextLength aiFlexInt `json:"context_length"`
			ContextWindow aiFlexInt `json:"context_window"`
			MaxOutput     aiFlexInt `json:"max_output_tokens"`
			TopProvider   struct {
				MaxCompletionTokens aiFlexInt `json:"max_completion_tokens"`
			} `json:"top_provider"`
			Limit struct {
				Context aiFlexInt `json:"context"`
				Input   aiFlexInt `json:"input"`
				Output  aiFlexInt `json:"output"`
			} `json:"limit"`
		} `json:"data"`
		Models []string `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&parsed); err != nil {
		return services.Fail(fmt.Errorf("响应解析失败: %w", err))
	}

	seen := map[string]bool{}
	caps := map[string]AIModelCaps{}
	out := make([]string, 0, len(parsed.Data)+len(parsed.Models))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, d := range parsed.Data {
		id := d.ID
		if id == "" {
			id = d.Name
		}
		add(id)
		w := int(d.ContextLength)
		if w <= 0 {
			w = int(d.ContextWindow)
		}
		if w <= 0 {
			w = int(d.Limit.Context)
		}
		if w <= 0 {
			w = int(d.Limit.Input)
		}
		o := int(d.TopProvider.MaxCompletionTokens)
		if o <= 0 {
			o = int(d.MaxOutput)
		}
		if o <= 0 {
			o = int(d.Limit.Output)
		}
		if id != "" && (w > 0 || o > 0) {
			caps[id] = AIModelCaps{ContextWindow: w, MaxOutput: o, Source: "models"}
		}
	}
	for _, m := range parsed.Models {
		add(m)
	}
	if len(out) == 0 {
		return services.FailMsg("该接口未返回可用模型，请手动填写模型名")
	}
	// Ollama 的 /v1/models 只回 id，真实窗口要问 /api/show。
	if len(caps) < len(out) && shouldProbeOllama(provider, baseURL) {
		for id, c := range a.ollamaCaps(baseURL, out) {
			if existing, ok := caps[id]; ok && existing.ContextWindow > 0 {
				continue
			}
			caps[id] = c
		}
	}
	sort.Strings(out)
	res := AIFetchModelsResult{Models: out}
	if len(caps) > 0 {
		res.Caps = caps
	}
	return services.Ok(res)
}

// aiFlexInt 兼容网关把 context_length 写成数字或字符串两种情况。
type aiFlexInt int

func (n *aiFlexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		*n = 0
		return nil
	}
	*n = aiFlexInt(v)
	return nil
}

// shouldProbeOllama 只对 Ollama 或本机回环地址试探 /api/show，
// 不给公网网关多送无关请求。
func shouldProbeOllama(provider, baseURL string) bool {
	if strings.EqualFold(strings.TrimSpace(provider), "ollama") {
		return true
	}
	u, err := url.Parse(baseURL)
	return err == nil && u.Hostname() != "" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

// ollamaCaps 通过 Ollama 的 /api/show 读取每个模型的真实上下文长度。
//
// 先探一个模型确认端点可用（避免对同在回环上的 vLLM 之类的网关发一堆 404），
// 成功后并发 3 个把剩余模型查完；任何失败都静默跳过，不阻塞模型列表。
func (a *AIService) ollamaCaps(baseURL string, models []string) map[string]AIModelCaps {
	root := strings.TrimRight(baseURL, "/")
	root = strings.TrimSuffix(root, "/v1")
	root = strings.TrimRight(root, "/")
	if root == "" {
		return nil
	}
	probe := func(ctx context.Context, model string) (int, bool) {
		body, _ := json.Marshal(map[string]string{"name": model})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, root+"/api/show", bytes.NewReader(body))
		if err != nil {
			return 0, false
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := a.aiHTTPClient.Do(req)
		if err != nil {
			return 0, false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return 0, false
		}
		// Ollama 的 model_info 是扁平 map，键如 "llama.context_length": 8192；
		// 同 map 里还有字符串/布尔值，只能按需解析关心的值，不能整表强解。
		var shown struct {
			ModelInfo map[string]json.RawMessage `json:"model_info"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&shown) != nil {
			return 0, false
		}
		best := 0
		for k, raw := range shown.ModelInfo {
			if !strings.Contains(k, "context_length") {
				continue
			}
			var v aiFlexInt
			if len(raw) > 0 && raw[0] == '{' {
				var nested struct {
					ContextLength aiFlexInt `json:"context_length"`
				}
				if json.Unmarshal(raw, &nested) == nil {
					v = nested.ContextLength
				}
			} else if json.Unmarshal(raw, &v) != nil {
				continue
			}
			if n := int(v); n > best {
				best = n
			}
		}
		return best, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	w, ok := probe(ctx, models[0])
	cancel()
	if !ok {
		return nil
	}
	out := map[string]AIModelCaps{}
	if w > 0 {
		out[models[0]] = AIModelCaps{ContextWindow: w, Source: "ollama"}
	}
	var (
		mu                sync.Mutex
		wg                sync.WaitGroup
		sem               = make(chan struct{}, 3)
		jobCtx, jobCancel = context.WithTimeout(context.Background(), 12*time.Second)
	)
	defer jobCancel()
	for _, m := range models[1:] {
		wg.Add(1)
		go func(model string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-jobCtx.Done():
				return
			}
			if w, ok := probe(jobCtx, model); ok && w > 0 {
				mu.Lock()
				out[model] = AIModelCaps{ContextWindow: w, Source: "ollama"}
				mu.Unlock()
			}
		}(m)
	}
	wg.Wait()
	return out
}
