package ai

// 编排作用域：一次顶层执行的「谁能被派活、还能不能派、花了多少」。
//
// 它随 ctx 走而不是挂在 AIService 上：AIService 是单例，同时可能有三条对话在跑，
// 把 run 状态挂在服务上就会互相覆盖（出现「A 对话的子 agent 记到 B 的 run 里」）。
// ctx 是天然的请求边界——这正是 Go 里放请求级状态的地方。
//
// 懒创建 run 是有意的：普通聊天（绝大多数）根本不会派活，若每条消息都建一条 run，
// 表里会立刻堆满只有根节点的空树，而前端的 run 树面板会对着每条回复都显示一棵
// 「什么也没发生」的树。第一次真正派活时才建 run + 根节点。

import (
	"context"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	"quickdock/internal/db"
	"quickdock/internal/logger"
)

const (
	// agentMaxDepth 编排树的最大深度。2 表示「主 agent 派子 agent」，
	// 子 agent 不能再往下派（派活深度 = depth+1 必须 < 2）。
	//
	// 为什么先卡死在两层：深度每加一层，一次提问的 token 花费按子节点数指数增长，
	// 而「子 agent 再派孙 agent」在实测里几乎总是在绕圈——真正需要三层的活儿，
	// 用 DAG（阶段 3）显式编排比让模型临场递归可控得多。
	agentMaxDepth = 2

	// agentMaxNodes 单次 run 的节点上限（含根节点），11 = 10 个子任务。
	// 超限后拒绝派活并给出明确文本：静默失败会让模型反复重试，把预算烧在重试上。
	//
	// 11 是产品侧的容量需求：DAG 编排（dag.go）也吃这个上限，宽扇出（一次拆到
	// 「按目录 / 按模块 / 按问题类型」十几块）在跨平台改造这类任务里是常态。
	// 曾经收到 5，实测下来限制太死，改回 11。
	//
	// 「一轮派 8 个 explore 查同一件事」不是靠砍节点数解决的：并发密度由
	// agentMaxParallel（5）挡、重复由提示词里「任务范围必须互不重叠」约束，
	// 节点上限只管「总共能拆多少块」，不该被迫兼管并发密度。
	// （范围重叠目前只有提示词约束，没有代码校验——模型不照做时仍会重复读。）
	//
	// 上限与硬顶是成对的：主对话硬顶 72 万 + 10×35 万 = 422 万，必须落在
	// agentRunBudgetMax（500 万）之内，每个子任务才拿得到足额 35 万配额。
	// 只抬节点数不抬硬顶，公式会撞天花板，子任务配额被悄悄压低，
	// 表现为「派到第 N 个就被拒」。
	agentMaxNodes = 11

	// agentMaxParallel 同一轮里最多几个子 agent 并发。
	//
	// 5 是实测定下来的：7 路并发时上游被打满，日志里单轮 10–28 秒、各路的完成
	// 间隔只剩十几毫秒——并发没换来整体速度，只把每一路都拖慢了（2026-11-19
	// 那个 6 路 run：123 万 token、跑十几分钟）。5 能覆盖多数分治场景，又给
	// 上游留出余量。排队语义不存在：超出的会立刻拿到信号量，只是等前面空出来。
	//
	// 曾经收到 3（想用它压住「一轮派 8 个 explore 读同一棵树」），但那次的病根
	// 是任务边界重叠、不是并发太高：收窄并发只会让宽扇出排队，重复读照样发生。
	// 并发密度归这里，重复归提示词里「任务范围必须互不重叠」，两者别互相代管。
	//
	// 这个数会被 injectScaleHint 注入提示词与 spawn_agent 的工具描述，
	// 改这里文案会跟着变，不用另找地方同步。
	agentMaxParallel = 5

	// agentTaskInputMaxRune 派活时 task 描述的字数上限。
	// 子 agent 看不到父对话，task 必须自带全部背景：目标、文件清单、git diff 摘要、
	// 验收标准。原来 4000 字在中文语境下塞不下，逼模型省略背景，子任务跑偏。
	// 放宽不烧钱（只在派活那一次付），比让模型猜哪些能省划算。
	agentTaskInputMaxRune = 8000

	// agentResultMaxRune 子 agent 结果回传给父 agent 时的截断长度。
	// 与输入上限是两件事：这里防的是一个长输出淹没父 agent 的汇总上下文。
	// 提示词另有「结论 800 字以内」的软要求（见 agent_spawn.go），这里 4000 是硬兜底。
	agentResultMaxRune = 4000

	// agentRunBudgetMax run 级预算的硬顶。
	//
	// 预算按「主对话硬顶 + 每个子 agent 的配额」相加得出（见 agentRunTokenBudget）：
	// 72 万 + 10×35 万 = 422 万。取 500 万留一点余量。
	//
	// 这两个数现在都是**窗口无关的常数**（主对话那项走 aiTurnBudgetBase，已被
	// 12 万基准夹住），所以正常配置下永远碰不到这个硬顶；换 1M / 2M 窗口也不会
	// 让公式一起膨胀。它只防「节点数或单节点配额被调到离谱值」后算出天文数字。
	//
	// 注意这个硬顶**不是**花费控制手段：真正管住单次提问的是
	// ① 每个子 agent 的 agentNodeTokenCap（35 万，超了就收尾）
	// ② 主对话的 chatBudget（85% 收尾线 + ×3 硬顶，见 agent_run.go）
	// ③ agentMaxNodes 节点数与 agentMaxParallel 并发数
	agentRunBudgetMax = 5_000_000
)

