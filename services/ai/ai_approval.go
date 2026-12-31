package ai

// 工具执行的审批闸门（方案 A1）。
//
// 为什么必须有它：在它之前，模型调 file_edit / run_command 就会被立刻执行，
// 唯一的防线是 aiutil.LocalCmdDangerRules（挡 git reset --hard 之类）与 fsguard
// 写白名单。那两样挡得住「明显灾难」，挡不住「删错一个函数」。而「能改文件 +
// 能跑命令 ⨯ 执行前拦不住 ⨯ 改完看不见 diff ⨯ 改错撤不回」四项叠加，等于把一把
// 能删库的钥匙交给模型、再拆掉刹车。这一层专门补「拦」。
//
// 三个刻意选择：
//
//  1. 闸门随 ctx 走，不挂 AIService 字段。AIService 是单例、同时可能有三条对话在跑，
//     挂字段必然出现「A 对话的审批被 B 对话的点击回应」——agentScope 已经因为同一个
//     原因从服务字段改成 ctx 携带（见 agent_scope.go 开头）。
//  2. 只有顶层执行有闸门。子 agent 用 dbSink 跑在后台，没有「人」在等它：审批事件
//     发出去只会等到超时然后自动拒绝，等于把 code 角色的能力整个废掉。子 agent 的
//     约束是工具面（agentRoleSpec 的 maxLevel），而派活本身（spawn_agent，LevelWrite）
//     已经在父级过了这道闸。
//  3. 拒绝不是错误码，而是一句给模型看的话。它要能读出「换方案 / 请用户自己动手」；
//     收到一个 ERROR_403 它只会原地重试同一个调用。

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	mcpsrv "quickdock/internal/mcp"
	"quickdock/services"
	aitools "quickdock/services/ai/tools"
)

const (
	// aiApprovalTimeout 等用户点按钮的上限。
	//
	// 90 秒是折中：再短会让「去倒杯水回来点」变成自动拒绝，再长会让整条对话卡在
	// 一个用户已经走开的卡片上。超时按拒绝处理（而不是放行）——拿不准的时候不做，
	// 与 SSH 面板「拿不到标注按最保守处理」是同一条原则。
	aiApprovalTimeout = 90 * time.Second

	// aiApprovalPoll 等待期间检查「前端是否已断开」的间隔。
	//
	// 审批期间没有 token 流出，sseSink 那条「写失败 → cancel」的通路不会被触发，
	// 所以只能主动问 Failed()。500ms 与 run 树的轮询同频，对人不可感知。
	aiApprovalPoll = 500 * time.Millisecond

	// aiPlanApprovalTimeout 等用户审批整份计划的上限。
	//
	// 比单条审批（90s）宽一倍多：计划卡要读的是一份清单——十几个文件、几条命令，
	// 认真核对本来就需要一两分钟。超时同样按拒绝处理。
	aiPlanApprovalTimeout = 180 * time.Second
)

// approvalMode 三态处置策略。
type approvalMode string

const (
	approvalAuto approvalMode = "auto" // 直接执行
	approvalAsk  approvalMode = "ask"  // 停下来问
	approvalDeny approvalMode = "deny" // 一律拒绝
)

// 执行权限三档。空串表示默认档，不另设 'default'。
//
// 原先「能力档」（assistant/readonly）与「执行权限」（默认/full）是两个正交维度，
// 分别是输入框上的两个标记，用户要在脑子里组合「有没有这只手」×「动手前问不问」。
// 三档合并后只留一个开关，一条轴上从紧到松：
//
//	readonly 只读：不挂写类工具，模型连调都调不到
//	""       默认：工具全开，敏感/高危操作逐个确认
//	full     完全访问：工具全开，不再逐条确认（高危仍由硬规则拦）
const (
	aiPermissionReadOnly = "readonly"
	aiPermissionFull     = "full"
)

// aiNormalizePermission 归一请求里的权限取值：只认 readonly / full，其余一律默认档。
//
// 拼错、传空、传 "default" 都落到默认这一档——权限是安全开关，不认识的取值
// 必须往「更严」的方向倒（默认档会问、full 不会），绝不能因为解析失败反而全放行。
func aiNormalizePermission(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case aiPermissionFull:
		return aiPermissionFull
	case aiPermissionReadOnly:
		return aiPermissionReadOnly
	}
	return ""
}

// approvalPolicy 一个工具本次的处置策略。
type approvalPolicy struct {
	mode approvalMode
	// rememberable 是否允许「本次会话都允许」。
	//
	// LevelRisk 不给：高危操作按单次授权，用户每点一次都要重新看一眼命令。
	// 提供这个按钮的结果是可预料的——用户为了少点几次而勾上它，然后一条 rm -rf
	// 在半小时后再也不问了。
	//
	// 注意这里只是「允许记住」，**能不能真记住由 approvalGrantKey 决定**：
	// run_command 还要看这条命令是否单一、有没有可归纳的命令族（见那个函数）。
	rememberable bool
}

// aiAgentFileWriteAuto 这些工具即便挂在写等级上，内置 AI 执行时也自动放行：
// file_write / file_edit 只作用于用户已授权的项目目录（fsguard 写白名单不含家目录），
// 且每次写盘前都有快照可回滚（ai_tools.go 的 snapshotBeforeWrite）。
//
// 在目录里干活时它们是每轮必调的高频动作——改一行弹一次确认，等于把「让 AI 写代码」
// 这件事的摩擦拉到不可用。读类（LevelRead）天然不拦，这里补「写文件」这一档的自动放行。
//
// 这里的豁免刻意只覆盖「改授权目录里的文件」：run_command 仍是任意命令执行，与「改一个
// 已登记目录里的文件」危险度不在一个量级，所以保留审批与「本次会话都允许」按钮。
// git 相关命令（commit / push / log）走 run_command，自然落在「允许 + 记住」那一档。
//
// 用户若在设置页显式把 file_write / file_edit 设成 ask / deny，下面的 rules 分支优先，
// 这条豁免不生效——它只决定「没有覆盖时的默认行为」。
var aiAgentFileWriteAuto = map[string]bool{
	"file_write": true,
	"file_edit":  true,
}

