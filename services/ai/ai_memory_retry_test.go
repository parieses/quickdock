package ai

// 记忆整理调用的失败重试（2026-12-03 实机故障回归）。
//
// 故障形态：廉价档没配（沿用主模型）时思考仍开着，1200 的输出预算整个被
// 思考吃光，正文零字，网关报「空回复」502。原实现只记日志就放弃，笔记与
// 常青条目双双落空——用户看到的就是「改完代码记忆没更新」。
// 修复 = 显式关思考（withoutThinking）+ 失败抬预算重试一次。这里钉死的是
// 「首发 1200 → 失败 → 重试 8192 → 成功落盘」这条链路。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"quickdock/services"
)

func TestWriteTaskMemoryRetriesWithRaisedTokens(t *testing.T) {
	var hits int32
	var maxTokensSeen []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(atomic.AddInt32(&hits, 1))
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.Unmarshal(raw, &req)
		maxTokensSeen = append(maxTokensSeen, req.MaxTokens)
		if n == 1 {
			// 复现实机故障：网关把「思考吃光预算的空回复」包成 502 透传回来。
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"an empty reply — the whole output spent on reasoning (the request's limit was 1200 tokens)"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"<长期>\n- [坑] 记忆整理的输出预算必须覆盖思考：1200 会被推理模型整个吃光\n</长期>"}}],"usage":{"prompt_tokens":100,"completion_tokens":40}}`))
	}))
	defer srv.Close()

	svc := &AIService{App: &services.AppService{}, aiHTTPClient: srv.Client()}
	root := t.TempDir()
	cfg := AIProfile{Provider: "custom", BaseURL: srv.URL, Model: "mock-thinking", APIKey: "k", ThinkingEnabled: true}
	sc := memoryScope{root: root, project: false}
	in := taskMemoryInput{
		ConvID: "conv-mem-retry",
		Cwd:    root,
		Title:  "修复记忆没更新",
		User:   "修复后记忆没更新，查一下原因",
		Reply:  "原因是整理调用的输出预算被思考吃光，已改为关思考加抬预算重试。",
		Rounds: 2,
		Tools:  1,
	}
	svc.writeTaskMemory(cfg, sc, in)

	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("请求次数 = %d，期望 2（首发失败 + 抬预算重试）", got)
	}
	if len(maxTokensSeen) != 2 || maxTokensSeen[0] != memoryNoteMaxTokens || maxTokensSeen[1] != memoryNoteThinkingMaxTokens {
		t.Errorf("两次请求的 max_tokens = %v，期望 [%d %d]", maxTokensSeen, memoryNoteMaxTokens, memoryNoteThinkingMaxTokens)
	}
	// 重试成功后常青条目要真的落进 MEMORY.md：这是「记忆没更新」的直接断言面。
	if _, err := os.Stat(filepath.Join(root, "MEMORY.md")); err != nil {
		t.Fatalf("重试成功后 MEMORY.md 应已写入: %v", err)
	}
}

// callAIOnce 不查 finish_reason，截断输出是 err==nil 的残本（实机见过 13 字、
// <笔记> 未闭合）。钉死「残缺输出 → 抬预算重试 → 成功落盘」这条链路。
func TestWriteTaskMemoryRetriesOnTruncatedOutput(t *testing.T) {
	var hits int32
	var maxTokensSeen []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(atomic.AddInt32(&hits, 1))
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.Unmarshal(raw, &req)
		maxTokensSeen = append(maxTokensSeen, req.MaxTokens)
		content := "<笔记>\n- 截断的半截输出"
		if n == 2 {
			content = "<笔记>\n- 修复截断后重试，结论已落盘\n</笔记>\n<长期>\n- [坑] 记忆整理截断时 err 为空，必须按残缺输出重试\n</长期>"
		}
		encoded, _ := json.Marshal(content)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + string(encoded) + `}}],"usage":{"prompt_tokens":100,"completion_tokens":40}}`))
	}))
	defer srv.Close()

	svc := &AIService{App: &services.AppService{}, aiHTTPClient: srv.Client()}
	root := t.TempDir()
	cfg := AIProfile{Provider: "custom", BaseURL: srv.URL, Model: "mock", APIKey: "k"}
	in := taskMemoryInput{
		ConvID: "conv-mem-truncated",
		Cwd:    root,
		Title:  "修复记忆截断不重试",
		User:   "工程笔记只输出 13 字就没了，记忆没写进去",
		Reply:  "原因是截断时 err 为空，未触发抬预算重试。",
		Rounds: 2,
		Tools:  1,
	}
	svc.writeTaskMemory(cfg, memoryScope{root: root, project: false}, in)

	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("请求次数 = %d，期望 2（首发截断 + 抬预算重试）", got)
	}
	if len(maxTokensSeen) != 2 || maxTokensSeen[0] != memoryNoteMaxTokens || maxTokensSeen[1] != memoryNoteThinkingMaxTokens {
		t.Errorf("两次请求的 max_tokens = %v，期望 [%d %d]", maxTokensSeen, memoryNoteMaxTokens, memoryNoteThinkingMaxTokens)
	}
	data, err := os.ReadFile(filepath.Join(root, "MEMORY.md"))
	if err != nil {
		t.Fatalf("重试成功后 MEMORY.md 应已写入: %v", err)
	}
	if !strings.Contains(string(data), "截断时 err 为空") {
		t.Errorf("MEMORY.md 缺少重试后的常青条目:\n%s", data)
	}
}

// 一直失败也要稳：两次都失败时不写任何文件，只留日志（「永不阻塞对话」与
// 「失败只是记忆少一段」的边界）。
func TestWriteTaskMemoryGivesUpQuietly(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"down"}}`))
	}))
	defer srv.Close()

	svc := &AIService{App: &services.AppService{}, aiHTTPClient: srv.Client()}
	root := t.TempDir()
	cfg := AIProfile{Provider: "custom", BaseURL: srv.URL, Model: "mock", APIKey: "k"}
	in := taskMemoryInput{
		ConvID: "conv-mem-down",
		Cwd:    root,
		Title:  "上游一直挂",
		User:   "上游一直挂的时候记忆也不能炸",
		Reply:  "任务结论：两次失败后安静放弃。",
		Rounds: 1,
		Tools:  1,
	}
	svc.writeTaskMemory(cfg, memoryScope{root: root, project: false}, in)

	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("请求次数 = %d，期望 2（首发 + 一次重试，不无限重试）", got)
	}
	if _, err := os.Stat(filepath.Join(root, "MEMORY.md")); !os.IsNotExist(err) {
		t.Errorf("两次失败后不该写出 MEMORY.md: %v", err)
	}
}
