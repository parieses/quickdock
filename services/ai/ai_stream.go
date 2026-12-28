package ai

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/services"
)

// aiStreamServer 本地 AI 流式服务。
// 仅监听 127.0.0.1 随机端口，前端通过 fetch 读取 SSE 分块响应
// （text/event-stream + Write+Flush），实现真正的逐字流式，不依赖 Wails 事件
// （事件在方法执行期间会被攒到返回后才一次性投递，无法逐字显示）。API Key
// 始终在 Go 后端（DPAPI 解密后调用模型），不暴露给前端。
type aiStreamServer struct {
	svc   *AIService
	srv   *http.Server
	ln    net.Listener
	port  int
	token string
}

// aiStreamMaxBodyBytes 单次流式请求的请求体上限。
//
// 按已开放的图片能力推导：最多 10 张 × 单张 10 MiB（见 ai_image.go），
// base64 膨胀 4/3 后约 134 MB 字符，再给 JSON 转义与正文留一点余量。
// 这不是为了省内存，是为了让「有人（或模型）构造一个巨大的请求」有明确上界，
// 而不是把整个进程的内存交给一次请求决定。
const aiStreamMaxBodyBytes = 160 << 20

// StartAIStreamServer 启动本地流式服务（绑定 127.0.0.1:0 随机端口）
func (a *AIService) StartAIStreamServer() {
	a.aiStreamMu.Lock()
	defer a.aiStreamMu.Unlock()
	if a.aiStream != nil {
		return // 已启动：幂等，避免重复监听泄漏 listener
	}
	s := &aiStreamServer{svc: a}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		logger.W("QuickDock: AI 流式令牌生成失败: %v", err)
		return
	}
	s.token = hex.EncodeToString(b)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		logger.W("QuickDock: AI 流式服务启动失败: %v", err)
		return
	}
	s.ln = ln
	s.port = ln.Addr().(*net.TCPAddr).Port
	mux := http.NewServeMux()
	mux.HandleFunc("/ai/stream", s.handle)
	// 运行中插入消息（见 ai_inject.go）：前端在这一轮还没跑完时发的下一句。
	mux.HandleFunc("/ai/inject", s.handleInject)
	// 用户点停止（见 ai_stop.go）：与「页面断开」区分开，只为把话说对。
	mux.HandleFunc("/ai/stop", s.handleStop)
	// 面板类问答（SSH / 剪贴板 / 笔记，见 ai_ask_stream.go）：同一套 SSE，
	// 让它们不必再依赖 Wails 事件来逐字显示。
	mux.HandleFunc("/ai/ask-stream", s.handleAskStream)
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	a.aiStream = s
	go func() {
		defer logger.RecoverPanic("ai stream server")
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.W("QuickDock: AI 流式服务异常退出: %v", err)
			// 异常退出后清掉单例引用：否则下次 StartAIStreamServer 会因
			// a.aiStream != nil 直接返回，服务再也起不来，端口与令牌也无法轮换。
			a.aiStreamMu.Lock()
			if a.aiStream == s {
				a.aiStream = nil
			}
			a.aiStreamMu.Unlock()
		}
	}()
	logger.I("QuickDock: AI 流式服务已启动 http://127.0.0.1:%d/ai/stream", s.port)
}

// StopAIStreamServer 关闭本地流式服务（应用退出时调用）
func (a *AIService) StopAIStreamServer() {
	a.aiStreamMu.Lock()
	s := a.aiStream
	a.aiStream = nil
	a.aiStreamMu.Unlock()
	if s != nil && s.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.srv.Shutdown(ctx)
	}
}

