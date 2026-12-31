package ai

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/services"
)

//go:embed lan/index.html lan/theme.css lan/favicon.ico lan/apple-touch-icon.png lan/vendor/*
var lanPageFS embed.FS

// lanConfig 局域网手机访问配置，落盘 <数据目录>/ai/lan.json。
// 只存密码哈希与会话盐，不存明文密码。
type lanConfig struct {
	Enabled      bool   `json:"enabled"`
	Port         int    `json:"port"`
	PasswordHash string `json:"passwordHash"`
	SessionSalt  string `json:"sessionSalt"`
}

const (
	lanDefaultPort       = 9231
	lanCookieName        = "qd_lan_session"
	lanCookieMaxAge      = 30 * 24 * 3600
	lanLoginMaxAttempts  = 5
	lanLoginWindow       = time.Minute
	lanPasswordMinLength = 6
)

type lanServer struct {
	svc   *AIService
	srv   *http.Server
	ln    net.Listener
	mu    sync.Mutex
	fails map[string]*lanLoginFail
}

type lanLoginFail struct {
	count   int
	resetAt time.Time
}

// lanLoadConfig 读配置；不存在时给默认端口，密码为空（未设置前禁止开启服务）。
func lanLoadConfig() *lanConfig {
	cfg := &lanConfig{Port: lanDefaultPort}
	data, err := os.ReadFile(platform.AILanConfigPath())
	if err != nil {
		return cfg
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		logger.W("[ai-lan] 配置解析失败，使用默认配置: %v", err)
		return &lanConfig{Port: lanDefaultPort}
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		cfg.Port = lanDefaultPort
	}
	return cfg
}

func lanSaveConfig(cfg *lanConfig) error {
	p := platform.AILanConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

func lanRandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// lanMakePasswordHash 生成自包含的 salt$hash，校验时无需另存 salt。
func lanMakePasswordHash(password string) string {
	salt := lanRandomHex(16)
	if salt == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(salt + ":" + password))
	return salt + "$" + hex.EncodeToString(sum[:])
}

// lanCookieValue 由会话盐派生固定 Cookie 值：改密码时轮换盐，旧登录立即失效。
func lanCookieValue(salt string) string {
	mac := hmac.New(sha256.New, []byte(salt))
	_, _ = mac.Write([]byte("quickdock-lan-v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

func lanPasswordOK(cfg *lanConfig, password string) bool {
	if cfg.PasswordHash == "" || cfg.SessionSalt == "" {
		return false
	}
	salt, want, ok := strings.Cut(cfg.PasswordHash, "$")
	if !ok || salt == "" {
		return false
	}
	sum := sha256.Sum256([]byte(salt + ":" + password))
	got := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func lanAuthed(r *http.Request, cfg *lanConfig) bool {
	if cfg.PasswordHash == "" || cfg.SessionSalt == "" {
		return false
	}
	c, err := r.Cookie(lanCookieName)
	if err != nil {
		return false
	}
	want := lanCookieValue(cfg.SessionSalt)
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(want)) == 1
}

// lanLocalIPv4 取第一个私有 IPv4，供桌面端显示手机可访问的地址。
func lanLocalIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() {
				continue
			}
			if ip[0] == 192 && ip[1] == 168 || ip[0] == 10 || ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31 {
				return ip.String()
			}
			if fallback == "" {
				fallback = ip.String()
			}
		}
	}
	return fallback
}

func (a *AIService) lanConfig() *lanConfig {
	a.lanMu.Lock()
	defer a.lanMu.Unlock()
	if a.lanCfg == nil {
		a.lanCfg = lanLoadConfig()
	}
	cp := *a.lanCfg
	return &cp
}

func (a *AIService) lanSetConfig(cfg *lanConfig) error {
	if err := lanSaveConfig(cfg); err != nil {
		return err
	}
	a.lanMu.Lock()
	a.lanCfg = cfg
	a.lanMu.Unlock()
	return nil
}

