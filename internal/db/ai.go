package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"quickdock/internal/aiutil"
)

// AISpace AI 空间：绑定一个目录的任务容器。
//
// 与「任务（会话）」的界线：空间是目录的映射，任务是一次对话。
// 用户在一个项目下会开十几条对话，但它们共享同一个目录——把这些对话聚在一个
// 空间下，侧栏才不会变成一长串看不出归属的标题。
type AISpace struct {
	ID   string `json:"id"`
	Name string `json:"name"` // 展示名，默认取目录名
	// Cwd 空间绑定的目录（绝对路径）。空串只在用户手工创建「不带目录的空间」时出现，
	// 目前创建入口都要求选目录，所以实践中恒非空。
	Cwd string `json:"cwd"`
	// Kind：'' 普通空间 / 'schedule' 定时任务专属空间 / 'ssh' SSH 助手专属空间。
	// 前端据此换图标（闹钟 / 终端）并收起「新建任务」这类普通空间才有的入口。
	Kind string `json:"kind"`
	// TaskID：定时任务空间的归属任务。普通空间为空。
	// 与 AIConversation.ScheduleID 的区别：那个记「哪次跑出来的会话」，
	// 这个记「这一整组会话属于哪个任务」。
	TaskID string `json:"task_id"`
	// TaskGone：定时任务空间对应的任务已被删除（仅 ListAISpaces 计算）。
	// 空间与历史会留着让人回看，但不能再「立即运行」——那条任务已经不存在了。
	TaskGone  bool   `json:"task_gone" db:"-"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// AIConversation AI 对话会话（界面上叫「任务」）
type AIConversation struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Summary          string `json:"summary"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	// MeasuredRequestTokens 上一发请求上游实测的输入 token（不是本地字符估算）。
	// 进程内 requestSizes 重启即丢，这里落一份，重启后上下文水位不会退回估算。
	MeasuredRequestTokens int    `json:"measured_request_tokens"`
	RequestCount          int    `json:"request_count"`
	Model                 string `json:"model"` // 最近一次问答使用的模型名（老数据为空）
	// Cwd 这个对话绑定的工作目录（绝对路径，空 = 未绑定）。
	// 绑在会话而不是全局设置上：同时开两个项目的对话是常态，
	// 而「AI 该在哪个目录里读文件/跑命令」必须跟着对话走，不能是全局状态。
	//
	// 为空且 SpaceID 非空时回退到空间的目录——换目录改空间一处即可，
	// 不必逐条任务改。
	Cwd string `json:"cwd"`
	// SpaceID 所属空间；空 = 普通任务（侧栏的「任务」组）。
	SpaceID string `json:"space_id"`
	// Mode 创建时选定的任务类型：chat / translate / summarize / explain / tutorial。
	// 存库而不是每次从前端带：模式是这个任务的属性（「这条对话是用来翻译的」），
	// 跟着任务走才不会切走再回来就变了。
	Mode string `json:"mode"`
	// Scene 这条对话的能力档：assistant（全开，写操作审批）/ readonly（只读）。
	//
	// 与 Mode 分成两个字段是有意的：Mode 回答「这条任务要 AI 干什么」，
	// Scene 回答「准它用多大能力」。挤在一个字段里的后果是「切到翻译模式」
	// 顺手把能不能停服务也改了。空串 = 老数据，读取时按 Mode 推导。
	Scene string `json:"scene"`
	// Skills 这条对话选中的技能名，JSON 数组字符串（`["translate"]`）。
	// 空串 = 从未选过 → 后端回落到 skills.json 的全局默认；`[]` = 明确「这条不用技能」。
	// 两者必须分得开，否则「我明明取消勾选了」和「我没动过」在库里长一个样子。
	Skills string `json:"skills"`
	// Permission 这条对话的执行权限：空 = 默认（敏感操作逐个确认），'full' = 完全访问。
	//
	// 绑在会话上而不是做成全局开关：完全访问是「这次我盯着它干活」的决定，
	// 一条对话开完就关；做成全局设置的结果是可预料的——某天忘了关，
	// 之后每条对话都在无人确认的情况下改文件、跑命令。
	Permission string `json:"permission"`
	// ProfileID 这条任务用哪个模型档案（ai_profiles 里的 id，不是模型名）。
	//
	// 存档案 id 而不是 model 字符串：两个档案可以指向同一个 model 但配不同的
	// baseURL / Key / 系统提示，只记名字会丢掉「用的哪家网关」。
	//
	// 空串 = 老数据或从未单独选过 → 回落到全局 ai_active_profile。这个回落必须
	// 保留：插件、SSH 屏显、摘要压缩这些没有模型选择器的入口，靠的就是全局值。
	ProfileID string `json:"profile_id"`
	// WorktreePath 这条任务独占的 git worktree 目录（绝对路径，空 = 没开工作区）。
	//
	// 开了之后 Cwd 会被指到这里：模型改的是工作区里的副本，原工程目录一个字节
	// 都不动。绑在会话上而不是做成全局开关——「这一步我不想它碰我的工作区」是
	// 针对某个任务的判断，一条任务干完就该结束。
	WorktreePath string `json:"worktree_path"`
	// WorktreeBranch 该工作区基于的分支（用户在下拉里选的那条）。
	WorktreeBranch string `json:"worktree_branch"`
	// Starred 星标：侧栏置顶收藏。单独一列而不是复用 space_id（自建「收藏」空间）：
	// 星标是横切属性 —— 一个任务可以既属于某空间又被星标，塞进空间就二选一了。
	// Unread 定时任务跑出来的会话默认未读，用户点开才清。
	// 只标记「有没有看过」，不改 updated_at（否则点开会把它顶到侧栏最前）。
	Unread bool `json:"unread"`
	// ScheduleID 产出这条会话的定时任务 id；手工会话为空。
	// 运行历史靠它反查「这次跑出了哪个会话」，也是将来「继续对话」的挂点。
	ScheduleID string `json:"schedule_id"`
	// Goal 这条对话当前在做什么（一句，取首条用户消息）。
	//
	// 为什么要存：中断之后要能一句话说清「上次在干什么」。只靠重新读全部消息
	// 推目标，既贵又不准——模型会按最近几条断章取义。
	Goal string `json:"goal"`
	// Plan 最近一次清单的完整 JSON（形状同 tools.PlanUpdate），空 = 从未规划过。
	// db 层不解析：清单的字段由 services/ai 定义，两边各自演进会打架。
	//
	// 单独一列而不是塞进 summary：清单是「还没做完的事」，要能被程序读出来
	// 拼进续跑提示；summary 是给人看的对话摘要，两者生命周期也不同。
	Plan string `json:"plan"`
	// PlanStatus running（还有未完成项）/ done（全打勾）/ ''（从未规划过）。
	// 与 Plan 分开存：判「要不要当续跑」只需要状态，不必每次都解析 JSON。
	PlanStatus string `json:"plan_status"`
	Starred    bool   `json:"starred"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// AIMessage AI 对话消息
//
// Images 为 JSON 数组字符串，元素形如 {"kind":"url","url":"https://..."} 或
// {"kind":"file","path":"ai/images/xxx.png","name":"shot.png"}（path 相对数据目录）。
// 只出现在 user 消息上：assistant 回复永远是纯文本。图片字节本身不放 DB——
// file 类落盘到数据目录，发送时按需重读；url 类只存链接。
//
// 后四个字段只在 assistant 消息上有值：这一次调用的模型与用量。
// 存到消息上而不是只放 ai_usage，是因为「回答下面那行小字」要能随消息一起
// 重新加载出来 —— 前端内存里的统计一刷新就没了。
type AIMessage struct {
	ID     string `json:"id"`
	ConvID string `json:"conv_id"`
	// RowID 是 SQLite 的隐式行号，**只读、不落库**（db:"-"）：分页游标要用它
	// （比 created_at 精确——同一条会话里两条消息可能落在同一秒）。写入路径不设它，
	// 排序与翻页一律以库里的真实 rowid 为准。
	RowID            int64  `json:"row_id,omitempty" db:"-"`
	Role             string `json:"role"`
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content"`
	// ReasoningRounds 每一轮工具调用的思考原文，JSON 数组：
	//   [{"round":1,"text":"..."},{"round":2,"text":"..."}]
	//
	// 为什么要单独存：ReasoningContent 是把多轮拼成的一段，界面只能把它挂在
	// 整条回复的顶部——十轮工具下来就是一坨几千字的东西。按轮拆开之后，
	// 每条调用旁边能显示「模型当时在想什么」。空串表示没有分轮信息（旧数据）。
	ReasoningRounds string `json:"reasoning_rounds"`
	Images          string `json:"images"`
	// AttachedFiles 用户主动插入的文件引用，JSON 数组：[{"name":"a.pdf","path":"D:/x/a.pdf"}]。
	// 只存元信息不存字节（粘贴/拖入的来源原文只在本次请求里展开进上下文）。
	// 与 Images 一样只出现在 user 消息上，用于刷新/重启后气泡里还能看到文件 chip。
	AttachedFiles    string `json:"attached_files"`
	Model            string `json:"model"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	CachedTokens     int    `json:"cached_tokens"`
	// EstimatedTokens 这条消息占多少上下文（估算，随写入时算好落库）。
	// 与 prompt/completion 那套**计费 token** 是两回事：那是上游实测，这是本地估算。
	// 上下文统计弹窗只 SUM 这一列，不再每次全量拉消息逐条算。
	EstimatedTokens int `json:"estimated_tokens"`
	// Stopped 这条助手回复是被用户中途打断的（内容是半截的），
	// 前端据此在气泡上标「已中断」，避免刷新后被当成完整回答。
	Stopped bool `json:"stopped"`
	// ToolCalls 这一条回复期间发生的工具调用，JSON 数组（结构由 services/ai 定义，
	// db 层不解析它——工具规格会随 MCP 面板演进，db 不该跟着改）。
	// 空串表示没调过工具；不写 "[]"，省掉绝大多数行的无意义字节。
	ToolCalls string `json:"tool_calls"`
	// ToolRounds 用了几轮工具调用（0 = 纯文本回答）。
	// 与「调用了几个工具」不同：一轮可以并发调多个，界面上「调了几轮」要看这个。
	ToolRounds int `json:"tool_rounds"`
	// Plan 这条回复自己的任务清单（plan_update 产出的完整 JSON，与
	// ai_conversations.plan 同形）。空串 = 这条回复没建过清单。
	// 会话级那份只有一份，重启后分不清是哪条回复创建的；消息级落一份，
	// 清单卡才能跟着创建它的回复走，而不是归到最后一条回答上。
	Plan string `json:"plan"`
	// Wire 这次提问里真正发给模型的工具对话原文，JSON 数组：
	//   [{"role":"assistant","tool_calls":[...]},{"role":"tool","tool_call_id":"...","content":"..."},...]
	//
	// 与 ToolCalls 是两回事：那个是给界面看的摘要（结果截到 2000 字），
	// 这个是给下一次请求做前缀缓存用的原文（与发出去的那份逐字节相同）。
	// 只保留最近一次提问，更早的清空——它是「重建历史」的原料，不是历史本身。
	// 不下发前端：单条上限十几万字，客户端投影不查这列，omitempty 让空值也不出现在 JSON。
	Wire string `json:"wire,omitempty"`
	// Skills 这条用户消息发出时真正挂上的技能名（JSON 数组字符串），空 = 没挂。
	// 只为了在聊天里标出「这条用到了哪个技能」——在此之前技能只存在于提示词里，
	// 模型读了 SKILL.md 也只留一条普通工具行，用户看不出自己选的技能生效没有。
	Skills string `json:"skills"`
	// Action 这条回复是一次性动作产出的（explain / translate / summarize / review），
	// 空串 = 普通对话。落库的意义：回放时能标出「这条是翻译」，也能统计用量；
	// 不落的话同一会话里翻译和对话在历史里毫无区别。
	Action    string `json:"action"`
	CreatedAt string `json:"created_at"`
}

func mapToAISpace(m map[string]interface{}) AISpace {
	return AISpace{
		ID:        str(m["id"]),
		Name:      str(m["name"]),
		Cwd:       str(m["cwd"]),
		Kind:      str(m["kind"]),
		TaskID:    str(m["task_id"]),
		CreatedAt: str(m["created_at"]),
		UpdatedAt: str(m["updated_at"]),
	}
}

func mapToAIConversation(m map[string]interface{}) AIConversation {
	c := AIConversation{
		ID:               str(m["id"]),
		Title:            str(m["title"]),
		Summary:          str(m["summary"]),
		PromptTokens:     integer(m["prompt_tokens"]),
		CompletionTokens: integer(m["completion_tokens"]),
		RequestCount:     integer(m["request_count"]),
		Model:            str(m["model"]),
		Cwd:              str(m["cwd"]),
		SpaceID:          str(m["space_id"]),
		Mode:             str(m["mode"]),
		Scene:            str(m["scene"]),
		Skills:           str(m["skills"]),
		Permission:       str(m["permission"]),
		ProfileID:        str(m["profile_id"]),
		WorktreePath:     str(m["worktree_path"]),
		WorktreeBranch:   str(m["worktree_branch"]),
		Starred:          integer(m["starred"]) == 1,
		Unread:           integer(m["unread"]) == 1,
		ScheduleID:       str(m["schedule_id"]),
		Goal:             str(m["goal"]),
		Plan:             str(m["plan"]),
		PlanStatus:       str(m["plan_status"]),
		CreatedAt:        str(m["created_at"]),
		UpdatedAt:        str(m["updated_at"]),
	}
	// 老库没有 mode 列时（升级前的行）这里会是空串。按 chat 处理而不是新增一次
	// 全表回填：空串在后端一律走「默认 chat」，效果等价，少一次迁移风险。
	if c.Mode == "" {
		c.Mode = "chat"
	}
	return c
}

// mapToAIMessage 解析全部列（含 wire / estimated_tokens / action），
// 只给上下文构建、分叉复制等内部路径用（见 ListAIMessagesForContext）。
func mapToAIMessage(m map[string]interface{}) AIMessage {
	return AIMessage{
		ID:               str(m["id"]),
		RowID:            int64(integer(m["row_id"])),
		ConvID:           str(m["conv_id"]),
		Role:             str(m["role"]),
		Content:          str(m["content"]),
		ReasoningContent: str(m["reasoning_content"]),
		ReasoningRounds:  str(m["reasoning_rounds"]),
		Action:           str(m["action"]),
		Images:           str(m["images"]),
		AttachedFiles:    str(m["attached_files"]),
		Model:            str(m["model"]),
		PromptTokens:     integer(m["prompt_tokens"]),
		CompletionTokens: integer(m["completion_tokens"]),
		CachedTokens:     integer(m["cached_tokens"]),
		EstimatedTokens:  integer(m["estimated_tokens"]),
		Stopped:          integer(m["stopped"]) != 0,
		ToolCalls:        str(m["tool_calls"]),
		ToolRounds:       integer(m["tool_rounds"]),
		Plan:             str(m["plan"]),
		Wire:             str(m["wire"]),
		Skills:           str(m["skills"]),
		CreatedAt:        str(m["created_at"]),
	}
}

// aiMessageFrontendCols 下发前端的消息列（显式列出）。
//
// 不通配 * 的原因：wire（工具对话原文，单条十几万字）与 estimated_tokens / action
// 前端都不消费，但 SELECT * 会把它们从 SQLite 读进 Go、再经 JSON 塞给 WebView，
// 长会话翻页一次就是几 MB 的无谓传输与常驻。分页 / 定位 / 编辑器全量接口统一走这里；
// 内部要 wire 的路径改用 ListAIMessagesForContext。
const aiMessageFrontendCols = `rowid AS row_id, id, conv_id, role, content, reasoning_content,
	reasoning_rounds, images, attached_files, model, prompt_tokens, completion_tokens,
	cached_tokens, stopped, tool_calls, tool_rounds, plan, skills, created_at`

// mapToAIMessageFrontend 解析裁剪列（见 aiMessageFrontendCols）。刻意不赋 Wire：
// 即使将来某条查询误带了 wire 列，下发对象里也不会把这份内部原文带出去。
func mapToAIMessageFrontend(m map[string]interface{}) AIMessage {
	return AIMessage{
		ID:               str(m["id"]),
		RowID:            int64(integer(m["row_id"])),
		ConvID:           str(m["conv_id"]),
		Role:             str(m["role"]),
		Content:          str(m["content"]),
		ReasoningContent: str(m["reasoning_content"]),
		ReasoningRounds:  str(m["reasoning_rounds"]),
		Images:           str(m["images"]),
		AttachedFiles:    str(m["attached_files"]),
		Model:            str(m["model"]),
		PromptTokens:     integer(m["prompt_tokens"]),
		CompletionTokens: integer(m["completion_tokens"]),
		CachedTokens:     integer(m["cached_tokens"]),
		Stopped:          integer(m["stopped"]) != 0,
		ToolCalls:        str(m["tool_calls"]),
		ToolRounds:       integer(m["tool_rounds"]),
		Plan:             str(m["plan"]),
		Skills:           str(m["skills"]),
		CreatedAt:        str(m["created_at"]),
	}
}

// ListAIConversations 会话列表（按更新时间倒序）
func (d *Database) ListAIConversations() ([]AIConversation, error) {
	rows, err := d.ListTableWhere("ai_conversations", "1=1 ORDER BY updated_at DESC, created_at DESC")
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToAIConversation), nil
}

// ListAIConversationsPage 会话列表分页（按更新时间倒序）。
// limit<=0 时用默认 50；offset<0 归零。与全量版共用排序，分页切换不会跳位。
func (d *Database) ListAIConversationsPage(limit, offset int) ([]AIConversation, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := d.Query(
		"SELECT * FROM ai_conversations ORDER BY updated_at DESC, created_at DESC LIMIT ? OFFSET ?",
		limit, offset)
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToAIConversation), nil
}

// SetAIConversationStar 设置/取消星标。
//
// 单独一个方法而不是复用 UpdateAIConversationMeta：后者「空串 = 不改」，
// 而星标是布尔量 —— 用空串/非空串表达会是另一种编码，两者混在一个签名里迟早出错。
func (d *Database) SetAIConversationStar(id string, starred bool) error {
	v := 0
	if starred {
		v = 1
	}
	// 不更新 updated_at：星标是「我怎么看这条任务」，不是对话内容变了。
	// 跟着刷新会让侧栏按更新时间排序时，取消星标的一条突然跳到最前面。
	return d.ExecuteParams(
		`UPDATE ai_conversations SET starred = ? WHERE id = ?`,
		[]interface{}{v, strings.TrimSpace(id)},
	)
}

// MarkAIScheduledConversation 把一次定时执行产出的会话标成未读并记下来源任务。
//
// 为什么是独立方法而不是让建会话时带上：runAgent 是 SSE 与子 agent 共用的执行核心，
// 让它为定时任务多带两个字段会把调度概念倒灌进 AI 引擎。跑完后按 convID 补一笔，
// 改动面只剩 db 层这一个方法。
// 与 SetAIConversationStar 同理，不更新 updated_at：定时会话按创建时间排即可，
// 标未读不该把它顶到列表最前。
func (d *Database) MarkAIScheduledConversation(convID, scheduleID string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET unread = 1, schedule_id = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(scheduleID), strings.TrimSpace(convID)},
	)
}

// SetAIConversationRead 用户点开会话时清未读。幂等，重复调无副作用。
func (d *Database) SetAIConversationRead(id string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET unread = 0 WHERE id = ? AND unread = 1`,
		[]interface{}{strings.TrimSpace(id)},
	)
}

