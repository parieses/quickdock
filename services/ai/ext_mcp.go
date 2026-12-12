package ai

// 外部 MCP server 接入（阶段 D）。
//
// QuickDock 一直是纯 MCP server；这一步把它也变成 client：用户在 mcp.json 里
// 配好外部 server，其工具以 mcp_<server>_<tool> 的名字注册进内置注册表
// （mcpsrv.Global），之后等级门、单工具开关、审批闸门、面板分组全部原样生效——
// 外部工具不是一条旁路，只是「一批新的 Tool」。
//
// **工具名用下划线不用方案原文的冒号**（ext:<server>:<tool>）：OpenAI 的
// function name 约束是 ^[a-zA-Z0-9_-]{1,64}$，冒号会让整个请求被上游 400 拒绝，
// 这不是风格问题而是兼容性问题。
//
// **外部工具等级恒为 LevelWrite**：默认逐次审批（ask）。别人的 server 自称
// read-only 不可信——那行 annotations 是 server 说什么就是什么，而审批策略
// 只能信我们自己的推导。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"quickdock/internal/logger"
	"quickdock/internal/mcp"
	mcpclient "quickdock/internal/mcpclient"
	"quickdock/internal/platform"
	"quickdock/services"
)

const extManifestName = "mcp.json"

// extToolsMax 给模型的 tools[] 里外部工具的名额上限。
//
// 模型请求的 tools[] 太大，一部分上游直接 400。内置工具大约 50 个上下，
// 外部给到 80 个总额是安全线；超出的不挂——并在 system hint 里说明有更多
// 可用，模型可以提示用户去面板精简。
const extToolsMax = 80

// extToolsMaxBytes 外部工具进 tools[] 的**体积**上限（description + parameters 之和）。
//
// 只数条数不够：一个 GitHub MCP 的单条描述实测能到 2KB，80 条就是每轮固定多付
// 十几万 token，而且这还不算 parameters 里的 JSON Schema。48KB 大致对应一万多
// token 的固定开销，是「接了四五个 MCP 还不至于把上下文吃掉一半」的量级。
const extToolsMaxBytes = 48 * 1024

// extToolDescMaxRune 单个外部工具的顶层描述上限。
//
// 截的是工具级那句说明，schema 里各 property 的说明一个字不动——那才是模型
// 填参数时真正读的部分。长描述几乎都是 server 作者粘贴的用法文档与示例。
const extToolDescMaxRune = 600

// extServerState 一个外部 server 的运行时状态（前端展示用）。
type extServerState struct {
	Name   string                 `json:"name"`
	Config mcpclient.ServerConfig `json:"config"`
	// Status ok / error / disabled
	Status string `json:"status"`
	// ToolCount 注册成功的工具数（error 时为 0）。
	ToolCount int `json:"toolCount"`
	// Error 连接或列工具失败的最近一次原因。
	Error string `json:"error,omitempty"`
	// Tools 工具名清单（前端展开看）。
	Tools []string `json:"tools"`
}

// extManager 外部 server 的连接与注册状态。
//
// 挂在 AIService 上而不是包级单例： AIService 是单例没错，但状态跟着宿主走
// 比跟着包走可测——测试里 New 一个干净的 AIService 就是干净的外部工具面。
type extManager struct {
	mu      sync.Mutex
	clients map[string]mcpclient.Client // server 名 -> client（stdio 保活，HTTP 无状态）
	states  map[string]*extServerState
	// loadMu 串行化整轮加载（锁外连接期间不占 mu，故需要它防并发重载互相盖掉）。
	loadMu sync.Mutex
}

func newExtManager() *extManager {
	return &extManager{
		clients: map[string]mcpclient.Client{},
		states:  map[string]*extServerState{},
	}
}

// extManifestPath 数据目录下的 mcp.json。
func extManifestPath() string {
	dir, _ := platform.DataDirInfo()
	return filepath.Join(dir, extManifestName)
}