// AILanStatus 返回手机访问服务的开关、运行状态、密码状态与手机连接地址。
func (a *AIService) AILanStatus() *services.ApiResult {
	cfg := a.lanConfig()
	a.lanMu.Lock()
	running := a.lanSrv != nil
	a.lanMu.Unlock()
	ip := lanLocalIPv4()
	url := ""
	if ip != "" {
		url = fmt.Sprintf("http://%s:%d/", ip, cfg.Port)
	}
	return services.Ok(map[string]any{
		"enabled":     cfg.Enabled,
		"running":     running,
		"port":        cfg.Port,
		"hasPassword": cfg.PasswordHash != "",
		"lanIP":       ip,
		"url":         url,
	})
}

// AILanSetPassword 设置/修改手机访问密码。改密码会轮换会话盐，已登录的手机立即失效。
func (a *AIService) AILanSetPassword(password string) *services.ApiResult {
	password = strings.TrimSpace(password)
	if len([]rune(password)) < lanPasswordMinLength {
		return services.FailMsg(fmt.Sprintf("密码至少 %d 位", lanPasswordMinLength))
	}
	sessionSalt := lanRandomHex(16)
	if sessionSalt == "" {
		return services.FailMsg("随机数生成失败")
	}
	hash := lanMakePasswordHash(password)
	if hash == "" {
		return services.FailMsg("随机数生成失败")
	}
	cfg := a.lanConfig()
	cfg.SessionSalt = sessionSalt
	cfg.PasswordHash = hash
	if err := a.lanSetConfig(cfg); err != nil {
		return services.Fail(err)
	}
	logger.I("[ai-lan] 访问密码已更新，旧登录已失效")
	return services.OkMsg(nil, "密码已设置，旧登录已失效")
}

// AILanSetEnabled 开关手机访问服务。开启前必须已设密码。
func (a *AIService) AILanSetEnabled(on bool) *services.ApiResult {
	cfg := a.lanConfig()
	if on && cfg.PasswordHash == "" {
		return services.FailMsg("请先设置访问密码")
	}
	cfg.Enabled = on
	if err := a.lanSetConfig(cfg); err != nil {
		return services.Fail(err)
	}
	if on {
		if err := a.StartAILanServer(); err != nil {
			return services.Fail(err)
		}
	} else {
		a.StopAILanServer()
	}
	return services.Ok(nil)
}

// StartAILanServer 按配置启动局域网手机访问服务（配置未开启时直接返回）。
//
//wails:ignore
func (a *AIService) StartAILanServer() error {
	cfg := a.lanConfig()
	if !cfg.Enabled {
		return nil
	}
	if cfg.PasswordHash == "" {
		return errors.New("未设置访问密码，拒绝开启局域网服务")
	}
	a.lanMu.Lock()
	if a.lanSrv != nil {
		a.lanMu.Unlock()
		return nil
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("0.0.0.0", strconv.Itoa(cfg.Port)))
	if err != nil {
		a.lanMu.Unlock()
		return fmt.Errorf("监听端口 %d 失败: %w", cfg.Port, err)
	}
	s := &lanServer{svc: a, ln: ln, fails: map[string]*lanLoginFail{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handlePage)
	mux.HandleFunc("/favicon.ico", s.handleFavicon)
	mux.HandleFunc("/apple-touch-icon.png", s.handleAppleTouchIcon)
	mux.HandleFunc("/lan/theme.css", s.handleThemeCSS)
	vendorFS, _ := fs.Sub(lanPageFS, "lan/vendor")
	mux.Handle("/lan/vendor/", http.StripPrefix("/lan/vendor/", http.FileServer(http.FS(vendorFS))))
	mux.HandleFunc("/lan/me", s.handleMe)
	mux.HandleFunc("/lan/login", s.handleLogin)
	mux.HandleFunc("/lan/logout", s.handleLogout)
	mux.HandleFunc("/lan/conversations", s.handleConversations)
	mux.HandleFunc("/lan/spaces", s.handleSpaces)
	mux.HandleFunc("/lan/running", s.handleRunning)
	mux.HandleFunc("/lan/messages", s.handleMessages)
	mux.HandleFunc("/lan/stream", s.handleStream)
	mux.HandleFunc("/lan/stop", s.handleStop)
	mux.HandleFunc("/lan/approve", s.handleApprove)
	mux.HandleFunc("/lan/clarify", s.handleClarify)
	mux.HandleFunc("/lan/fork", s.handleFork)
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	a.lanSrv = s
	a.lanMu.Unlock()
	go func() {
		defer logger.RecoverPanic("ai lan server")
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.W("[ai-lan] 服务异常退出: %v", err)
		}
		a.lanMu.Lock()
		if a.lanSrv == s {
			a.lanSrv = nil
		}
		a.lanMu.Unlock()
	}()
	logger.I("[ai-lan] 手机访问服务已启动 http://%s:%d/", lanLocalIPv4(), cfg.Port)
	return nil
}