// agentScope 一次顶层执行的编排状态。
//
// 零值不可用，用 newAgentScope 构造。并发安全：同一轮里多个 spawn_agent
// 会同时进入 reserveNode / ensureRun。
type agentScope struct {
	svc    *AIService
	convID string
	goal   string
	cwd    string
	// scope 这次编排的「读取范围」根：顶层就是 cwd，子 agent 沿用父级的根。
	//
	// 必须与 cwd 分开：子 agent 可以被派到项目里的某个子目录（cwd=src/api），
	// 但「这次对话属于哪个项目」没变。拿 cwd 当范围，它连 go.mod 都读不到。
	scope string
	// profileID 这次编排用的模型档案：子 agent 必须跟父级同一个，
	// 不能各自回落到全局激活项——否则父任务用 A 家网关、派出去的子任务
	// 却用 B 家，能力和价格都对不上，日志里还看不出为什么。
	profileID string
	depth     int // 当前 agent 在树里的深度，顶层为 0
	budget    int // run 级 token 上限，0 = 不限

	mu    sync.Mutex
	runID string
	// nodeID 当前这个 agent 在 run 树里对应的节点。
	// 顶层（lead）在第一次派活时随 run 一起建出来，此前为空；
	// 子 agent 在构造时就带上了自己的节点 id。
	nodeID string
	nodes  int
	used   int
	gates  map[string]chan struct{}
}

func newAgentScope(svc *AIService, convID, goal, cwd string, cfg AIProfile) *agentScope {
	cwd = strings.TrimSpace(cwd)
	return &agentScope{
		svc:       svc,
		convID:    convID,
		goal:      clipRunes(strings.TrimSpace(goal), 300),
		cwd:       cwd,
		scope:     cwd,
		profileID: cfg.ID,
		budget:    agentRunTokenBudget(cfg),
	}
}

// newChildAgentScope 子 agent 的作用域：run 与节点都已存在，由父级传进来。
//
// 子 agent 的预算沿用同一个 run 的（sc.budget 只是本地镜像，
// 真正的超限判断看 overBudget —— 它按已用量比，不按剩余量分配）。
//
// scope 是父级的读取范围，空则退回子 agent 自己的 cwd（顶层执行的老行为）。
func newChildAgentScope(svc *AIService, convID, runID, nodeID, cwd, scope string, depth int, cfg AIProfile) *agentScope {
	sc := newAgentScope(svc, convID, "", cwd, cfg)
	if s := strings.TrimSpace(scope); s != "" {
		sc.scope = s
	}
	sc.runID = runID
	sc.nodeID = nodeID
	sc.depth = depth
	return sc
}

