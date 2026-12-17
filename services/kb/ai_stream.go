package kb

// 知识库问答的本地 SSE 通道（与 SSH / 剪贴板 / 笔记同一条端点）。
//
// 原先前端用 Wails 事件 ai:ask-delta 接增量，但事件在绑定方法执行期间会被
// 攒到返回后才投递：用户看到整段蹦出来，且和最终 answer 叠加显示两遍。
// 这里把同一份问答主体（askKBOnce）接到 SSE 上，增量逐字可见，
// 最终 done 事件带回与原 AskKB 绑定完全同构的 AskKBResult。
//
// 业务放 kb 包、流式帧放 ai 包；注册在 main.go 装配阶段完成，避免循环依赖。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"quickdock/services"
	aisvc "quickdock/services/ai"
)

// askKBOnce 是 AskKB 与 AskOverStream 的共同主体：一次检索 + 一次生成。
// onDelta 由调用方决定是合批发 Wails 事件还是写成 SSE 帧。
func (s *KBService) askKBOnce(req AskKBRequest, onDelta func(string)) (AskKBResult, error) {
	q := strings.TrimSpace(req.Question)
	if q == "" {
		return AskKBResult{}, errors.New("问题不能为空")
	}
	if s.App.AskAIFnStreamReason == nil {
		return AskKBResult{}, errors.New("AI 能力不可用，请先在设置里配置模型")
	}

	search, err := unwrapSearch(s.searchKB(q, req.TopN, req.LibraryID, req.SourceID))
	if err != nil {
		return AskKBResult{}, err
	}
	if len(search.Hits) == 0 {
		return AskKBResult{Citations: []SearchHit{}}, nil
	}

	prompt, cited := buildKBPrompt(q, search.Hits)
	var buf strings.Builder
	onToken := func(delta string) {
		buf.WriteString(delta)
		if onDelta != nil {
			onDelta(delta)
		}
	}

	start := time.Now()
	// thinking=true：知识库问答没有思考开关，沿用档案配置（onReason 为 nil，
	// 思考增量不往界面上推，但仍会占首字时间——这是档案层面的选择）。
	out, model, err := s.App.AskAIFnStreamReason("", kbAskSystemPrompt, prompt, 120, true, onToken, nil)
	if err != nil {
		return AskKBResult{}, err
	}
	if out == "" {
		out = buf.String()
	}
	return AskKBResult{
		Answer:    out,
		Citations: cited,
		Model:     model,
		ElapsedMs: time.Since(start).Milliseconds(),
	}, nil
}

// AskOverStream 同 AskKB，但增量交给 emit（本地 SSE 端点调用）。
//
//wails:ignore
func (s *KBService) AskOverStream(ctx context.Context, body []byte, emit aisvc.AskStreamEmit) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	var req AskKBRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return services.Fail(err)
	}
	if ctx != nil && ctx.Err() != nil {
		return services.Fail(ctx.Err())
	}

	var deltaBuf strings.Builder
	flush := func() {
		if deltaBuf.Len() == 0 {
			return
		}
		if emit != nil {
			emit("delta", map[string]any{"text": deltaBuf.String()})
		}
		deltaBuf.Reset()
	}
	res, err := s.askKBOnce(req, func(d string) {
		deltaBuf.WriteString(d)
		// 合批 ~40 字节：逐 token 写帧开销过大。
		if deltaBuf.Len() >= 40 {
			flush()
		}
	})
	flush()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(res)
}
