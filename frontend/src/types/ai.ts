import type { AIProfile } from '../../bindings/quickdock/services/ai/models'

// Wails 不会为嵌套在 ApiResult.data 内的类型生成绑定，故在此手动定义。
// 该文件是前端源码，不会被 `wails3 generate bindings` 覆盖。
// 字段名需与 Go 端 json tag 一致（小写 active / askActive / profiles）。
export interface AIProfilesResult {
  active: string
  /** 一次性问答（SSH / 剪贴板 / 笔记 / 插件）单独指定的档案 id；空 = 跟随 active。 */
  askActive?: string
  profiles: AIProfile[]
}

// AI 用量统计（对应 Go 端 services/ai.AIUsageStats）。
// 金额单位是人民币元，且是估算：按内置价目表线性折算，不是账单。
export interface AICostEntry {
  key: string
  requests: number
  promptTokens: number
  completionTokens: number
  cachedTokens: number
  totalTokens: number
  estimatedCost: number
  savedByCache: number
  priced: boolean
}

export interface AIUsageStatsResult {
  days: number
  conversations: number
  requests: number
  promptTokens: number
  completionTokens: number
  cachedTokens: number
  totalTokens: number
  estimatedCost: number
  savedByCache: number
  currency: string
  unpricedRequests: number
  models: AICostEntry[]
  daily: AICostEntry[]
  sources: AICostEntry[]
}

// 审批统计（对应 Go 端 services/ai.AIApprovalStats）。
// deny 与 auto 分开：前者是用户明确点了拒绝，后者是超时/停止/断开——
// 「不想让它干」和「压根没看到卡」是两种问题，混在一起会误判闸门太严。
export interface AIApprovalToolStat {
  tool: string
  allow: number
  deny: number
  auto: number
}

export interface AIApprovalStatsResult {
  allow: number
  deny: number
  auto: number
  byTool: AIApprovalToolStat[]
}

// 工具审批策略的一行（对应 Go 端 services/ai.aiApprovalRuleView）。
// custom 为 false 表示这一行显示的是按等级推导的默认值，不是用户设的。
export interface AIApprovalRuleView {
  tool: string
  level: number
  desc: string
  mode: 'auto' | 'ask' | 'deny'
  custom: boolean
  agentOnly: boolean
  // editable=false 表示读类工具：策略恒 auto，只展示不可改。
  editable: boolean
}

// 一条沉淀下来的放行规则（对应 Go 端 services/ai.AIGrantView，WP6）。
//
// 与上面那个的区别：上面是「每个工具的默认策略」，这里是「用户点过一次
// 『以后都允许』留下的具体放行」。scope=workspace 时只在 workspace 目录下生效。
export interface AIGrantView {
  tool: string
  // prefix（命令首词）/ path（目录）/ exact（这一具体调用）
  kind: 'prefix' | 'path' | 'exact'
  value: string
  scope: 'global' | 'workspace'
  workspace: string
  created_at: string
  // note 一句话说明这条规则放行了什么。
  note: string
}

// 消息正文搜索的一条命中（对应 Go 端 db.AIMessageHit）。
export interface AIMessageHit {
  msg_id: string
  conv_id: string
  conv_title: string
  role: string
  snippet: string
  created_at: string
}

// 按对话聚合后的命中（对应 Go 端 services/ai.aiConvHit）。
// count 是这条对话里命中了几条消息，latest 是其中最新那一条。
export interface AIConvHit {
  conv_id: string
  conv_title: string
  count: number
  latest: AIMessageHit
}

// 一个目录的 AI 钩子情况（对应 Go 端 services/ai.aiHooksView）。
// found=false 表示这个目录没有 hooks.json；error 有值即配置写坏了，视为未生效。
export interface AIHooksInfo {
  found: boolean
  path: string
  afterEdit: string[]
  beforeCommand: string[]
  sessionStart: string[]
  beforeTool: string[]
  afterTool: string[]
  stop: string[]
  approved: boolean
  error: string
}

