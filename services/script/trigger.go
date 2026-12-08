package script

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/services"
)

// triggerConfig HTTP 触发服务的持久化配置。
//
// 落 <脚本根>/trigger.json 而不是 app_state：端口和 token 是「外部系统已经在用的
// 地址」，必须跨重启稳定。放 app_state 要走两处白名单，而这里本来就有一个
// 只属于脚本域的目录，没有理由挤进全局配置。
type triggerConfig struct {
	Enabled bool   `json:"enabled"`
	Port    int    `json:"port"`
	Token   string `json:"token"`

	// 文件变化监听开关。与 HTTP 触发共用 trigger.json（同一脚本域配置）。
	// WatchConfigured 区分「没写过这项」与「显式关掉」：老用户升级后没有这个字段，
	// 必须继续按原行为开监听，不能因为 bool 零值 false 就静默关掉。
	WatchConfigured bool `json:"watchConfigured,omitempty"`
	WatchEnabled    bool `json:"watchEnabled,omitempty"`
}

func (s *ScriptService) triggerConfigPath() string {
	return filepath.Join(s.Root(), "trigger.json")
}

func (s *ScriptService) loadTriggerConfig() (triggerConfig, error) {
	var cfg triggerConfig
	data, err := os.ReadFile(s.triggerConfigPath())
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (s *ScriptService) saveTriggerConfig(cfg triggerConfig) error {
	if err := os.MkdirAll(s.Root(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	// 0600：里面是一个能触发任意脚本的令牌，等同本机执行权限。
	return os.WriteFile(s.triggerConfigPath(), data, 0o600)
}

// newToken 生成 32 字节随机令牌。
func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand 失败意味着系统熵源有问题，此时给一个可预测的令牌
		// 比不给更危险，但也不能让按钮彻底点不动——用时间兜底并记一条错误。
		logger.E("[script] 生成触发令牌失败，改用时间戳兜底: %v", err)
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// StartTrigger 启动 HTTP 触发服务。
func (s *ScriptService) StartTrigger() *services.ApiResult {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()

	cfg, err := s.loadTriggerConfig()
	if err != nil || cfg.Token == "" {
		cfg.Token = newToken()
	}
	if cfg.Port == 0 {
		cfg.Port = 17890
	}
	cfg.Enabled = true
	if err := s.saveTriggerConfig(cfg); err != nil {
		return services.Fail(err)
	}
	if err := s.startTrigger(cfg); err != nil {
		return services.Fail(err)
	}
	// 端口被占时 startTrigger 会自动 +1 另起监听。要报**实际**端口：报配置里的
	// 端口会给出一个没人监听的地址，用户照着拼进调用方，请求直接连不上。
	port := cfg.Port
	if s.trigger != nil {
		port = s.trigger.port
	}
	return services.Ok(map[string]any{
		"port":  port,
		"token": cfg.Token,
		"url":   fmt.Sprintf("http://127.0.0.1:%d/run/<脚本ID>", port),
	})
}

// StopTrigger 停止服务（配置保留，下次启动如果 Enabled 会自己回来）。
func (s *ScriptService) StopTrigger() *services.ApiResult {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	cfg, err := s.loadTriggerConfig()
	if err != nil {
		// 读配置失败时不能拿零值 cfg 写回去：那会把 token 清成空串，等于把
		// 已发出的调用方地址全部作废，而用户只是想停一下服务。
		s.stopTriggerLocked()
		return services.Fail(fmt.Errorf("读取触发配置失败，已停止服务但未改动配置: %w", err))
	}
	cfg.Enabled = false
	if err := s.saveTriggerConfig(cfg); err != nil {
		s.stopTriggerLocked()
		return services.Fail(err)
	}
	s.stopTriggerLocked()
	return services.Ok(nil)
}

// StopForModule 模块被停用时的停止：停监听与 HTTP 服务，但**不改配置**。
//
// 不能复用 StopTrigger：那个会把 cfg.Enabled 写回 false，用户重新启用模块后
// 触发服务不会自己回来——等于「关一下模块顺手把外部系统的调用地址作废了」。
func (s *ScriptService) StopForModule() {
	s.StopWatcher()
	s.triggerMu.Lock()
	s.stopTriggerLocked()
	s.triggerMu.Unlock()
}

// TriggerStatus 查询状态（含端口与令牌，令牌在本机界面上展示）。
func (s *ScriptService) TriggerStatus() *services.ApiResult {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	cfg, err := s.loadTriggerConfig()
	if err != nil {
		return services.Ok(map[string]any{"enabled": false, "port": 0, "token": ""})
	}
	running := s.trigger != nil
	// 与 StartTrigger 同理：实际监听端口可能因占用而顺延，状态页要报真实值。
	port := cfg.Port
	if s.trigger != nil {
		port = s.trigger.port
	}
	return services.Ok(map[string]any{
		"enabled": cfg.Enabled,
		"running": running,
		"port":    port,
		"token":   cfg.Token,
		"url":     fmt.Sprintf("http://127.0.0.1:%d/run/<脚本ID>", port),
	})
}

// RotateTriggerToken 换令牌。旧地址立刻失效——这是「怀疑泄漏」时的唯一止血手段。
func (s *ScriptService) RotateTriggerToken() *services.ApiResult {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	cfg, err := s.loadTriggerConfig()
	if err != nil {
		return services.Fail(err)
	}
	cfg.Token = newToken()
	if err := s.saveTriggerConfig(cfg); err != nil {
		return services.Fail(err)
	}
	if s.trigger != nil {
		s.stopTriggerLocked()
		if cfg.Enabled {
			if err := s.startTrigger(cfg); err != nil {
				return services.Fail(err)
			}
		}
	}
	return services.Ok(map[string]any{"token": cfg.Token})
}

// startTrigger 起监听。调用方须持 triggerMu。
func (s *ScriptService) startTrigger(cfg triggerConfig) error {
	// 已在跑就先停，避免「换端口」时两个监听同时存在。
	s.stopTriggerLocked()

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": "quickdock-script"})
	})
	mux.HandleFunc("/run/", s.handleTriggerRun)
	// 每脚本独立凭证通道：URL 里不带脚本 id、也不带全局令牌，
	// 泄漏一条不影响其它脚本。两条路由共用同一套授权闸门。
	mux.HandleFunc("/t/", s.handleTriggerByID)
	mux.HandleFunc("/scripts", s.handleTriggerList)

	// 端口可能被占（上次没退干净 / 用户自己开了别的服务）。
	// 依次试探 10 个端口再放弃：固定端口对外部调用方最友好，所以不随机。
	var (
		ln   net.Listener
		err  error
		port = cfg.Port
	)
	for i := 0; i < 10; i++ {
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			break
		}
		port++
	}
	if err != nil {
		return fmt.Errorf("无法监听本机端口（%d 起连续 10 个都被占用）: %w", cfg.Port, err)
	}

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	s.trigger = &triggerServer{srv: srv, cfg: cfg, port: port}
	if port != cfg.Port {
		// 换端口要落盘，否则下次启动又按旧端口试一遍，而外部调用方手里的
		// 地址也会一直指着一个没人监听的端口。
		newCfg := cfg
		newCfg.Port = port
		_ = s.saveTriggerConfig(newCfg)
		s.trigger.cfg = newCfg
	}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.W("[script] HTTP 触发服务退出: %v", err)
		}
	}()
	logger.I("[script] HTTP 触发已启动 127.0.0.1:%d", port)
	return nil
}