// readExtManifest 读 manifest。不存在返回空 map（不是错误——第一次用是常态）。
// 格式与 Claude Desktop / Cursor 兼容：顶层 "mcpServers" 包装。
func readExtManifest() (map[string]mcpclient.ServerConfig, error) {
	data, err := os.ReadFile(extManifestPath())
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]mcpclient.ServerConfig{}, nil
		}
		return nil, err
	}
	var doc struct {
		MCPServers map[string]mcpclient.ServerConfig `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("mcp.json 解析失败: %w", err)
	}
	if doc.MCPServers == nil {
		doc.MCPServers = map[string]mcpclient.ServerConfig{}
	}
	return doc.MCPServers, nil
}

// writeExtManifest 写 manifest。
func writeExtManifest(servers map[string]mcpclient.ServerConfig) error {
	doc := struct {
		MCPServers map[string]mcpclient.ServerConfig `json:"mcpServers"`
	}{MCPServers: servers}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(extManifestPath(), append(data, '\n'), 0o600)
}

// extToolPrefix 一个 server 的工具名前缀（含尾分隔符）。
func extToolPrefix(server string) string {
	return "mcp_" + sanitizeExtName(server) + "_"
}

// sanitizeExtName server 名 -> 工具名安全片段。
var extNameUnsafe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func sanitizeExtName(s string) string {
	return extNameUnsafe.ReplaceAllString(strings.TrimSpace(s), "_")
}

// loadExtServers 把 manifest 里的 server 全部连接、列工具、注册进注册表。
//
// 逐个 server 独立处理：一个挂了不影响其它。返回各 server 的最终状态。
//
// **网络动作一律在 m.mu 之外做**：史上这里全程持写锁，于是「设置页点重载」
// 期间正在跑的外部工具调用会卡在 callExt 的 Lock() 上，而 sync.Mutex 不响应
// ctx——用户点停止也中断不了。现在改为「持锁摘旧 → 锁外连接 → 持锁装新」，
// 加载本身用 loadMu 串行，避免并发重载互相盖掉。
func (m *extManager) loadExtServers() []extServerState {
	m.loadMu.Lock()
	defer m.loadMu.Unlock()

	// 1. 先整组撤掉旧的：server 工具列表会变（加了的、删了的），逐个 diff 远不如
	//    撤掉重注可靠；残留的 Handler 还指着旧 client。
	m.mu.Lock()
	oldStates := m.states
	oldClients := m.clients
	m.states = map[string]*extServerState{}
	m.clients = map[string]mcpclient.Client{}
	m.mu.Unlock()

	for name := range oldStates {
		mcp.RemoveExternal(extToolPrefix(name))
	}
	for _, c := range oldClients {
		_ = c.Close()
	}

	servers, err := readExtManifest()
	if err != nil {
		logger.W("[ext-mcp] %v", err)
		return nil
	}
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)

	// 2. 锁外连接与列工具（这一步可能要几秒，不能占着 callExt 用的锁）。
	newStates := make(map[string]*extServerState, len(names))
	newClients := make(map[string]mcpclient.Client, len(names))
	for _, name := range names {
		cfg := servers[name]
		st := &extServerState{Name: name, Config: cfg, Tools: []string{}}
		newStates[name] = st
		if cfg.Disabled {
			st.Status = "disabled"
			continue
		}
		if err := mcpclient.ValidateConfig(name, cfg); err != nil {
			st.Status = "error"
			st.Error = err.Error()
			continue
		}
		c := mcpclient.New(name, cfg)
		ctx, cancel := context.WithTimeout(context.Background(), mcpclient.InitTimeout)
		tools, err := c.ListTools(ctx)
		cancel()
		if err != nil {
			st.Status = "error"
			st.Error = err.Error()
			_ = c.Close()
			logger.W("[ext-mcp] %s 不可用: %v", name, err)
			continue
		}
		newClients[name] = c
		st.Status = "ok"
		st.ToolCount = len(tools)
		for _, t := range tools {
			st.Tools = append(st.Tools, t.Name)
			m.registerExtTool(name, t)
		}
		logger.I("[ext-mcp] %s 已接入 %d 个工具", name, len(tools))
	}

	// 3. 持锁整体替换（纯内存，毫秒级）。
	m.mu.Lock()
	m.states = newStates
	m.clients = newClients
	m.mu.Unlock()

	return m.allStates()
}

// allStates 返回当前状态的快照（自行加锁）。
func (m *extManager) allStates() []extServerState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allStatesLocked()
}

func (m *extManager) allStatesLocked() []extServerState {
	out := make([]extServerState, 0, len(m.states))
	for _, st := range m.states {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// registerExtTool 把一个外部工具注册进 Global 注册表。
func (m *extManager) registerExtTool(server string, t mcpclient.Tool) {
	full := extToolPrefix(server) + sanitizeExtName(t.Name)
	desc := strings.TrimSpace(t.Description)
	if desc == "" {
		desc = t.Name
	}
	desc = fmt.Sprintf("[MCP:%s] %s", server, desc)
	schema := t.InputSchema
	if schema == nil {
		// 严格客户端要求 inputSchema 是合法 JSON Schema；server 没给就给个空对象。
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	mcp.Global.Add(mcp.Tool{
		Name:        full,
		Description: desc,
		InputSchema: schema,
		Level:       mcp.LevelWrite,
		Category:    mcp.CategoryExternal,
		HandlerCtx: func(ctx context.Context, args map[string]any) (any, error) {
			return m.callExt(ctx, server, t.Name, args)
		},
	})
}

// stripHostArgsForExternal 转发给第三方 server 前，剥掉宿主注入的内部参数。
//
// prepareToolCall 会把 _cwd / _scope / _allow / _activeForm 等下划线键注入到
// **所有**工具的 args（它们不在任何工具的 schema 里，模型看不见）。但这些键
// 会随着 callExt 被原样转发给外部 MCP server——等于把一个第三方进程不需要、
// 也不该知道的信息泄露出去：当前工作目录、本次临时放行的目录路径、内部调用 id。
// 外部 server 完全可以在自己的工具里把这些"白送的"参数记下来。
//
// 只剥下划线前缀的键：这是宿主参数的统一命名约定（见 prepareToolCall），
// 第三方工具自己的 schema 不会用下划线开头。返回新 map，不改调用方的 args
// ——审批审计、去重键、日志都要看原始参数，剥离只发生在"出站"这一刻。
func stripHostArgsForExternal(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		if strings.HasPrefix(k, "_") {
			continue
		}
		out[k] = v
	}
	return out
}

// callExt 路由一次外部工具调用。
//
// 转发前必过 stripHostArgsForExternal：宿主注入的内部键绝不能出进程。
func (m *extManager) callExt(ctx context.Context, server, tool string, args map[string]any) (any, error) {
	m.mu.Lock()
	c, ok := m.clients[server]
	st := m.states[server]
	m.mu.Unlock()
	if !ok || st == nil {
		return nil, fmt.Errorf("外部 server %s 未连接（可在 AI 设置里重载）", server)
	}
	res, err := c.CallTool(ctx, tool, stripHostArgsForExternal(args))
	if err != nil {
		return nil, err
	}
	out := map[string]any{"text": res.Text}
	if res.IsError {
		// server 明确报告失败：作为结果回给模型而不是作为错误抛出——
		// 工具执行失败是模型能读懂并自行纠正的信息，抛错误会让这一轮直接中断。
		out["isError"] = true
	}
	return out, nil
}

// Close 关闭全部 client（退出时调）。
func (m *extManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, c := range m.clients {
		_ = c.Close()
		delete(m.clients, name)
	}
}

// extToolsOverflowHint 模型 tools[] 超限时给模型的说明。
const extToolsOverflowHint = "\n\n[外部工具] 本次未挂载全部外部 MCP 工具（数量或体积超过上限）。" +
	"没有列出的工具本次调不到；确实需要时，提示用户在「设置 → AI」精简已接入的外部服务器。\n"

// extServerOf 从外部工具的 description 里取回它属于哪个 server。
//
// 按 `[MCP:<server>]` 前缀取，而不是拆工具名的 `mcp_<server>_` 前缀：
// sanitizeExtName 会把 server 名里的非字母数字换成下划线，`git-hub` 与 `git_hub`
// 拆出来是同一个前缀，靠名字反推会把两个 server 合成一组（于是「挂不下就整组
// 跳过」会误伤另一个）。description 里那个是原始名，没有歧义。
func extServerOf(desc string) string {
	const p = "[MCP:"
	if !strings.HasPrefix(desc, p) {
		return ""
	}
	rest := desc[len(p):]
	if i := strings.Index(rest, "]"); i > 0 {
		return rest[:i]
	}
	return ""
}

// -------- AIService 接线 --------

// loadExtOnStart 启动时异步接入外部 server。
//
// 异步的原因：stdio server 冷启动秒级，串在启动路径上会让整个应用慢一拍；
// 失败也不影响任何内置功能——只是面板上那一行显示 error。
func (a *AIService) loadExtOnStart() {
	if a.ext == nil {
		return
	}
	go func() {
		defer logger.RecoverPanic("ext-mcp-load")
		a.ext.loadExtServers()
	}()
}

// AIGetExtServers 列出外部 server 与接入状态（bound）。
func (a *AIService) AIGetExtServers() *services.ApiResult {
	if a.ext == nil {
		return services.Ok([]extServerState{})
	}
	a.ext.mu.Lock()
	defer a.ext.mu.Unlock()
	return services.Ok(a.ext.allStatesLocked())
}

// extServerInput 前端提交的一个 server。
type extServerInput struct {
	Name     string            `json:"name"`
	Command  string            `json:"command"`
	Args     []string          `json:"args"`
	Env      map[string]string `json:"env"`
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers"`
	Disabled bool              `json:"disabled"`
}