// 一个外部 MCP server 的接入状态（对应 Go 端 services/ai.extServerState）。
// config 就是 mcp.json 里那个 server 的对象，编辑时原样带回去。
export interface AIExtServerState {
  name: string
  config: {
    command?: string
    args?: string[]
    env?: Record<string, string>
    url?: string
    headers?: Record<string, string>
    disabled?: boolean
  }
  status: 'ok' | 'error' | 'disabled'
  toolCount: number
  error?: string
  tools: string[]
}

// ===== 对话实体（AIPage 与 utils/aiTools.ts 共用） =====
// 这些原本定义在 AIPage.vue 里；工具卡片解析搬到 utils/aiTools.ts 后
// 两处都要用，放这里避免组件反向导出类型。

// 任务 = 一条对话。界面上叫「任务」而不是「会话」：它对应的是「我交给 AI 的一件事」，
// 而且创建时要先选类型（翻译 / 总结 / 解释 …），本来就不是闲聊。
export interface AIConversation {
  id: string; title: string; summary: string
  prompt_tokens: number; completion_tokens: number
  created_at: string; updated_at: string
  cwd?: string
  // 所属空间（空 = 普通任务，侧栏列在「任务」组里）
  space_id?: string
  // 创建时选定的类型。后端对老数据回落 chat，这里同样兜底。
  mode?: string
  // 星标：侧栏置顶一组收藏。与 space_id 正交 —— 空间里的任务也能星标。
  starred?: boolean
  // 这条对话选中的技能名，JSON 数组字符串（空串 = 从未选过 → 后端走全局默认）。
  // 存原样而不是解析成数组：前端要区分「没选过」和「选过但全取消」，
  // 那两种在 JSON 里是 "" 和 "[]"，解析后都成了空数组。
  skills?: string
  // 执行权限三档：'' = 默认（敏感操作逐个确认）、'readonly' = 只读（写类工具不挂）、
  // 'full' = 完全访问（不再逐条确认）。不认识的取值一律按默认档显示，与后端同口径。
  permission?: string
  // 合并前的「能力档」列：新数据不再写它，只在读老会话时把 readonly 平移成只读档
  // （见 AIPage 的 restorePermLevel）。
  scene?: string
  // 这条任务选中的模型档案 id（ai_profiles.id）。空 = 从未单独选过 →
  // 显示全局「最后选择」；老数据升级后也是空，不能当成「没配模型」。
  profile_id?: string
  // 最近一次问答实际使用的模型名（后端每次调用都会回写）。
  // 切会话时用它还原「档案内选中的型号」——档案只决定走哪家网关，
  // 同一条档案下不同任务可以用不同型号（见后端 qd_ai_model_<convId>）。
  model?: string
  // 隔离工作区（git worktree）：非空 = 这条任务已经在独立工作区里跑。
  // worktree_branch 是它**基于**的分支（不是工作区自己的 quickdock/xxxx 分支）。
  worktree_path?: string
  worktree_branch?: string
  // 定时任务跑出来的会话：后端标未读，用户点开才清（AIMarkConversationRead）。
  // schedule_id 是产出它的定时任务 id，手工会话没有。
  unread?: boolean
  schedule_id?: string
  // 任务状态（WP17）：目标 / 清单 / 清单状态。
  //
  // plan 是最近一次 plan_update 的完整 JSON（形状同 PlanCardState），
  // plan_status 是 running / done / ''。三者都由后端在写清单时落库，
  // 这里读回来是为了「刷新、重启、切走再回来，清单还在」——
  // 此前清单只活在 SSE 事件里，页面一刷新就没了。
  goal?: string
  plan?: string
  plan_status?: string
}

