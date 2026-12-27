package mcp

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
)

// DefaultPort MCP 默认监听端口。刻意避开 9099（Wails 内置 MCP 的默认值），两者可共存。
const DefaultPort = 9230

// Server MCP 服务端。宿主进程内单例，由环境管理页启停。
type Server struct {
	mu     sync.Mutex
	srv    *http.Server
	ln     net.Listener
	addr   string
	ver    string
	sessID string
	// 访问令牌。requireToken=false 时完全放行——仅用于兼容历史配置（缺该字段时按
	// false 放行，避免升级后已配好的 Claude Code / Cursor 立刻连不上）；新装库默认
	// 开启校验。由 MCPRuntime 在 Start 与面板改动时通过 SetAuth 注入，本包不自己读配置文件。
	token        string
	requireToken bool
}

// Default 进程内唯一实例：环境管理（启停/状态）与业务工具注册共用。
var Default = &Server{}

// Start 在 127.0.0.1 上监听 port（0=由系统分配空闲端口），返回实际监听地址。
func (s *Server) Start(port int, version string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv != nil {
		return s.addr, errors.New("MCP 服务已在运行")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", itoa(port)))
	if err != nil {
		return "", err
	}
	s.ln = ln
	s.addr = ln.Addr().String()
	s.ver = version
	s.sessID = "qd-" + randHex(8)
	s.srv = &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.E("[mcp] 监听异常: %v", err)
		}
	}()
	logger.I("[mcp] 服务已启动 url=http://%s/mcp", s.addr)
	return s.addr, nil
}

// SetAuth 注入访问令牌与是否强制校验，运行中改动立即生效。
// 不在 Stop 里清空：下次 Start 会重新 SetAuth，而面板在服务没启动时也要能读到令牌。
func (s *Server) SetAuth(token string, require bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
	// 没生成出令牌时不许把校验打开：那会让所有请求都 401 且无从恢复。
	s.requireToken = require && token != ""
}

// tokenPrefix 令牌前缀。纯 32 位十六进制和任意哈希、ID 长得一模一样：
// 用户打开 mcp.json 分不清哪一格是密钥，GitHub secret scanning / gitleaks 之类
// 也认不出来，误提交后不会告警。加可识别前缀是密钥的惯例（sk_ / sk-），
// 让「这是凭据」成为机器和人都能读到的信息。
const tokenPrefix = "sk_"

// NewToken 生成一枚新访问令牌：sk_ + 32 位十六进制。供 env 层首次落盘与轮换复用，
// 两处用同一个生成器，令牌格式不会出现两套答案。
//
// 存量令牌是升级前的裸 32 位 hex，这里刻意不做归一化：authTokenOK 是整串
// ConstantTimeCompare，旧值照旧有效；若反过来在校验时给旧值补前缀，所有已经
// 写进客户端配置片段的令牌会在升级后集体 401。想换格式的用户点「重新生成」即可。
func NewToken() string { return tokenPrefix + randHex(16) }

// Stop 关闭监听。未运行时返回 nil。
func (s *Server) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv == nil {
		return nil
	}
	err := s.srv.Close()
	s.srv, s.ln, s.addr, s.sessID = nil, nil, "", ""
	logger.I("[mcp] 服务已停止")
	return err
}

// Running 是否在运行
func (s *Server) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.srv != nil
}

// Addr 返回实际监听地址（host:port），未运行时为空串。
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Port 返回实际监听端口，未运行返回 0。
func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return 0
	}
	if tcp, ok := s.ln.Addr().(*net.TCPAddr); ok {
		return tcp.Port
	}
	return 0
}

// Endpoint 返回客户端配置用的完整地址，未运行返回空串。
func (s *Server) Endpoint() string {
	a := s.Addr()
	if a == "" {
		return ""
	}
	return "http://" + a + "/mcp"
}