// SetAIConversationSpace 把会话挂到指定空间下（幂等：已经挂对时不写库）。
//
// 定时任务续聊要用：用户可能把任务的空间删了，下一次执行会按原创建时间重建一个
// 新空间，而旧会话的 space_id 还指向那个已删空间 —— 它在侧栏里就再也找不到了
// （空间列表按 space_id 归组，悬挂的会话不会出现在任何组里，也不在「任务」组，
// 因为那一组只收 space_id 为空的）。执行时顺手归位，代价是一条 UPDATE。
func (d *Database) SetAIConversationSpace(convID, spaceID string) error {
	convID = strings.TrimSpace(convID)
	spaceID = strings.TrimSpace(spaceID)
	if convID == "" || spaceID == "" {
		return nil
	}
	return d.ExecuteParams(
		`UPDATE ai_conversations SET space_id = ? WHERE id = ? AND COALESCE(space_id, '') <> ?`,
		[]interface{}{spaceID, convID, spaceID},
	)
}

// ---- 定时任务专属空间 ----
//
// 一个 AI 定时任务 = 一个空间 + 一条会话：空间名是「任务名 · 创建时间」，
// 每次执行都把这一轮问答追加进同一条会话（上下文会自然延续，也方便回看）。
// 早期版本是「一个空间装所有任务」+「每次运行新开一条会话」，两边都容易看错：
// 前者让多个任务挤在一起，后者让同一个任务攒出一串同名会话。