// 空间 = 一个目录 + 挂在这个目录下的若干任务。
// kind='schedule' 表示这是一个定时任务专属空间（侧栏闹钟图标、会话是逐次运行结果）；
// task_id 是归属的定时任务 id，普通空间这两项为空。
export interface AISpace {
  id: string; name: string; cwd: string
  kind?: string; task_id?: string
  // 定时任务空间的归属任务已被删除：历史留着能看，但不能「立即运行」。
  task_gone?: boolean
  created_at: string; updated_at: string
}

// 技能 = skills/<名字>/SKILL.md 一份操作说明（后端 services/ai/skills.go）。
// 与插件、外部 MCP 的区别：它不新增任何执行能力，只是让模型知道「这类活有现成套路」。
export interface AISkill {
  name: string
  // description 一句话说明「什么时候该用」，来自 SKILL.md 的 front-matter
  description: string
  // path SKILL.md 绝对路径：模型按需 file_read 读全文
  path: string
  dir: string
  // enabled 是 skills.json 里的「默认启用」，不是「此刻生效」。
  // 生效范围是会话：勾选存在 ai_conversations.skills，见 AIConversation.skills。
  enabled: boolean
  // icon 可选：skill.json 的 icon 字段或目录里的 icon.*，本地图片为 data URL
  icon?: string
  // builtin 随二进制分发的内置技能：删了下次扫描会补回，后端拒绝删除
  builtin?: boolean
  // error 非空 = 目录认得出来但读不出内容（例如缺 SKILL.md）
  error?: string
  // allowed-tools 声明的技能专用工具白名单（只收不放，见后端 skillAllowNames）
  allowedTools?: string[]
  // entry 技能脚本相对路径，来自 front-matter `entry:`，模型用 run_command 执行
  entry?: string
}

/**
 * AIPrompt 提示词库里的一条模板（见 internal/db/prompt.go）。
 *
 * 与 AISkill 的区别：技能是插进输入框的胶囊（告诉模型「有这套路」，正文由模型去读），
 * 提示词是直接填进输入框的一段正文，可以带 {{date}} / {{time}} / {{selection}} 变量。
 * builtin = 1 的条目不能删（删了下次启动还会回来），但可以改名改内容。
 */
export interface AIPrompt {
  id: string
  name: string
  content: string
  category: string
  sort: number
  builtin: number
  sourceKey: string
  createdAt: string
  updatedAt: string
}

// 连接器 = mcp.json 里的一个外部 MCP server（QuickDock 作为 MCP 客户端接入的）。
// 只保留 + 菜单要用的字段：command/env 这些属于设置页，列在对话里是噪音。
export interface AIConnector {
  name: string
  status: string // ok / error / disabled
  toolCount: number
  disabled: boolean
  error?: string
}

export interface AIMsgImage { kind: 'file' | 'url'; url?: string; path?: string; name?: string; dataUrl?: string }

// 历史消息里的一条插入文件（只存元信息，原文不进 DB）
export interface AIAttachedMsgFile { name: string; path?: string }