// handle 只做 HTTP 外壳：握手、校验、解析、分帧；执行逻辑全在 runAgent。
//
// 这条边界是刻意划的。执行核心（agent_run.go）不碰 ResponseWriter，
// 才能单独验证（给一个测试用的 sink 就能跑完整轮循环）；而这里剩下的事
// 没有一件能脱离真实连接。
//
// 错误分两截，别搞混：
//   - 响应头写出去之前（本函数前半段）用 http.Error 回真实状态码；
//   - 写出去之后（runAgent 内部）只能发 event: error —— 已经回 200 了，改不了状态码。
func (s *aiStreamServer) handle(w http.ResponseWriter, r *http.Request) {
	// 这条 handler 里任何 panic 都只该断掉这一条流：宿主进程必须活着，
	// 否则「问了一句引起异常的话」就等于把整个 QuickDock 搞崩。
	// net/http 自己会为连接 recover 一次，但那样日志里什么都不留、前端也收不到提示。
	defer logger.RecoverPanic("ai stream handler")

	// CORS：只允许本机页面与 Wails 内部 origin，不反射任意 Origin（含 null / file://）。
	// 本地服务虽只绑 127.0.0.1，但回显任意来源等于让任意本地网页都能读响应；
	// 令牌仍是主防线，这里收窄来源，减少令牌泄露后的可利用面。
	applyStreamCORS(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 随机令牌校验（通过 Header 传递，避免 URL 泄露到日志/Referer），防止本机其他程序随意调用
	if r.Header.Get("X-Stream-Token") != s.token {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// 必须在写入任何响应之前读取并解析请求体。若先 WriteHeader+Flush 再读
	// r.Body，net/http 会使请求体为空（读到 EOF），导致“请求解析失败”。
	var req struct {
		ConvID string `json:"convId"`
		Mode   string `json:"mode"`
		// PromptAction 一次性动作（explain/translate/summarize/review）与它的参数。
		//
		// 为什么不叫 action：上面那个 `action` 已经被「regen / edit」占用了
		// （重新生成、改写重发），两个语义混在一个字段里会互相覆盖。
		// 这个字段只影响**这一条消息**的提示词，见 ai_actions.go。
		PromptAction       string            `json:"promptAction"`
		PromptActionParams map[string]string `json:"promptActionParams"`
		// SpaceID 只在新建任务时用：把这条对话直接放进某个空间。
		// 已有会话的归属不能被一次请求改掉——那会让「随便说句话就把任务搬了家」。
		SpaceID string        `json:"spaceId"`
		Message string        `json:"message"`
		Cwd     string        `json:"cwd"`
		Images  []AIChatImage `json:"images"`
		// Mentions 用 @ 显式引用的文件 / 目录 / 历史对话（见 ai_mentions.go）。
		// 引用内容由后端展开进上下文，前端只送引用目标，不送文件内容。
		Mentions []AIMention `json:"mentions"`
		// AttachedFiles 用户主动插入的本地文件（见 ai_attached_files.go）。
		// 前端只送路径，后端按后缀解析成文本展开进上下文，不回传原文。
		AttachedFiles []AIAttachedFile `json:"attachedFiles"`
		// Skills 这条消息要用的技能名，来自输入框里打的 /名字。前端每次都带
		// （含空数组 =「这条不用技能」）；缺这个字段 = 前端没表态，后端沿用
		// 会话上存的选择（老会话因此不会因为升级就丢掉技能）。
		Skills []string `json:"skills"`
		// Permission 这条对话的执行权限，三档："" = 默认、readonly = 只读、full = 完全访问。
		// 缺这个字段的老前端一律按默认权限处理——安全开关断线时要倒向「问」。
		Permission string `json:"permission"`
		// ProfileID 输入框里当前选中的模型档案。前端每次都带；老前端不带 → 空串，
		// 后端按「会话上存过的 → 全局激活项」回落，升级不会丢已有对话的模型。
		ProfileID string `json:"profileId"`
		// Worktree 是否在隔离工作区里跑这条任务（见 ai_worktree.go）。
		// 老前端不带这个字段 → false，行为与升级前完全一致。
		Worktree bool `json:"worktree"`
		// WorktreeBranch 基于哪条分支建工作区（空 = 当前分支）。
		WorktreeBranch string `json:"worktreeBranch"`
		// Action / TargetID：重新生成（regen）与编辑重发（edit）。
		// 老前端不带这两个字段 → 空值 → 行为与升级前完全一致。
		// regen 的 targetID 是要重答的 assistant 消息，edit 是要改写的 user 消息。
		Action   string `json:"action"`
		TargetID string `json:"targetId"`
	}
	// 请求体必须设上限：一次可以带 10 张 10 MiB 的图（见 ai_image.go），
	// base64 之后是 ~134 MB 字符，无脑 ReadAll 等于把这么大一块直接读进内存。
	// 超限按 413 回，前端 finally 会把已生成的部分收尾，不会卡在转圈。
	raw, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, aiStreamMaxBodyBytes))
	if rerr != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(rerr, &tooLarge) {
			logger.W("[ai] 请求体超过 %d MB，已拒绝", aiStreamMaxBodyBytes>>20)
			http.Error(w, "请求体过大", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "请求读取失败", http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}

	// 重新生成 / 编辑重发：先截断历史，再进流式。
	//
	// 放在这里而不是 runAgent 里，有三个理由：
	//  1. 此刻响应头还没发出，失败能直接回 400；等 200 发出去之后错误只能走
	//     event: error，而前端已经乐观收起了旧气泡，回滚要绕一圈。
	//  2. 引擎完全不用改：runAgent / saveUserTurn / buildAIMessages 看到的都是
	//     截断后的库。regen 时最后一条回到原 user → saveUserTurn 幂等跳过，
	//     不会多出一条重复提问；edit 时最后一条是上一轮回答 → 正常插入改写后的提问。
	//  3. 截断走事务，失败时一行都没删，旧对话保持原样。
	action := strings.TrimSpace(req.Action)
	if action == "regen" || action == "edit" {
		if strings.TrimSpace(req.ConvID) == "" || strings.TrimSpace(req.TargetID) == "" {
			http.Error(w, "重新生成缺少会话或目标消息", http.StatusBadRequest)
			return
		}
		if err := s.svc.App.DB.TruncateAIMessagesFrom(req.ConvID, req.TargetID); err != nil {
			logger.W("[ai] 截断历史失败 conv=%s action=%s: %v", req.ConvID, action, err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // 禁用代理缓冲，确保分块即时到达
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// 跟随请求上下文，前端 abort 时 r.Context() 取消，立即停止读取模型流。
	// defer 顺序要紧：cancel 先注册、fl.close 后注册，于是 close 先执行（LIFO），
	// 与改造前一致——先把残留帧冲刷干净，再撤掉上下文。
	//
	// 用 WithCancelCause 而不是 WithCancel：取消的原因要能传下去。r.Context()
	// 被取消时原因只能是 context.Canceled（HTTP 层不区分），但用户点停止会先在
	// /ai/stop 里用 errStopByUser 掐一次，那个原因就留在了这条 ctx 上。
	ctx, cancelCause := context.WithCancelCause(r.Context())
	defer cancelCause(nil)

	// 停止入口：请求里的 convId 已知就现在挂，新建会话则等 id 出来再挂
	// （见 sseSink.onConvID）。注销放在 handler 退出时统一做，因为 id 可能是
	// 后来才有的。
	var stopConvID string
	var stopSlot *stopSlot
	registerStop := func(id string) {
		if id == "" || stopConvID != "" {
			return
		}
		stopConvID = id
		stopSlot = s.svc.registerStop(id, cancelCause)
	}
	registerStop(strings.TrimSpace(req.ConvID))
	defer func() {
		if stopConvID != "" {
			s.svc.unregisterStop(stopConvID, stopSlot)
		}
	}()

	// 从这里开始 fl 是响应体的唯一写者（后台协程会批量写 token）。
	//
	// 提前到执行之前创建（原来是等会话确定后才建）是为了让 sink 从头可用：
	// 否则「会话确定之前」那批事件只能直写 ResponseWriter，与后面的批量写
	// 变成两套写法、同一个格式。新建会话时 id 还不存在，由 sink.SetConvID 补上。
	fl := newSSEFlusher(w, flusher, strings.TrimSpace(req.ConvID))
	defer fl.close()

	startedAt := time.Now()
	res := s.svc.runAgent(ctx, AgentRunReq{
		ConvID: req.ConvID,
		Mode:   firstTurnMode(req.ConvID, req.Mode),
		// 落地页的快捷方式（还没建会话时选了「翻译/解释/总结」）：
		// 旧实现把它当成会话级 mode 存进库，于是**之后每一轮都被翻译**。
		// 新语义下这些是一次性动作，所以新建会话时改写成 action + mode=chat，
		// 动作只作用于这条消息；老会话（已有 ConvID）仍走 mode 回填。
		Action:         firstTurnAction(req.ConvID, req.Mode, req.PromptAction),
		ActionParams:   req.PromptActionParams,
		SpaceID:        req.SpaceID,
		Message:        req.Message,
		Cwd:            req.Cwd,
		Images:         req.Images,
		Mentions:       req.Mentions,
		AttachedFiles:  req.AttachedFiles,
		Skills:         req.Skills,
		Permission:     req.Permission,
		ProfileID:      req.ProfileID,
		Worktree:       req.Worktree,
		WorktreeBranch: req.WorktreeBranch,
	}, &sseSink{fl: fl, cancel: cancelCause, onConvID: registerStop})

	// 每次回答结束都通知：用户常在别处干活，跑完/中断/失败都需要被叫回来，
	// 否则他不知道 AI 已经答完（尤其被切到后台、或去干别的了）。
	//
	// 但「中断」要分两种：用户按的停止配得上一条通知；页面自己断了（刷新、
	// 关窗、网络断）也弹「AI 回答已停止」就是在骗人——他根本没按过。
	// 通知文案按当前界面语言生成（locale 存在 app_state）：英文界面下不让
	// 通知中心/桌面气泡混进中文。文案集中在这里，避免散落在收尾 switch 里。
	texts := s.svc.aiNotifyTexts()
	app := s.svc.App
	switch {
	case res.Err == nil && !res.Stopped:
		s.notifyAIDone(res.ConvID, req.Message, res.Text, texts, time.Since(startedAt))
	case res.Stopped && errors.Is(res.StopCause, errStopByUser):
		services.PushNotificationI18n(app, "ai", "info", texts.stoppedTitle,
			logger.Trunc(strings.TrimSpace(req.Message), 24), "ai", res.ConvID,
			services.NotifyI18n{Title: []services.NotifyPart{services.NotifyKey("ncAiStoppedTitle", nil)}})
	case res.Stopped:
		// 客户端断开：半截内容已经落库（saveSegment 里标了 stopped），这里只留痕。
		// 之所以还发一条 warn：如果是刷新页面，用户回来会看到半条回答，需要知道
		// 原因；如果是关掉应用，通知也跟着进程一起没了，不会造成噪音。
		logger.I("[ai] 客户端断开导致本轮结束 conv=%s cause=%v", res.ConvID, res.StopCause)
		q := logger.Trunc(strings.TrimSpace(req.Message), 24)
		services.PushNotificationI18n(app, "ai", "warn", texts.interruptedTitle,
			fmt.Sprintf(texts.interruptedBody, q), "ai", res.ConvID,
			services.NotifyI18n{
				Title: []services.NotifyPart{services.NotifyKey("ncAiInterruptedTitle", nil)},
				Body:  []services.NotifyPart{services.NotifyKey("ncAiInterruptedBody", map[string]interface{}{"q": q})},
			})
	case errors.Is(res.Err, errConvBusy):
		// 并发被拒：这不是「回答失败」，只是同一会话已经在另一处跑着了
		// （多窗口/插件重复提交）。错误已经通过 event: error 回到发起的那条流，
		// 不再额外弹一条桌面失败通知，免得误导。
		logger.I("[ai] 同一会话并发提交被拒 conv=%s", res.ConvID)
	default:
		services.PushNotificationI18n(app, "ai", "error", texts.failedTitle,
			logger.Trunc(res.Err.Error(), 160), "ai", res.ConvID,
			services.NotifyI18n{Title: []services.NotifyPart{services.NotifyKey("ncAiFailedTitle", nil)}})
	}
}

// streamOriginAllowed 判断请求 Origin 是否属于可信的本机来源。
//
// 允许：本机回环页（localhost / 127.0.0.1 / [::1]，含 dev vite 端口）、
// Wails WebView 的 wails://wails 与 http(s)://wails.localhost；
// 拒绝 null（sandbox/file:// 页面）、任意远端域名与其它自定义 scheme。
func streamOriginAllowed(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "wails":
		return strings.EqualFold(u.Host, "wails")
	case "http", "https":
		h := strings.ToLower(u.Hostname())
		return h == "wails.localhost" || h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

// applyStreamCORS 统一写 CORS 头（四个流式端点共用）。
//
// 只有白名单里的 Origin 才回显 Access-Control-Allow-Origin；空 Origin（本地脚本、
// 非浏览器客户端）不回显——它不需要 CORS，靠令牌把关即可。非白名单来源照样
// 返回 403（浏览器侧则因缺少 ACAO 头直接拦截响应）。
func applyStreamCORS(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "Origin")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Stream-Token")
	origin := r.Header.Get("Origin")
	if origin != "" && streamOriginAllowed(origin) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
}

// prepareStream 三条流式端点共用的握手：CORS + POST 校验 + 随机令牌。
// 返回 false 表示已经回过错误（或这是 OPTIONS 预检），调用方直接 return。
//
// 抽出来不是为了少写几行：三处各写一遍时，改其中一处的校验（比如令牌头名）
// 必然漏掉另外两处，而漏掉的表现是「某个面板突然 403」，很难联想到是这里。
func (s *aiStreamServer) prepareStream(w http.ResponseWriter, r *http.Request) bool {
	applyStreamCORS(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return false
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	if r.Header.Get("X-Stream-Token") != s.token {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

// handleInject 接收「运行中插入的消息」（见 ai_inject.go）。
//
// 为什么是独立的短请求而不是复用 /ai/stream：插入必须**立刻有回音**——这一轮还在
// 不在跑、话有没有接住，前端要据此决定「等它接走」还是「把这句当新的一条发」。
// 走流式的话，回音要等这一轮结束才可能出来，那就等于没有。
//
// 没在跑时回 409 而不是 500：这不是失败，是「这一轮刚好结束了」。前端据此改走
// 正常的发送路径，用户看到的是一条新消息，而不是一句「插入失败」。
func (s *aiStreamServer) handleInject(w http.ResponseWriter, r *http.Request) {
	defer logger.RecoverPanic("ai inject handler")

	if !s.prepareStream(w, r) {
		return
	}

	var req struct {
		ConvID  string `json:"convId"`
		ID      string `json:"id"`
		Message string `json:"message"`
		// Immediate 用户点了「立即发送」：打断正在生成的回答，立刻接走这句话。
		// 老前端不带这个字段 → 行为与升级前完全一致（只入队，等当前这次调用结束）。
		Immediate bool `json:"immediate"`
		// Cancel 用户点了「撤回」：把这句话从队列里摘掉，不再接进对话。
		// 摘不掉（已被接走）回 removed=false，前端如实提示。与 Immediate 互斥，
		// Cancel 优先——撤回时 Message 是空的也无所谓。
		Cancel bool `json:"cancel"`
	}
	// 插入只带文本，1 MiB 绰绰有余；仍然设上限，理由与 /ai/stream 相同。
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if req.Cancel {
		res := s.svc.AICancelInject(req.ConvID, req.ID)
		if res.Code != 0 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"ok":false,"reason":"inject-cancel-failed"}`)
			return
		}
		removed, _ := res.Data.(map[string]bool)["removed"]
		_, _ = io.WriteString(w, `{"ok":true,"removed":`+strconv.FormatBool(removed)+`}`)
		return
	}
	res := s.svc.AIInjectMessage(req.ConvID, req.ID, req.Message, req.Immediate)
	if res.Code != 0 {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"ok":false,"reason":"inject-failed"}`)
		return
	}
	// 这里直接读内部结果而不是再解包 ApiResult：HTTP 层的回执格式与 bound 方法
	// 解耦，前端两条路径（bindings / fetch）各自只看自己需要的两个字段。
	ir, _ := res.Data.(injectResult)
	if !ir.Queued {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"ok":false,"reason":"no-run"}`)
		return
	}
	// interrupted 只对 immediate 有意义：false 表示此刻在跑工具、不在模型调用里，
	// 这句话还在队里，那一步结束就会接走——前端据此把按钮退回去并说明原因，
	// 而不是一直转着「正在打断…」。
	_, _ = io.WriteString(w, `{"ok":true,"interrupted":`+strconv.FormatBool(ir.Interrupted)+`}`)
}

// handleStop 接收「用户点了停止」。
//
// 为什么需要它：点停止最直接的做法是 abort 掉 fetch，而 abort 与刷新页面、
// 关闭窗口、网线被拔在 HTTP 层完全一样——都是 r.Context() 取消。后端没有
// 别的通道能知道「这一次断开是用户主动的」，于是只能一律记成用户中断，
// 症状是刷一下页面就收到一条「AI 回答已停止」。
//
// 只入队一个取消原因，不等待执行收尾：请求立刻返回，前端拿到 ok 就 abort，
// 停止按钮的手感不变。
func (s *aiStreamServer) handleStop(w http.ResponseWriter, r *http.Request) {
	defer logger.RecoverPanic("ai stop handler")

	if !s.prepareStream(w, r) {
		return
	}

	var req struct {
		ConvID string `json:"convId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	// ok=false 不是错误：这一轮可能刚好自己结束了。前端照常 abort，
	// 只是后端不会把它记成「用户停止」（那时它本来也已经正常收尾了）。
	_, _ = io.WriteString(w, `{"ok":`+strconv.FormatBool(s.svc.requestStop(req.ConvID))+`}`)
}

// doneEvent 组装流式结束事件：附带首字延迟与本次用量，回传前端展示。
// 字段名与前端 AIPage 的读取保持一致（promptTokens/completionTokens）。
// 字段缺失（上游未回 usage）时为 0，前端按 0 隐藏即可。
func doneEvent(convID string, firstTokenAt time.Duration, usage db.TokenUsage, model string, rounds, tools int, reasoning ...int) map[string]any {
	out := map[string]any{
		"convId":           convID,
		"firstTokenMs":     firstTokenAt.Milliseconds(),
		"promptTokens":     usage.Prompt,
		"completionTokens": usage.Completion,
		"cachedTokens":     usage.Cached,
		// 这一条回复用了几轮工具、调了几个工具。token 里已经含了工具轮次的消耗，
		// 但「花了同样的钱，一个是模型自己想多了、一个是真的查了五轮」对用户
		// 是完全不同的两件事，所以要单独给出来。
		"toolRounds": rounds,
		"toolCalls":  tools,
		// 回传本次实际使用的模型：前端刚落地的那条回复要用它显示模型名，
		// 刷新后是 DB 里同一份值，两边口径一致（不取前端的档案名，那可能是旧值）。
		"model": strings.TrimSpace(model),
	}
	// WP20：推理分段统计（[轮数, 字符数]）。
	//
	// 为什么要有：用户报「只看到一个深度思考」。两种成因——模型确实只在第一轮
	// 给了 reasoning（不是 bug），或者我们跨轮累加把 N 轮拼成了一段（是 bug）。
	// 没有这两个数字就只能靠猜。有了它们，一眼能分开。
	if len(reasoning) >= 2 {
		out["reasoningRounds"] = reasoning[0]
		out["reasoningChars"] = reasoning[1]
	}
	// 单条回复的费用估算。价目表只有一份（ai_pricing.go），前端不复制一份
	// —— 两处价格一旦漂移，气泡上写 ¥0.03、设置页账单写 ¥0.05，谁都不再可信。
	//
	// 三态，缺一不可：正常计价 → cost；价目表未收录 → pricingMissed（「未计价」）；
	// 上游没回 usage → costUnknown（「费用未知」）。此前两种「没有 cost」被前端
	// 一并跳过，用户分不清是模型没收录还是请求根本没拿到用量。
	if !usage.Empty() {
		// 刚跑完的这一次：按「结束时刻」判峰谷。上游按请求到达时间计价，
		// 与结束时刻最多差几分钟，跨峰谷边界的调用极少，误差可忽略。
		if cost, ok := estimateCost(model, usage.Prompt, usage.Completion, usage.Cached, isPeakForPricing(time.Now())); ok {
			out["cost"] = cost
		} else {
			out["pricingMissed"] = true
		}
	} else {
		out["costUnknown"] = true
	}
	return out
}

// sseFlusher 把上游逐 token 的写入合并成批量的 SSE 帧。
//
// 上游每吐一个 token 就 Write+Flush 一次，一次长回复能产生上千次
// 系统调用 + 上千个 SSE 帧，浏览器侧也要解析上千次。前端已做 16ms 合帧，
// 服务端这层再合并一次，能进一步减少网络包与事件数。
//
// 并发约束：http.ResponseWriter 不是并发安全的，且 SSE 要求帧序严格。
// 因此本类型是响应体的唯一写者：token 先进队列，由后台协程按 20ms 窗口
// 批量写出；控制类事件（error/done）走 writeEvent，会先在锁内把队列里的
// token 冲刷干净再写自己，保证「先 token 后 done」的顺序不变。
type sseFlusher struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	f      http.Flusher
	rc     *http.ResponseController
	convID string

	pending []sseFrame // 待下发的 token 帧（按产生顺序）
	err     error
	closed  bool

	stop chan struct{}
	done chan struct{}
}

type sseFrame struct {
	event string
	text  string
}

// sseBatchWindow 合并窗口：20ms 约 3 帧以内，人眼不可辨延迟。
const sseBatchWindow = 20 * time.Millisecond

// sseWriteTimeout 单次写响应的上限。
//
// 为什么必须设：对端如果变成半开连接（笔记本合盖、Wi-Fi 掉线、代理静默丢包），
// Write 会一直阻塞在 TCP 发送缓冲里——不报错、不返回。那时后台 flush 协程卡死，
// close() 里的 <-done 也跟着卡死，整个 handler 永远不退出，连带那条 agent 协程
// 与它持有的 ctx。一两条这样的连接看起来只是「回答卡住」，积几条就是进程内
// 一批永远不会结束的请求。
const sseWriteTimeout = 15 * time.Second

// sseCloseWait close() 等待后台协程退出的上限。
//
// 写超时已经能让阻塞的写自己失败，这里是第二道闸：万一某次写卡在
// ResponseController 不支持的老 writer 上，handler 也不该被它拖住。
//
// 必须比 sseWriteTimeout 大：否则一次正在进行的写还没到截止时间，handler 就
// 先返回了，而后台协程会往一个已经交还给 net/http 的连接上继续写——那种写入
// 是未定义行为，可能污染同一条复用连接上的下一个响应。
const sseCloseWait = sseWriteTimeout + 5*time.Second

func newSSEFlusher(w http.ResponseWriter, f http.Flusher, convID string) *sseFlusher {
	s := &sseFlusher{
		w:      w,
		f:      f,
		rc:     http.NewResponseController(w),
		convID: convID,
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go s.loop()
	return s
}

// arm 给下一次写设一个截止时间。
//
// 用 http.ResponseController 而不是自己拿 net.Conn：经过中间件包装的
// ResponseWriter 只有它能穿透到真正的连接。SetWriteDeadline 返回
// ErrNotSupported 时静默放过——那是测试里的假 writer，不该因此报错。
func (s *sseFlusher) arm() {
	if s.rc != nil {
		_ = s.rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	}
}

// setConvID 补上会话 id。
//
// 新建会话时创建 fl 的那一刻这个 id 还不存在（它由 DB 生成），而每个文本帧都要
// 带上 convId。所以由执行核心在拿到 id 后立刻告知，而不是让这里去猜、或者把
// fl 的创建推迟到会话确定之后——后者会把 HTTP 的时序约束倒灌回执行核心。
func (s *sseFlusher) setConvID(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.convID = id
}

// push 把一段文本入队，等待批量下发。
func (s *sseFlusher) push(event, text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.err != nil {
		return
	}
	s.pending = append(s.pending, sseFrame{event: event, text: text})
}

// writeEvent 同步写出一条控制类事件（error/done/conv）。
// 写之前会在锁内冲刷待发 token，保证帧序：所有 token 先于 done 送达。
func (s *sseFlusher) writeEvent(event string, data map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if err := s.flushLocked(); err != nil {
		return err
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	s.arm()
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, b); err != nil {
		s.err = err
		return err
	}
	s.f.Flush()
	return nil
}

// failed 报告是否已发生写错误（客户端断开）。用于触发上游请求取消。
func (s *sseFlusher) failed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err != nil
}

// close 停止后台协程并冲刷残留帧。流结束后必须调用。
//
// 有界等待：半开连接上的一次写可能卡到写截止时间才失败，这里不能无脑
// `<-s.done`——那会把 handler 连同它持的 ctx 一起吊死（见 sseCloseWait）。
func (s *sseFlusher) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	close(s.stop)
	select {
	case <-s.done:
	case <-time.After(sseCloseWait):
		logger.W("[ai] SSE 后台写出协程未在 %v 内退出（连接多半已半开），放弃等待", sseCloseWait)
	}
	// 撤掉写截止时间：截止时间是设在 TCP 连接上的，而这条连接随后可能被
	// net/http 复用给下一个请求——留着一个已经过去的截止时间，下一个请求
	// 一写就失败，症状是「偶尔某个请求立刻 500」，且与 AI 毫无关系。
	if s.rc != nil {
		_ = s.rc.SetWriteDeadline(time.Time{})
	}
}

// flushLocked 冲刷队列（调用方须持有锁）。相邻同类型帧合并成一条。
func (s *sseFlusher) flushLocked() error {
	if len(s.pending) == 0 {
		return nil
	}
	frames := s.pending
	s.pending = nil
	merged := make([]sseFrame, 0, len(frames))
	for _, fr := range frames {
		if n := len(merged); n > 0 && merged[n-1].event == fr.event {
			merged[n-1].text += fr.text
			continue
		}
		merged = append(merged, fr)
	}
	for _, fr := range merged {
		b, err := json.Marshal(map[string]any{"text": fr.text, "convId": s.convID})
		if err != nil {
			s.err = err
			return err
		}
		s.arm()
		if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", fr.event, b); err != nil {
			s.err = err
			return err
		}
		s.f.Flush()
	}
	return nil
}

// loop 后台批量写出协程。
func (s *sseFlusher) loop() {
	defer close(s.done)
	ticker := time.NewTicker(sseBatchWindow)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			s.mu.Lock()
			_ = s.flushLocked()
			s.mu.Unlock()
			return
		case <-ticker.C:
			s.mu.Lock()
			_ = s.flushLocked()
			s.mu.Unlock()
		}
	}
}