// agentRunTokenBudget 一次 run 的 token 上限 = 主对话额度 + 所有子 agent 配额。
//
// 主对话那份额度取「轮次预算硬顶」（chatBudgetHard = aiChatTurnBudget ×
// aiChatBudgetHardFactor，大窗口下 72 万），而不是「历史预算 × 6」。
//
// 为什么改：原来按历史预算 × 6 算，1M 窗口下就是 475 万、2M 窗口近 1000 万，
// 而主对话实际最多只花到 chatBudgetHard（72 万）——那一项纯属虚数，却把 run
// 总账撑到几百万，硬顶（agentRunBudgetMax）跟着被迫抬到 900 万，等于自欺。
// 换成硬顶之后总账与窗口无关，恒为常数，调窗口不会再偷偷放宽一次编排的花费。
//
// 为什么要单独给子 agent 配额：子 agent 是各自 fresh 的独立上下文，**不共享**
// 主对话那份；塞进同一个额度里，结果就是「4 个 review 各 27 万，第 4 个刚跑完
// 就把 72 万吃光」（2026-11-19 实测）。所以按节点数逐个预留。
func agentRunTokenBudget(cfg AIProfile) int {
	// 主对话额度。aiChatTurnBudget 为 0（配置不完整）时整条预算不限，与老行为一致。
	mainBudget := aiChatTurnBudget(cfg) * aiChatBudgetHardFactor
	if mainBudget <= 0 {
		return 0
	}
	budget := mainBudget + (agentMaxNodes-1)*agentNodeTokenCap
	if budget > agentRunBudgetMax {
		budget = agentRunBudgetMax
	}
	return budget
}

type agentScopeKey struct{}

func withAgentScope(ctx context.Context, sc *agentScope) context.Context {
	return context.WithValue(ctx, agentScopeKey{}, sc)
}

// agentScopeFrom 从 ctx 取编排作用域；不在编排上下文里返回 nil。
func agentScopeFrom(ctx context.Context) *agentScope {
	if ctx == nil {
		return nil
	}
	sc, _ := ctx.Value(agentScopeKey{}).(*agentScope)
	return sc
}

// Depth 当前 agent 的深度（顶层 0）。
func (sc *agentScope) Depth() int {
	if sc == nil {
		return 0
	}
	return sc.depth
}

// CanSpawn 当前 agent 还能不能派子 agent。
func (sc *agentScope) CanSpawn() bool {
	if sc == nil {
		return false
	}
	return sc.depth+1 < agentMaxDepth
}

// RunID 已创建的 run id（未派过活时为空）。
func (sc *agentScope) RunID() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.runID
}

// CurrentNodeID 当前 agent 对应的节点 id（顶层尚未建 run 时为空）。
func (sc *agentScope) CurrentNodeID() string {
	if sc == nil {
		return ""
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.nodeID
}

// ensureRun 拿到本次执行的 run 与根节点，必要时创建（幂等）。
//
// 根节点不是可有可无的装饰：run 树要能渲染成「一个目标下面挂着几个子任务」，
// 没有根就只能在顶层平铺，用户看不出「这些子任务是为哪个问题服务的」。
func (sc *agentScope) ensureRun() (runID, nodeID string, err error) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.runID != "" {
		return sc.runID, sc.nodeID, nil
	}
	if sc.svc == nil || sc.svc.App == nil || sc.svc.App.DB == nil {
		return "", "", errors.New("数据库尚未就绪，无法记录编排运行")
	}
	// 灰度开关（WP1 §9）：关掉时**一条记录都不建**。
	// 留半条记录（run 建了、事件不写）会让「这次任务到底跑过没有」永远查不清。
	if !sc.svc.traceEnabled() {
		return "", "", nil
	}
	run, err := sc.svc.App.DB.CreateAgentRun(db.NewAgentRun{
		ConvID:       sc.convID,
		Goal:         sc.goal,
		Cwd:          sc.cwd,
		Trigger:      "chat",
		BudgetTokens: sc.budget,
	})
	if err != nil {
		return "", "", err
	}
	node, err := sc.svc.App.DB.CreateAgentNode(db.NewAgentNode{
		RunID: run.ID,
		Role:  "lead",
		Task:  sc.goal,
		Cwd:   sc.cwd,
	})
	if err != nil {
		// 建根节点失败的 run 没有渲染价值（前端拿不到树），标成失败而不是
		// 留一条永远 running 的记录——后者会让「有没有卡住的 run」这个问题永远查不清。
		if err := sc.svc.App.DB.UpdateAgentRunStatus(run.ID, db.AgentStatusFailed, err.Error()); err != nil {
			logger.W("[ai] 回填 run 失败状态失败 run=%s: %v", run.ID, err)
		}
		return "", "", err
	}
	sc.runID = run.ID
	sc.nodeID = node.ID
	sc.nodes = 1
	return sc.runID, sc.nodeID, nil
}