// FindScheduledSpace 按任务 id 找它专属的空间；没有返回 (nil, nil)。
//
// QueryOne 在没有命中时返回 sql.ErrNoRows 而不是 nil，这里必须把它当「没有」：
// 当成错误往上抛会让 EnsureScheduledSpace 在「第一次建空间」这条唯一的主路径上
// 直接失败（日志里那条「建立定时任务空间失败：no rows in result set」就是它）。
func (d *Database) FindScheduledSpace(taskID string) (*AISpace, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, nil
	}
	row, err := d.QueryOne(
		`SELECT * FROM ai_spaces WHERE kind = 'schedule' AND task_id = ? ORDER BY created_at ASC LIMIT 1`,
		strings.TrimSpace(taskID),
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	s := mapToAISpace(row)
	return &s, nil
}

// EnsureScheduledSpace 幂等地拿到任务专属空间，不存在就按给定名字创建。
// 用 task_id 查而不是按名字查：用户可能给空间改过名，按名字查会再建一个重复的。
func (d *Database) EnsureScheduledSpace(taskID, name string) (*AISpace, error) {
	if sp, err := d.FindScheduledSpace(taskID); err != nil || sp != nil {
		return sp, err
	}
	// 升级兼容：早期版本所有 AI 任务共用一个叫「定时任务」的普通空间。
	// 直接按新规则另建一个，会让老记录留在旧空间、新记录进新空间，用户看到的
	// 就是「同一个任务有两处历史，还都只有一半」。若旧空间里只有这一个任务的
	// 会话，就原地认领成它的专属空间（改名 + 打标记），历史自然归位。
	if sp, err := d.adoptLegacyScheduledSpace(taskID, name); err != nil || sp != nil {
		return sp, err
	}
	s := &AISpace{
		ID:        newID(),
		Name:      strings.TrimSpace(name),
		Kind:      "schedule",
		TaskID:    strings.TrimSpace(taskID),
		CreatedAt: now(),
		UpdatedAt: now(),
	}
	if err := d.BulkInsert("ai_spaces", []map[string]interface{}{structToMap(s)}); err != nil {
		return nil, err
	}
	return s, nil
}

// adoptLegacyScheduledSpace 认领早期版本的共享「定时任务」空间。
// 只在「该空间下所有定时会话都来自同一个任务，且正是当前任务」时才动，
// 否则宁可新建——把别人的历史并到这个任务下比多一个空间更糟。
func (d *Database) adoptLegacyScheduledSpace(taskID, name string) (*AISpace, error) {
	row, err := d.QueryOne(
		`SELECT id FROM ai_spaces
		 WHERE name = '定时任务' AND kind = '' AND task_id = '' LIMIT 1`,
	)
	// 没有旧共享空间是最常见的正常情况（全新安装），不该被当成失败。
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	id := str(row["id"])
	owner, err := d.QueryOne(
		`SELECT COUNT(DISTINCT schedule_id) AS n, MIN(schedule_id) AS owner
		 FROM ai_conversations WHERE space_id = ? AND schedule_id <> ''`,
		id,
	)
	if err != nil || owner == nil || integer(owner["n"]) != 1 || str(owner["owner"]) != taskID {
		return nil, err
	}
	if err := d.ExecuteParams(
		`UPDATE ai_spaces SET kind = 'schedule', task_id = ?, name = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(taskID), strings.TrimSpace(name), now(), id},
	); err != nil {
		return nil, err
	}
	// 认领只负责空间归属；空间里那几条「每次运行一条」的老会话由调用方
	// 再调 MergeScheduledConversations 并成一条（见 services.ensureAllAISpaces）。
	return d.GetAISpace(id)
}

// FindScheduledConversation 取定时任务的主会话（最早那条）；没有返回 (nil, nil)。
//
// 「一个定时任务一条会话」是当前口径：每次执行追加到同一条会话里，
// 不再按次新建。首次执行时找不到 → 调用方新建，之后永远命中这一条。
func (d *Database) FindScheduledConversation(taskID string) (*AIConversation, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, nil
	}
	row, err := d.QueryOne(
		`SELECT * FROM ai_conversations
		 WHERE schedule_id = ? ORDER BY created_at ASC, rowid ASC LIMIT 1`,
		strings.TrimSpace(taskID),
	)
	if err != nil {
		// 首次执行时还没有会话：ErrNoRows 就是「没有」，交给调用方新建。
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	c := mapToAIConversation(row)
	return &c, nil
}

// MergeScheduledConversations 把同一任务历次执行留下的多条会话并成一条，返回保留的会话 id。
//
// 为什么要并：早期口径是「每次运行新开一条会话」，一个跑了几天的任务会在侧栏里
// 攒出一串同名兄弟，看上去像互不相干的多个子任务。改成「一个任务一条会话」之后，
// 存量数据必须收拢，否则同一条任务的老记录还在旧空间里散着。
//
// 保留最早那条（= 这个任务第一次运行，标题与上下文都是最初的），其余会话的消息
// 按原插入顺序搬过去再删空壳。ai_messages 有 ON DELETE CASCADE，所以必须先搬后删。
//
// 幂等：0 条或 1 条时直接返回，不产生任何写入。
func (d *Database) MergeScheduledConversations(taskID string) (string, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "", nil
	}
	rows, err := d.ListTableWhere("ai_conversations",
		"schedule_id = ? ORDER BY created_at ASC, rowid ASC", taskID)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", nil
	}
	keep := str(rows[0]["id"])
	if keep == "" {
		return "", nil
	}
	if len(rows) == 1 {
		return keep, nil
	}
	promptTokens, completionTokens, requests := 0, 0, 0
	// 未读取「任一条未读」：合并后只要有一条没看过，这条会话就该继续亮着点。
	unread := integer(rows[0]["unread"]) == 1
	lastAt := ""
	for _, r := range rows[1:] {
		id := str(r["id"])
		if id == "" || id == keep {
			continue
		}
		if err := d.ExecuteParams(
			`UPDATE ai_messages SET conv_id = ? WHERE conv_id = ?`,
			[]interface{}{keep, id},
		); err != nil {
			return keep, err
		}
		promptTokens += integer(r["prompt_tokens"])
		completionTokens += integer(r["completion_tokens"])
		requests += integer(r["request_count"])
		unread = unread || integer(r["unread"]) == 1
		if at := str(r["updated_at"]); at > lastAt {
			lastAt = at
		}
		if err := d.ExecuteParams(
			`DELETE FROM ai_conversations WHERE id = ?`,
			[]interface{}{id},
		); err != nil {
			return keep, err
		}
		// 运行历史里记的是「会话 <id> · 摘要」。会话被并掉之后那个 id 就不存在了，
		// 点「查看会话」会跳到空处。把历史里的旧 id 一并换成保留的那条，
		// 历史记录本身（时间、状态、摘要）一个字都不动。
		oldRef := "会话 " + id + " · "
		if err := d.ExecuteParams(
			`UPDATE schedule_runs SET result = REPLACE(result, ?, ?) WHERE result LIKE ?`,
			[]interface{}{oldRef, "会话 " + keep + " · ", "%" + oldRef + "%"},
		); err != nil {
			return keep, err
		}
	}
	// 用量与请求数按「并进来的部分」累加：列表里那条 token 数不能因为合并凭空变小。
	// updated_at 取并进来的最大值，让这条会话仍停在它实际最后活跃的位置。
	if lastAt == "" {
		lastAt = now()
	}
	if err := d.ExecuteParams(
		`UPDATE ai_conversations
		 SET prompt_tokens = prompt_tokens + ?, completion_tokens = completion_tokens + ?,
		     request_count = request_count + ?, unread = ?, updated_at = ?
		 WHERE id = ?`,
		[]interface{}{promptTokens, completionTokens, requests, b2i(unread), lastAt, keep},
	); err != nil {
		return keep, err
	}
	return keep, nil
}

// SyncScheduledSpaceName 任务改名时同步空间名前缀，但只在空间名仍是旧自动名时改。
// 用户手动改过空间名的话不能被悄悄覆盖——这是「改名等于被撤销」的那类坑。
func (d *Database) SyncScheduledSpaceName(taskID, oldName, newName string) error {
	return d.ExecuteParams(
		`UPDATE ai_spaces SET name = ?, updated_at = ?
		 WHERE kind = 'schedule' AND task_id = ? AND name = ?`,
		[]interface{}{strings.TrimSpace(newName), now(), strings.TrimSpace(taskID), strings.TrimSpace(oldName)},
	)
}

// ---- 空间 ----

// ListAISpaces 全部空间（按更新时间倒序）。
//
// 多带一个 task_alive 子查询：定时任务的专属空间在任务被删后仍留着历史，
// 前端要据此把「立即运行」按钮藏掉，否则点下去只会得到「任务不存在」。
// 用 EXISTS 而不是 JOIN：普通空间 task_id 为空，JOIN 条件写不好会掉行。
func (d *Database) ListAISpaces() ([]AISpace, error) {
	rows, err := d.Query(
		`SELECT s.*, (SELECT COUNT(1) FROM scheduled_tasks t WHERE t.id = s.task_id) AS task_alive
		 FROM ai_spaces s
		 ORDER BY s.updated_at DESC, s.created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	out := make([]AISpace, 0, len(rows))
	for _, r := range rows {
		sp := mapToAISpace(r)
		if sp.Kind == "schedule" && sp.TaskID != "" && integer(r["task_alive"]) == 0 {
			sp.TaskGone = true
		}
		out = append(out, sp)
	}
	return out, nil
}

// GetAISpace 读取单个空间
func (d *Database) GetAISpace(id string) (*AISpace, error) {
	row, err := d.QueryOne("SELECT * FROM ai_spaces WHERE id = ?", id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("空间不存在")
	}
	s := mapToAISpace(row)
	return &s, nil
}

// AIWorkDirs 返回 AI 空间与会话绑定过的全部工作目录（去重、非空）。
//
// 为什么让 fsguard 用它：空间目录、新建任务时临时挑的文件夹都不会进快捷项，
// 但「在界面上亲手选一个目录」和「加一个快捷项」是同等强度的授权意图。
// 不补这一条会出现最费解的状态——AI 能把文件写进空间目录（写路径带会话 cwd），
// 却预览不了自己刚写的文件（预览只查白名单，不带 cwd）。
//
// 只取 cwd 一列而不是 ListAISpaces/ListAIConversations：后者把整行拉出来，
// 每次判路径都要扫两张表的全部列，纯属浪费。
func (d *Database) AIWorkDirs() []string {
	out := make([]string, 0, 16)
	seen := map[string]bool{}
	for _, q := range []string{
		`SELECT DISTINCT cwd FROM ai_spaces WHERE cwd IS NOT NULL AND TRIM(cwd) <> ''`,
		`SELECT DISTINCT cwd FROM ai_conversations WHERE cwd IS NOT NULL AND TRIM(cwd) <> ''`,
	} {
		rows, err := d.Query(q)
		if err != nil {
			continue
		}
		for _, r := range rows {
			cwd := strings.TrimSpace(str(r["cwd"]))
			if cwd == "" {
				continue
			}
			key := cwd
			if runtime.GOOS == "windows" {
				key = strings.ToLower(cwd)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, cwd)
		}
	}
	return out
}

// FindAISpaceByCwd 按目录找空间（同一目录不该建出两个空间）。
// 目录比较前统一 Clean + 小写（Windows 不区分大小写），否则「D:\pp\quickdock」
// 与「d:/pp/quickdock」会被判成两个目录，用户每换一种写法就多一个空空间。
func (d *Database) FindAISpaceByCwd(cwd string) (*AISpace, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return nil, nil
	}
	list, err := d.ListAISpaces()
	if err != nil {
		return nil, err
	}
	want := strings.ToLower(filepath.Clean(cwd))
	for i := range list {
		if strings.ToLower(filepath.Clean(list[i].Cwd)) == want {
			s := list[i]
			return &s, nil
		}
	}
	return nil, nil
}