// aiApprovalPolicyFor 由用户覆盖、工具名与等级推导策略。
//
// 读类不拦是这条功能的生死线——如果读文件也要确认，三分钟内就会被关掉，
// 而关掉之后就再也不会打开。
//
// rules 优先：用户显式设过的策略就是他的决定，哪怕它比默认值更宽松。
// 唯一的例外是「设成 ask」时要按等级决定给不给「本次会话都允许」——
// 高危工具的那个按钮一旦给出去，等于把用户刚做的收紧又打开了。
func aiApprovalPolicyFor(name string, level int, rules map[string]approvalMode) approvalPolicy {
	if m, ok := rules[name]; ok {
		switch m {
		case approvalAuto:
			return approvalPolicy{mode: approvalAuto}
		case approvalDeny:
			return approvalPolicy{mode: approvalDeny}
		default:
			return approvalPolicy{mode: approvalAsk, rememberable: level < mcpsrv.LevelRisk}
		}
	}
	// 写文件类对内置 AI 自动放行（只限授权目录 + 写前快照回滚）：见 aiAgentFileWriteAuto。
	// 放在等级分支之前——它是对「写等级但免确认」这一特例的显式声明，高于等级的默认值。
	if aiAgentFileWriteAuto[name] {
		return approvalPolicy{mode: approvalAuto}
	}
	switch level {
	case mcpsrv.LevelRead:
		return approvalPolicy{mode: approvalAuto}
	case mcpsrv.LevelWrite:
		// 写类一律允许记住，具体粒度交给 approvalGrantKey：
		// run_command 记的是命令族（npm 记 npm，rm 仍要问）。
		return approvalPolicy{mode: approvalAsk, rememberable: true}
	default:
		// LevelRisk 及以上：问，且只给单次。
		return approvalPolicy{mode: approvalAsk}
	}
}

// approvalGrantKey 「本次会话都允许」记在哪个 key 上。
//
// 第二个返回值为 false 表示这次不给记住按钮。粒度由工具自己声明（Tool.GrantKey）：
// run_command 按命令族、schedule_create 按任务名、schedule_update 按任务 ID + 名称、其余默认按工具名。
// 声明写在注册处（见 services/mcp 与 services/ai/tools 的 withGrantKey），
// 这里只负责取——按工具名 switch 的老写法每加一个工具就要回来改一次，
// 而且改的地方离工具定义很远，容易漏。
func approvalGrantKey(name string, args map[string]any) (string, bool) {
	t, ok := mcpsrv.ToolByName(name)
	if !ok {
		return name, true
	}
	return mcpsrv.GrantKeyOf(t, args)
}

// aiApprovalGrantScope 描述「这次记住的是什么范围」，给前端写在按钮旁边。
//
// 按命令族 / 按任务名记住必须让用户看见范围：他点的是「本次会话都允许」，
// 如果他以为是「这一条」，后来发现别的也被静默放行（或反过来），这个按钮就再没人信了。
func aiApprovalGrantScope(name, grantKey string) string {
	// 三档语义：命令类可按命令族永久放行；文件编辑类只到本次会话结束——
	// 目录级永久规则会把「这次改这个文件」悄悄变成「以后这个目录随便改」。
	// 返回空串时前端不渲染「以后都不问」按钮，内存里的 session grant 仍然有效。
	if strings.HasPrefix(name, "file_") || name == "doc_write" {
		return ""
	}
	// 形如 run_command:npm、schedule_create:系统占用巡检 —— 取冒号后的部分。
	if i := strings.IndexByte(grantKey, ':'); i >= 0 && i+1 < len(grantKey) {
		return grantKey[i+1:]
	}
	return ""
}

// approvalDecision 一次点击的结果。
type approvalDecision struct {
	Allow    bool
	Remember bool
	// SkipEdits 多 hunk 编辑（file_patch）被用户勾掉的块序号（0 起）。
	//
	// 只有 Allow=true 时有意义：allow 但排除一部分 = 「这些改动可以，那些不要」。
	// await 收到后在 args 里就地剔除被排除的 edits——审批发生在工具执行之前，
	// 此时 handler 还没读 args，就地修改是安全的。
	SkipEdits []int
	// RejectNote 用户拒绝时写的补充说明（可选）。模型拿到它才能换方案，
	// 省掉「拒绝 → 模型重试同一调用 → 再拒绝」这一整轮。
	RejectNote string
	// CommandOverride 用户改过的命令（仅 run_command）。改完按新串执行，
	// 且不允许同时记住——原命令算出的 grantKey 不能用来放行新命令。
	CommandOverride string
}

// pendingApproval 一条正在等确认的调用。
//
// callID 只是模型给的那个 id 的副本，用于日志与旧调用方兼容；真正做键的是宿主
// 生成的审批键（见 approvalGate.pending 的注释）。
type pendingApproval struct {
	ch     chan approvalDecision
	callID string
}