// StopAILanServer 关闭手机访问服务（应用退出时调用）。
//
//wails:ignore
func (a *AIService) StopAILanServer() {
	a.lanMu.Lock()
	s := a.lanSrv
	a.lanSrv = nil
	a.lanMu.Unlock()
	if s != nil && s.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.srv.Shutdown(ctx)
	}
}

// ---- HTTP 外壳 ----

func (s *lanServer) authed(w http.ResponseWriter, r *http.Request) bool {
	if !lanAuthed(r, s.svc.lanConfig()) {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (s *lanServer) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := lanPageFS.ReadFile("lan/index.html")
	if err != nil {
		http.Error(w, "page missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// 图标免鉴权：浏览器与手机「添加到主屏幕」在登录前就会请求。
func (s *lanServer) handleFavicon(w http.ResponseWriter, r *http.Request) {
	s.serveLanAsset(w, "lan/favicon.ico", "image/x-icon")
}

func (s *lanServer) handleAppleTouchIcon(w http.ResponseWriter, r *http.Request) {
	s.serveLanAsset(w, "lan/apple-touch-icon.png", "image/png")
}

func (s *lanServer) serveLanAsset(w http.ResponseWriter, name, mime string) {
	data, err := lanPageFS.ReadFile(name)
	if err != nil {
		http.Error(w, "asset missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

func (s *lanServer) handleThemeCSS(w http.ResponseWriter, r *http.Request) {
	data, err := lanPageFS.ReadFile("lan/theme.css")
	if err != nil {
		http.Error(w, "theme missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *lanServer) handleMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !lanAuthed(r, s.svc.lanConfig()) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	_, _ = io.WriteString(w, `{"ok":true}`)
}

func (s *lanServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	defer logger.RecoverPanic("ai lan login")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := s.svc.lanConfig()
	ip := r.RemoteAddr
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}
	s.mu.Lock()
	rec := s.fails[ip]
	if rec != nil && time.Now().After(rec.resetAt) {
		rec = nil
		delete(s.fails, ip)
	}
	if rec != nil && rec.count >= lanLoginMaxAttempts {
		s.mu.Unlock()
		http.Error(w, "尝试次数过多，请稍后再试", http.StatusTooManyRequests)
		return
	}
	s.mu.Unlock()

	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}
	if !lanPasswordOK(cfg, body.Password) {
		s.mu.Lock()
		if rec == nil {
			rec = &lanLoginFail{resetAt: time.Now().Add(lanLoginWindow)}
			s.fails[ip] = rec
		}
		rec.count++
		s.mu.Unlock()
		http.Error(w, "密码错误", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	delete(s.fails, ip)
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     lanCookieName,
		Value:    lanCookieValue(cfg.SessionSalt),
		Path:     "/",
		MaxAge:   lanCookieMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, `{"ok":true}`)
}

func (s *lanServer) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: lanCookieName, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	_, _ = io.WriteString(w, `{"ok":true}`)
}

func (s *lanServer) handleConversations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !s.authed(w, r) {
		return
	}
	s.jsonResult(w, s.svc.AIListConversations())
}

func (s *lanServer) handleSpaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !s.authed(w, r) {
		return
	}
	s.jsonResult(w, s.svc.AIListSpaces())
}

// AIRunningConversations 返回当前正在运行顶层轮次的会话 id（不限发起端）。
// 桌面端 convRunState 只由本机 runs 驱动，手机端发起的轮次不进桌面端 runs，
// 靠这个轮询把外部运行状态同步到侧栏运行点与当前会话提示条。
func (a *AIService) AIRunningConversations() []string {
	ids := make([]string, 0)
	if a == nil {
		return ids
	}
	a.runningConvs.Range(func(k, _ any) bool {
		if id, ok := k.(string); ok && id != "" {
			ids = append(ids, id)
		}
		return true
	})
	return ids
}

// handleRunning 返回当前正在运行的会话 id：桌面端用内存里的 runs 画运行状态点，
// 手机页刷新后内存清空，只能从后端运行位取（与 acquireConvRun 同一份权威来源）。
func (s *lanServer) handleRunning(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !s.authed(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s.svc.AIRunningConversations())
}

func (s *lanServer) handleMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !s.authed(w, r) {
		return
	}
	convID := strings.TrimSpace(r.URL.Query().Get("convId"))
	if convID == "" {
		http.Error(w, "缺少 convId", http.StatusBadRequest)
		return
	}
	res := s.svc.AIGetMessages(convID)
	s.jsonResult(w, res)
}

func (s *lanServer) jsonResult(w http.ResponseWriter, res *services.ApiResult) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if res == nil || res.Code != 0 {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"查询失败"}`)
		return
	}
	b, err := json.Marshal(res.Data)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(b)
}

// handleStream 与本地 /ai/stream 同构，鉴权改用登录 Cookie；权限与桌面完全一致。
func (s *lanServer) handleStream(w http.ResponseWriter, r *http.Request) {
	defer logger.RecoverPanic("ai lan stream")
	if r.Method != http.MethodPost || !s.authed(w, r) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	var req struct {
		ConvID     string `json:"convId"`
		Mode       string `json:"mode"`
		Message    string `json:"message"`
		Permission string `json:"permission"`
		ProfileID  string `json:"profileId"`
	}
	raw, rerr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if rerr != nil {
		http.Error(w, "请求体过大或读取失败", http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		http.Error(w, "消息不能为空", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx, cancelCause := context.WithCancelCause(r.Context())
	defer cancelCause(nil)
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
	fl := newSSEFlusher(w, flusher, strings.TrimSpace(req.ConvID))
	defer fl.close()
	s.svc.runAgent(ctx, AgentRunReq{
		ConvID:     req.ConvID,
		Mode:       firstTurnMode(req.ConvID, req.Mode),
		Message:    req.Message,
		Permission: req.Permission,
		ProfileID:  req.ProfileID,
	}, &sseSink{fl: fl, cancel: cancelCause, onConvID: registerStop})
}

func (s *lanServer) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.authed(w, r) {
		return
	}
	var req struct {
		ConvID string `json:"convId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}
	_, _ = io.WriteString(w, `{"ok":`+strconv.FormatBool(s.svc.requestStop(req.ConvID))+`}`)
}

func (s *lanServer) handleApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.authed(w, r) {
		return
	}
	var req struct {
		ConvID   string `json:"convId"`
		CallID   string `json:"callId"`
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}
	res := s.svc.AIApproveToolCall(req.ConvID, req.CallID, req.Decision, false, "")
	if res.Code != 0 {
		http.Error(w, res.Msg, http.StatusBadRequest)
		return
	}
	_, _ = io.WriteString(w, `{"ok":true}`)
}

func (s *lanServer) handleClarify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.authed(w, r) {
		return
	}
	var req struct {
		ConvID     string `json:"convId"`
		ClarifyKey string `json:"clarifyKey"`
		Answer     string `json:"answer"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}
	res := s.svc.AIAnswerClarify(req.ConvID, req.ClarifyKey, req.Answer, false)
	if res.Code != 0 {
		http.Error(w, res.Msg, http.StatusBadRequest)
		return
	}
	_, _ = io.WriteString(w, `{"ok":true}`)
}

// handleFork 复刻桌面端「分叉」：从某条回复复制上下文到新会话，原会话不动。
func (s *lanServer) handleFork(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !s.authed(w, r) {
		return
	}
	var req struct {
		ConvID    string `json:"convId"`
		MessageID string `json:"messageId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "请求解析失败", http.StatusBadRequest)
		return
	}
	s.jsonResult(w, s.svc.AIForkConversation(req.ConvID, req.MessageID))
}