// CreateAISpace 新建空间（cwd 必填：没有目录的空间只是个文件夹分组，
// 那是 notes 的活，不该在这里重复造）。
func (d *Database) CreateAISpace(name, cwd string) (*AISpace, error) {
	s := &AISpace{
		ID:        newID(),
		Name:      strings.TrimSpace(name),
		Cwd:       strings.TrimSpace(cwd),
		CreatedAt: now(),
		UpdatedAt: now(),
	}
	if s.Name == "" {
		s.Name = filepath.Base(s.Cwd)
	}
	if err := d.BulkInsert("ai_spaces", []map[string]interface{}{structToMap(s)}); err != nil {
		return nil, err
	}
	return s, nil
}

// UpdateAISpaceMeta 改空间名 / 绑定目录（空字段表示不更新）。
//
// 与会话的 UpdateAIConversationMeta 同构：刻意保持一致的「空串 = 不改」约定，
// 两个入口各写一套语义是最容易记反的那种不一致。
func (d *Database) UpdateAISpaceMeta(id, name, cwd string) error {
	sets := []string{}
	args := []interface{}{}
	if name != "" {
		sets = append(sets, "name = ?")
		args = append(args, name)
	}
	if cwd != "" {
		sets = append(sets, "cwd = ?")
		args = append(args, cwd)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now(), id)
	return d.ExecuteParams("UPDATE ai_spaces SET "+strings.Join(sets, ", ")+" WHERE id = ?", args)
}

// ListAIConversationsInSpace 某空间下的全部任务
func (d *Database) ListAIConversationsInSpace(spaceID string) ([]AIConversation, error) {
	rows, err := d.ListTableWhere("ai_conversations", "space_id = ? ORDER BY updated_at DESC", spaceID)
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToAIConversation), nil
}

// ---- 任务（会话）----

// NewAIConversation 新建任务的参数。
//
// 用结构体而不是继续往 CreateAIConversation 上加位置参数：加上 mode/spaceID/cwd
// 之后已经有四个 string 了，调用点会变成一长串难以核对的实参，而它们的类型
// 全都相同 —— 传错顺序编译器一声不响，出错的表现只是「这条对话的模式不对」。
type NewAIConversation struct {
	Title string
	Mode  string // 空 = chat
	// Scene 能力档（空 = 按 mode 推导）。落地页可以先把「只读」选好再发第一句，
	// 那条路径只有建会话能记录。
	Scene   string
	SpaceID string // 空 = 普通任务
	Cwd     string // 空 = 未绑定（空间任务会回退到空间目录）
	// Skills 创建时就选中的技能名（JSON 数组字符串，空 = 没选过 → 全局默认）。
	// 与 mode 同理：技能选择是这条任务的属性，随创建一起落库，
	// 不然「在落地页选好技能再发第一句」这条路径就丢了选择。
	Skills string
	// Permission 创建时的执行权限（空 = 默认，'full' = 完全访问）。
	// 与 skills 同理：用户可能在落地页就把权限切成完全访问再发第一句，
	// 那条路径只有建会话能记录。
	Permission string
	// ProfileID 落地页选好模型再发第一句时，随建会话一起落库。
	// 少了这一步，用户在输入框里刚切的模型要等第二句才生效。
	ProfileID string
	// WorktreePath / WorktreeBranch 建会话时就开好隔离工作区（落地页勾了 Worktree
	// 再发第一句）。空 = 不开；两列随创建落库，后续轮次读会话即可复用同一个工作区。
	WorktreePath   string
	WorktreeBranch string
}

// CreateAIConversation 新建任务
func (d *Database) CreateAIConversation(in NewAIConversation) (*AIConversation, error) {
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = "chat"
	}
	c := &AIConversation{
		ID:             newID(),
		Title:          strings.TrimSpace(in.Title),
		Mode:           mode,
		Scene:          strings.TrimSpace(in.Scene),
		SpaceID:        strings.TrimSpace(in.SpaceID),
		Cwd:            strings.TrimSpace(in.Cwd),
		Skills:         strings.TrimSpace(in.Skills),
		Permission:     strings.TrimSpace(in.Permission),
		ProfileID:      strings.TrimSpace(in.ProfileID),
		WorktreePath:   strings.TrimSpace(in.WorktreePath),
		WorktreeBranch: strings.TrimSpace(in.WorktreeBranch),
		CreatedAt:      now(),
		UpdatedAt:      now(),
	}
	if err := d.BulkInsert("ai_conversations", []map[string]interface{}{structToMap(c)}); err != nil {
		return nil, err
	}
	return c, nil
}

// ForkAIConversation 从一条会话的指定消息处分叉出新会话。
//
// 语义：把源会话从开头到 upToMessageID（含）的消息复制进一条新会话，
// 新会话继承源会话的目录/模式/技能/权限/档案/计划/目标，但用量统计清零
// （消息上各轮的用量原样保留，「回答下面那行小字」不丢）。
// 典型用途：AI 跑偏了，从某个还健康的回答分一条支线重问，而不必重发
// 前面的全部上下文，也不污染原会话。
//
// 返回新会话与复制的消息条数；upToMessageID 不在该会话里时报错。
// 新消息 ID 全部重新分配：两条会话各自演进，消息 id 语义上是「这条会话里的
// 消息」，共享 id 会让按 id 的操作（wire 定位、审批记录）串台。
func (d *Database) ForkAIConversation(srcConvID, upToMessageID string) (*AIConversation, int, error) {
	src, err := d.GetAIConversation(srcConvID)
	if err != nil {
		return nil, 0, err
	}
	msgs, err := d.ListAIMessagesForContext(srcConvID)
	if err != nil {
		return nil, 0, err
	}
	cut := -1
	for i, m := range msgs {
		if m.ID == upToMessageID {
			cut = i
			break
		}
	}
	if cut < 0 {
		return nil, 0, fmt.Errorf("分叉点消息不在该会话中")
	}
	keep := msgs[:cut+1]

	title := strings.TrimSpace(src.Title)
	if title == "" {
		title = "分叉会话"
	} else {
		title = "分叉·" + title
		// 标题列宽有限，加上前缀后按原会话标题口径截断（与定时任务同一上限）。
		if r := []rune(title); len(r) > 60 {
			title = string(r[:60]) + "…"
		}
	}
	nc, err := d.CreateAIConversation(NewAIConversation{
		Title:      title,
		Mode:       src.Mode,
		Scene:      src.Scene,
		SpaceID:    src.SpaceID,
		Cwd:        src.Cwd,
		Skills:     src.Skills,
		Permission: src.Permission,
		ProfileID:  src.ProfileID,
	})
	if err != nil {
		return nil, 0, err
	}
	// 计划与目标不在 NewAIConversation 里（创建入口收不到），分叉后单独回填：
	// 它们描述的是「这条分支此刻的状态」，带上它们分支才能无缝续聊。
	if src.Goal != "" || src.Plan != "" || src.PlanStatus != "" {
		if err := d.ExecuteParams(
			`UPDATE ai_conversations SET goal = ?, plan = ?, plan_status = ? WHERE id = ?`,
			[]interface{}{src.Goal, src.Plan, src.PlanStatus, nc.ID},
		); err != nil {
			return nil, 0, err
		}
	}

	rows := make([]map[string]interface{}, 0, len(keep))
	for i := range keep {
		m := keep[i]
		cp := m
		cp.ID = newID()
		cp.ConvID = nc.ID
		// 用量统计清零是会话层面的（prompt_tokens 等），消息上的原样保留。
		rows = append(rows, structToMap(&cp))
	}
	if len(rows) > 0 {
		if err := d.BulkInsert("ai_messages", rows); err != nil {
			return nil, 0, err
		}
	}
	return nc, len(rows), nil
}

// TouchAIConversation 推进会话的更新时间。
//
// 给「外部写入方」用：SSH 助手这类能力自己往 ai_messages 里写问答，
// 但侧栏按 updated_at 排序，不推时间的话刚问过的任务会一直沉在列表底部。
// 只改时间、不碰其它字段——调用方并不拥有这条任务，无权改它的标题/空间/模式。
func (d *Database) TouchAIConversation(id string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	return d.ExecuteParams(
		`UPDATE ai_conversations SET updated_at = ? WHERE id = ?`,
		[]interface{}{now(), strings.TrimSpace(id)},
	)
}

// SetAIConversationMode 改任务的模式（创建后仍允许改：用户可能开错了类型）。
func (d *Database) SetAIConversationMode(id, mode string) error {
	if strings.TrimSpace(mode) == "" {
		mode = "chat"
	}
	return d.ExecuteParams(
		`UPDATE ai_conversations SET mode = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(mode), now(), strings.TrimSpace(id)},
	)
}

// SetAIConversationScene 改一条对话的能力档（assistant / readonly）。
//
// 与 Mode 分开的写入通道：用户可能在对话中途才决定「这条只让它看、别动手」，
// 而 mode 是任务模板，改它会把提示词也一起换掉。
func (d *Database) SetAIConversationScene(id, scene string) error {
	scene = strings.TrimSpace(scene)
	if scene != "assistant" && scene != "readonly" {
		scene = ""
	}
	return d.ExecuteParams(
		`UPDATE ai_conversations SET scene = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{scene, now(), strings.TrimSpace(id)},
	)
}

// GetAIConversation 读取单个会话
func (d *Database) GetAIConversation(id string) (*AIConversation, error) {
	row, err := d.QueryOne("SELECT * FROM ai_conversations WHERE id = ?", id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("会话不存在")
	}
	c := mapToAIConversation(row)
	return &c, nil
}