// approvalGate 一次顶层执行的审批通道。
type approvalGate struct {
	sink   EventSink
	convID string
	// database 只用于落审批明细（ai_approvals），不参与拦截判定。
	database *db.Database
	// rules 用户为具体工具设定的策略覆盖（见 ai_approval_rules.go）。
	//
	// 一次 run 读一次、全程复用：一轮对话里改设置不该让同一轮的两个调用
	// 按两套策略走。改了设置下一轮对话生效。
	rules map[string]approvalMode

	// grants 沉淀下来的放行规则（见 ai_approval_grants.go）。
	// 与 granted 的区别：那个是「本次会话」，这个是跨会话落库的。
	grants []aiApprovalGrant
	// cwd 本次 run 的工作目录：workspace 作用域的规则只在它之内生效。
	cwd string

	// fullAccess 这条对话是否处于「完全访问」。
	//
	// 一次 run 一个值：用户在这轮进行中把权限切回来，也不影响正在跑的这条——
	// 半路改口径会让同一轮里前后的调用按两套规则走，事后没人说得清
	// 「那次 rm 到底是批准过还是没批准过」。
	fullAccess bool

	// askMu 串行化整个「问 → 等」过程。
	//
	// 并发轮次里三个工具同时要审批时，不加这个锁就会同时发三条 approval 事件，
	// 前端一次弹三张卡；用户点第一张的时候，另外两张的上下文已经变了。
	// 串行的代价只是「多问几秒」，换来的是「一次只看一张卡」。
	askMu sync.Mutex

	// pMu 保护下面两个 map。必须与 askMu 分开：decide 发生在另一条 RPC goroutine
	// 里，如果它也去抢 askMu，就会和正在等待的 await 互相等死。
	pMu sync.Mutex
	// pending 的键是**宿主生成的审批键**，不是模型给的 callID。
	//
	// 模型给的 id 不保证唯一：重试、并行编排复用同一模板时会出现重复的 fn_call_id，
	// 两张卡就会写进同一个键——先弹的那张被后弹的覆盖，用户点「允许」放行的是另一
	// 条命令。键改由宿主生成，callID 只随事件下发，用于展示与日志对号。
	pending map[string]*pendingApproval
	granted map[string]bool

	// planFiles / planCmds 任务级计划（plan_submit）批准后的放行清单。
	//
	// 文件按归一化路径（相对 cwd 转绝对、Windows 下忽略大小写）精确匹配；
	// 命令按原文精确匹配——**不做命令族归纳**：用户批准的是计划里列出的那几条，
	// 「批准过 npm test」绝不等于「本会话放行一切 npm 命令」，后者正是
	// 会话级 grant 保留命令族粒度也无法兜住的放大。清单只活在本次执行里：
	// 不跨会话、不落库，run 结束随 gate 一起销毁。两表由 pMu 保护。
	planFiles map[string]bool
	planCmds  map[string]bool
}

func newApprovalGate(sink EventSink, convID string, database *db.Database, rules map[string]approvalMode, fullAccess bool, grants []aiApprovalGrant, cwd string) *approvalGate {
	return &approvalGate{
		sink:       sink,
		convID:     convID,
		database:   database,
		rules:      rules,
		fullAccess: fullAccess,
		grants:     grants,
		cwd:        cwd,
		pending:    make(map[string]*pendingApproval),
		granted:    make(map[string]bool),
		planFiles:  make(map[string]bool),
		planCmds:   make(map[string]bool),
	}
}

// record 落一条审批明细。
//
// 写失败只记日志、不影响审批结果：统计是治理用的，不能因为它把这半秒的
// 用户等待变成一次失败。db 为空（单测、无库）时直接跳过。
func (g *approvalGate) record(callID, name, decision string, remember bool) {
	if g == nil || g.database == nil {
		return
	}
	err := g.database.RecordAIApproval(db.AIApproval{
		ID:       uuid.New().String(),
		ConvID:   g.convID,
		CallID:   callID,
		Tool:     name,
		Decision: decision,
		Remember: remember,
	})
	if err != nil {
		logger.W("[ai-approval] 记录审批结果失败: %v", err)
	}
}

// approvalCtxKey 私有类型：避免与别的包往 ctx 里塞的键撞名。
type approvalCtxKey struct{}

func withApprovalGate(ctx context.Context, g *approvalGate) context.Context {
	return context.WithValue(ctx, approvalCtxKey{}, g)
}

// approvalGateFrom 取本次执行的闸门。没有（子 agent / 非 AI 调用路径）时返回 nil，
// 调用方据此跳过审批——「没有闸门」不是错误，是设计。
func approvalGateFrom(ctx context.Context) *approvalGate {
	g, _ := ctx.Value(approvalCtxKey{}).(*approvalGate)
	return g
}

