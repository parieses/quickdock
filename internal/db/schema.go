package db

import (
	"fmt"
	"regexp"
)

// baseTables 所有表结构（首次初始化时全部创建）
// 使用 CREATE TABLE IF NOT EXISTS 确保幂等
//
// 索引不写在这里：老库的列可能少于建表语句（新增列靠 columnMigrations
// 补），索引一旦引用新列就会在补列之前执行而报 no such column，
// 导致整个迁移失败、应用起不来。索引统一下方 postMigrations。
var baseTables = []string{
	`CREATE TABLE IF NOT EXISTS workspaces (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		storage TEXT DEFAULT '',
		remark TEXT DEFAULT '',
		no_search INTEGER NOT NULL DEFAULT 0,
		sort INTEGER DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS scenes (
		id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		type TEXT DEFAULT '通用',
		description TEXT DEFAULT '',
		group_name TEXT DEFAULT '',
		icon TEXT DEFAULT '',
		color TEXT DEFAULT '',
		favorite INTEGER DEFAULT 0,
		recent INTEGER DEFAULT 0,
		recent_at TEXT,
		unbound INTEGER DEFAULT 0,
		no_search INTEGER NOT NULL DEFAULT 0,
		usage_count INTEGER DEFAULT 0,
		sort INTEGER DEFAULT 0,
		env TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS collections (
		id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
		scene_id TEXT REFERENCES scenes(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		type TEXT DEFAULT '目录集合',
		description TEXT DEFAULT '',
		group_name TEXT DEFAULT '',
		default_tool_id TEXT DEFAULT '',
		tool TEXT DEFAULT '',
		icon TEXT DEFAULT '',
		color TEXT DEFAULT '',
		open_strategy TEXT DEFAULT 'single',
		favorite INTEGER DEFAULT 0,
		recent INTEGER DEFAULT 0,
		recent_at TEXT,
		unbound INTEGER DEFAULT 0,
		no_search INTEGER NOT NULL DEFAULT 0,
		plugin_id TEXT,
		usage_count INTEGER DEFAULT 0,
		sort INTEGER DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS items (
		id TEXT PRIMARY KEY,
		workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
		collection_id TEXT NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		type TEXT DEFAULT '目录',
		value TEXT NOT NULL,
		working_directory TEXT,
		tool_id TEXT,
		tool TEXT DEFAULT '',
		args TEXT,
		icon TEXT DEFAULT '',
		color TEXT DEFAULT '',
		remark TEXT,
		plugin_data TEXT,
		no_search INTEGER NOT NULL DEFAULT 0,
		usage_count INTEGER DEFAULT 0,
		sort INTEGER DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		env TEXT DEFAULT ''
	)`,

	`CREATE TABLE IF NOT EXISTS tools (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		type TEXT NOT NULL,
		path TEXT NOT NULL,
		args TEXT DEFAULT '',
		is_default INTEGER DEFAULT 0,
		sort INTEGER DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	)`,

	// 操作流水：谁在什么时候做了什么（打开项目 / 连主机 / 跑插件命令…）。
	// 该表与 snapshots 同批建好但长期没有写入方，属于空置表；启用时补上
	// kind（分类，驱动图标与配色）、ref_id（关联对象 id，供前端跳转）、
	// created_ts（Unix 毫秒，排序与前端直接 new Date）与 source（谁触发的：
	// 用户自己点 / AI 通过 MCP 工具，见 ActivitySource*）。
	`CREATE TABLE IF NOT EXISTS activity (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL DEFAULT '',
		ref_id TEXT NOT NULL DEFAULT '',
		text TEXT NOT NULL,
		created_at TEXT NOT NULL,
		created_ts INTEGER NOT NULL DEFAULT 0,
		source TEXT NOT NULL DEFAULT 'ui'
	)`,
	// 注意：activity 的 created_ts 索引不能放这里，见 postMigrations。

	`CREATE TABLE IF NOT EXISTS snapshots (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		label TEXT,
		note TEXT,
		payload TEXT NOT NULL,
		size INTEGER DEFAULT 0,
		created_at TEXT NOT NULL
	)`,

	// 删除墓碑（回收站）：collection=主体表名，id=主体 id，label=展示名，
	// payload=恢复载荷 JSON（级联删除时含整棵子树，见 tombstone.go）。
	`CREATE TABLE IF NOT EXISTS tombstones (
		collection TEXT NOT NULL,
		id TEXT NOT NULL,
		deleted_at TEXT NOT NULL,
		label TEXT NOT NULL DEFAULT '',
		payload TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (collection, id)
	)`,

	`CREATE TABLE IF NOT EXISTS app_state (
		key TEXT PRIMARY KEY,
		value TEXT
	)`,

	`CREATE TABLE IF NOT EXISTS clipboard_entries (
		id TEXT PRIMARY KEY,
		content_type TEXT NOT NULL DEFAULT 'text',
		text_content TEXT,
		image_path TEXT,
		image_hash TEXT,
		source_app TEXT DEFAULT '',
		is_pinned INTEGER DEFAULT 0,
		copy_count INTEGER DEFAULT 0,
		note TEXT DEFAULT '',
		created_at INTEGER NOT NULL,
		text_type TEXT DEFAULT ''
	)`,

	// 剪贴板自动规则：复制到文本后按优先级做一次转换。
	// 注意表名不是 snippets（历史迁移会删它），也不要和 clipboard_entries 混用。
	`CREATE TABLE IF NOT EXISTS clipboard_rules (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		priority INTEGER NOT NULL DEFAULT 0,
		match_kind TEXT NOT NULL DEFAULT 'all',
		match_expr TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL DEFAULT '',
		action_arg TEXT NOT NULL DEFAULT '',
		write_back INTEGER NOT NULL DEFAULT 0,
		created_ts INTEGER NOT NULL,
		updated_ts INTEGER NOT NULL
	)`,

	// 剪贴板常用语：用户攒的常用文本片段（地址/手机号/固定回复），一键复制或粘贴。
	// 表名不能叫 snippets —— 上面的迁移会把 snippets 合并/重命名为 notes。
	`CREATE TABLE IF NOT EXISTS clipboard_phrases (
		id TEXT PRIMARY KEY,
		content TEXT NOT NULL,
		group_name TEXT NOT NULL DEFAULT '',
		copy_count INTEGER NOT NULL DEFAULT 0,
		created_ts INTEGER NOT NULL,
		updated_ts INTEGER NOT NULL
	)`,

	// notifications 应用内通知（收口通知中心）。
	// 与系统托盘通知是两条路：托盘那条会消失、不保留历史，这里留档给「回头看」。
	`CREATE TABLE IF NOT EXISTS notifications (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL DEFAULT 'system',
		level TEXT NOT NULL DEFAULT 'info',
		title TEXT NOT NULL DEFAULT '',
		body TEXT NOT NULL DEFAULT '',
		ref_type TEXT NOT NULL DEFAULT '',
		ref_id TEXT NOT NULL DEFAULT '',
		i18n TEXT NOT NULL DEFAULT '',
		read INTEGER NOT NULL DEFAULT 0,
		created_ts INTEGER NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS notes (
		id TEXT PRIMARY KEY,
		keyword TEXT NOT NULL UNIQUE,
		content TEXT NOT NULL,
		category TEXT DEFAULT '',
		name TEXT DEFAULT '',
		parent_id TEXT DEFAULT '',
		is_folder INTEGER DEFAULT 0,
		sort INTEGER DEFAULT 0,
		tags TEXT DEFAULT '',
		is_note INTEGER DEFAULT 0,
		format TEXT DEFAULT 'markdown',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT ''
	)`,

	// 笔记修订历史：每次保存前把「旧内容」拍下来，供误覆盖 / 误删后回滚。
	// 刻意不建外键：删笔记时修订由墓碑一并带走，恢复时和主体一起回来；
	// 加了 FK 反而会在恢复顺序上多一层约束。
	`CREATE TABLE IF NOT EXISTS note_revisions (
		id TEXT PRIMARY KEY,
		note_id TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL,
		tags TEXT NOT NULL DEFAULT '[]',
		reason TEXT NOT NULL DEFAULT 'save',
		created_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS plugins (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		version TEXT NOT NULL,
		author TEXT DEFAULT '',
		description TEXT DEFAULT '',
		category TEXT DEFAULT '',
		icon TEXT DEFAULT '',
		enabled INTEGER DEFAULT 1,
		usage_count INTEGER DEFAULT 0,
		capabilities TEXT DEFAULT '[]',
		permissions TEXT DEFAULT '{}',
		config TEXT DEFAULT '{}',
		installed_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS plugin_data (
		plugin_id TEXT NOT NULL,
		key TEXT NOT NULL,
		value TEXT,
		PRIMARY KEY (plugin_id, key)
	)`,

	`CREATE TABLE IF NOT EXISTS usage_frecency (
		key TEXT PRIMARY KEY,
		type TEXT NOT NULL DEFAULT '',
		label TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		count INTEGER NOT NULL DEFAULT 1,
		last_used TEXT NOT NULL,
		input TEXT NOT NULL DEFAULT ''
	)`,

	`CREATE TABLE IF NOT EXISTS todos (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		done INTEGER NOT NULL DEFAULT 0,
		priority TEXT NOT NULL DEFAULT 'none',
		due_date TEXT DEFAULT '',
		note TEXT DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		completed_at TEXT DEFAULT '',
		start_time TEXT DEFAULT '',
		end_time TEXT DEFAULT '',
		reminder_time TEXT DEFAULT '',
		reminder_sent INTEGER DEFAULT 0,
		tags TEXT DEFAULT '',
		recurrence TEXT DEFAULT '',
		parent_id TEXT DEFAULT '',
		status TEXT DEFAULT 'todo'
	)`,

	`CREATE TABLE IF NOT EXISTS scheduled_tasks (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		action TEXT NOT NULL DEFAULT 'app',
		target TEXT NOT NULL DEFAULT '',
		working_dir TEXT DEFAULT '',
		http_method TEXT DEFAULT 'GET',
		http_headers TEXT DEFAULT '',
		http_body TEXT DEFAULT '',
		schedule_kind TEXT NOT NULL DEFAULT 'once',
		run_at TEXT DEFAULT '',
		interval_sec INTEGER NOT NULL DEFAULT 0,
		time_of_day TEXT DEFAULT '',
		weekdays TEXT DEFAULT '',
		-- cron_expr / day_of_month：标准 cron 与「每月几号」的显式字段。老库由
		-- columnMigrations 补列，默认 '' / 0 与升级前行为一致（0 = 沿用旧口径）。
		cron_expr TEXT NOT NULL DEFAULT '',
		day_of_month INTEGER NOT NULL DEFAULT 0,
		enabled INTEGER NOT NULL DEFAULT 1,
		notify INTEGER NOT NULL DEFAULT 1,
		notify_channels TEXT NOT NULL DEFAULT 'system,webhook',
		-- retry_count：定时触发失败后的重试次数（0=不重试）。新增列，老库由
		-- columnMigrations 补上；默认 0 保证升级后行为与之前一致。
		retry_count INTEGER NOT NULL DEFAULT 0,
		-- AI 定时任务（2026-11-13）：ai_mode 只被 action='ai' 读取；ai_scope 预留
		-- 「回到同一会话」（当前只支持 new）；有效期与通知策略对所有动作通用。
		-- 默认值必须对齐升级前行为：老任务 notify_policy='always' 照旧每次都通知，
		-- 有效期为空 = 不限，ai_mode 为空 = 不是 AI 动作。
		ai_mode TEXT NOT NULL DEFAULT '',
		ai_scope TEXT NOT NULL DEFAULT 'new',
		valid_from TEXT NOT NULL DEFAULT '',
		valid_until TEXT NOT NULL DEFAULT '',
		notify_policy TEXT NOT NULL DEFAULT 'always',
		next_run TEXT DEFAULT '',
		last_run TEXT DEFAULT '',
		last_status TEXT DEFAULT '',
		last_result TEXT DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS monitors (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		-- kind/target：探测类型与目标。http 走 url（老列，牵着证书检查与地址校验）；
		-- tcp/process/cmd 走 target。默认 'http' 让老库升级后行为不变。
		kind TEXT NOT NULL DEFAULT 'http',
		target TEXT NOT NULL DEFAULT '',
		url TEXT NOT NULL DEFAULT '',
		method TEXT NOT NULL DEFAULT 'GET',
		interval_sec INTEGER NOT NULL DEFAULT 60,
		timeout_sec INTEGER NOT NULL DEFAULT 10,
		expected_status TEXT NOT NULL DEFAULT '2xx',
		follow_redirects INTEGER NOT NULL DEFAULT 1,
		enabled INTEGER NOT NULL DEFAULT 1,
		notify_down INTEGER NOT NULL DEFAULT 1,
		notify_up INTEGER NOT NULL DEFAULT 1,
		last_status TEXT DEFAULT '',
		last_checked_at TEXT DEFAULT '',
		last_checked_ts INTEGER NOT NULL DEFAULT 0,
		last_latency_ms INTEGER NOT NULL DEFAULT 0,
		last_status_code INTEGER NOT NULL DEFAULT 0,
		last_error TEXT DEFAULT '',
		skip_tls_verify INTEGER NOT NULL DEFAULT 0,
		cert_warn_days INTEGER NOT NULL DEFAULT 14,
		cert_expires_at INTEGER NOT NULL DEFAULT 0,
		last_cert_warned INTEGER NOT NULL DEFAULT 0,
		content_match_type TEXT NOT NULL DEFAULT 'none',
		content_match_pattern TEXT NOT NULL DEFAULT '',
		down_alert_threshold INTEGER NOT NULL DEFAULT 1,
		consecutive_down INTEGER NOT NULL DEFAULT 0,
		group_name TEXT NOT NULL DEFAULT '',
		latency_alert_ms INTEGER NOT NULL DEFAULT 0,
		-- 自定义请求头 / 请求体：POST/PUT/PATCH 类健康检查（带 token 的接口、
		-- 需要提交 JSON 的探针）没有这两列就只能带空 body 发出去，等于方法形同虚设。
		-- headers 存 "Name: Value" 每行一条，便于编辑与人工核对。
		http_headers TEXT NOT NULL DEFAULT '',
		http_body TEXT NOT NULL DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		deleted_at TEXT DEFAULT '',
		maintenance_until INTEGER NOT NULL DEFAULT 0,
		mute_until INTEGER NOT NULL DEFAULT 0,
		-- 内容变化检测的基线：hash 是本轮正文的规范化摘要，changed_at 是上次判定变化的时刻。
		-- 二者都是运行态，不参与「编辑监控」的字段回填（见 UpdateMonitor）。
		content_hash TEXT NOT NULL DEFAULT '',
		content_changed_at INTEGER NOT NULL DEFAULT 0
	)`,

	`CREATE TABLE IF NOT EXISTS monitor_logs (
		id TEXT PRIMARY KEY,
		monitor_id TEXT NOT NULL,
		checked_at TEXT DEFAULT '',
		checked_ts INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'down',
		status_code INTEGER NOT NULL DEFAULT 0,
		latency_ms INTEGER NOT NULL DEFAULT 0,
		error TEXT DEFAULT '',
		changed INTEGER NOT NULL DEFAULT 0
	)`,

	`CREATE TABLE IF NOT EXISTS plugin_exec_logs (
		id TEXT PRIMARY KEY,
		plugin_id TEXT NOT NULL,
		command_id TEXT NOT NULL,
		executed_at TEXT DEFAULT '',
		executed_ts INTEGER NOT NULL DEFAULT 0,
		success INTEGER NOT NULL DEFAULT 0,
		duration_ms INTEGER NOT NULL DEFAULT 0,
		result TEXT DEFAULT '',
		error TEXT DEFAULT '',
		trigger TEXT DEFAULT 'manual'
	)`,

	// ai_spaces 空间：一组任务的容器，绑定一个目录。
	//
	// 为什么要单独一张表而不是把「是不是空间」打在会话上：空间与任务是一对多，
	// 而会话表里没有「父会话」这个概念。用一条 is_space 标记表达不了
	// 「这个空间里有哪几个任务」，最后只能去 LIKE 标题，那不是结构。
	//
	// 目录（cwd）绑在空间上而不是每个任务各存一份：同一个项目下的十几条对话
	// 几乎总是同一个目录，各存一份意味着换目录要改十几行，且必然改漏。
	// 任务自己的 cwd 仍可用（ai_conversations.cwd）——它表示「这条对话临时换了个目录」，
	// 解析时以任务自己的为准，为空才回退到空间。
	`CREATE TABLE IF NOT EXISTS ai_spaces (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		cwd TEXT NOT NULL DEFAULT '',
		-- kind：'' 普通空间 / 'schedule' 定时任务专属空间（侧栏用闹钟图标）
		-- / 'ssh' SSH 助手空间（侧栏用终端图标，任务由连接产生）。
		-- task_id：该空间归属的定时任务 id，普通空间为空。靠它精确做「改名同步」
		-- 「删任务连带空间」「执行时把会话放回去」，不用拿空间名反查任务。
		kind TEXT NOT NULL DEFAULT '',
		task_id TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,
	// ai_conversations: cwd 是这个对话绑定的工作目录（用户选的文件夹）；
	// space_id 非空表示它属于某个空间（侧栏收在空间下而不是「任务」组里）；
	// mode 是创建时就选定的任务类型（对话/翻译/总结/解释/使用教程），
	// 存库是因为它要跟着这个任务走——切走再回来、甚至重启应用，模式都不该变。
	// skills 是这条对话选中的技能名（JSON 数组，空串 = 从未选过 → 走全局默认）。
	//
	// 新库直接带这些列，老库靠 columnMigrations 补——两处都要有，漏一边就是
	// 「新装用户能用、老用户升级后列不存在」。
	`CREATE TABLE IF NOT EXISTS ai_conversations (
		id TEXT PRIMARY KEY,
		title TEXT DEFAULT '',
		summary TEXT DEFAULT '',
		cwd TEXT NOT NULL DEFAULT '',
		space_id TEXT NOT NULL DEFAULT '',
		mode TEXT NOT NULL DEFAULT 'chat',
		-- scene 能力档（assistant / readonly），与 mode 正交：
		-- mode 是「这条任务要 AI 干什么」（任务模板），scene 是「这条任务准它用多大能力」。
		-- 以前两者挤在 mode 一个字段里，于是「翻译一条」和「能不能停服务」被绑在一起。
		-- 老库由 columnMigrations 补成空串，读取时按 mode 推导，行为不变。
		scene TEXT NOT NULL DEFAULT '',
		skills TEXT NOT NULL DEFAULT '',
		permission TEXT NOT NULL DEFAULT '',
		profile_id TEXT NOT NULL DEFAULT '',
		worktree_path TEXT NOT NULL DEFAULT '',
		worktree_branch TEXT NOT NULL DEFAULT '',
		starred INTEGER NOT NULL DEFAULT 0,
		-- unread / schedule_id：定时任务跑出来的会话标成未读，用户点开才清。
		-- schedule_id 让运行历史能反查「这次跑出了哪个会话」，也供「继续对话」用。
		-- 两者都是 0 / '' 起步，存量会话升级后行为完全不变。
		unread INTEGER NOT NULL DEFAULT 0,
		schedule_id TEXT NOT NULL DEFAULT '',
		-- 任务状态（WP17）：让「清单」和「继续」有落点。
		--
		-- 此前 plan_update 只走 SSE 事件，前端一刷新就没了，中断后更是无从恢复；
		-- 而「继续」只是一条普通 user 消息，模型只好从零重新规划。
		-- 这三个字段把「这条对话在做什么、做到哪了」变成可持久化的事实：
		--   goal        当前目标（一句，取首条用户消息）
		--   plan        最近一次清单的完整 JSON（形状同 tools.PlanUpdate）
		--   plan_status running（还有未完成项）/ done（全打勾）/ ''（从未规划过）
		-- 默认值全部不改变升级前行为：没有任何清单的会话就是 ''。
		goal TEXT NOT NULL DEFAULT '',
		plan TEXT NOT NULL DEFAULT '',
		plan_status TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		prompt_tokens INTEGER DEFAULT 0,
		completion_tokens INTEGER DEFAULT 0,
		-- 上一发请求上游实测输入 token；进程内缓存重启即丢，落库后水位不回退到估算。
		measured_request_tokens INTEGER NOT NULL DEFAULT 0,
		model TEXT NOT NULL DEFAULT '',
		request_count INTEGER NOT NULL DEFAULT 0
	)`,
	// ai_messages: tool_calls 是这一条回复期间发生的工具调用（JSON 数组，由
	// services/ai 写入，db 只当中转）。tool_rounds 是「用了几轮」——
	// 与 len(tool_calls) 不是一回事：一轮可以并发调多个工具，两者都要留，
	// 否则界面上「调了几轮」只能靠猜。
	`CREATE TABLE IF NOT EXISTS ai_messages (
		id TEXT PRIMARY KEY,
		conv_id TEXT NOT NULL REFERENCES ai_conversations(id) ON DELETE CASCADE,
		role TEXT NOT NULL,
		content TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		prompt_tokens INTEGER NOT NULL DEFAULT 0,
		completion_tokens INTEGER NOT NULL DEFAULT 0,
		cached_tokens INTEGER NOT NULL DEFAULT 0,
		estimated_tokens INTEGER NOT NULL DEFAULT 0,
		stopped INTEGER NOT NULL DEFAULT 0,
		tool_calls TEXT NOT NULL DEFAULT '',
		tool_rounds INTEGER NOT NULL DEFAULT 0,
		plan TEXT DEFAULT '',
		wire TEXT NOT NULL DEFAULT '',
		reasoning_content TEXT NOT NULL DEFAULT '',
		reasoning_rounds TEXT NOT NULL DEFAULT '',
		images TEXT NOT NULL DEFAULT '',
		attached_files TEXT NOT NULL DEFAULT '',
		skills TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	)`,

	// AI 编辑快照（回滚点）：一次写盘操作一行，文件本体落在数据目录
	// ai/checkpoints/<conv_id>/<seq>/ 下。
	//
	// 为什么文件不进库：一个快照文件动辄几百 KB，塞进 payload 会让这张表比整个库
	// 还大，而那之后 VACUUM 与备份都会变成用户能感知的卡顿。
	//
	// files 是 JSON 数组（见 db.AICheckpointFile）：一条调用现在只改一个文件，
	// 将来批量改多个时不用动表结构。
	`CREATE TABLE IF NOT EXISTS ai_checkpoints (
		id TEXT PRIMARY KEY,
		conv_id TEXT NOT NULL DEFAULT '',
		seq INTEGER NOT NULL DEFAULT 0,
		tool_call_id TEXT NOT NULL DEFAULT '',
		tool TEXT NOT NULL DEFAULT '',
		files TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	)`,

	// AI 审批结果明细：一次「停下来问用户」一行。
	//
	// 只记真的问过人的那些（auto 放行不记，否则读文件会把这张表灌满）。
	// 为什么要有它：闸门设得太严时用户的表现是「AI 变笨了」，然后一路点拒绝，
	// 最后把整个功能关掉——只有「拒绝了几次、卡在哪几个工具上」这个数能说明问题，
	// 没有它就只能靠猜。
	`CREATE TABLE IF NOT EXISTS ai_approvals (
		id TEXT PRIMARY KEY,
		conv_id TEXT NOT NULL DEFAULT '',
		call_id TEXT NOT NULL DEFAULT '',
		tool TEXT NOT NULL DEFAULT '',
		decision TEXT NOT NULL DEFAULT '',
		remember INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,

	// AI 后台任务：模型用 run_command(background=true) 起的临时进程。
	//
	// 不并进 scheduled_tasks：那是用户配的定时任务（有调度、有重试、用户看得见），
	// 这是模型为了「跑个 dev server 看看」临时起的东西，生命周期完全不同，
	// 混在一起会让「我配的定时任务呢」在列表里找不着。
	//
	// log_path 指向 <dataDir>/ai/jobs/<id>.log：输出可能很长（一条 build 几十 MB），
	// 塞进库会让备份与 VACUUM 变成用户能感知的卡顿。
	// pid 留着是为了退出时能整组杀掉——它是独立进程组，宿主退出不会带走它。
	`CREATE TABLE IF NOT EXISTS ai_jobs (
		id TEXT PRIMARY KEY,
		conv_id TEXT NOT NULL DEFAULT '',
		label TEXT NOT NULL DEFAULT '',
		command TEXT NOT NULL DEFAULT '',
		cwd TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'running',
		exit_code INTEGER NOT NULL DEFAULT 0,
		log_path TEXT NOT NULL DEFAULT '',
		pid INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		started_at TEXT NOT NULL,
		ended_at TEXT NOT NULL DEFAULT ''
	)`,

	// AI 用量明细：一次模型调用一行。
	//
	// 为什么不复用 ai_conversations 上的累加列：那是 upsert 口径，只能回答「这个会话一共
	// 用了多少」，答不了「今天花了多少钱」「哪个模型最费」。日期与模型必须跟这一次调用
	// 绑在一起才有意义，而累加列每次都被覆盖成最新值。
	// 删会话时明细不清（conv_id 不建外键约束）：历史花费不该因为清理对话而消失。
	//
	// run_id / node_id 是「多 agent 编排」的成本归集维度：一次 run 会把 token 摊在
	// 多个子 agent 上，只有 conv 维度时答不了「这次编排到底烧了多少」。
	// 归集用独立列而不是塞进 kind —— kind 已经在表达 chat/ask/title/summary 的语义，
	// 两个维度混在一列里，以后既不能按 kind 统计也不能按 run 统计。
	`CREATE TABLE IF NOT EXISTS ai_usage (
		id TEXT PRIMARY KEY,
		conv_id TEXT NOT NULL DEFAULT '',
		run_id TEXT NOT NULL DEFAULT '',
		node_id TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'chat',
		prompt_tokens INTEGER NOT NULL DEFAULT 0,
		completion_tokens INTEGER NOT NULL DEFAULT 0,
		cached_tokens INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,

	// ── 多 agent 编排的三张表（run / node / event）──────────────────────────
	//
	// 为什么必须进库而不是只放在内存里：一次 run 要能「跑到一半关窗口、重开后
	// 还能看到跑到哪一步」，也要能回答「上周那次定时编排为什么失败」。
	// 只存在内存里的执行树，重启即失忆，且没法做 run 级成本归集。
	//
	// 三级关系的语义：
	//   run   —— 一次编排（一个目标）。子 agent 共享同一个 run，不另起 run。
	//   node  —— run 里的一个执行单元（一个 role 的一次派活），parent_id 表达谁派的谁，
	//            这棵树就是前端要展示的 run 树。
	//   event —— 执行过程中发生的结构化事件（tool/tool_result/notice/error/done），
	//            按 seq 单调递增，供「轮询增量拉取」与事后回放。
	//
	// token / reasoning 这类流式碎片不落 event 表：一次回答能产生上千帧，
	// 落进去只会让表爆炸；完整正文在 ai_messages 里已经有了。
	`CREATE TABLE IF NOT EXISTS agent_runs (
		id TEXT PRIMARY KEY,
		conv_id TEXT NOT NULL DEFAULT '',
		goal TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'running',
		cwd TEXT NOT NULL DEFAULT '',
		trigger TEXT NOT NULL DEFAULT 'chat',
		budget_tokens INTEGER NOT NULL DEFAULT 0,
		used_tokens INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,
	// agent_nodes: seq 由库分配（同一 run 内 MAX+1），不信任调用方传入——
	// 并发派活时两个节点可能同时拿到「我要第 3 个」，排序就乱了。
	// ON DELETE CASCADE 让「删 run」一步到底，不必记得先删节点再删事件。
	`CREATE TABLE IF NOT EXISTS agent_nodes (
		id TEXT PRIMARY KEY,
		run_id TEXT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
		parent_id TEXT NOT NULL DEFAULT '',
		seq INTEGER NOT NULL DEFAULT 0,
		stage INTEGER NOT NULL DEFAULT 0,
		depends_on TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT '',
		task TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'pending',
		cwd TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		result TEXT NOT NULL DEFAULT '',
		prompt_tokens INTEGER NOT NULL DEFAULT 0,
		completion_tokens INTEGER NOT NULL DEFAULT 0,
		started_at TEXT NOT NULL DEFAULT '',
		ended_at TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS agent_events (
		id TEXT PRIMARY KEY,
		run_id TEXT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
		node_id TEXT NOT NULL DEFAULT '',
		seq INTEGER NOT NULL DEFAULT 0,
		kind TEXT NOT NULL DEFAULT '',
		payload TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	)`,

	// SSH 主机与会话树节点（文件夹与主机同表，用 is_folder 区分，与 notes 一致）。
	// parent_id / is_folder / sort / env 是 P2「会话树 + 多标签」的前置字段，
	// 现在就加，避免后期对用户库做数据迁移。
	`CREATE TABLE IF NOT EXISTS ssh_hosts (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		host TEXT NOT NULL DEFAULT '',
		port INTEGER NOT NULL DEFAULT 22,
		user TEXT NOT NULL DEFAULT '',
		auth_type TEXT NOT NULL DEFAULT 'password',
		password TEXT NOT NULL DEFAULT '',
		key_path TEXT NOT NULL DEFAULT '',
		key_passphrase TEXT NOT NULL DEFAULT '',
		legacy_algorithms INTEGER NOT NULL DEFAULT 0,
		env TEXT NOT NULL DEFAULT 'test',
		-- 跳板机：另一台 ssh_hosts 主机的 id，空串 = 直连。链式可多级，
		-- 环由门面层在保存/连接时挡住（DB 不建外键，删跳板由 DeleteSshHost 解绑）。
		jump_host_id TEXT NOT NULL DEFAULT '',
		parent_id TEXT NOT NULL DEFAULT '',
		is_folder INTEGER NOT NULL DEFAULT 0,
		sort INTEGER NOT NULL DEFAULT 0,
		remark TEXT NOT NULL DEFAULT '',
		-- 以下 9 列一次加齐（2026-11-13 SSH 增强）：主机级 MCP 授权、自定义
		-- 标签/颜色/图标、登录后命令与自动应答、ProxyCommand 及其显式确认、
		-- 可配保活间隔。分多次迁移要反复动 baseTables + columnMigrations +
		-- sshHostCols + INSERT/UPDATE 五处，老用户每升一次级都要跑一遍 ALTER，
		-- 不如一次补齐；所有默认值都刻意等于升级前的行为。
		-- proxy_command 只存字符串，导入进来的默认 enabled=0：外部命令不能在
		-- 用户没看过、没点确认的情况下被自动执行（见 internal/sshconfig）。
		mcp_allowed INTEGER NOT NULL DEFAULT 0,
		tags TEXT NOT NULL DEFAULT '',
		color TEXT NOT NULL DEFAULT '',
		icon TEXT NOT NULL DEFAULT '',
		post_login_command TEXT NOT NULL DEFAULT '',
		auto_reply_sudo INTEGER NOT NULL DEFAULT 0,
		proxy_command TEXT NOT NULL DEFAULT '',
		proxy_command_enabled INTEGER NOT NULL DEFAULT 0,
		keepalive_interval INTEGER NOT NULL DEFAULT 45,
		last_connected_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	// 已信任的主机密钥。主键含 key_type：同一台服务器可同时有 ed25519/ecdsa/rsa，
	// 只按 host+port 存一条会导致「协商到另一个算法就误报指纹变更」。
	`CREATE TABLE IF NOT EXISTS ssh_known_hosts (
		host TEXT NOT NULL,
		port INTEGER NOT NULL,
		key_type TEXT NOT NULL,
		fingerprint TEXT NOT NULL,
		added_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (host, port, key_type)
	)`,

	// 密码库：跨场景复用的账号密码（浏览器自动填充、SSH、数据库、WebDAV、API Key 共用一张表）。
	//
	// 为什么单独一张表而不是继续塞 app_state：app_state 是「一个键一个值」的扁平存储，
	// 没法按 host/kind 检索、没法记使用次数、也没法让用户逐条管理。
	//
	// 安全取舍（与 ssh_hosts 同一套）：secret 列存密文，读取接口一律不投影这一列，
	// 只回 has_secret 布尔；明文只在「即将使用」的瞬间由 GetCredentialSecret 解出。
	//
	// 刻意不加进 snapshot.go 的 syncExtraTables：密码库不随 WebDAV 备份/快照离开本机。
	// 代价是换机后需要重新录入 —— 这与「密码不外泄」是同一个取舍的两面。
	//
	// source/source_id 记录来源（如 source='ssh_host' + source_id=<主机 id>），
	// 用于「从密码库填充」时的单向溯源，本表不反写来源。
	`CREATE TABLE IF NOT EXISTS credentials (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'login',
		username TEXT NOT NULL DEFAULT '',
		secret TEXT NOT NULL DEFAULT '',
		host TEXT NOT NULL DEFAULT '',
		port INTEGER NOT NULL DEFAULT 0,
		url TEXT NOT NULL DEFAULT '',
		notes TEXT NOT NULL DEFAULT '',
		tags TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT '',
		source_id TEXT NOT NULL DEFAULT '',
		favorite INTEGER NOT NULL DEFAULT 0,
		use_count INTEGER NOT NULL DEFAULT 0,
		last_used_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	// 定时任务执行历史（append-only）。每条执行（自动到点 / 手动「立即运行」）
	// 落一条；任务名做快照，重命名/删除后仍可追溯。保留策略在 InsertScheduleRun 内执行，
	// 避免无限增长：每任务仅留最近 N 条，并清理超过 D 天的记录。
	`CREATE TABLE IF NOT EXISTS schedule_runs (
		id TEXT PRIMARY KEY,
		task_id TEXT NOT NULL,
		task_name TEXT DEFAULT '',
		run_at TEXT DEFAULT '',
		status TEXT DEFAULT '',
		result TEXT DEFAULT '',
		duration_ms INTEGER NOT NULL DEFAULT 0,
		created_ts INTEGER NOT NULL DEFAULT 0
	)`,

	// AI 提示词库：用户自己的「一句话指令」模板。
	//
	// 为什么不复用 skills：技能是 skills/<名字>/SKILL.md，装 = 把目录拷进去，
	// 作用是让模型知道「这类活有现成套路」，生命周期跟着文件走；
	// 提示词是用户自己的话术，要在界面上增删改、要能带变量（{{date}} / {{selection}}），
	// 点一下把正文填进输入框，生命周期跟着库走（进备份、进快照）。
	// 两者入口也不同：技能是 / 里的胶囊，提示词是 + 面板里的一段正文。
	//
	// source_key 是内置条目的稳定身份：升级时按它判「这条是不是已经有了」。
	// 不用 name 判断——用户改名后就匹配不上，会重复插一份新的。
	// 空串表示用户自建（不受版本影响，也不允许被内置文案覆盖）。
	`CREATE TABLE IF NOT EXISTS ai_prompts (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		builtin INTEGER NOT NULL DEFAULT 0,
		source_key TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	// 文件置物架：只记路径、不搬文件。kind 是加入时判定的 file/dir，
	// 用于选图标；原文件后来被删也不自动清理，由 service 层 os.Stat 标失效。
	`CREATE TABLE IF NOT EXISTS file_shelf (
		id TEXT PRIMARY KEY,
		path TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		created_ts INTEGER NOT NULL DEFAULT 0,
		last_opened_ts INTEGER NOT NULL DEFAULT 0
	)`,

	// 知识库分组（多库隔离）。
	//
	// 为什么单独一张表而不是在 kb_sources 上放个字符串分类：分类要能改名、
	// 排序、显示文档数，而且删库时要连带清掉整个库的索引——那是三张表的事务，
	// 没有实体表就没地方挂这个操作。
	//
	// name 允许为空串：默认库用空名字，界面按当前语言显示「默认知识库」，
	// 这样中英文界面不会出现一份写死的「默认知识库」文案。
	// icon 存一个 emoji，仅作视觉区分，不参与逻辑。
	`CREATE TABLE IF NOT EXISTS kb_libraries (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		icon TEXT NOT NULL DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	// 知识库源文件：只登记路径与指纹，不搬文件本体。
	//
	// 为什么原地引用：用户的文档在自己的目录里持续演进，复制进 dataDir 就等于
	// 制造一份永不更新的死副本。这里存 mtime+size 做快筛、hash 做确认，
	// 变化时按 hash 判要不要重建索引（同一份文件反复「另存」不会重复调 embedding）。
	//
	// status 是索引流水线的状态机：
	//   pending → parsing → chunking → embedding → ready
	//   任一步失败 → failed（err 带原因）；文件不见了 → missing；
	//   换过 embedding 模型 → stale（旧向量与新模型不可比，等用户点重建）
	// 刻意区分 failed 与「向量未建立」：后者源仍是 ready，检索降级为纯关键词。
	//
	// path 仍然是全局 UNIQUE 而不是 (library_id, path)：一份文档只属于一个库。
	// 允许重复登记会让「改了文件、两个库各自重建」产生两份向量，
	// 检索时还会因为 source 去重逻辑把另一份挤掉。
	`CREATE TABLE IF NOT EXISTS kb_sources (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		library_id TEXT NOT NULL DEFAULT '',
		path TEXT NOT NULL UNIQUE,
		ext TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0,
		mtime INTEGER NOT NULL DEFAULT 0,
		hash TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'pending',
		chunk_count INTEGER NOT NULL DEFAULT 0,
		page_count INTEGER NOT NULL DEFAULT 0,
		err TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	// 知识库切片：检索的最小单位。
	//
	// vec 是归一化后的 float32 小端数组（dim*4 字节）。归一化之后余弦退化成点积，
	// 检索时省掉每行一次开方——这是纯 Go 无 CGO 环境下唯一可行的向量方案
	// （sqlite-vec 需要加载 C 扩展，modernc 驱动不支持）。
	//
	// embed_model 存在行上而不是全局配置：换模型时按行比对就知道哪些要重算，
	// 也允许分两批用不同模型建索引而不互相污染。
	`CREATE TABLE IF NOT EXISTS kb_chunks (
		id TEXT PRIMARY KEY,
		source_id TEXT NOT NULL,
		idx INTEGER NOT NULL DEFAULT 0,
		heading TEXT NOT NULL DEFAULT '',
		text TEXT NOT NULL DEFAULT '',
		char_count INTEGER NOT NULL DEFAULT 0,
		page INTEGER NOT NULL DEFAULT 0,
		vec BLOB,
		dim INTEGER NOT NULL DEFAULT 0,
		embed_model TEXT NOT NULL DEFAULT '',
		UNIQUE(source_id, idx)
	)`,

	// 条目 / 笔记 / 待办三者的互链边。单独建表而不是在三张表里塞 JSON：
	// 「谁链接了我」是核心体验，行内 JSON 只能全表扫三遍且要双向对称维护。
	// 不在删除主体时级联清理 —— 回收站整行恢复后 id 不变，关联应自动回来；
	// 悬空的边由查询侧按 label 容错展示，不假装目标还在。
	`CREATE TABLE IF NOT EXISTS entity_links (
		id TEXT PRIMARY KEY,
		src_type TEXT NOT NULL,
		src_id TEXT NOT NULL,
		dst_type TEXT NOT NULL,
		dst_id TEXT NOT NULL DEFAULT '',
		dst_label TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'manual',
		created_at TEXT NOT NULL
	)`,

	// SSH 命令片段：用户自己攒的常用命令，跟着快照走。
	// 表名不能叫 snippets —— 上面的迁移会把 snippets 合并/重命名为 notes。
	// 也不往 notes 里塞 category：那会污染笔记列表与 AI 上下文。
	`CREATE TABLE IF NOT EXISTS ssh_commands (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		command TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL DEFAULT '',
		usage_count INTEGER NOT NULL DEFAULT 0,
		sort INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`,

	// 专注会话：番茄钟此前只把历史写进 localStorage，换设备/清缓存即丢，
	// 也无法做周月统计与「按任务累计耗时」。这里只记「一次专注的结果」，
	// 不记运行中的计时状态 —— 后者仍归前端的 localStorage（切页恢复用），
	// 两者边界刻意分明：数据库里只留已结束、可统计的事实。
	// todo_id / title 在结束时快照：待办之后被删或改名，历史仍读得懂。
	`CREATE TABLE IF NOT EXISTS focus_sessions (
		id TEXT PRIMARY KEY,
		todo_id TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		minutes INTEGER NOT NULL DEFAULT 0,
		started_at TEXT NOT NULL,
		ended_at TEXT NOT NULL,
		done INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,

	// 下载任务元数据 + 终态快照。
	//
	// 进度/速度仍然只在内存里用 aria2 的实时值渲染（双写会打架），这里落的是
	// 「aria2 重启后自己也记不住」的那部分：状态、总大小、错误原文、结束时间。
	// aria2 的 tellStopped 是纯内存态，进程一退，已完成/失败的任务就彻底没了；
	// 落一份到库里，下载页才能在重启后继续显示历史记录（见 ListDlTasks 的用法）。
	`CREATE TABLE IF NOT EXISTS dl_tasks (
		gid TEXT PRIMARY KEY,
		url TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		save_dir TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT '',
		total INTEGER NOT NULL DEFAULT 0,
		completed INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL DEFAULT 0,
		finished_at INTEGER NOT NULL DEFAULT 0
	)`,

	mailFoldersDDL,
	mailMessagesDDL,
	mailAttachmentsDDL,
	mailSyncDDL,
	mailDraftsDDL,
}

// notesFtsDDL 笔记全文索引（trigram 普通内容表）的建表语句。
// 抽成常量是因为重建索引（rebuildNoteIndex）在 DROP 损坏表后也要用同一句，
// 不能和 ftsTables 里的副本各写一份、改一处漏一处。
const notesFtsDDL = `CREATE VIRTUAL TABLE IF NOT EXISTS notes_fts USING fts5(
	name,
	content,
	tags,
	tokenize='trigram'
)`

// clipboardFtsDDL 剪贴板正文的全文索引（trigram 普通内容表）。
// rowid 与 clipboard_entries.rowid 对齐；增量同步见 syncClipboardIndexRow /
// purgeClipboardIndexOrphans，损坏重建见 rebuildClipboardIndex。
// 与 notes_fts 同范式，不用 external content + delete 触发器（该组合在本构建下
// 会写坏 trigram 虚拟表，报 267）。
const clipboardFtsDDL = `CREATE VIRTUAL TABLE IF NOT EXISTS clipboard_fts USING fts5(
	text_content,
	tokenize='trigram'
)`

// ftsTables FTS5 全文索引（虚拟表，必须用 CREATE VIRTUAL TABLE）
var ftsTables = []string{
	`CREATE VIRTUAL TABLE IF NOT EXISTS items_fts USING fts5(
		id UNINDEXED,
		name,
		value,
		content='items',
		content_rowid='rowid',
		tokenize='unicode61'
	)`,

	// 知识库切片索引。两处和 items_fts 不同，都是刻意的：
	//
	// 1) tokenize='trigram'：unicode61 对中文完全无效——中文没有空格，整句会变成
	//    一个 token，搜「数据库」永远命中不了。trigram 按 3 字滑窗切，中文子串
	//    匹配可用，且零依赖（jieba 那一档的分词器是另一个量级的依赖）。
	//    代价是索引膨胀约 3 倍、查询短于 3 字无结果。
	//
	// 2) 不用 content=''（contentless）：contentless 表删行时必须回传原始文本，
	//    只有 SQLite 3.43+ 且显式开 contentless_delete 才能直接 DELETE。为省一半
	//    空间去赌驱动打包的版本特性不划算——个人规模多存一份正文就是几百 MB。
	//
	// rowid 与 kb_chunks.rowid 对齐，检索时 JOIN 回主表取 vec 与来源信息。
	`CREATE VIRTUAL TABLE IF NOT EXISTS kb_chunks_fts USING fts5(
		text,
		heading,
		tokenize='trigram'
	)`,

	// 脚本任务（青龙式）：正文与依赖文件在 dataDir/scripts/<id>/ 下，磁盘是唯一
	// 真相源；本表只存索引与运行策略（详见 internal/db/script.go 的文件头注释）。
	// 三张表都刻意不进 snapshot 的 syncExtraTables：脚本目录本身不随快照走，
	// 只带元数据回来等于得到一堆指向空文件的记录；要迁移走「导出 zip」。
	`CREATE TABLE IF NOT EXISTS scripts (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		lang TEXT NOT NULL DEFAULT 'python',
		entry TEXT NOT NULL DEFAULT 'main.py',
		interpreter TEXT NOT NULL DEFAULT '',
		default_args TEXT NOT NULL DEFAULT '[]',
		timeout_sec INTEGER NOT NULL DEFAULT 0,
		concurrency INTEGER NOT NULL DEFAULT 1,
		auto_install INTEGER NOT NULL DEFAULT 0,
		pinned INTEGER NOT NULL DEFAULT 0,
		mcp_allowed INTEGER NOT NULL DEFAULT 0,
		-- http_allowed：允许通过本机 HTTP 触发执行（逐脚本授权，默认关）。
		-- 与 mcp_allowed 是两个独立的口子：MCP 面向 AI 客户端，HTTP 面向
		-- 外部程序/定时器。用一个开关兼管两者会让「给 AI 开了」变成
		-- 「顺带对任何拿到 token 的本地进程也开了」。
		http_allowed INTEGER NOT NULL DEFAULT 0,
		-- trigger_id：每脚本独立的触发凭证（32 位十六进制，空 = 未生成）。
		-- 令牌下沉到脚本级后，泄漏一条不影响其它脚本；URL 里也不再出现脚本 id，
		-- 攻击面收敛成「知道这条随机串」。
		trigger_id TEXT NOT NULL DEFAULT '',
		tags TEXT NOT NULL DEFAULT '',
		run_count INTEGER NOT NULL DEFAULT 0,
		fail_count INTEGER NOT NULL DEFAULT 0,
		last_run TEXT NOT NULL DEFAULT '',
		last_status TEXT NOT NULL DEFAULT '',
		last_duration_ms INTEGER NOT NULL DEFAULT 0,
		sort INTEGER NOT NULL DEFAULT 0,
		-- watch_path：事件触发监听的路径（文件或目录，空 = 不监听）。
		-- 走 5 秒轮询 mtime，不引 fsnotify：脚本目录本来就在本机磁盘上，
		-- 一个 ticker 扫全部启用项的成本远小于多一个原生依赖的维护成本。
		watch_path TEXT NOT NULL DEFAULT '',
		-- watch_enabled：这条脚本是否参与监听（全局总闸之外的逐条开关）。
		-- 默认 1：升级前「有路径就监听」，补列后行为不变。
		watch_enabled INTEGER NOT NULL DEFAULT 1,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT ''
	)`,

	// 脚本变量：script_id 为空 = 全局。env_key / env_value 而不是 key / value
	// （KEY 在部分 SQL 方言里是保留字，且 list 通用列名容易撞）。
	`CREATE TABLE IF NOT EXISTS script_envs (
		id TEXT PRIMARY KEY,
		script_id TEXT NOT NULL DEFAULT '',
		env_key TEXT NOT NULL,
		env_value TEXT NOT NULL DEFAULT '',
		secret INTEGER NOT NULL DEFAULT 0,
		remark TEXT NOT NULL DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,

	// 运行记录：与 schedule_runs 并存（定时触发两边都写，靠 runID 关联）——
	// 手动/HTTP/MCP 触发根本不经过调度器，没有独立记录就查不到这三次运行。
	`CREATE TABLE IF NOT EXISTS script_runs (
		id TEXT PRIMARY KEY,
		script_id TEXT NOT NULL,
		script_name TEXT NOT NULL DEFAULT '',
		trigger_kind TEXT NOT NULL DEFAULT 'manual',
		status TEXT NOT NULL DEFAULT 'running',
		exit_code INTEGER NOT NULL DEFAULT 0,
		duration_ms INTEGER NOT NULL DEFAULT 0,
		log_path TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		ai_patch TEXT NOT NULL DEFAULT '',
		started_at TEXT NOT NULL DEFAULT '',
		finished_at TEXT NOT NULL DEFAULT ''
	)`,

	// 笔记正文/标题/标签的全文索引。
	// 与 items_fts（unicode61）不同，这里必须用 trigram：笔记以中文为主，
	// unicode61 没有空格就把整句切成一个 token，搜「数据库」永远 0 命中。
	// 用「普通内容表」（索引里自己存一份 name/content/tags，与 kb_chunks_fts 同范式），
	// 而非 external content：本构建下 trigram + external content + 命令式 'delete' 触发器
	// 在写入时会把虚拟表写坏（SQLITE_CORRUPT_VTAB / 267），实测复现。普通内容表配
	// 直接 DELETE 删除则稳定。正文在索引里多存一份，个人量级可接受（知识库亦如此）。
	// 重建逻辑见 rebuildNoteIndex；索引的增量同步已由整表重建取代（触发器会死锁，见该注释）。
	// 书签/网页条目的存活状态（死链检查结果）。
	//
	// 单独建表而不是给 items 加列：探活结果是易失数据（每次检查整行覆盖），
	// 与条目本身的编辑语义无关；混进 items 会让「补列 → 迁移 → 绑定 → 前端全量
	// 重拉」跟着一起动，而这张表只有书签页会读。
	// content_hash 用来判断「内容是否悄悄变了」（同 URL 但页面已换），
	// 只在用户勾选深度检查时写入，平时为空。
	// 订阅源与抓下来的条目。条目按 (source_id, guid) 去重，重复抓取不会刷屏；
	// 不写进 items 表是为了不污染书签统计与沉寂判定，收藏/稍后读用 starred 标记。
	`CREATE TABLE IF NOT EXISTS feed_sources (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		url TEXT NOT NULL DEFAULT '',
		kind TEXT NOT NULL DEFAULT 'auto',
		enabled INTEGER NOT NULL DEFAULT 1,
		interval_min INTEGER NOT NULL DEFAULT 60,
		keywords TEXT NOT NULL DEFAULT '',
		last_fetch_at TEXT NOT NULL DEFAULT '',
		last_fetch_ts INTEGER NOT NULL DEFAULT 0,
		etag TEXT NOT NULL DEFAULT '',
		last_modified TEXT NOT NULL DEFAULT '',
		last_error TEXT NOT NULL DEFAULT '',
		sort INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,

	`CREATE TABLE IF NOT EXISTS feed_entries (
		id TEXT PRIMARY KEY,
		source_id TEXT NOT NULL,
		guid TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		url TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		published_at TEXT NOT NULL DEFAULT '',
		fetched_at TEXT NOT NULL DEFAULT '',
		read INTEGER NOT NULL DEFAULT 0,
		starred INTEGER NOT NULL DEFAULT 0,
		UNIQUE(source_id, guid)
	)`,

	`CREATE TABLE IF NOT EXISTS item_health (
		item_id TEXT PRIMARY KEY,
		status TEXT NOT NULL DEFAULT '',
		http_code INTEGER DEFAULT 0,
		final_url TEXT DEFAULT '',
		err_msg TEXT DEFAULT '',
		content_hash TEXT DEFAULT '',
		changed INTEGER DEFAULT 0,
		checked_at TEXT DEFAULT '',
		FOREIGN KEY (item_id) REFERENCES items(id) ON DELETE CASCADE
	)`,

	notesFtsDDL,
	clipboardFtsDDL,
	mailFtsDDL,
}

// ftsTriggers 同步 items ↔ items_fts 的触发器
var ftsTriggers = []string{
	`CREATE TRIGGER IF NOT EXISTS items_ai AFTER INSERT ON items BEGIN
		INSERT INTO items_fts(rowid, id, name, value) VALUES (new.rowid, new.id, new.name, new.value);
	END`,
	`CREATE TRIGGER IF NOT EXISTS items_ad AFTER DELETE ON items BEGIN
		INSERT INTO items_fts(items_fts, rowid, id, name, value) VALUES ('delete', old.rowid, old.id, old.name, old.value);
	END`,
	`CREATE TRIGGER IF NOT EXISTS items_au AFTER UPDATE ON items BEGIN
		INSERT INTO items_fts(items_fts, rowid, id, name, value) VALUES ('delete', old.rowid, old.id, old.name, old.value);
		INSERT INTO items_fts(rowid, id, name, value) VALUES (new.rowid, new.id, new.name, new.value);
	END`,
}

// migrate 按固定顺序执行所有幂等初始化与旧库升级步骤。
// 各阶段实现见 schema_migrate.go；这里只保留编排，方便一眼核对顺序契约
// （补列 → 建索引 → 写数据 → 全文索引自愈）。
func (d *Database) migrate() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	steps := []struct {
		name string
		fn   func() error
	}{
		{"snippets→notes", d.migrateSnippetsToNotes},
		{"基础表/种子/FTS", d.migrateCreateBaseSchema},
		{"补齐缺失列", d.migrateColumns},
		{"补列后索引", d.migratePostIndexes},
		{"存量数据回填", d.migrateDataBackfills},
		{"全文索引自愈", d.ensureFtsIndexes},
		{"工作空间数据归并", d.migrateWorkspaceData},
	}
	for _, step := range steps {
		if err := step.fn(); err != nil {
			return err
		}
	}
	return nil
}

// addColumnIfMissing 为已有表安全新增列（幂等）。
// table/col 均为代码内置常量，非用户输入，故直接拼接 SQL（pragma 表名无法参数化）。
func (d *Database) addColumnIfMissing(table, col, colType string) (bool, error) {
	var count int
	if err := d.conn.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('`+table+`') WHERE name = ?`, col,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("检查列 %s.%s 失败: %w", table, col, err)
	}
	if count == 0 {
		if err := validateColumnType(colType); err != nil {
			return false, err
		}
		if _, err := d.conn.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + colType); err != nil {
			return false, fmt.Errorf("新增列 %s.%s 失败: %w", table, col, err)
		}
		return true, nil
	}
	return false, nil
}

// tableExists 判断表是否存在（用于幂等迁移，如 snippets→notes 重命名）。
func (d *Database) tableExists(name string) bool {
	var cnt int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name = ?`, name).Scan(&cnt); err != nil {
		return false
	}
	return cnt > 0
}

// validColTypeRE 严格约束 addColumnIfMissing 的 colType，防止 ALTER 语句注入。
// 仅允许：基础类型 + 可选 NOT NULL + 可选 DEFAULT（字符串字面量或数字）。
var validColTypeRE = regexp.MustCompile(`^(INTEGER|TEXT|REAL|BLOB)(\s+NOT\s+NULL)?(\s+DEFAULT\s+('[^']*'|[0-9]+))?$`)

func validateColumnType(colType string) error {
	if !validColTypeRE.MatchString(colType) {
		return fmt.Errorf("非法列类型: %q（仅允许类型/NOT NULL/DEFAULT 组合）", colType)
	}
	return nil
}