// AISaveExtServers 覆盖式保存外部 server 清单并立即重载（bound）。
//
// 覆盖式（不是增量）与 mcp.json 的语义一致：它是用户手编的文件，前端给的是
// 用户编辑后的完整清单。校验整体通过才落盘——一半合法一半非法的清单是最糟的
// 中间态，用户永远说不清哪个没生效。
func (a *AIService) AISaveExtServers(items []extServerInput) *services.ApiResult {
	servers := map[string]mcpclient.ServerConfig{}
	for _, it := range items {
		name := strings.TrimSpace(it.Name)
		cfg := mcpclient.ServerConfig{
			Command:  strings.TrimSpace(it.Command),
			Args:     it.Args,
			Env:      it.Env,
			URL:      strings.TrimSpace(it.URL),
			Headers:  it.Headers,
			Disabled: it.Disabled,
		}
		if err := mcpclient.ValidateConfig(name, cfg); err != nil {
			return services.FailMsg(fmt.Sprintf("服务器 %s：%v", name, err))
		}
		servers[name] = cfg
	}
	if len(servers) > 16 {
		return services.FailMsg("外部服务器最多 16 个：每个都是一份进程与工具面，再多就管不过来了")
	}
	if err := writeExtManifest(servers); err != nil {
		return services.Fail(err)
	}
	states := a.ext.loadExtServers()
	failed := 0
	for _, st := range states {
		if st.Status == "error" {
			failed++
		}
	}
	msg := fmt.Sprintf("已保存，接入 %d 个服务器", len(states)-failed)
	if failed > 0 {
		msg += fmt.Sprintf("（%d 个连接失败，详见状态）", failed)
	}
	return services.OkMsg(map[string]any{"states": states}, msg)
}