// await 若该调用需要人工确认，就在这里停下来等。
//
// 返回 (是否允许, 给模型看的说明)。allow=false 时说明里必须写清「因为什么没执行」：
// 模型据此换方案，而一句空的 failed 会让它原地重试同一个调用。
//
// forceAsk 用于「等级上是只读、但这次目标越界」的场景（读取当前对话目录之外的文件）：
// 工具策略本来是 auto，这里强制升到 ask，让用户点名同意。noteOverride 非空时
// 覆盖卡片上的风险说明——通用文案（「高危操作」）在越界读取这件事上等于没说。
func (g *approvalGate) await(ctx context.Context, callID, name string, level int, args map[string]any, forceAsk bool, noteOverride string) (bool, string) {
	pol := aiApprovalPolicyFor(name, level, g.rules)
	// mustAsk 是独立于策略档位的「这次必须问到人」标记，用于越界读取。
	//
	// 它不能被下面任何一条「省一次弹窗」的快通道短路（完全访问 / 已批准计划 /
	// 本会话记住 / 沉淀规则）——否则「强制确认」只是把档位从 auto 改成 ask，
	// 一个此前点过「完全访问」或「记住某命令族」的会话就能静默读到目录之外。
	// deny 比 ask 更严，不在这里放宽：用户显式禁用的工具照旧直接拒绝。
	mustAsk := forceAsk && pol.mode != approvalDeny
	if mustAsk {
		// 刻意不给 rememberable：按目录记一份永久白名单，会把「只看这一次」
		// 悄悄变成「这个项目以后都能读」。要长期读，用户该去把目录设为工作目录，
		// 那是界面上一个看得见的动作，而不是一次误点的复选框。
		pol = approvalPolicy{mode: approvalAsk}
	}
	switch pol.mode {
	case approvalAuto:
		return true, ""
	case approvalDeny:
		return false, "该工具已被策略禁用"
	}

	// 完全访问：用户在这个对话里显式按过「允许完全访问」，并勾了风险确认。
	//
	// 只绕过「问」这一档，不改 auto / deny —— deny 是用户在设置页逐个关掉的工具，
	// 属于比「完全访问」更明确的意图，不该被一个更宽的开关重新打开。
	//
	// 仍然挡得住的东西（刻意保留）：
	//   - run_command 的硬拦截：LocalCmdDangerRules 判 high 的命令（rm -rf /、
	//     格式化磁盘之类）由工具层直接拒绝执行，不经过这道闸门；
	//   - fsguard 写白名单：写操作只能在授权目录里，完全访问不是「整个磁盘都授权」。
	// 这两层是能力边界，不是确认步骤，放开确认步骤不该连带放开它们。
	if g.fullAccess && !mustAsk {
		return true, ""
	}

	// 任务级计划（plan_submit）批准过的操作：自动放行。
	//
	// 放在 askMu 之前：计划命中是「用户已经批量批准过」的快速通道，不该排在
	// 单条审批的锁后面干等。planAllows 自带 pMu，与 requestPlan 的写侧互斥。
	//
	// mustAsk（越界读取）不认计划：计划批准的是「这份计划里的文件/命令」，
	// 不是「读计划之外任意目录的通行证」。
	if !mustAsk && g.planAllows(name, args) {
		return true, ""
	}

	g.askMu.Lock()
	defer g.askMu.Unlock()

	// 「本次会话都允许」记在 grantKey 上：普通写工具就是工具名，
	// run_command 是「run_command:命令首词」——批准 npm install 之后 npm 一族
	// 不再问，而 rm / curl / git push 换了首词，照问。
	grantKey, canRemember := approvalGrantKey(name, args)
	rememberable := pol.rememberable && canRemember

	// 本会话已经放行过这一族调用（用户点过「本次会话都允许」）。
	// 放在 askMu 之后再查：并发轮次里两个同样的调用会排在锁上，第一个点完之后
	// 第二个走到这里就能直接放行，不会把同一张卡再弹一次。
	//
	// 越界读取（mustAsk）不认会话放行：用户点「记住 file_read」时同意的是
	// 当前目录内的读取，不是「以后读哪个目录都不用问」。
	if canRemember && !mustAsk {
		g.pMu.Lock()
		allowed := g.granted[grantKey]
		g.pMu.Unlock()
		if allowed {
			return true, ""
		}
	}

	// 沉淀规则（WP6）：用户以前明确批准过「这一族」或「这个目录」。
	//
	// 放在会话放行之后、弹卡之前：它是同一件事的长效版本。
	// 注意它**只**省掉这次确认——工具层的风险判定（高危命令 / 供应链禁令）
	// 与 fsguard 的写白名单都还在，那两层是能力边界，不是确认步骤。
	//
	// 越界读取同样不认沉淀规则：目录级 grant 覆盖的是「改这个目录的文件」，
	// 把它当成「读这个目录之外任意文件免确认」是范围放大，不是同一件事。
	if !mustAsk && matchApprovalGrant(g.grants, name, g.cwd, args) {
		return true, ""
	}

	// 已经停止的提问不该再弹卡片：用户按了停止之后界面还在要确认，
	// 是最典型的「这软件失控了」的观感。
	if err := ctx.Err(); err != nil {
		g.record(callID, name, db.AIDecisionStopped, false)
		return false, "本次提问已停止"
	}

	// 带缓冲 1：decide 在另一条 goroutine 里，无缓冲会把它卡住并牵连那条 RPC。
	ch := make(chan approvalDecision, 1)
	// 审批键由宿主生成，不复用模型给的 callID：重复的 fn_call_id 会让两张卡
	// 落进同一个键，用户点了「允许」放行的却是另一条命令。
	approvalKey := "ap-" + uuid.New().String()
	g.pMu.Lock()
	g.pending[approvalKey] = &pendingApproval{ch: ch, callID: callID}
	g.pMu.Unlock()
	defer func() {
		g.pMu.Lock()
		delete(g.pending, approvalKey)
		g.pMu.Unlock()
	}()

	riskNote := aiApprovalRiskNote(name, level, args)
	if strings.TrimSpace(noteOverride) != "" {
		riskNote = noteOverride
	}
	// 摘要用来一眼认出「在动什么」，全量参数用来展开核对。前端卡里只画摘要；
	// 摘要 parse 失败或截断时用户仍能从全量里看到原始 JSON。
	argsFull, argsTruncated := aiApprovalArgsFull(args)
	g.sink.Event("approval", map[string]any{
		"callId":        callID,
		"approvalKey":   approvalKey,
		"convId":        g.convID,
		"name":          name,
		"level":         level,
		"levelName":     aiApprovalLevelName(level),
		"args":          aiApprovalArgsBrief(name, args),
		"argsFull":      argsFull,
		"argsTruncated": argsTruncated,
		"riskNote":      riskNote,
		"hunks":         aiApprovalHunks(args),
		"rememberable":  rememberable,
		"grantScope":    aiApprovalGrantScope(name, grantKey),
		"timeout":       int(aiApprovalTimeout.Seconds()),
	})

	timer := time.NewTimer(aiApprovalTimeout)
	defer timer.Stop()
	tick := time.NewTicker(aiApprovalPoll)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			g.record(callID, name, db.AIDecisionStopped, false)
			return false, "本次提问已停止"
		case <-timer.C:
			logger.W("[ai-approval] 等待确认超时 conv=%s tool=%s call=%s", g.convID, name, callID)
			g.record(callID, name, db.AIDecisionTimeout, false)
			return false, fmt.Sprintf("等待确认超时（%d 秒）", int(aiApprovalTimeout.Seconds()))
		case <-tick.C:
			if g.sink.Failed() {
				g.record(callID, name, db.AIDecisionDisconnected, false)
				return false, "连接已断开"
			}
		case d := <-ch:
			if !d.Allow {
				g.record(callID, name, db.AIDecisionDeny, false)
				// 拒绝理由要给模型：它据此换方案，而不是重试同一个调用。
				note := "用户拒绝了这次操作"
				if s := strings.TrimSpace(d.RejectNote); s != "" {
					note = "用户拒绝：" + s
				}
				if strings.TrimSpace(noteOverride) != "" {
					// 带上具体路径：模型要知道「是哪个位置被拒了」。
					return false, noteOverride + "；" + note
				}
				return false, note
			}
			// 逐 hunk 排除（file_patch 审批卡的勾选）：只放行用户留下的那些。
			// 修改必须发生在 handler 执行之前——此刻正处在审批返回点，Resolve
			// 拿同一个 args 引用调工具，剔除后的列表就是工具实际执行的编辑。
			// 全部被剔除时没有可执行的内容，按拒绝处理。
			if len(d.SkipEdits) > 0 {
				if _, ok := applySkipEdits(args, d.SkipEdits); !ok {
					g.record(callID, name, db.AIDecisionDeny, false)
					return false, "用户拒绝了这次操作的全部编辑，没有可执行的内容"
				}
			}
			remember := d.Remember && rememberable
			decision := db.AIDecisionAllow
			// 命令可编辑后执行（仅 run_command）：新串按原样交给工具 handler，
			// 危险规则在 handler 里执行（Invoke 之后），所以改过的命令仍会被拦。
			// 关键：编辑后禁止 remember —— grantKey 是按原命令算的，
			// 把「本会话都允许 npm」写进 granted 会放行用户改出的任意命令。
			if edited := strings.TrimSpace(d.CommandOverride); edited != "" && name == "run_command" {
				if before, ok := args["command"].(string); ok && strings.TrimSpace(before) != edited {
					args["command"] = edited
					args["_approval_edited_from"] = before // 审计用，工具 handler 不读
					decision = db.AIDecisionAllowEdited
					remember = false
				}
			}
			if remember {
				g.pMu.Lock()
				g.granted[grantKey] = true
				g.pMu.Unlock()
			}
			// 记的是「实际生效的记住」而不是「用户点没点」：高危工具与多段命令
			// 点不了这个按钮，若按点击算，统计会显示一堆其实没生效的记住。
			g.record(callID, name, decision, remember)
			return true, ""
		}
	}
}