// aiNotifyTexts 一次回答收尾相关的通知文案（zh-CN / en-US）。
type aiNotifyTexts struct {
	doneTitle        string
	doneNamedTitle   string // 带问题摘要：%s
	doneEmptyBody    string
	doneElapsed      string // 带耗时：%s
	stoppedTitle     string
	interruptedTitle string
	interruptedBody  string // 带问题摘要：%s
	failedTitle      string
}

// aiNotifyTexts 取当前界面语言对应的通知文案。
func (a *AIService) aiNotifyTexts() aiNotifyTexts {
	locale := "zh-CN"
	if a != nil && a.App != nil && a.App.DB != nil {
		locale = a.App.DB.Locale()
	}
	if strings.HasPrefix(strings.ToLower(locale), "en") {
		return aiNotifyTexts{
			doneTitle:        "AI reply completed",
			doneNamedTitle:   "AI reply completed: %s",
			doneEmptyBody:    "(no text output)",
			doneElapsed:      "took %s",
			stoppedTitle:     "AI reply stopped",
			interruptedTitle: "AI reply interrupted",
			interruptedBody:  "Connection dropped; only the generated part was saved (%s)",
			failedTitle:      "AI reply failed",
		}
	}
	return aiNotifyTexts{
		doneTitle:        "AI 回答已完成",
		doneNamedTitle:   "AI 回答已完成：%s",
		doneEmptyBody:    "（无文本输出）",
		doneElapsed:      "耗时 %s",
		stoppedTitle:     "AI 回答已停止",
		interruptedTitle: "AI 回答被中断",
		interruptedBody:  "页面连接断开了，只保存了已生成的部分（%s）",
		failedTitle:      "AI 回答失败",
	}
}