// DeleteAIConversation 硬删除（不进回收站）。
//
// 只给「系统自己发起的清理」用（例如恢复回收站时要先清掉同名残留）。
// 用户主动删除一律走 DeleteAIConversationToRecycle —— 见 tombstone.go 的动机说明。
func (d *Database) DeleteAIConversation(id string) error {
	if err := d.ExecuteParams("DELETE FROM ai_messages WHERE conv_id = ?", []interface{}{id}); err != nil {
		return err
	}
	// 编排运行轨迹随会话一起删（节点与事件由外键 ON DELETE CASCADE 带走）。
	// 不进回收站：run 树是排障用的执行轨迹，恢复一条对话不该连带恢复
	// 半年前那次失败的执行过程——那既不是用户内容，也可能已经和当前代码不符。
	if err := d.DeleteAgentRunsForConv(id); err != nil {
		return err
	}
	return d.ExecuteParams("DELETE FROM ai_conversations WHERE id = ?", []interface{}{id})
}

// DeleteAIConversationToRecycle 用户主动删除任务：先拍墓碑再真删。
//
// 一条任务里攒着的是几十轮对话，误删等于丢掉一整段上下文；而它不像笔记那样
// 能被「再写一遍」替代。走项目/集合/定时任务同一套 tombstone 机制，
// 「设置 → 历史 → 回收站」里一键恢复。
//
// 消息一并入墓碑：只恢复一个空会话等于什么都没恢复——用户要的是那几轮对话，
// 不是一行标题。消息行数可能成百上千，但都是纯文本，拍进 payload 的代价可以接受。
func (d *Database) DeleteAIConversationToRecycle(id string) error {
	rows := map[string][]map[string]interface{}{}
	d.mu.RLock()
	conv, cerr := captureRows(d.conn, "ai_conversations", "id = ?", id)
	if cerr == nil {
		msgs, merr := captureRows(d.conn, "ai_messages", "conv_id = ?", id)
		if merr == nil {
			rows["ai_messages"] = msgs
		}
		rows["ai_conversations"] = conv
	}
	d.mu.RUnlock()
	if cerr != nil {
		return cerr
	}
	if len(conv) == 0 {
		return d.DeleteAIConversation(id)
	}
	label := rowLabel(conv[0])
	if label == "" {
		// ai_conversations 没有 name 列，rowLabel 取不到值；标题是它真正的展示名。
		if t, ok := conv[0]["title"].(string); ok && t != "" {
			label = t
		} else {
			label = id
		}
	}
	if err := d.AddTombstone(RecycleAITask, id, label, rows); err != nil {
		return err
	}
	return d.DeleteAIConversation(id)
}

// DeleteAISpaceToRecycle 用户主动删除空间：连它下面的全部任务与消息一起进回收站。
//
// 只拍容器不拍内容会让「恢复空间」变成「恢复一个空文件夹」——比误删更难看。
// 因此载荷里带上空间行、其下所有会话行，以及这些会话的全部消息行；
// restoreOrder 保证恢复时按 空间 → 会话 → 消息 的顺序写回，不会撞外键。
func (d *Database) DeleteAISpaceToRecycle(id string) error {
	rows := map[string][]map[string]interface{}{}
	d.mu.RLock()
	space, serr := captureRows(d.conn, "ai_spaces", "id = ?", id)
	var convs []map[string]interface{}
	if serr == nil {
		convs, _ = captureRows(d.conn, "ai_conversations", "space_id = ?", id)
	}
	d.mu.RUnlock()
	if serr != nil {
		return serr
	}
	if len(space) == 0 {
		return d.DeleteAISpace(id)
	}
	rows["ai_spaces"] = space
	msgRows := []map[string]interface{}{}
	for _, c := range convs {
		cid, _ := c["id"].(string)
		if cid == "" {
			continue
		}
		d.mu.RLock()
		msgs, err := captureRows(d.conn, "ai_messages", "conv_id = ?", cid)
		d.mu.RUnlock()
		if err != nil {
			return err
		}
		msgRows = append(msgRows, msgs...)
	}
	rows["ai_conversations"] = convs
	rows["ai_messages"] = msgRows

	label := rowLabel(space[0])
	if label == "" {
		label = id
	}
	if err := d.AddTombstone(RecycleAISpace, id, label, rows); err != nil {
		return err
	}
	// 任务与消息要真删：它们已经在墓碑里了，留着的副本会在恢复时被 upsert 覆盖，
	// 而「删了空间却发现侧栏还挂着那些任务」是最让人困惑的一种界面。
	// 这里不能用 DeleteAISpace —— 那条路是把任务降级为普通任务保留下来。
	for _, c := range convs {
		cid, _ := c["id"].(string)
		if cid == "" {
			continue
		}
		if err := d.DeleteAIConversation(cid); err != nil {
			return err
		}
	}
	return d.ExecuteParams("DELETE FROM ai_spaces WHERE id = ?", []interface{}{id})
}

// DeleteAISpace 解散空间：删掉空间本身，其下任务降级为普通任务而不是一起删掉。
//
// 与 DeleteAISpaceToRecycle 的区别是任务去留：用户看到的删除入口一律走回收站
// （连任务一起走），这条留给「只是不想再分组了」的场景——它不进回收站，
// 因为任务都还在，没有可恢复的东西。
func (d *Database) DeleteAISpace(id string) error {
	if err := d.ExecuteParams(
		`UPDATE ai_conversations SET space_id = '', updated_at = ? WHERE space_id = ?`,
		[]interface{}{now(), id}); err != nil {
		return err
	}
	return d.ExecuteParams("DELETE FROM ai_spaces WHERE id = ?", []interface{}{id})
}

// SetAIConversationCwd 设置（或清空）这个会话绑定的工作目录。
//
// 单独一个方法而不是塞进 UpdateAIConversationMeta：那个用空串表示「这个字段不更新」，
// 而这里的空串是一个有意义的取值——解绑。语义冲突，不能共用一个入参。
func (d *Database) SetAIConversationCwd(id, cwd string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET cwd = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(cwd), now(), strings.TrimSpace(id)},
	)
}

// SetAIConversationSkills 写这条对话选中的技能（JSON 数组字符串）。
//
// 与 SetAIConversationCwd 同一个理由单独开一个方法：空串在这里是有意义的取值
// （「从未选过 → 用全局默认」），不能塞进「空串 = 不更新」的通用更新里。
func (d *Database) SetAIConversationSkills(id, skillsJSON string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET skills = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(skillsJSON), now(), strings.TrimSpace(id)},
	)
}

// SetAIConversationPlan 写这条对话的任务清单与它的状态（WP17）。
//
// 刻意不推进 updated_at：清单每完成一步都会重写一次，跟着刷新会把会话一直顶在
// 侧栏最前（用户只是让它干活，并没有「新消息」）。排序看消息时间，不看清单。
//
// planJSON 原样存（形状由 services/ai 定义），db 层不解析——理由同 ai_messages.tool_calls。
func (d *Database) SetAIConversationPlan(id, planJSON, status string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET plan = ?, plan_status = ? WHERE id = ?`,
		[]interface{}{planJSON, strings.TrimSpace(status), strings.TrimSpace(id)},
	)
}

// SetAIConversationGoal 写这条对话的当前目标（一句话）。同样不动 updated_at。
func (d *Database) SetAIConversationGoal(id, goal string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET goal = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(goal), strings.TrimSpace(id)},
	)
}

// SetAIConversationPermission 改这条对话的执行权限（空 = 默认，'full' = 完全访问）。
//
// 和 SetAIConversationCwd 一样单独一个方法：空串是有效取值（回到默认权限），
// 而 UpdateAIConversationMeta 用空串表示「这个字段不更新」，语义冲突。
func (d *Database) SetAIConversationPermission(id, permission string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET permission = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(permission), now(), strings.TrimSpace(id)},
	)
}

// SetAIConversationProfile 记下这条任务选中的模型档案。
//
// 同样单独一个方法：空串是有效取值（「回到全局默认」），不能走
// UpdateAIConversationMeta 里「空串 = 不更新」的口径。
func (d *Database) SetAIConversationProfile(id, profileID string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET profile_id = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(profileID), now(), strings.TrimSpace(id)},
	)
}

// SetAIConversationWorktree 设置 / 清空这条任务的隔离工作区（路径 + 基于的分支）。
//
// 与 SetAIConversationCwd 同样单独一个方法：空串是有效取值（关掉工作区），
// 塞进「空串 = 不更新」的通用更新里就再也关不掉了。
func (d *Database) SetAIConversationWorktree(id, path, branch string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET worktree_path = ?, worktree_branch = ?, updated_at = ? WHERE id = ?`,
		[]interface{}{strings.TrimSpace(path), strings.TrimSpace(branch), now(), strings.TrimSpace(id)},
	)
}

// UpdateAIConversationTitleIf 仅当标题仍等于 oldTitle 时才改成 newTitle。
//
// 给异步起标题用（CAS）：回答结束后后台算出的标题要回来覆盖临时占位，
// 但这一轮里用户可能已经手动改名、定时任务也可能写入了任务名——
// 那些更权威，不能被迟到的异步结果顶掉。返回 nil 不代表一定改了（条件不满足
// 时是 0 行更新），调用方要确认生效需自己回读。
func (d *Database) UpdateAIConversationTitleIf(id, oldTitle, newTitle string) error {
	return d.ExecuteParams(
		`UPDATE ai_conversations SET title = ? WHERE id = ? AND title = ?`,
		[]interface{}{strings.TrimSpace(newTitle), strings.TrimSpace(id), strings.TrimSpace(oldTitle)},
	)
}

// UpdateAIConversationMeta 更新标题/摘要/更新时间（空字段表示不更新）
func (d *Database) UpdateAIConversationMeta(id, title, summary string) error {
	sets := []string{}
	args := []interface{}{}
	if title != "" {
		sets = append(sets, "title = ?")
		args = append(args, title)
	}
	if summary != "" {
		sets = append(sets, "summary = ?")
		args = append(args, summary)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now())
	args = append(args, id)
	sql := "UPDATE ai_conversations SET " + strings.Join(sets, ", ") + " WHERE id = ?"
	return d.ExecuteParams(sql, args)
}

// RecordAIUsage 记录一次模型调用的用量明细（ai_usage 一行）。
//
// 只写明细、不动会话上的累加列，两者分开是有意为之：
// 生成标题 / 压缩摘要也是模型调用（要花钱、要进统计），但它们不属于
// 「这个对话里的一问一答」。早期把两者混在一起累加，对话列表里的 token
// 就会比「各条回复下面那些数字之和」大出一截 —— 用户一眼就看出不对。
// 累加交给 AddAIConversationUsage，由调用方决定这次算不算一轮问答。
//
// convID 为空表示这次调用不属于任何对话（SSH 面板 / 剪贴板 / 笔记 / 插件的一次性调用）。
func (d *Database) RecordAIUsage(convID, model, kind string, u TokenUsage) error {
	return d.RecordAIUsageScoped(convID, "", "", model, kind, u)
}