// decide 把一次点击送到正等着它的那条调用上。
//
// id 是前端从 approval 事件里拿到并原样回传的值：新版是宿主生成的 approvalKey，
// 升级前就开着的窗口只会回传模型的 callID。两种都要认——先按审批键查，查不到
// 再按模型 callID 兜底扫一遍（重复 id 时取第一条，尽力而为；新前端不会走这条）。
//
// skipEdits 是逐 hunk 审批勾掉的编辑序号（file_patch），只有 allow=true 时有意义；
// 旧前端不传这个参数，行为与原先完全一致。
//
// 返回「这个 id 是否真的有人在等」：前端卡片可能比 gate 晚一步消失
// （会话已结束、用户已点停止），此时静默丢弃比报错好——报错只会让前端弹一个
// 用户无从解释的红框。
func (g *approvalGate) decide(id string, allow, remember bool, skipEdits []int, extras ...string) bool {
	if id == "" {
		return false
	}
	// extras[0]=拒绝理由，extras[1]=改过的命令。旧调用方只传前四个参数，
	// 行为完全不变——这是升级期间旧窗口仍能点审批卡的前提。
	d := approvalDecision{Allow: allow, Remember: remember, SkipEdits: skipEdits}
	if len(extras) > 0 {
		d.RejectNote = extras[0]
	}
	if len(extras) > 1 {
		d.CommandOverride = extras[1]
	}
	var pa *pendingApproval
	g.pMu.Lock()
	pa = g.pending[id]
	if pa == nil {
		for _, cand := range g.pending {
			if cand.callID == id {
				pa = cand
				break
			}
		}
	}
	g.pMu.Unlock()
	if pa == nil {
		return false
	}
	select {
	case pa.ch <- d:
		return true
	default:
		// 缓冲已满 = 已经有人点过（连点两下），后一次丢掉。
		return false
	}
}