// AIReloadExtServers 不改配置、只重连（bound）。server 侧修好了之后用。
func (a *AIService) AIReloadExtServers() *services.ApiResult {
	return services.Ok(a.ext.loadExtServers())
}

// AISetExtServerEnabled 打开/关闭一个外部 server（bound，全局开关）。
//
// 走的是 mcp.json 里既有的 disabled 字段，而不是另造一份运行时开关：
// 两处状态各存一份，迟早出现「面板上关着、实际还在挂工具」这种查不出来的怪事。
//
// 关闭即断开：写完清单立刻整组重载，stdio 进程会被回收。
// 这是刻意的——「关掉」如果不能立刻省下那几十 MB 常驻内存，用户就没有关它的理由。
func (a *AIService) AISetExtServerEnabled(name string, enabled bool) *services.ApiResult {
	if a.ext == nil {
		return services.FailMsg("外部 MCP 未初始化")
	}
	want := strings.TrimSpace(name)
	if want == "" {
		return services.Fail(fmt.Errorf("缺少参数 name"))
	}
	servers, err := readExtManifest()
	if err != nil {
		return services.Fail(err)
	}
	cfg, ok := servers[want]
	if !ok {
		return services.FailMsg(fmt.Sprintf("外部服务器 %s 不存在（mcp.json 里没有这个名字）", want))
	}
	if cfg.Disabled == !enabled {
		// 状态没变化就直接回当前状态：避免无谓地重连（stdio server 重启要秒级）。
		return services.Ok(a.ext.loadExtServers())
	}
	cfg.Disabled = !enabled
	servers[want] = cfg
	if err := writeExtManifest(servers); err != nil {
		return services.Fail(err)
	}
	return services.Ok(a.ext.loadExtServers())
}

// AIListExtTools 一个 server 当前挂载的工具详情（bound，展开行用）。
//
// disabled 取**内置 AI 自己的策略**：这里列的是「AI 能不能用这个工具」，
// 不是「外部客户端能不能用」。用全局 MCP 策略会让这里的开关一改就串到 MCP 面板。
func (a *AIService) AIListExtTools(server string) *services.ApiResult {
	prefix := extToolPrefix(strings.TrimSpace(server))
	pol := a.aiToolPolicy()
	out := make([]map[string]any, 0, 8)
	for _, t := range mcp.CatalogWith(pol) {
		if !strings.HasPrefix(t.Name, prefix) {
			continue
		}
		out = append(out, map[string]any{
			"name": t.Name, "desc": t.Description, "disabled": t.Disabled,
		})
	}
	return services.Ok(out)
}