export interface AIMessage {
  id: string; conv_id: string; role: string; content: string; created_at: string
  /** SQLite rowid（只读，后端分页查询才带）：前端拿它当「加载更早」的游标。 */
  row_id?: number
  reasoning_content?: string; images?: string; imgList?: AIMsgImage[]
  // 这条用户消息插入过的文件：库里存 JSON 原文（name/path），解析后的数组放 attachedList。
  // 与 skills 同样的口径——前端展示用，原文不解析成对象避免每条消息都多一份副本。
  attached_files?: string
  attachedList?: AIAttachedMsgFile[]
  // 按轮拆开的思考（JSON 数组 `[{round,text}]`，空 = 没有分轮信息）。
  // 界面用它把「第 N 轮在想什么」摆到第 N 轮的工具卡片上方；
  // 没有它时回落到 reasoning_content 那一段整块。
  reasoning_rounds?: string
  // 这条用户消息发出时挂上的技能名（JSON 数组字符串，空 = 没挂）。
  // 只用于在聊天里标出「这条用到了哪个技能」——技能本身只活在提示词里。
  skills?: string
  // 该条回复自己那一次调用的用量（assistant 才有值，老消息为 0/undefined）
  model?: string; prompt_tokens?: number; completion_tokens?: number; cached_tokens?: number
  // 这条回复的估算费用（元）。后端按当前价目表现算，未收录的模型没有这个字段。
  cost?: number
  // cost 缺失的两种原因：价目表未收录（未计价）vs 上游没回 usage（费用未知）。
  pricingMissed?: boolean
  costUnknown?: boolean
  // 这条回复被用户中途停止（内容是半截的）。后端同样落库，刷新后标记仍在。
  stopped?: boolean
  // 与 stopped 的区别：这个不是用户停的，是连接断了/后端崩了。
  // 两者都是半截内容，但用户回来时要能分清「我停的」和「断了、要重发」。
  interrupted?: boolean
  // 这条回复期间的工具调用记录（JSON 数组字符串，后端落库原文）。
  // 空串/undefined = 没调过工具。不解析成对象是因为它只在渲染那一处用到，
  // 提前解析会让每条消息都多一份副本，而绝大多数消息用不上。
  tool_calls?: string
  // 用了几轮工具调用（0/undefined = 纯文本回答）
  tool_rounds?: number
  // 这一轮产生的任务清单快照（本会话内固化时挂上）。清单按会话存一份，
  // 但显示要跟着「生成它的那条回复」走，否则下一轮回答下面会挂着上一轮的清单。
  // 后端把清单 JSON 落在这条消息上（ai_messages.plan，字符串），
  // 加载时解析成对象；老会话没有消息级清单时才按会话的 plan 回填到最后一条。
  plan_raw?: string
  plan?: { items: Array<{ text: string; status: string }>; note: string }
}