// registerGate / unregisterGate 维护「会话 → 审批通道」的索引。
//
// 为什么要 AIService 上的一张表：bound 方法 AIApproveToolCall 只拿得到 convID
// （前端只能知道自己当时在哪个会话里），要找到那个 goroutine 正在等的 channel，
// 只能查表。表按 convID 索引而不是单个字段，所以并发会话互不影响。
func (a *AIService) registerGate(convID string, g *approvalGate) {
	if convID == "" || g == nil {
		return
	}
	a.gatesMu.Lock()
	defer a.gatesMu.Unlock()
	if a.gates == nil {
		a.gates = make(map[string]*approvalGate)
	}
	a.gates[convID] = g
}

// unregisterGate 必须在 runAgent 退出时调用，否则每问一次漏一个 gate
// （连带它持住的 sink 与 map），长会话里是实打实的泄漏。
//
// 传 g 而不是只传 convID，是为了在锁内比对指针再删：停止后几百毫秒内用户
// 又发一句时，旧 run 的 defer 可能晚于新 run 的 register 执行——只按 convID
// 删就会把**新的**那个 gate 删掉，症状是新卡片点了没反应（前端以为在问，
// 后端查表查不到），而日志里一切正常。
func (a *AIService) unregisterGate(convID string, g *approvalGate) {
	a.gatesMu.Lock()
	defer a.gatesMu.Unlock()
	if cur, ok := a.gates[convID]; ok && (g == nil || cur == g) {
		delete(a.gates, convID)
	}
}

func (a *AIService) gateFor(convID string) *approvalGate {
	a.gatesMu.Lock()
	defer a.gatesMu.Unlock()
	return a.gates[convID]
}

// AIApproveToolCall 前端对一条待确认的工具调用作出决定（bound 方法）。
//
// id 既可以是 approval 事件里的 approvalKey（HostTime 生成），也可以是模型的
// callId（升级前就开着的窗口只会回传后者），两种都认，见 decide。
//
// decision 只认 "allow" / "deny"，不把前端字符串直接转 bool：拼错一个字母会被
// 当成 false（拒绝），而那种 bug 表现为「点了允许但什么也没发生」，极难查。
//
// skipEdits 是逐 hunk 审批（file_patch 审批卡勾选区）勾掉的编辑序号 JSON 数组，
// 如 "[0,2]"。空串 / 非法 JSON 一律按「没有排除」处理——安全开关解析失败时往
// 「无排除」倒等于整卡放行，方向是对的：勾选区是用户主动展开的附加粒度，
// 不是默认防线。
//
// 与其它 bound 方法一样返回 *services.ApiResult：全包唯一一个返回裸 error 的
// 方法不该破坏契约——bindings 会据此生成统一的解包签名，前端调用方式才一致。
func (a *AIService) AIApproveToolCall(convID, callID, decision string, remember bool, skipEdits string) *services.ApiResult {
	return a.aiApproveToolCall(convID, callID, decision, remember, skipEdits, "", "")
}

// AIApproveToolCallEx 在旧签名上补两样东西：拒绝理由与改过的命令。
//
// 单独开一个 bound 方法而不是改 AIApproveToolCall 的参数个数：升级期间可能还有
// 旧窗口开着（它按 5 参数调用），改签名会让那些窗口的审批按钮全变成报错。
func (a *AIService) AIApproveToolCallEx(convID, callID, decision string, remember bool, skipEdits, note, command string) *services.ApiResult {
	return a.aiApproveToolCall(convID, callID, decision, remember, skipEdits, note, command)
}

func (a *AIService) aiApproveToolCall(convID, callID, decision string, remember bool, skipEdits, note, command string) *services.ApiResult {
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return services.FailMsg("缺少 callId")
	}
	var allow bool
	switch strings.TrimSpace(decision) {
	case "allow":
		allow = true
	case "deny":
		allow = false
	default:
		return services.FailMsg(fmt.Sprintf("未知决定 %q（只接受 allow / deny）", decision))
	}
	var skip []int
	if s := strings.TrimSpace(skipEdits); s != "" && s != "[]" {
		if err := json.Unmarshal([]byte(s), &skip); err != nil {
			// 解析失败按「没有排除」处理（见上方注释），但要留日志——
			// 前后端的序号口径对不上时，这里通常是唯一的线索。
			logger.W("[ai-approval] skipEdits 解析失败（按无排除处理）: %v", err)
		}
	}

	g := a.gateFor(strings.TrimSpace(convID))
	if g == nil {
		// 这个会话没有在等审批：已结束、已停止，或卡片残留。返回成功而不是失败
		// ——前端点一张已经失效的卡片时，弹一个红框只会让人以为软件坏了。
		logger.W("[ai-approval] 会话没有待审批的调用 conv=%s call=%s", convID, callID)
		return services.Ok(nil)
	}
	if !g.decide(callID, allow, remember, skip, note, command) {
		logger.W("[ai-approval] 没有在等这个调用 conv=%s call=%s（可能已超时或已停止）", convID, callID)
	}
	return services.Ok(nil)
}

// aiApprovalLevelName 等级的英文标识（前端据此选配色，不用数字）。
func aiApprovalLevelName(level int) string {
	switch level {
	case mcpsrv.LevelRead:
		return "read"
	case mcpsrv.LevelWrite:
		return "write"
	default:
		return "risk"
	}
}