// handle 统一入口：POST /mcp 走 JSON-RPC，GET /mcp 返回 405（本实现不做 SSE 推流），
// GET / 返回服务自描述，便于用户用浏览器确认是否活着。
func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	if !localOrigin(r) {
		http.Error(w, "forbidden: cross-origin request rejected", http.StatusForbidden)
		return
	}
	// 只把 /mcp 当受保护资源：GET / 是给浏览器确认「服务还活着」的自描述，
	// 里面只有 endpoint 和工具数，没有令牌，放行不影响安全也方便排查。
	// 放在路由分发之前，POST（tools/call）、DELETE、GET 405 一视同仁。
	if r.URL.Path == "/mcp" && !s.authTokenOK(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="quickdock-mcp"`)
		http.Error(w, "unauthorized: MCP token required", http.StatusUnauthorized)
		return
	}
	switch {
	case r.URL.Path == "/mcp" && r.Method == http.MethodPost:
		s.handleRPC(w, r, s.tokenMatched(r))
	case r.URL.Path == "/mcp" && r.Method == http.MethodDelete:
		// 客户端显式结束会话；本实现无会话状态，直接确认。
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"service":  "quickdock-mcp",
			"endpoint": s.Endpoint(),
			"tools":    len(List()),
		})
	case r.URL.Path == "/mcp" && r.Method == http.MethodGet:
		http.Error(w, "本服务仅支持 Streamable HTTP 的 POST 通道", http.StatusMethodNotAllowed)
	default:
		http.NotFound(w, r)
	}
}

// authTokenOK 校验 /mcp 请求的访问令牌。
// 两种写法都收：标准 Authorization: Bearer（大多数客户端的 headers 字段），
// 以及 X-MCP-Token（只能配自定义请求头的客户端）。刻意不支持 ?token=：
// URL 会进代理/访问日志，把长期有效的令牌写进日志得不偿失。
func (s *Server) authTokenOK(r *http.Request) bool {
	s.mu.Lock()
	token, require := s.token, s.requireToken
	s.mu.Unlock()
	if !require || token == "" {
		return true
	}
	return tokenMatches(r, token)
}

// tokenMatched 判断请求是否真的带了正确的令牌，**不看 requireToken 开关**。
// 破坏性工具用它做二次闸：开关关着（兼容老客户端）只放行只读调用，
// 想动数据就得证明自己拿得到令牌。
func (s *Server) tokenMatched(r *http.Request) bool {
	s.mu.Lock()
	token := s.token
	s.mu.Unlock()
	if token == "" {
		return false
	}
	return tokenMatches(r, token)
}

func tokenMatches(r *http.Request, token string) bool {
	got := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		got = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	if got == "" {
		got = r.Header.Get("X-MCP-Token")
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request, bearerOK bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", ID: nil, Error: &rpcError{Code: codeParseError, Message: "读取请求体失败"}})
		return
	}
	// 单请求 or 批量数组
	var batch []rpcRequest
	single := rpcRequest{}
	if strings.HasPrefix(strings.TrimSpace(string(body)), "[") {
		if err := json.Unmarshal(body, &batch); err != nil {
			writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: codeParseError, Message: err.Error()}})
			return
		}
	} else {
		if err := json.Unmarshal(body, &single); err != nil {
			writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: codeParseError, Message: err.Error()}})
			return
		}
		batch = []rpcRequest{single}
	}

	results := make([]rpcResponse, 0, len(batch))
	// 破坏性工具无条件要求令牌（见 registry.go 的 RequiresToken）：requireToken 关着
	// 只是「为了不打断已配好的老客户端」，不等于把删除/执行/停服务也敞开。
	// 放在 dispatch 之前，才能按 HTTP 语义回 401 而不是 200+isError。
	if !bearerOK {
		for _, req := range batch {
			if req.Method != "tools/call" || len(req.Params) == 0 {
				continue
			}
			var p toolCallParams
			if err := json.Unmarshal(req.Params, &p); err != nil {
				continue
			}
			if RequiresToken(p.Name) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="quickdock-mcp"`)
				http.Error(w, "unauthorized: 破坏性工具 "+p.Name+" 需要访问令牌（Bearer / X-MCP-Token）", http.StatusUnauthorized)
				return
			}
		}
	}
	for i := range batch {
		req := batch[i]
		if req.Method == "" {
			results = append(results, errResp(req.ID, codeInvalidRequest, "缺少 method"))
			continue
		}
		if req.isNotification() {
			// 通知（如 notifications/initialized）：不回响应体
			continue
		}
		res := s.dispatch(req)
		res.JSONRPC = "2.0"
		results = append(results, res)
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Mcp-Session-Id", s.sessionID())
	if len(results) == 0 {
		// 全部是通知：MCP 规范要求 202 Accepted 且无响应体
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if len(batch) == 1 {
		writeJSON(w, http.StatusOK, results[0])
		return
	}
	writeJSON(w, http.StatusOK, results)
}

func (s *Server) dispatch(req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{ID: req.ID, Result: map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "quickdock", "version": s.version()},
		}}
	case "ping":
		return rpcResponse{ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{ID: req.ID, Result: map[string]any{"tools": List()}}
	case "tools/call":
		var p toolCallParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return errResp(req.ID, codeInvalidParams, err.Error())
			}
		}
		res, err := callToolSafe(p.Name, p.Arguments)
		if err != nil {
			// 工具执行失败按 MCP 约定回 isError 内容块，而非协议错误，便于模型读懂并自我纠正
			logger.W("[mcp] 工具 %s 执行失败: %v", p.Name, err)
			return rpcResponse{ID: req.ID, Result: toolResult{
				Content: []contentBlock{{Type: "text", Text: err.Error()}},
				IsError: true,
			}}
		}
		return rpcResponse{ID: req.ID, Result: toolResult{
			Content: []contentBlock{{Type: "text", Text: JSON(res)}},
		}}
	case "resources/list":
		return rpcResponse{ID: req.ID, Result: map[string]any{"resources": []any{}}}
	case "prompts/list":
		return rpcResponse{ID: req.ID, Result: map[string]any{"prompts": []any{}}}
	default:
		return errResp(req.ID, codeMethodNotFound, "不支持的方法: "+req.Method)
	}
}