// reserveNode 在 run 树里登记一个子节点，并把上限检查一起做掉。
//
// 检查与写入必须在同一把锁里：两个子 agent 同时派活时，先查后写会让第 8、9 个
// 都拿到「还没满」的答案，于是上限变成 9（或更多，取决于运气）。
func (sc *agentScope) reserveNode(role, task, cwd, model string) (*db.AgentNode, error) {
	return sc.reserveNodeWithMeta(role, task, cwd, model, 0, "")
}

// reserveNodeWithMeta 与 reserveNode 相同，但额外记录 DAG 的 stage / depends_on。
func (sc *agentScope) reserveNodeWithMeta(role, task, cwd, model string, stage int, dependsOn string) (*db.AgentNode, error) {
	runID, parentID, err := sc.ensureRun()
	if err != nil {
		return nil, err
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.nodes >= agentMaxNodes {
		return nil, errAgentNodeLimit
	}
	// 轨迹关闭时 ensureRun 返回空 runID（一条记录都不建，见它的注释）。
	// 这时绝不能拿空 runID 去插 agent_nodes：run_id 是 NOT NULL 外键，
	// 插入必失败，连带把子 agent 整个废掉——关掉轨迹不该关掉派活。
	// 返回一个内存态节点（ID 为空），spawn 侧据此跳过所有 DB 回填。
	if runID == "" {
		sc.nodes++
		return &db.AgentNode{Role: role, Task: task, Cwd: cwd, Model: model,
			Stage: stage, DependsOn: dependsOn}, nil
	}
	node, err := sc.svc.App.DB.CreateAgentNode(db.NewAgentNode{
		RunID:     runID,
		ParentID:  parentID,
		Stage:     stage,
		DependsOn: dependsOn,
		Role:      role,
		Task:      task,
		Cwd:       cwd,
		Model:     model,
	})
	if err != nil {
		return nil, err
	}
	sc.nodes++
	return node, nil
}

// addUsage 累加本次 run 已经烧掉的 token（子 agent 的用量由这里汇总）。
func (sc *agentScope) addUsage(u db.TokenUsage) {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.used += u.Prompt + u.Completion
}

// overBudget 是否已超出 run 级预算。
func (sc *agentScope) overBudget() bool {
	if sc == nil {
		return false
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.budget > 0 && sc.used >= sc.budget
}

// budgetUsage 当前用量快照（已用, 上限），给拒绝文案用。
//
// 只报「预算用完了」模型不知道还剩多少余地；带上具体数字它才能判断这是真收尾
// 而不是换个说法再派一次。
func (sc *agentScope) budgetUsage() (int, int) {
	if sc == nil {
		return 0, 0
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.used, sc.budget
}

// cwdGate 取某个目录的串行闸。
//
// 「同 cwd 强制串行」只对会写盘的 role 生效（见 agent_spawn.go）：两个 explore
// 在同一目录里只读并发是安全的，而两个 code 一起改同一棵树必然互相踩。
// 用 channel 而不是 sync.Mutex：排队等闸的子 agent 需要能被用户点停止打断，
// Mutex 没有可取消的等待。
func (sc *agentScope) cwdGate(cwd string) chan struct{} {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.gates == nil {
		sc.gates = map[string]chan struct{}{}
	}
	g, ok := sc.gates[cwd]
	if !ok {
		g = make(chan struct{}, 1)
		sc.gates[cwd] = g
	}
	return g
}

// errAgentNodeLimit 节点数超限。单独定义是为了让 spawn 侧能给出一句
// 「该怎么继续」的话，而不是把 err.Error() 直接丢给模型。
var errAgentNodeLimit = errors.New("本次编排的子任务数量已达上限")

func clipRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}