// aiApprovalArgsBrief 卡片上展示的参数摘要。
//
// 只挑用户判断所需的键，不做全量展示：run_command 的整条命令必须给人看（那是他
// 判断的唯一依据），而 file_edit 的 old_string / new_string 可能很长——给路径就够
// 知道改的是哪个文件。全量塞进事件会让一条 SSE 帧大到几 MB。
//
// 挑哪个键由工具自己声明（Tool.ArgBrief），这里只做默认兜底。
func aiApprovalArgsBrief(name string, args map[string]any) string {
	if t, ok := mcpsrv.ToolByName(name); ok {
		if brief := mcpsrv.ArgBriefOf(t, args); brief != "" {
			return brief
		}
	}
	for _, k := range []string{"task", "query", "url", "pattern", "note", "title"} {
		if v := mcpsrv.Arg(args, k); v != "" {
			return v
		}
	}
	return ""
}

// aiApprovalArgsFull 给审批卡「展开原始参数」用的全量 JSON。
//
// 摘要只回答「在动什么」，核对命令拼得对不对、编辑改的是哪几行必须看原参数。
// 但 file_write.content 可能是几十 KB，整帧塞进 SSE 会把流式通道撑爆——
// 超过 8KB 就截断并明确标记，让界面写「参数过长，已截断」而不是静默少一截。
func aiApprovalArgsFull(args map[string]any) (string, bool) {
	b, err := json.Marshal(args)
	if err != nil {
		return "", true
	}
	const max = 8 << 10
	if len(b) <= max {
		return string(b), false
	}
	return string(b[:max]), true
}

// aiApprovalRiskNote 风险说明。
//
// 具体文案由工具声明（Tool.RiskNote）：run_command 复用 aiutil.LocalCmdDangerRules，
// spawn_agent 要讲清「子 agent 中途不再逐条确认」。没有声明时按等级给一句通用的——
// 编造更具体的风险描述反而会让人不再读它。
func aiApprovalRiskNote(name string, level int, args map[string]any) string {
	if t, ok := mcpsrv.ToolByName(name); ok && t.RiskNote != nil {
		if note := strings.TrimSpace(t.RiskNote(args)); note != "" {
			return note
		}
	}
	switch level {
	case mcpsrv.LevelWrite:
		return "会修改磁盘上的文件"
	default:
		return "高危操作，请确认目标与影响"
	}
}

// aiApprovalRejectText 未获批准时回给模型的文本。
//
// 三件事都要写到：没执行、为什么、接下来该怎么办。缺最后一条时，模型最常见的
// 反应是「换个说法再调一次同一个工具」，而用户看到的是同一个弹窗又来一遍。
func aiApprovalRejectText(name, note string) string {
	return fmt.Sprintf("未执行 %s：%s。不要重复调用同一工具——请改用不需要该权限的做法，或直接告诉用户需要他手动完成这一步。", name, note)
}

// ---- 多 hunk 编辑的逐块审批（file_patch）----
//
// file_patch 一次调用最多带 10 处编辑；整卡「允许/拒绝」的粒度太粗——用户只想
// 落其中 3 处时，要么全部执行、要么全部重来。审批事件的 hunks 字段把每处编辑
// 摘出来给审批卡分块勾选，放行时被勾掉的序号经 SkipEdits 传回，await 在 args
// 里就地剔除（Resolve 拿同一个 map 调 handler，工具只执行剩下的编辑）。

