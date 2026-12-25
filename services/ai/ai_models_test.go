package ai

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 拉取模型列表时顺带读窗口：/models 元数据 + 本机 /api/show 两条路。
func TestAIFetchModelsCaps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"meta-model","context_length":"131072","top_provider":{"max_completion_tokens":8192}},
				{"id":"plain-model"}
			]}`))
		case "/api/show":
			_, _ = w.Write([]byte(`{"model_info":{"llama.context_length":8192,"general.architecture":"llama","tokenizer.chat_template":"{{ .Prompt }}"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc, _ := newTestAIService(t)
	res := svc.AIFetchModels(AIFetchModelsRequest{Provider: "openai", BaseURL: srv.URL + "/v1"})
	if res.Code != 0 {
		t.Fatalf("拉取失败: %+v", res)
	}
	got, ok := res.Data.(AIFetchModelsResult)
	if !ok {
		t.Fatalf("返回类型不是 AIFetchModelsResult: %T", res.Data)
	}
	if len(got.Models) != 2 {
		t.Fatalf("模型数不对: %v", got.Models)
	}
	if c := got.Caps["meta-model"]; c.ContextWindow != 131072 || c.MaxOutput != 8192 {
		t.Errorf("/models 元数据未读出: %+v", c)
	}
	if c := got.Caps["plain-model"]; c.ContextWindow != 8192 {
		t.Errorf("/api/show 未补出窗口: %+v", c)
	}
}

func TestShouldProbeOllama(t *testing.T) {
	if !shouldProbeOllama("ollama", "https://remote.example.com/v1") {
		t.Error("provider=ollama 应允许试探")
	}
	if !shouldProbeOllama("openai", "http://127.0.0.1:11434/v1") {
		t.Error("本机回环应允许试探")
	}
	if shouldProbeOllama("openai", "https://api.openai.com/v1") {
		t.Error("公网网关不应试探 /api/show")
	}
}