// callToolSafe 包装工具调用，捕获 handler 内部 panic 并转成普通 error，
// 让 MCP 返回干净的 isError 内容块而非连接被重置/空 body，便于模型自我纠正。
// net/http 虽会在连接层 recover 进程级 panic，但恢复后不会写出任何合法响应，
// 客户端拿到的是截断空 body，对应 MCP 通道被废弃。
func callToolSafe(name string, args map[string]interface{}) (res interface{}, err error) {
	defer func() {
		if r := recover(); r != nil {
			logger.E("[mcp] 工具 %s panic: %v", name, r)
			err = fmt.Errorf("工具 %s 执行异常: %v", name, r)
		}
	}()
	// 审计：外部客户端没有交互确认这道闸，写类与高危调用至少留痕。
	// 只记工具名与等级，不记参数——参数里可能是用户数据或密钥，
	// 而「谁在什么时候动了哪类能力」已经够用于事后追查。
	if lvl := ToolLevel(name); lvl >= LevelWrite {
		logger.I("[mcp-audit] 外部客户端调用 %s level=%d", name, lvl)
	}
	return Call(name, args)
}

func (s *Server) sessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessID
}

func (s *Server) version() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ver == "" {
		return "dev"
	}
	return s.ver
}

// -------- helpers --------

func errResp(id json.RawMessage, code int, msg string) rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return rpcResponse{ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// localOrigin DNS-rebinding 防护：只接受来自本机的请求（无 Origin 头的 CLI 客户端放行）。
func localOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	host := origin
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	p := len(buf)
	for i > 0 {
		p--
		buf[p] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		p--
		buf[p] = '-'
	}
	return string(buf[p:])
}