// aiApprovalHunks 逐块展示用的编辑摘要。单处编辑不值得分块（整卡就是那一处），
// 返回 nil 时前端不渲染勾选区，行为退化为普通的整卡审批。
func aiApprovalHunks(args map[string]any) []map[string]any {
	raw, ok := args["edits"].([]any)
	if !ok || len(raw) < 2 {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for i, e := range raw {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		// old_string 是用户判断「这是改哪一处」的主要依据；替换文本在这里反而
		// 噪音更大，勾选区只给目标文件 + 被替换内容的开头。
		out = append(out, map[string]any{
			"index": i,
			"path":  mcpsrv.Arg(m, "path"),
			"brief": mcpsrv.TruncateRunes(strings.TrimSpace(mcpsrv.Arg(m, "old_string")), 80),
		})
	}
	return out
}

// applySkipEdits 从 args["edits"] 里剔除 skip 集合中的序号（就地生效）。
// 返回剩余条数与「是否还有剩余」：全部被剔除时审批按拒绝处理。
func applySkipEdits(args map[string]any, skip []int) (int, bool) {
	raw, ok := args["edits"].([]any)
	if !ok || len(raw) == 0 {
		return 0, false
	}
	drop := make(map[int]bool, len(skip))
	for _, i := range skip {
		if i >= 0 && i < len(raw) {
			drop[i] = true
		}
	}
	kept := make([]any, 0, len(raw))
	for i, e := range raw {
		if !drop[i] {
			kept = append(kept, e)
		}
	}
	if len(kept) == 0 {
		return 0, false
	}
	args["edits"] = kept
	return len(kept), true
}

// ---- 任务级计划审批（plan_submit，一次批准整份计划）----
//
// 动机与边界写在 tools/plan_submit.go 的文件头；这里只放闸门侧的实现。
// 三个要点：
//  1. 计划放行是 await 的**前置快速通道**（见 await 里的 planAllows 分支），
//     只覆盖 file_write / file_edit / file_patch / doc_write 的目标路径与
//     run_command 的原文命令；计划外的调用照常走单条审批。
//  2. requestPlan 与单条审批共用 pending 表和 decide 回传通道（approvalKey 机制
//     完全一致），前端不需要新的回传方法；差别只在事件载荷（planFiles /
//     planCommands 清单）与超时（180s，读一份清单需要更久）。
//  3. 与单条审批共用 askMu 串行：计划卡在等的时候，别的确认卡不会同时弹出来
//     抢注意力——「一次只看一张卡」的原则在这里同样成立。

// planAllows 判断这次调用是否落在已批准的计划里。无清单或没命中返回 false，
// 调用方继续走常规审批——「计划外仍逐个确认」是这条功能的承诺，不能倒过来。
func (g *approvalGate) planAllows(name string, args map[string]any) bool {
	g.pMu.Lock()
	defer g.pMu.Unlock()
	if len(g.planFiles) == 0 && len(g.planCmds) == 0 {
		return false
	}
	if name == "run_command" {
		cmd, _ := args["command"].(string)
		return g.planCmds[strings.TrimSpace(cmd)]
	}
	switch name {
	case "file_write", "file_edit", "file_patch", "doc_write":
		p, _ := args["path"].(string)
		if p == "" {
			return false
		}
		k, ok := planFileKey(g.cwd, p)
		return ok && g.planFiles[k]
	}
	return false
}

// planFileKey 路径归一化：相对路径按本次 run 的工作目录转绝对，Clean 掉多余的
// ./ 与 ..，Windows 下忽略大小写。归一化必须与工具 handler 的解析方式对齐
// （file_write 也是相对 cwd 解析），否则计划里的相对路径在命中检查时对不上。
func planFileKey(cwd, path string) (string, bool) {
	p := strings.TrimSpace(path)
	if p == "" {
		return "", false
	}
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p, true
}

// applyPlan 把用户批准的计划写进放行清单（requestPlan 专调，锁由调用方持有纪律：
// 实际持的是 askMu + 内部再取 pMu——写侧只有 requestPlan 一处，读侧 planAllows/await）。
func (g *approvalGate) applyPlan(files, commands []string) {
	g.pMu.Lock()
	defer g.pMu.Unlock()
	for _, f := range files {
		if k, ok := planFileKey(g.cwd, f); ok {
			g.planFiles[k] = true
		}
	}
	for _, c := range commands {
		if s := strings.TrimSpace(c); s != "" {
			g.planCmds[s] = true
		}
	}
}

// requestPlan 计划级一次性审批：弹计划卡，等用户对整份计划表态。
//
// 由 tools/plan_submit 的 handler 经 ctx 回调进入（PlanApprovalFn）。批准后
// applyPlan 落放行清单，返回 ok；拒绝/超时/断开时把带原因的说明回给模型——
// 它要据此调整方案重新提交，所以拒绝说明必须能读出「为什么」。
func (g *approvalGate) requestPlan(ctx context.Context, req aitools.PlanRequest) aitools.PlanVerdict {
	g.askMu.Lock()
	defer g.askMu.Unlock()

	if err := ctx.Err(); err != nil {
		g.record(req.CallID, "plan_submit", db.AIDecisionStopped, false)
		return aitools.PlanVerdict{Note: "本次提问已停止"}
	}
	// 完全访问：确认环节整个不存在（见 await 同名分支），计划没有可批准的对象，
	// 直接放行——否则模型会提交一份没人看的计划，白等 180 秒。
	if g.fullAccess {
		return aitools.PlanVerdict{Allowed: true}
	}

	ch := make(chan approvalDecision, 1)
	approvalKey := "plan-" + uuid.New().String()
	g.pMu.Lock()
	g.pending[approvalKey] = &pendingApproval{ch: ch, callID: req.CallID}
	g.pMu.Unlock()
	defer func() {
		g.pMu.Lock()
		delete(g.pending, approvalKey)
		g.pMu.Unlock()
	}()

	g.sink.Event("approval", map[string]any{
		// callId 必须是模型的 fn_call_id：前端靠它把审批状态挂回那张工具卡
		// （先发的 tool 事件用的就是它）；回传走 approvalKey，两者机制与单条审批一致。
		"callId":        req.CallID,
		"approvalKey":   approvalKey,
		"convId":        g.convID,
		"name":          "plan_submit",
		"level":         "write",
		"levelName":     "write",
		"args":          req.Summary,
		"argsFull":      "",
		"argsTruncated": false,
		"planFiles":     req.Files,
		"planCommands":  req.Commands,
		"riskNote":      "批准后，计划内的文件修改与命令执行不再逐个确认；计划外的操作仍会逐个询问",
		"rememberable":  false,
		"grantScope":    "",
		"timeout":       int(aiPlanApprovalTimeout.Seconds()),
	})

	timer := time.NewTimer(aiPlanApprovalTimeout)
	defer timer.Stop()
	tick := time.NewTicker(aiApprovalPoll)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			g.record(req.CallID, "plan_submit", db.AIDecisionStopped, false)
			return aitools.PlanVerdict{Note: "本次提问已停止"}
		case <-timer.C:
			logger.W("[ai-approval] 计划等待确认超时 conv=%s", g.convID)
			g.record(req.CallID, "plan_submit", db.AIDecisionTimeout, false)
			return aitools.PlanVerdict{Note: fmt.Sprintf("等待计划确认超时（%d 秒），计划未获批", int(aiPlanApprovalTimeout.Seconds()))}
		case <-tick.C:
			if g.sink.Failed() {
				g.record(req.CallID, "plan_submit", db.AIDecisionDisconnected, false)
				return aitools.PlanVerdict{Note: "连接已断开"}
			}
		case d := <-ch:
			if !d.Allow {
				g.record(req.CallID, "plan_submit", db.AIDecisionDeny, false)
				note := strings.TrimSpace(d.RejectNote)
				return aitools.PlanVerdict{Note: note}
			}
			g.applyPlan(req.Files, req.Commands)
			g.record(req.CallID, "plan_submit", db.AIDecisionAllow, false)
			return aitools.PlanVerdict{Allowed: true}
		}
	}
}