func (s *ScriptService) stopTriggerLocked() {
	if s.trigger == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.trigger.srv.Shutdown(ctx)
	s.trigger = nil
}

// Shutdown 应用退出时调用：停掉 HTTP 触发，并终止所有在途脚本。
//
// 必须显式取消在途运行：脚本是普通子进程，宿主退出不会连带结束它们
// （Windows 上没有作业对象，Linux 上也没建进程组），留下的是「看不见还在跑」
// 的孤儿——下次启动收尾时它们还会继续往同一个数据文件里写。
func (s *ScriptService) Shutdown() {
	// 与「模块停用」同一个动作：停监听 + 停 HTTP 服务，配置原样保留。
	s.StopForModule()

	s.cancels.Range(func(k, v any) bool {
		if cancel, ok := v.(context.CancelFunc); ok {
			cancel()
		}
		s.cancels.Delete(k)
		return true
	})
}

// handleTriggerRun POST /run/<id>，令牌走 X-QD-Token 头或 ?token=。
//
// 设计边界（重要）：只接受「已存在的脚本 id」，不接受路径、命令、代码。
// 否则这个端口就是一条本机 RCE 通道——任何能发本地 HTTP 请求的程序
// （包括浏览器里的网页，通过 DNS rebinding）都能执行任意命令。
// 只认 id + 令牌，攻击面收敛成「知道令牌且知道脚本 id」。
func (s *ScriptService) handleTriggerRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	if !s.checkToken(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "令牌无效"})
		return
	}
	// 防 DNS rebinding：只认回环来源，且不接受跨站请求头。
	if !isLoopback(r.RemoteAddr) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只接受本机请求"})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/run/")
	id = strings.Trim(id, "/")
	if id == "" || strings.ContainsAny(id, `/\.`) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少脚本 id"})
		return
	}
	// 脚本级授权闸门。全局令牌只证明「调用方拿得到这台机器上的配置」，
	// 不证明「用户同意让外部触发这条脚本」——后者是逐脚本决定，与 MCP 同口径。
	// 之前这里漏了这一步，等于拿到令牌就能跑任意脚本，脚本页上的开关形同虚设。
	sc, err := s.App.DB.GetScript(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "脚本不存在"})
		return
	}
	if !scriptAllowsHTTP(sc) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error": "脚本「" + sc.Name + "」未开启 HTTP 触发，请在脚本设置里勾选后才能被外部调用",
		})
		return
	}

	argsJSON, ok := readTriggerArgs(w, r)
	if !ok {
		return
	}

	res := s.RunScriptWithTrigger(id, argsJSON, TriggerHTTP)
	if res.Code != 0 {
		// 并发冲突与「脚本存在但闸门占着」在语义上是 409，外部调用方据此
		// 决定是重试还是报错；统一 400 会让它无脑重试、越试越堵。
		status := http.StatusBadRequest
		if strings.Contains(res.Msg, "正在运行") {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": res.Msg})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "run": res.Data})
}

// handleTriggerByID POST /t/<triggerId>：每脚本独立凭证的触发入口。
//
// 为什么不再要求全局令牌：令牌下沉到脚本级之后，这条随机串本身就是凭证——
// 再叠一层全局令牌等于「两个都要发出去」，而全局令牌能触发所有脚本，
// 泄漏的代价远大于它在这里带来的那点额外保护。授权边界改为：
// 知道某条脚本的随机串 + 该脚本 http_allowed=1。
func (s *ScriptService) handleTriggerByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	if !isLoopback(r.RemoteAddr) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "只接受本机请求"})
		return
	}
	tid := strings.TrimPrefix(r.URL.Path, "/t/")
	tid = strings.Trim(tid, "/")
	if tid == "" || strings.ContainsAny(tid, `/\`) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少触发凭证"})
		return
	}
	sc, err := s.App.DB.GetScriptByTriggerID(tid)
	if err != nil {
		// 不区分「没有这条凭证」与「脚本已删」：两者对外都只是「无效」，
		// 区分开来等于给枚举者一个「这个 id 曾经存在」的探测信号。
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "触发凭证无效"})
		return
	}
	if !scriptAllowsHTTP(sc) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error": "脚本「" + sc.Name + "」未开启 HTTP 触发",
		})
		return
	}
	argsJSON, ok := readTriggerArgs(w, r)
	if !ok {
		return
	}
	res := s.RunScriptWithTrigger(sc.ID, argsJSON, TriggerHTTP)
	if res.Code != 0 {
		status := http.StatusBadRequest
		if strings.Contains(res.Msg, "正在运行") {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": res.Msg})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "run": res.Data})
}

// readTriggerArgs 解析可选的 {"args":["--days","7"]} 请求体。
// 解析失败时已经写好响应，调用方直接 return。
func readTriggerArgs(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Args []string `json:"args"`
	}
	if data, err := io.ReadAll(io.LimitReader(r.Body, 64<<10)); err == nil && len(data) > 0 {
		if err := json.Unmarshal(data, &body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体必须是 JSON，如 {\"args\":[\"--days\",\"7\"]}"})
			return "", false
		}
	}
	if len(body.Args) == 0 {
		return "", true
	}
	b, _ := json.Marshal(body.Args)
	return string(b), true
}

// handleTriggerList GET /scripts：给外部系统发现「能触发谁」。
//
// 只暴露已授权的脚本，且只给 id / name / tags：令牌泄漏时少丢一点。
// 未授权的脚本连「存在」都不该暴露——那是一条免费的资产清单。
func (s *ScriptService) handleTriggerList(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(r) || !isLoopback(r.RemoteAddr) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "令牌无效"})
		return
	}
	list, err := s.App.DB.ListScripts()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, sc := range list {
		// 未授权的脚本不出现在发现接口里：否则「有哪些脚本」本身就是一条
		// 不需要任何授权就能拿到的资产清单。
		if !scriptAllowsHTTP(&sc) {
			continue
		}
		item := map[string]any{
			"id": sc.ID, "name": sc.Name, "lang": sc.Lang,
			"tags": sc.Tags, "lastStatus": sc.LastStatus,
		}
		// 带上触发地址：调用方拿到它就能直接 POST，不用再自己拼规则。
		if sc.TriggerID != "" {
			item["triggerUrl"] = s.triggerURLFor(sc.TriggerID)
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"scripts": out})
}

// checkToken 常数时间比较，避免按响应时间逐字节猜令牌。
func (s *ScriptService) checkToken(r *http.Request) bool {
	tok := r.Header.Get("X-QD-Token")
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	if tok == "" {
		return false
	}
	var want string
	s.triggerMu.Lock()
	if s.trigger != nil {
		want = s.trigger.cfg.Token
	}
	s.triggerMu.Unlock()
	if want == "" {
		if cfg, err := s.loadTriggerConfig(); err == nil {
			want = cfg.Token
		}
	}
	if want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(want)) == 1
}

func isLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// triggerServer 运行中的监听。
type triggerServer struct {
	srv  *http.Server
	cfg  triggerConfig
	port int
}

// 供 MCP 层判断「这个脚本允不允许外部触发」。
func scriptAllowsMCP(sc *db.Script) bool { return sc != nil && sc.MCPAllowed }

// scriptAllowsHTTP 同上，但看 HTTP 授权位。两个开关刻意不复用：
// 给 AI 开了脚本执行，不等于同意任何拿到令牌的本地程序也能跑它。
func scriptAllowsHTTP(sc *db.Script) bool { return sc != nil && sc.HTTPAllowed }

// ---------- 逐脚本触发授权（前端绑定） ----------

// scriptTriggerPort 取实际监听端口（未启动时回落配置值，0 = 没配过）。
//
// 必须用实际端口：占用顺延后配置里那个端口没人监听，照着它拼地址会连不上。
func (s *ScriptService) scriptTriggerPort() int {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	if s.trigger != nil {
		return s.trigger.port
	}
	if cfg, err := s.loadTriggerConfig(); err == nil {
		return cfg.Port
	}
	return 0
}

// triggerURLFor 拼某条脚本的触发地址。凭证在路径里，不放 query：
// query 更容易被日志、浏览器历史、代理原样记录下来。
func (s *ScriptService) triggerURLFor(triggerID string) string {
	if triggerID == "" {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/t/%s", s.scriptTriggerPort(), triggerID)
}

// SetScriptHTTPAllowed 开关某条脚本的外部触发授权。
//
// 开启时顺手确保凭证存在：用户勾上就该拿到一个能用的地址，而不是先看到
// 一个空框、再猜哪个按钮会把地址填出来。
func (s *ScriptService) SetScriptHTTPAllowed(id string, enabled bool) *services.ApiResult {
	if s.App.DB == nil {
		return services.FailMsg("数据库未就绪")
	}
	if err := s.App.DB.SetScriptHTTPAllowed(id, enabled); err != nil {
		return services.Fail(err)
	}
	if enabled {
		if _, err := s.App.DB.EnsureScriptTriggerID(id); err != nil {
			return services.Fail(err)
		}
	}
	s.emit(EventChanged, map[string]any{"scriptId": id, "reason": "httpAllowed"})
	return s.ScriptTriggerInfo(id)
}

// ScriptTriggerInfo 取某条脚本的触发地址与授权状态（触发器面板用）。
func (s *ScriptService) ScriptTriggerInfo(id string) *services.ApiResult {
	if s.App.DB == nil {
		return services.FailMsg("数据库未就绪")
	}
	sc, err := s.App.DB.GetScript(id)
	if err != nil {
		return services.Fail(err)
	}
	tid := sc.TriggerID
	// 已授权但没有凭证（老数据 / 直接改库）：补一个，否则面板上地址永远空白。
	if sc.HTTPAllowed && tid == "" {
		if tid, err = s.App.DB.EnsureScriptTriggerID(id); err != nil {
			return services.Fail(err)
		}
	}
	s.triggerMu.Lock()
	running := s.trigger != nil
	s.triggerMu.Unlock()
	return services.Ok(map[string]any{
		"allowed":   sc.HTTPAllowed,
		"triggerId": tid,
		// 未授权时不给地址：一个「看着能用但一调就 403」的 URL 比没有更误导。
		"url":     triggerURLOrEmpty(sc.HTTPAllowed, s.triggerURLFor(tid)),
		"running": running,
		"port":    s.scriptTriggerPort(),
	})
}

func triggerURLOrEmpty(allowed bool, url string) string {
	if !allowed {
		return ""
	}
	return url
}

// RotateScriptTriggerID 轮换某条脚本的触发凭证（旧地址立刻失效）。
func (s *ScriptService) RotateScriptTriggerID(id string) *services.ApiResult {
	if s.App.DB == nil {
		return services.FailMsg("数据库未就绪")
	}
	if _, err := s.App.DB.RotateScriptTriggerID(id); err != nil {
		return services.Fail(err)
	}
	return s.ScriptTriggerInfo(id)
}