// 一条工具调用（前端展示用）。running 只在流式期间为 true：
// 历史记录从库里读回来时一定是已完成的，没有中间态。
export interface AIToolCall {
  id: string; name: string; args?: string
  result?: string; error?: string; ms?: number
  round?: number; running?: boolean
  // 模型在参数 _activeForm 里自带的进行时状态短句（后端 tool 事件随 form 下发）。
  // 只在流式期存在：跑动中的活动行/卡片标题优先显示它，取不到回退工具动词。
  form?: string
  // dedup 与本次提问里之前某次调用完全相同，宿主跳过了执行。
  dedup?: boolean
  // denied 被用户拒绝（审批闸门），没有执行。与 dedup 分开：两个都是「没跑」，
  // 但原因不同——一个是「同样的事刚做过」，一个是「你拒绝了」，卡片上要说不同的话。
  denied?: boolean
  // 审批（见 ai_approval.go）：写类与高危工具在宿主侧停下来等用户点按钮。
  // pending 只在流式期间存在；allowed / denied 是点完之后的终态，
  // expired 表示卡片还在但后端已经不等了（会话结束 / 用户点了停止）。
  approval?: 'pending' | 'allowed' | 'denied' | 'expired'
  riskNote?: string
  rememberable?: boolean
  // 「记住」的范围：命令类工具按命令族记住，这里放族名（如 npm），
  // 按钮上要写明「允许 npm 命令」，否则用户以为自己只批准了这一条。
  grantScope?: string
  // 审批归属的会话：后端下发而不是读 activeId —— 用户在等待期间可能切走，
  // 切回来再点时 activeId 已经不是原来那个会话了。
  approvalConvId?: string
  // 宿主生成的审批键：回传 AIApproveToolCall 时用它，不能用 id。
  //
  // id 是模型给的 fn_call_id，不保证唯一（重试、并行编排会重复），早先直接拿
  // 它当待批表的键，重复时两张卡会串台——点「允许」放行的是另一条命令。
  approvalKey?: string
  // 多 hunk 编辑的逐块摘要（file_patch 审批事件下发，≥2 处才有）。
  // 审批卡按它渲染勾选区，勾掉的序号随 allow 传回后端剔除。
  hunks?: Array<{ index: number; path: string; brief: string }>
  // 任务级计划（plan_submit 审批事件下发）：整份计划的文件与命令清单。
  // 审批卡按它们渲染计划列表；批准一次，计划内操作不再逐个确认。
  planFiles?: string[]
  planCommands?: string[]
  // 审批倒计时（秒）+ 事件到达的本地时间戳。后端 timer 才是真正判定，前端只显示
  // 剩余秒数并在归零时替用户点「拒绝」，免得卡片凭空消失。
  timeout?: number
  approvalAt?: number
  timedOut?: boolean
  // 摘要之外的全量参数（8KB 上限），供审批卡「展开原始参数」核对。
  argsFull?: string
  argsTruncated?: boolean
  // clarify 卡：跳过 / 超时按跳过处理。按 tc.id 粒度存，一批多张卡互不影响。
  clarifySkipped?: boolean
  clarifyTimedOut?: boolean
  // 待答澄清卡的键与归属会话（clarify_ask 事件下发）。
  //
  // 不能拿 tc.id 当键：模型给的 fn_call_id 会重复，而这张表要按下标回传后端
  // 唤醒那个 goroutine，键必须唯一（与 approvalKey 是同一个理由）。
  clarifyKey?: string
  clarifyConvId?: string
  // 用户答过（挂起式链路里答案进了工具结果，不再靠「后面有没有 user 消息」判断）。
  clarifyAnswered?: boolean
  // 改动行数（file_edit 有值）：卡片摘要行右侧显示 +N / -M。
  added?: number; removed?: number
  // 行级 diff（file_edit / file_write）：数字说明「改了多少」，它说明「改成了什么」。
  // 只有数字时用户只知道动了两行，那正是「不敢让它改代码」的原因。
  diff?: string
  // 触及的文件路径（file_write / file_edit 有值，后端从结果里摘出来随事件下发）。
  // 回答产物条与文件预览都靠它：从结果 JSON 里抠会在结果被截断时整块失败。
  path?: string
  // 这条调用所属的编排 run / 节点（只有 spawn_agent 才有）。
  // 有了它才能在回复下面挂出 run 树，不必去解析可能被截断的结果文本。
  run_id?: string; node_id?: string
  // 人看的输出（目前只有 run_command 有）：命令的 stdout/stderr 原样文本。
  // 与 result 分开：result 是回给模型的 JSON，卡片上铺开就是一团转义字符，
  // 截断后连 JSON 都不成立——用户看到的只剩一句「已截断」。
  output?: string
  // 实时输出（run_command 专用，见后端 tools/cmd_stream.go）。
  // live 是已经换行的完整行，只往后加；liveTail 是还没换行的当前行，
  // 下一次事件整段替换它——命令用 \r 重写进度条时，那一行要在原地跳，
  // 追加进去就会变成几十行几乎一样的百分比。
  live?: string
  liveTail?: string
  // 派活组的整体进度（spawn_progress 事件，只有 spawn_agent 卡片有）。
  // 主 agent 在等子任务结论时一声不吭，没有这三个数，界面只能显示「调用中」。
  groupDone?: number; groupTotal?: number; groupElapsedMs?: number
  // 本卡片自己那个子 agent 的实时进度（child 事件）。
  // phase=tool 时 tool/round 有值，tool_done 带 ms，done 表示它已经收尾。
  child?: {
    phase: 'start' | 'round' | 'tool' | 'tool_done' | 'done'
    round?: number
    tool?: string
    toolCallId?: string
    ok?: boolean
    ms?: number
  }
}

// 一条编辑快照（回滚点）。Wails 只在 bound 参数里生成类型，返回值里的结构
// （ApiResult.data）是 any，所以这里按后端 AICheckpointView 的 JSON 手写一份。
export interface AICheckpointView {
  id: string; seq: number; tool: string; tool_call_id: string
  created_at: string
  files: { path: string; existed: boolean; mode: number; backup: string; bytes: number }[]
}