// RecordAIUsageScoped 同 RecordAIUsage，额外带上编排维度（runID / nodeID）。
//
// 为什么要独立方法而不是给 RecordAIUsage 加两个参数：后者有十几处调用点，
// 全都要传两个空串——噪音大且容易传错位（都是 string，编译器不拦）。
// 编排外的调用保持原样，只有编排器那条路径需要指明「这笔钱算谁的」。
func (d *Database) RecordAIUsageScoped(convID, runID, nodeID, model, kind string, u TokenUsage) error {
	if u.Empty() {
		return nil
	}
	if strings.TrimSpace(kind) == "" {
		kind = "chat"
	}
	return d.ExecuteParams(
		`INSERT INTO ai_usage (id, conv_id, run_id, node_id, model, kind, prompt_tokens, completion_tokens, cached_tokens, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		[]interface{}{newID(), strings.TrimSpace(convID), strings.TrimSpace(runID), strings.TrimSpace(nodeID),
			strings.TrimSpace(model), kind, u.Prompt, u.Completion, u.Cached, now()},
	)
}

// SetAIMessageWire 写入某条助手回复对应的「工具对话原文」（见 AIMessage.Wire）。
//
// 单独一个入口而不是塞进 SaveAssistantTurn：wire 要等整次 run 结束、所有工具轮
// 都跑完才拼得出来，而消息是在收尾时落库的——两者时刻不同。也正因为只在结束时
// 写一次，中途插话切出来的多条回复里只有最后一条会带 wire（下次重建历史时也只
// 需要还原这一条，更早的已经被压缩/摘要，还原了也用不上）。
func (d *Database) SetAIMessageWire(messageID, wire string) error {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil
	}
	// wire 是上下文占用的大头（能占一条回复的九成），写入时同步重算估算值，
	// 否则统计弹窗读到的落库值会长期偏低。
	rows, err := d.Query(`SELECT content, images FROM ai_messages WHERE id = ?`, messageID)
	if err == nil && len(rows) > 0 {
		content, _ := rows[0]["content"].(string)
		images, _ := rows[0]["images"].(string)
		est := aiutil.EstimateMessageTokens(content, wire, storedImageCount(images))
		return d.ExecuteParams(`UPDATE ai_messages SET wire = ?, estimated_tokens = ? WHERE id = ?`,
			[]interface{}{wire, est, messageID})
	}
	return d.ExecuteParams(`UPDATE ai_messages SET wire = ? WHERE id = ?`, []interface{}{wire, messageID})
}

// SetAIMessagePlan 把任务清单 JSON 落到某条助手回复上（见 AIMessage.Plan）。
// messageID 为空时静默跳过：清单挂在「创建它的那条回复」上，那条没落库
// （如 Fresh/计划模式）就没有落点，不能因此报错。
func (d *Database) SetAIMessagePlan(messageID, planJSON string) error {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return nil
	}
	return d.ExecuteParams(`UPDATE ai_messages SET plan = ? WHERE id = ?`, []interface{}{planJSON, messageID})
}

// ClearAIMessageWires 清空某会话里除 keepID 之外所有消息的 wire。
//
// 「只留最近一条」的旧策略：wire 存的是与「发给模型的原文」逐字节相同的一份，
// 一次提问几十 KB，全留着库体积随提问次数线性增长。会话级保真重放（见
// services/ai 的 buildAIMessages）之后改用 TrimAIConversationWires 按总预算裁，
// 不再无条件清——但保留这个入口：快照回滚等场景仍可能要整段清空。
func (d *Database) ClearAIMessageWires(convID, keepID string) error {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return nil
	}
	return d.ExecuteParams(
		`UPDATE ai_messages SET wire = '' WHERE conv_id = ? AND id <> ? AND wire <> ''`,
		[]interface{}{convID, keepID},
	)
}

// TrimAIConversationWires 把某会话的 wire 总量裁到 maxTotalRunes 字以内。
//
// 为什么要留所有 wire：重建历史时每条带 wire 的助手回复都能与「当时真实发出的
// 请求」逐字节对齐，前缀缓存才能跨提问连续命中——只留最近一条时，第二次追问
// 起前缀就从更早的助手消息开始分叉，之前的整段历史全按全价重算。
//
// 为什么又要裁：一条 wire 最多 160K 字（aiWireMaxRune），几十次提问不裁就是
// 几 MB。裁的策略是**从最老的开始丢**：最老的提问对应的原文大概率已经被摘要
// 压缩挤出上下文，丢了它只影响很早那段的重放对齐；keepID（最新一条）不丢。
//
// 返回实际清掉的条数：调用方要据此告知用户（「已清理 N 条更早的上下文记录」）。
// 静默丢 wire 会让人在长会话里莫名其妙地丢掉缓存命中与重放能力。
func (d *Database) TrimAIConversationWires(convID, keepID string, maxTotalRunes int) (int, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" || maxTotalRunes <= 0 {
		return 0, nil
	}
	rows, err := d.Query(
		`SELECT id, LENGTH(wire) AS n, content, images FROM ai_messages WHERE conv_id = ? AND wire <> '' ORDER BY rowid ASC`,
		convID)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, r := range rows {
		if v, ok := r["n"].(int64); ok {
			total += int(v)
		}
	}
	if total <= maxTotalRunes {
		return 0, nil
	}
	dropped := 0
	for _, r := range rows {
		if total <= maxTotalRunes {
			break
		}
		id, _ := r["id"].(string)
		if id == "" || id == keepID {
			continue
		}
		// wire 没了，这条消息的上下文占用也要跟着降回去。
		content, _ := r["content"].(string)
		images, _ := r["images"].(string)
		est := aiutil.EstimateMessageTokens(content, "", storedImageCount(images))
		if err := d.ExecuteParams(`UPDATE ai_messages SET wire = '', estimated_tokens = ? WHERE id = ?`,
			[]interface{}{est, id}); err != nil {
			return dropped, err
		}
		dropped++
		if v, ok := r["n"].(int64); ok {
			total -= int(v)
		}
	}
	return dropped, nil
}

// AddAIMessageUsage 把一次额外调用（记忆整理）的用量并进某条回复。
//
// 为什么并进消息行：输入框下方的 token 用量是前端把消息行的 prompt/completion
// 加起来的（AIPage.vue 的 statusPills），单开一列或一张表，那个数字就永远不含
// 记忆整理的开销——用户看着「我就问了几句怎么花了这么多」也解释不清。
// 语义上也说得通：这条回复连带它触发的记忆整理一共花了多少。
//
// ai_usage 明细仍然按真实模型记一行（kind=memory），成本报表与按模型统计不受影响；
// 这里只改「这条回复的 token 数」。代价是消息卡片下方的估算费用会把记忆调用也按
// 聊天模型的单价算一遍（配了廉价档时会略高）——精确花费看用量面板的 ai_usage 明细。
func (d *Database) AddAIMessageUsage(messageID string, u TokenUsage) (bool, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" || u.Empty() {
		return false, nil
	}
	// 必须看影响行数：消息行可能已经不在（会话被删、生成中途被打断没落库、
	// 快照回滚）。只当成功的话，调用方会照常往前端推一条「用量 +N」的事件，
	// 用户看到数字变了、刷新又变回去——像是账算错了。
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.conn.Exec(
		`UPDATE ai_messages SET prompt_tokens = prompt_tokens + ?, completion_tokens = completion_tokens + ?,
		        cached_tokens = cached_tokens + ? WHERE id = ?`,
		u.Prompt, u.Completion, u.Cached, messageID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// SumAIUsageByRun 按 run 汇总成本（供编排器做预算控制与事后归集）。
//
// 只汇总该 run 的行：编排外的一次性调用（标题生成、SSH 面板问答）run_id 为空，
// 不会串进来，所以「本次编排花了多少」不会被别处的开销污染。
func (d *Database) SumAIUsageByRun(runID string) (TokenUsage, error) {
	var u TokenUsage
	if strings.TrimSpace(runID) == "" {
		return u, nil
	}
	// 必须给聚合列起别名：QueryOne 返回的是 map，无别名的表达式列名不可预测。
	row, err := d.QueryOne(
		`SELECT COALESCE(SUM(prompt_tokens), 0) AS p,
		        COALESCE(SUM(completion_tokens), 0) AS c,
		        COALESCE(SUM(cached_tokens), 0) AS k
		 FROM ai_usage WHERE run_id = ?`, strings.TrimSpace(runID))
	if err != nil {
		if err == sql.ErrNoRows {
			return u, nil
		}
		return u, err
	}
	u.Prompt = integer(row["p"])
	u.Completion = integer(row["c"])
	u.Cached = integer(row["k"])
	return u, nil
}

// AddAIConversationUsage 把一次问答累加到会话行（列表要显示「这个对话花了多少」，
// 逐次 SUM 查一遍不划算）。只有真正的一问一答才该调它。
//
// countRequest 控制「问答次数」是否 +1：内置 agent 一次提问可能连调五轮工具，
// 五轮都算一次问答会让「我问了 3 句」在列表里显示成 15 次。token 每轮照加
// （那确实是五次计费），次数只在用户自己发问的那一轮加。
func (d *Database) AddAIConversationUsage(convID, model string, u TokenUsage, countRequest bool) error {
	if u.Empty() || strings.TrimSpace(convID) == "" {
		return nil
	}
	n := 0
	if countRequest {
		n = 1
	}
	return d.ExecuteParams(
		`UPDATE ai_conversations SET
		   prompt_tokens = prompt_tokens + ?, completion_tokens = completion_tokens + ?,
		   request_count = request_count + ?, model = ?, updated_at = ?
		 WHERE id = ?`,
		[]interface{}{u.Prompt, u.Completion, n, strings.TrimSpace(model), now(), strings.TrimSpace(convID)},
	)
}

// AIUsageGroup 用量明细的分组行（天 × 模型 × 来源 × 北京小时 × 北京星期）
//
// 多带小时与星期，是为了让上游按时段计价的厂商（DeepSeek 峰时翻倍）能算准钱。
// 峰时的判定规则留在 services/ai（isPeakBeijing），db 层只负责把记录换算成
// 「北京几点、星期几」——时区换算与业务规则分开，规则改一次不用动 SQL。
type AIUsageGroup struct {
	Day              string `json:"day"`
	Model            string `json:"model"`
	Kind             string `json:"kind"`
	Hour             int    `json:"hour"`    // 北京时区 0-23
	Weekday          int    `json:"weekday"` // 北京时区 0=周日
	Requests         int    `json:"requests"`
	PromptTokens     int    `json:"promptTokens"`
	CompletionTokens int    `json:"completionTokens"`
	CachedTokens     int    `json:"cachedTokens"`
}

// aiUsageFilter 窗口过滤条件；since 为空表示不限时间。
func aiUsageFilter(since string) (string, []interface{}) {
	if strings.TrimSpace(since) == "" {
		return "", nil
	}
	return " WHERE created_at >= ?", []interface{}{since}
}

// ListAIUsageGroups 按「天 × 模型 × 来源 × 北京小时」聚合用量明细。
//
// 一次查询同时喂给按天、按模型、总额三路统计：分三次查各写一遍过滤条件，
// 很容易出现「总额 ≠ 各模型之和」这种自相矛盾的界面。分组交给 SQL，
// 汇总与计价交给调用方，口径只有一处。
//
// 分组里带小时是为了峰谷计价：created_at 落的是 RFC3339（带机器时区偏移），
// strftime 会先转 UTC，所以统一 +8 小时换到北京时区再取小时/星期 —— 上游的
// 峰时是按北京时间的，跟用户机器在哪个时区无关。分组数最多多出一个量级
// （一天里同一个模型不会横跨 24 个小时都有调用），代价可以忽略。
func (d *Database) ListAIUsageGroups(since string) ([]AIUsageGroup, error) {
	where, args := aiUsageFilter(since)
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(
		`SELECT substr(created_at, 1, 10) AS day, COALESCE(model, ''), COALESCE(kind, ''),
		        COALESCE(CAST(strftime('%H', created_at, '+8 hours') AS INTEGER), 0) AS bj_hour,
		        COALESCE(CAST(strftime('%w', created_at, '+8 hours') AS INTEGER), 0) AS bj_wd,
		        COUNT(*), COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(completion_tokens), 0),
		        COALESCE(SUM(cached_tokens), 0)
		 FROM ai_usage`+where+`
		 GROUP BY day, model, kind, bj_hour, bj_wd ORDER BY day DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AIUsageGroup{}
	for rows.Next() {
		var g AIUsageGroup
		if err := rows.Scan(&g.Day, &g.Model, &g.Kind, &g.Hour, &g.Weekday,
			&g.Requests, &g.PromptTokens, &g.CompletionTokens, &g.CachedTokens); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CountAIUsageConversations 统计窗口内有过模型调用的会话数。
// 窗口口径与 ListAIUsageGroups 一致（按明细时间），否则「会话数」会对不上 token。
func (d *Database) CountAIUsageConversations(since string) (int, error) {
	where, args := aiUsageFilter(since)
	q := `SELECT COUNT(DISTINCT conv_id) FROM ai_usage`
	if where == "" {
		q += ` WHERE conv_id <> ''`
	} else {
		q += where + ` AND conv_id <> ''`
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	var n int
	err := d.conn.QueryRow(q, args...).Scan(&n)
	return n, err
}

// ListAIMessages 某会话的全部消息（按插入顺序正序），**前端投影**（不含 wire）。
//
// 注意：同一次问答里 user 与 assistant 的 created_at 往往落在同一秒，再用随机 UUID 作为
// tiebreaker 会导致顺序不确定（偶发 assistant 排在 user 前面）。改用 rowid（插入顺序）可
// 精确保证 user 消息始终先于其 assistant 回复，且对已存的乱序历史记录无需迁移即可正确展示。
//
// 给界面读历史（AIGetMessages 等）走这里；内部要 wire 做上下文/分叉复制请用
// ListAIMessagesForContext。
func (d *Database) ListAIMessages(convID string) ([]AIMessage, error) {
	rows, err := d.Query(
		"SELECT "+aiMessageFrontendCols+" FROM ai_messages WHERE conv_id = ? ORDER BY rowid ASC", convID)
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToAIMessageFrontend), nil
}

// ListAIMessagesForContext 某会话的全部消息（含 wire 等内部列）。
//
// 与 ListAIMessages 的区别只在列投影：上下文构建（buildAIMessagesWithin）要用 wire
// 逐字节重放工具对话，分叉复制要原样搬走全部列；这些路径不该为了拿 wire 就连带
// 把整份投影语义混在一起，故单独开这个方法。
func (d *Database) ListAIMessagesForContext(convID string) ([]AIMessage, error) {
	rows, err := d.Query(
		"SELECT rowid AS row_id, * FROM ai_messages WHERE conv_id = ? ORDER BY rowid ASC", convID)
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToAIMessage), nil
}

// ListAIMessagesPage 分页取消息，供聊天窗"加载更早"用（前端投影，不含 wire）。
// beforeRow<=0 取最新一页；>0 取 rowid 更早的一页。返回正序，前端可直接 prepend。
func (d *Database) ListAIMessagesPage(convID string, limit, beforeRow int) ([]AIMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	q := "SELECT " + aiMessageFrontendCols + " FROM ai_messages WHERE conv_id = ?"
	args := []interface{}{convID}
	if beforeRow > 0 {
		q += " AND rowid < ?"
		args = append(args, beforeRow)
	}
	q += " ORDER BY rowid DESC LIMIT ?"
	args = append(args, limit)
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	msgs := mapSlice(rows, mapToAIMessageFrontend)
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// ListAIMessagesAround 取包含目标消息的一段窗口（按 rowid 正序，前端投影）。
//
// 给「搜索命中跳转」用：原来那条路径会把整个会话全量拉回前端（长会话是几 MB 的
// JSON），只为了定位到其中一条。现在按目标 rowid 取前后各半页，滚动到目标即可，
// 更早的历史照常走 ListAIMessagesPage 的游标翻页。
// 目标消息不存在（被删/被压缩掉）时返回空切片，由调用方决定落点。
func (d *Database) ListAIMessagesAround(convID, msgID string, limit int) ([]AIMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	target, err := d.QueryOne(
		"SELECT rowid AS row_id FROM ai_messages WHERE conv_id = ? AND id = ?", convID, msgID)
	if err != nil {
		// 目标不在（被压缩掉/被删）不是查询失败：返回空窗口，由前端回落到最新一页。
		if errors.Is(err, sql.ErrNoRows) {
			return []AIMessage{}, nil
		}
		return nil, err
	}
	if target == nil {
		return []AIMessage{}, nil
	}
	targetRow := int64(integer(target["row_id"]))
	half := limit / 2
	if half < 1 {
		half = 1
	}
	before, err := d.Query(
		"SELECT "+aiMessageFrontendCols+" FROM ai_messages WHERE conv_id = ? AND rowid <= ? ORDER BY rowid DESC LIMIT ?",
		convID, targetRow, half)
	if err != nil {
		return nil, err
	}
	after, err := d.Query(
		"SELECT "+aiMessageFrontendCols+" FROM ai_messages WHERE conv_id = ? AND rowid > ? ORDER BY rowid ASC LIMIT ?",
		convID, targetRow, limit-half)
	if err != nil {
		return nil, err
	}
	msgs := append(mapSlice(before, mapToAIMessageFrontend), mapSlice(after, mapToAIMessageFrontend)...)
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].RowID < msgs[j].RowID })
	return msgs, nil
}

