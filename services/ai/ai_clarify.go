package ai

// 澄清卡的挂起通道。
//
// clarify 工具在顶层对话里不该「问完就退」：那样这一轮立即结束，用户看到的
// 是「AI 问了一句、然后回答已经结束了」，而答案只能以一条新的用户消息发回去
// ——模型会把那条消息当成新诉求，重新理解一遍上下文。
//
// 这里的做法与审批闸门同构：工具在原地阻塞，前端把答案经 RPC 送回来，
// 答案作为本次工具结果回到模型，同一轮继续跑。
//
// 三个刻意选择：
//
//  1. 通道挂 ctx，不挂 AIService 字段。多会话并发时挂字段必然出现「A 对话的
//     回答被 B 对话的卡片收到」。AIService 上只留一张「会话 → 通道」索引，
//     供 bound 方法定位（与 ai_approval.go 的 gates 同一个取舍）。
//  2. 只有顶层执行有通道。子 agent 背后没有人，问出去只会等到超时；
//     它那边 ctx 里取不到 asker，按「只出提示」处理。
//  3. 超时比审批长得多（4 分钟 vs 90 秒）：审批只需要点一下，
//     澄清要读题、比较方向、可能还要自己补一句。

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"quickdock/internal/logger"
	"quickdock/services"
	aitools "quickdock/services/ai/tools"
)

const (
	// aiClarifyTimeout 等用户作答的上限。
	//
	// 4 分钟是折中：够走开倒杯水回来，又不至于让一张卡占着这一轮的执行槽
	// 直到用户彻底忘了它。
	aiClarifyTimeout = 4 * time.Minute
	// aiClarifyPoll 轮询连接是否还活着的间隔：页面关掉后不该继续占着模型预算。
	aiClarifyPoll = 2 * time.Second
)

// clarifyReply 一次作答的结果。
type clarifyReply struct {
	Text   string
	Status string // answered / skipped
}

type pendingClarify struct {
	ch chan clarifyReply
}

// clarifyGate 一次顶层执行的澄清通道。
type clarifyGate struct {
	sink   EventSink
	convID string

	// askMu 串行化「问 → 等」：一轮里并发调两次 clarify 时，不能让两张卡
	// 同时悬在输入框上方——用户答完一张，另一张的上下文已经过期了。
	askMu sync.Mutex

	mu    sync.Mutex
	waits map[string]*pendingClarify
}

func newClarifyGate(sink EventSink, convID string) *clarifyGate {
	return &clarifyGate{
		sink:   sink,
		convID: convID,
		waits:  make(map[string]*pendingClarify),
	}
}

// Ask 发事件、挂起、等作答。返回值满足 aitools.ClarifyAsker。
func (g *clarifyGate) Ask(ctx context.Context, intro string, questions []aitools.ClarifyQuestion) (string, string) {
	g.askMu.Lock()
	defer g.askMu.Unlock()

	if ctx.Err() != nil {
		return "", "stopped"
	}
	if g.sink.Failed() {
		return "", "stopped"
	}

	// 键由宿主生成：模型给的 fn_call_id 不保证唯一，多张卡会串台
	// （审批那边踩过同一个坑，见 ai_approval.go 的 pending 注释）。
	key := "cl-" + uuid.New().String()
	ch := make(chan clarifyReply, 1)
	g.mu.Lock()
	g.waits[key] = &pendingClarify{ch: ch}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.waits, key)
		g.mu.Unlock()
	}()

	g.sink.Event("clarify_ask", map[string]any{
		"clarifyKey": key,
		"convId":     g.convID,
		"intro":      intro,
		"questions":  questions,
		"timeout":    int(aiClarifyTimeout.Seconds()),
	})

	timer := time.NewTimer(aiClarifyTimeout)
	defer timer.Stop()
	tick := time.NewTicker(aiClarifyPoll)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", "stopped"
		case <-timer.C:
			logger.W("[ai-clarify] 等待回答超时 conv=%s", g.convID)
			return "", "timeout"
		case <-tick.C:
			if g.sink.Failed() {
				return "", "stopped"
			}
		case r := <-ch:
			if r.Status == "" {
				r.Status = "answered"
			}
			return r.Text, r.Status
		}
	}
}

// deliver 唤醒正在等待的 Ask。
func (g *clarifyGate) deliver(key string, r clarifyReply) bool {
	g.mu.Lock()
	p := g.waits[key]
	g.mu.Unlock()
	if p == nil {
		return false
	}
	select {
	case p.ch <- r:
		return true
	default:
		// 双击提交 / 重复调用：丢弃后一次，不阻塞 RPC。
		return false
	}
}

func (a *AIService) registerClarifyGate(convID string, g *clarifyGate) {
	if convID == "" || g == nil {
		return
	}
	a.gatesMu.Lock()
	defer a.gatesMu.Unlock()
	if a.clarifyGates == nil {
		a.clarifyGates = make(map[string]*clarifyGate)
	}
	a.clarifyGates[convID] = g
}

// unregisterClarifyGate 传 g 比对指针再删：停止后立刻重发时，旧 run 的 defer
// 可能晚于新 run 的 register 执行，只按 convID 删会把新的那个删掉
// （症状是新卡片点了没反应）。
func (a *AIService) unregisterClarifyGate(convID string, g *clarifyGate) {
	a.gatesMu.Lock()
	defer a.gatesMu.Unlock()
	if cur, ok := a.clarifyGates[convID]; ok && (g == nil || cur == g) {
		delete(a.clarifyGates, convID)
	}
}

func (a *AIService) clarifyGateFor(convID string) *clarifyGate {
	a.gatesMu.Lock()
	defer a.gatesMu.Unlock()
	return a.clarifyGates[convID]
}

// AIAnswerClarify 前端对一张待答澄清卡作答（bound 方法）。
//
// skipped=true 表示用户点了 × / 跳过：模型收到的是「没答」，据此自己选方向，
// 而不是被当成「空白回答」。
func (a *AIService) AIAnswerClarify(convID, clarifyKey, answer string, skipped bool) *services.ApiResult {
	convID = strings.TrimSpace(convID)
	clarifyKey = strings.TrimSpace(clarifyKey)
	if clarifyKey == "" {
		return services.FailMsg("缺少 clarifyKey")
	}
	reply := clarifyReply{Text: strings.TrimSpace(answer), Status: "answered"}
	if skipped {
		reply.Status = "skipped"
		reply.Text = ""
	} else if reply.Text == "" {
		return services.FailMsg("回答不能为空")
	}

	g := a.clarifyGateFor(convID)
	if g == nil {
		// 会话没有在等：已结束、已停止，或卡片残留。返回成功而不是失败
		// ——点一张失效的卡片弹红框只会让人以为软件坏了（与审批同一口径）。
		logger.W("[ai-clarify] 会话没有待答的澄清卡 conv=%s key=%s", convID, clarifyKey)
		return services.Ok(nil)
	}
	if !g.deliver(clarifyKey, reply) {
		logger.W("[ai-clarify] 没有在等这个澄清键 conv=%s key=%s（可能已超时或已停止）", convID, clarifyKey)
	}
	return services.Ok(nil)
}