// 检查点时间线的「改动前 → 改动后」对比（AIReadCheckpointDiff，按需拉取）。
export interface AICheckpointDiffFile {
  path: string
  existed: boolean
  diff: string
  before: string
  after: string
  truncated: boolean
  note?: string
}
export interface AICheckpointDiffView {
  seq: number
  tool: string
  files: AICheckpointDiffFile[]
}

// 一个生效的规则文件（后端 ai_rules.go 的 aiRuleFile）。
export interface AIRuleFile { name: string; bytes: number; truncated?: boolean }

// @ 补全列表的一项（后端 AIMentionItem，或本地拼的会话项）。
// 会话项没有 path，只有 convId。
export interface AIMentionItem { kind: 'file' | 'dir' | 'conv'; name: string; path?: string; convId?: string }

// 回答产物：一条回复里 AI 写过 / 改过的文件，聚合成条挂在回答下方，点击预览。
export interface AIArtifact {
  path: string
  name: string
  op: 'write' | 'edit'
  // 最近一次写它的工具调用 id。同一文件被改第二次时它会变——侧栏靠这个
  // 判断「已经打开的那个标签页是不是过期了」（路径集合不变时 else 看不出来）。
  callId?: string
  // 这次调用是否已结束。流式期 file_write 还在跑时是 false：此时磁盘上
  // 可能只有半截内容，列表可以先列出来，但重读文件要等它变 true。
  done?: boolean
}

// 回答里引用过的网页来源：从 web_fetch / web_links / 外部 MCP 搜索工具的
// 结果里提取 URL，聚合后挂在回答下方（「🔥 N 个来源」徽标）。
export interface AISource {
  url: string
  title?: string
}

// 大纲里的一条：从「用户提过的每一句」里取首行，点它跳到该条消息。
export interface OutlineItem { id: string; text: string }

// 过程条/归档时间线里的「子任务波块」成员行。
//
// 数据是 child 事件（或归档 tool_calls 里的 child 快照）的当前状态：只有
// 「此刻轮次号」与「此刻在跑的工具」；完整逐轮历史在团队卡成员展开里。
// 流式与归档共用同一行结构，才谈得上两个视图「样式统一」。
export interface AISpawnRow {
  id: string
  name: string
  round: number
  tool: string
  /** pending / running / done / failed，色点与团队卡同一套全局 .qd-run-dot */
  cls: string
  statusText: string
}

// 后台任务的一行（对应后端 services/ai/ai_jobs.go 的 AIJobView，只取用得到的字段）。
//
// 消息卡片要靠它把「后台任务 job_xxx」翻成「运行中 / 已结束 · 退出码 1」：
// 那个 id 是主键（时间戳 + pid），对用户没有信息量，不该出现在正文里。
export interface AIJobRow {
  id: string
  command: string
  status: string
  exitCode: number
  running: boolean
  startedAt: string
  durationMs: number
}

/** 后端 ai:job-done 事件的载荷（services/ai/tools/job.go 的 notifyJobDone）。 */
export interface AIJobDoneEvent {
  convId: string
  id: string
  command: string
  status: string
  exitCode: number
  durationMs: number
  errMsg?: string
  /** 前端异步补上的日志摘要，不来自事件本身。 */
  logTail?: string
}

// 一条回复的用量统计（流式结束后由后端 AIStreamStat 事件逐条补齐）。
export interface AIStreamStat {
  elapsedMs: number
  firstTokenMs: number
  promptTokens: number
  completionTokens: number
  cachedTokens: number
  cost?: number
  pricingMissed?: boolean
  costUnknown?: boolean
  toolRounds?: number
  // 批次 0 埋点：一次运行的分段耗时与轨迹完整性，只在本次流式 done 里有。
  profileMs?: number
  contextMs?: number
  buildMs?: number
  compactMs?: number
  traceIncomplete?: boolean
}