// ListAIMessagesTail 取某会话最近 limit 条消息（按插入顺序正序返回）。
//
// 标题生成、会话摘要、@ 引用对话这几条路径都只读尾部若干条，却一直调
// ListAIMessages 把整个会话（含 reasoning、几十 KB 的工具结果）全量载入再切
// tail。长会话里这笔 IO 随消息数线性增长，而 SQL 加个 LIMIT 就能只传回真正要用的行。
// 调用方原有的「len > 上限再截一次」可以留着，结果等价。
func (d *Database) ListAIMessagesTail(convID string, limit int) ([]AIMessage, error) {
	if limit <= 0 {
		limit = 1
	}
	rows, err := d.Query(
		"SELECT * FROM ai_messages WHERE conv_id = ? ORDER BY rowid DESC LIMIT ?",
		convID, limit)
	if err != nil {
		return nil, err
	}
	msgs := mapSlice(rows, mapToAIMessage)
	// SQL 是倒序取的（才能用上 rowid 索引直接拿尾部），反转回正序，
	// 让调用方拿到的顺序与 ListAIMessages 完全一致。
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// AllAIMessageImageJSON 取出全部带图片的消息的 images 原始 JSON。
//
// 只给「孤儿图片清理」用：ai/images 下的文件是 uuid 命名、与会话没有目录级归属，
// 想知道一张图还有没有人引用，只能反查这张表。只取 images 一列而不是 SELECT *：
// 一条消息的 reasoning / tool_calls 可能有几十 KB，而清理只要那一小段路径。
func (d *Database) AllAIMessageImageJSON() ([]string, error) {
	rows, err := d.Query(`SELECT images FROM ai_messages WHERE images <> ''`)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if s, ok := r["images"].(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

// LastAIMessage 取这个会话的最后一条消息（按插入顺序），还没有消息时返回 (nil, nil)。
//
// 单独开这个查询而不是让调用方 ListAIMessages 之后取末位：幂等落库（见 services/ai
// 的 saveUserTurn）每轮发送都要比对「最后一条是不是我」，而整表读会把这个会话的
// 全部历史（含 reasoning 与几十 KB 的工具结果）拉出来，长会话里这一步会随对话
// 长度线性变慢——而它本来只需要一行。
func (d *Database) LastAIMessage(convID string) (*AIMessage, error) {
	row, err := d.QueryOne("SELECT * FROM ai_messages WHERE conv_id = ? ORDER BY rowid DESC LIMIT 1", convID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	m := mapToAIMessage(row)
	return &m, nil
}

// AIMessageTextStats 一条会话的消息条数与正文字符数（不含图片）。
//
// 只给「上下文用了多少」那个弹框用（WP2）：它要回答的是「历史占了多少」，
// 而把整段历史读出来只为数一下字符，长会话上就是几十 MB 的无谓拷贝。
// 走 SUM(LENGTH()) 让 SQLite 自己算，一个聚合查询就够。
//
// 不含 images：图片按张数计价（见 estimateLoopTokens 的注释），
// 按 base64 字符数会高估三个数量级。
func (d *Database) AIMessageTextStats(convID string) (count int, chars int, err error) {
	row, err := d.QueryOne(
		`SELECT COUNT(*) AS cnt, COALESCE(SUM(LENGTH(COALESCE(content,'')) + LENGTH(COALESCE(tool_calls,''))), 0) AS chars
		   FROM ai_messages WHERE conv_id = ?`, strings.TrimSpace(convID))
	if err != nil {
		return 0, 0, err
	}
	return integer(row["cnt"]), integer(row["chars"]), nil
}

// SetAIConversationMeasuredTokens 记下上一发请求上游实测的输入 token。
// 与 AddAIConversationUsage 的计费用量分开：那个是累计账单，这个是「当前上下文
// 到底多大」，重启后不该退回字符估算。写失败只影响水位精度，不影响对话本身。
func (d *Database) SetAIConversationMeasuredTokens(convID string, tokens int) error {
	if strings.TrimSpace(convID) == "" {
		return nil
	}
	return d.ExecuteParams(
		`UPDATE ai_conversations SET measured_request_tokens = ? WHERE id = ?`,
		[]interface{}{tokens, strings.TrimSpace(convID)},
	)
}

// SumAIMessageEstimatedTokens 会话内已落库的上下文估算总量。
//
// counted < total 说明库里还有升级前写入的老行（estimated_tokens=0），
// 调用方应回退到逐条估算，否则弹窗会系统性低估老会话。
func (d *Database) SumAIMessageEstimatedTokens(convID string) (sum, counted, total int, err error) {
	row, err := d.QueryOne(
		`SELECT COALESCE(SUM(estimated_tokens), 0) AS s,
		        COALESCE(SUM(CASE WHEN estimated_tokens > 0 THEN 1 ELSE 0 END), 0) AS c,
		        COUNT(*) AS t
		   FROM ai_messages WHERE conv_id = ?`, strings.TrimSpace(convID))
	if err != nil {
		return 0, 0, 0, err
	}
	return integer(row["s"]), integer(row["c"]), integer(row["t"]), nil
}

// TruncateAIMessagesFrom 删除 targetID 及其之后的所有消息，并重算会话累计 token。
//
// 用于「重新生成 / 编辑重发」：这两种动作都是在改写历史，不能只往后面追加一个新回答。
// 追加式重新生成会绕过 saveUserTurn 的幂等判据（它比的是「最后一条是不是同内容的
// user」，而重新生成时最后一条是 assistant），刷新后就会冒出一条重复的提问。
//
// 删除 + 重算必须在一条事务里：删完却没重算会留下「历史短了、侧栏 token 没变」的不一致；
// 目标 id 找不到时绝不能退化成「删掉之后所有消息」，那会铲掉整段对话。
//
// 注意 Transaction 持着 d.mu，事务内只能用 tx —— 再调 d.QueryOne / d.ExecuteParams
// 会二次加锁，RWMutex 不可重入，启动期就死锁。
func (d *Database) TruncateAIMessagesFrom(convID, targetID string) error {
	convID, targetID = strings.TrimSpace(convID), strings.TrimSpace(targetID)
	if convID == "" || targetID == "" {
		return fmt.Errorf("会话或消息 id 为空")
	}
	return d.Transaction(func(tx *sql.Tx) error {
		var rid int64
		err := tx.QueryRow(
			"SELECT rowid FROM ai_messages WHERE conv_id = ? AND id = ?", convID, targetID,
		).Scan(&rid)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("这条消息已被上下文压缩清理，无法编辑")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(
			"DELETE FROM ai_messages WHERE conv_id = ? AND rowid >= ?", convID, rid,
		); err != nil {
			return err
		}
		// 会话行记的是「现存上下文的累计花费」，被删掉的 assistant 回答不该继续挂在侧栏上。
		// ai_usage 明细刻意不清：那是一次真实发生过的模型调用，钱照样算（见 ai_usage.go）。
		var promptTokens, completionTokens int
		if err := tx.QueryRow(
			"SELECT COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(completion_tokens), 0) "+
				"FROM ai_messages WHERE conv_id = ? AND role = 'assistant'", convID,
		).Scan(&promptTokens, &completionTokens); err != nil {
			return err
		}
		_, err = tx.Exec(
			"UPDATE ai_conversations SET prompt_tokens = ?, completion_tokens = ?, updated_at = ? WHERE id = ?",
			promptTokens, completionTokens, now(), convID,
		)
		return err
	})
}

// AddAIMessage 追加一条消息（不含 reasoning）
func (d *Database) AddAIMessage(convID, role, content string) (*AIMessage, error) {
	m := &AIMessage{
		ID:              newID(),
		ConvID:          convID,
		Role:            role,
		Content:         content,
		EstimatedTokens: aiutil.EstimateMessageTokens(content, "", 0),
		CreatedAt:       now(),
	}
	if err := d.BulkInsert("ai_messages", []map[string]interface{}{structToMap(m)}); err != nil {
		return nil, err
	}
	return m, nil
}

// storedImageCount 消息里带了几张图。images 是 JSON 数组原文，坏数据按 0 处理——
// 图片估值只是上下文占用的一部分，一条坏 JSON 不该把整条消息估成天文数字。
func storedImageCount(images string) int {
	if strings.TrimSpace(images) == "" {
		return 0
	}
	var arr []json.RawMessage
	if err := json.Unmarshal([]byte(images), &arr); err != nil {
		return 0
	}
	return len(arr)
}

// AddAIMessageFull 追加一条消息（含 reasoning_content）
func (d *Database) AddAIMessageFull(convID, role, content, reasoningContent string) (*AIMessage, error) {
	m := &AIMessage{
		ID:               newID(),
		ConvID:           convID,
		Role:             role,
		Content:          content,
		ReasoningContent: reasoningContent,
		EstimatedTokens:  aiutil.EstimateMessageTokens(content, "", 0),
		CreatedAt:        now(),
	}
	if err := d.BulkInsert("ai_messages", []map[string]interface{}{structToMap(m)}); err != nil {
		return nil, err
	}
	return m, nil
}

// AssistantTurn 一次助手回复的落库参数。
//
// 用结构体而不是继续往 SaveAssistantTurn 上加参数：加上工具调用后已经有 8 个位置
// 参数了，调用点会变成一长串难以核对的实参，传错顺序编译器还不一定拦得住
// （model 与 toolCalls 都是 string）。
type AssistantTurn struct {
	Content          string
	ReasoningContent string
	Model            string
	Usage            TokenUsage
	// Stopped 这条回复被用户中途打断：内容照样落库（半截也比没有强），
	// 但要带标记，否则刷新后无法区分「模型只答了这些」与「我自己点了停止」。
	Stopped bool
	// ToolCalls 工具调用记录的 JSON；空串表示没调过工具。ToolRounds 是轮数。
	ToolCalls  string
	ToolRounds int
	// ReasoningRounds 按轮拆开的思考（JSON 数组，见 AIMessage.ReasoningRounds）。
	ReasoningRounds string
	// Action 一次性动作名（空 = 普通对话），见 services/ai/ai_actions.go。
	Action string
	// Wire 这次提问发给模型的工具对话原文（见 AIMessage.Wire），空串 = 没调过工具
	// 或调用方没提供。调用方在 run 结束时单独写也可以（见 SetAIMessageWire）。
	Wire string
}

// SaveAssistantTurn 追加一条助手回复，并记下这一次调用自己的用量。
//
// 与 AddAIMessageFull 分开：那个签名已经被「不带用量的写入」用着（例如外部
// 直接补一条消息），把 usage 塞成第 5 个参数会让每个调用点都要判断传什么。
// 用量放消息上是为了「回答下面那行小字」能持久化——前端 statMap 只活在当前会话。
func (d *Database) SaveAssistantTurn(convID string, t AssistantTurn) (*AIMessage, error) {
	m := &AIMessage{
		ID:               newID(),
		ConvID:           convID,
		Role:             "assistant",
		Content:          t.Content,
		ReasoningContent: t.ReasoningContent,
		Model:            strings.TrimSpace(t.Model),
		PromptTokens:     t.Usage.Prompt,
		CompletionTokens: t.Usage.Completion,
		CachedTokens:     t.Usage.Cached,
		Stopped:          t.Stopped,
		ToolCalls:        t.ToolCalls,
		ToolRounds:       t.ToolRounds,
		Wire:             t.Wire,
		EstimatedTokens:  aiutil.EstimateMessageTokens(t.Content, t.Wire, 0),
		ReasoningRounds:  t.ReasoningRounds,
		Action:           t.Action,
		CreatedAt:        now(),
	}
	if err := d.BulkInsert("ai_messages", []map[string]interface{}{structToMap(m)}); err != nil {
		return nil, err
	}
	return m, nil
}

// AddAIMessageImages 追加一条带图片引用的 user 消息。
// images 为 JSON 数组字符串（结构见 AIMessage.Images 注释），无图片时传 ""。
// 与 AddAIMessageFull 分开而不是加可选参数：调用点（流式链路）两种形态都要用，
// 分开后每个调用点的意图在签名上就可见，不会出现"这个参数到底传不传"的犹豫。
func (d *Database) AddAIMessageImages(convID, role, content, images string) (*AIMessage, error) {
	m := &AIMessage{
		ID:              newID(),
		ConvID:          convID,
		Role:            role,
		Content:         content,
		Images:          images,
		EstimatedTokens: aiutil.EstimateMessageTokens(content, "", storedImageCount(images)),
		CreatedAt:       now(),
	}
	if err := d.BulkInsert("ai_messages", []map[string]interface{}{structToMap(m)}); err != nil {
		return nil, err
	}
	return m, nil
}

// AddAIMessageUser 追加一条用户消息，连同图片引用与本次挂上的技能名。
//
// 单独一个入口而不是继续加参数：AddAIMessageImages 还有别的调用点，
// 而「图片 + 技能」只出现在用户消息这一条路径上。
func (d *Database) AddAIMessageUser(convID, content, images, skills string) (*AIMessage, error) {
	return d.AddAIMessageUserAttached(convID, content, images, skills, "")
}

// AddAIMessageUserAttached 追加用户消息，并记下这条消息插入过的文件（name/path JSON）。
// 与 AddAIMessageUser 分开：其余调用点（SSH 问答、重试补写等）没有文件，签名上
// 不该多一个空字符串参数让人猜。
func (d *Database) AddAIMessageUserAttached(convID, content, images, skills, attachedFiles string) (*AIMessage, error) {
	m := &AIMessage{
		ID:              newID(),
		ConvID:          convID,
		Role:            "user",
		Content:         content,
		Images:          images,
		AttachedFiles:   attachedFiles,
		Skills:          skills,
		EstimatedTokens: aiutil.EstimateMessageTokens(content, "", storedImageCount(images)),
		CreatedAt:       now(),
	}
	if err := d.BulkInsert("ai_messages", []map[string]interface{}{structToMap(m)}); err != nil {
		return nil, err
	}
	return m, nil
}

// DeleteOldAIMessages 仅保留最近 keep 条，删除更早的消息（摘要压缩后清理冗余上下文）
// 用 rowid 代替 created_at 判定"最新"，避免同秒消息按随机 UUID 误删（可能把同一对问答中的
// user 留下而删掉 assistant，或反之）。rowid 即插入顺序，保留的是最近插入的 keep 条。
func (d *Database) DeleteOldAIMessages(convID string, keep int) error {
	if keep <= 0 {
		return nil
	}
	total, err := d.CountWhere("ai_messages", "conv_id = ?", convID)
	if err != nil {
		return err
	}
	if total <= keep {
		return nil
	}
	sql := `DELETE FROM ai_messages WHERE conv_id = ? AND id NOT IN (
		SELECT id FROM ai_messages WHERE conv_id = ? ORDER BY rowid DESC LIMIT ?
	)`
	return d.ExecuteParams(sql, []interface{}{convID, convID, keep})
}