// notifyAIDone 在回答正常完成时把结果落到通知中心，并弹一条桌面气泡。
//
// 这里不再判断「窗口有没有盯着」——用户明确反馈过：盯着屏幕时也常常注意不到
// AI 已经答完（尤其回答较长、他中途切去干别的），所以一律通知。
// 中断与失败由调用方用不同的标题单独通知（且只进通知中心，不弹气泡）。
func (s *aiStreamServer) notifyAIDone(convID, question, answer string, texts aiNotifyTexts, elapsed time.Duration) {
	if s.svc == nil || s.svc.App == nil || s.svc.App.DB == nil {
		return
	}
	answer = strings.TrimSpace(answer)
	title := texts.doneTitle
	titlePart := services.NotifyKey("ncAiDoneTitle", nil)
	qShort := ""
	if q := strings.TrimSpace(question); q != "" {
		qShort = logger.Trunc(strings.ReplaceAll(q, "\n", " "), 24)
		title = fmt.Sprintf(texts.doneNamedTitle, qShort)
		titlePart = services.NotifyKey("ncAiDoneNamedTitle", map[string]interface{}{"q": qShort})
	}
	answer = logger.Trunc(answer, 160)
	loc := services.NotifyI18n{Title: []services.NotifyPart{titlePart}}
	if answer == "" {
		answer = texts.doneEmptyBody
		loc.Body = []services.NotifyPart{services.NotifyKey("ncAiDoneEmptyBody", nil)}
	}
	// 耗时追加在截断之后：长回答不能把「跑了多久」挤掉。
	elapsedLine := ""
	if elapsed > 0 && texts.doneElapsed != "" {
		elapsedLine = "\n" + fmt.Sprintf(texts.doneElapsed, aiFmtElapsed(elapsed))
	}
	services.PushNotificationI18n(s.svc.App, "ai", "success", title, answer+elapsedLine, "ai", convID, loc)
	// 桌面气泡：左下角通知中心要用户主动点开才看得见，人切去做别的事时等于没有。
	// 与待办「发送测试提醒」走同一条系统通知通道（宿主 NotifyDesktop），
	// 回答越长越需要这一下——用户反馈过"盯着屏幕也会看漏"。
	// ID 带时间戳：同一会话连问两次，相同 ID 会被系统按同一条通知就地替换、不重弹。
	s.svc.App.NotifyDesktop("ai-done-"+convID+"-"+time.Now().Format("150405"),
		title, logger.Trunc(answer, 120)+elapsedLine)
}

// aiFmtElapsed 完成通知里的耗时：秒 / 分秒 / 时分，双语通用。
func aiFmtElapsed(d time.Duration) string {
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm%ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh%dm", sec/3600, (sec%3600)/60)
}

// firstTurnMode / firstTurnAction 把「新建会话时的快捷方式」翻译成一次性动作。
//
// 背景：落地页的 4 个卡片其实是动作（解释/翻译/总结），旧实现写成了会话级
// mode，导致「选了翻译 → 后面每一句都被翻译」。新语义下新建会话一律落 chat，
// 动作随第一条消息走；老会话（已有 ConvID）保持原样，靠 aiActionNameFor 回填。
func firstTurnMode(convID, mode string) string {
	if strings.TrimSpace(convID) != "" {
		return mode
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case aiActionExplain, aiActionTranslate, aiActionSummarize:
		return "chat"
	}
	return mode
}

func firstTurnAction(convID, mode, action string) string {
	if strings.TrimSpace(convID) != "" {
		return action
	}
	if strings.TrimSpace(action) != "" {
		return action
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case aiActionExplain, aiActionTranslate, aiActionSummarize:
		return strings.ToLower(strings.TrimSpace(mode))
	}
	return ""
}
