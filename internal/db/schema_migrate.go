package db

import (
	"database/sql"
	"fmt"
	"regexp"
	"time"

	"quickdock/internal/logger"
)

// 以下 migrate* 阶段方法由 migrate() 按固定顺序调用，全部持有 d.mu。
// 顺序契约不可随意调整：补列 → 建索引 → 写数据，且 notes_fts / clipboard_fts
// 的自愈必须在所有数据回填之后（见各阶段内注释）。

// migrateSnippetsToNotes snippets 表迁移为 notes（幂等；兼容旧版本库）。
func (d *Database) migrateSnippetsToNotes() error {
	// 数据迁移：snippets 表迁移为 notes（幂等；兼容旧版本库）。
	// 旧库可能处于三种状态：
	//   1) 只有 snippets —— 直接 RENAME；
	//   2) snippets 与 notes 并存（重命名中途/重复迁移遗留）—— 把 snippets 中 notes 没有的
	//      id 合并进 notes，再删除 snippets，避免 "already another table named notes"；
	//   3) 只有 notes —— 跳过。
	if d.tableExists("snippets") {
		if d.tableExists("notes") {
			if _, err := d.conn.Exec(`
				INSERT OR IGNORE INTO notes
					(id, keyword, content, category, name, parent_id, is_folder, sort, tags, is_note, format, created_at)
				SELECT id, keyword, content, category, name, parent_id, is_folder, sort, tags, is_note, format, created_at
				FROM snippets
				WHERE id NOT IN (SELECT id FROM notes)
			`); err != nil {
				return fmt.Errorf("合并 snippets→notes 失败: %w", err)
			}
			if _, err := d.conn.Exec(`DROP TABLE snippets`); err != nil {
				return fmt.Errorf("删除遗留 snippets 表失败: %w", err)
			}
		} else {
			if _, err := d.conn.Exec(`ALTER TABLE snippets RENAME TO notes`); err != nil {
				return fmt.Errorf("重命名 snippets→notes 失败: %w", err)
			}
		}
	}
	return nil
}

// migrateCreateBaseSchema 建基础表、写内置种子、建 FTS 表与触发器，并升级旧版 notes_fts 结构。
func (d *Database) migrateCreateBaseSchema() error {
	for _, sql := range baseTables {
		if _, err := d.conn.Exec(sql); err != nil {
			return fmt.Errorf("创建表失败: %w", err)
		}
	}

	// 内置提示词：只补缺、不覆盖（详见 seedAIPrompts 注释）。
	// 放在建表之后、列补齐之前：它只依赖 ai_prompts 自身的列，与其它表的 ALTER 无关。
	if err := d.seedAIPrompts(); err != nil {
		return fmt.Errorf("写入内置提示词失败: %w", err)
	}
	// 常用语首次安装预设：只在新库且表为空时写一次，标记落 app_state（详见注释）。
	if err := d.seedClipboardPhrases(); err != nil {
		return fmt.Errorf("写入常用语预设失败: %w", err)
	}

	for _, sql := range ftsTables {
		if _, err := d.conn.Exec(sql); err != nil {
			return fmt.Errorf("FTS5 创建失败: %w", err)
		}
	}

	// 创建 FTS5 同步触发器
	for _, sql := range ftsTriggers {
		if _, err := d.conn.Exec(sql); err != nil {
			return fmt.Errorf("FTS5 触发器创建失败: %w", err)
		}
	}

	// 清理旧版 notes_fts 触发器（notes_ai / notes_ad / notes_au）。
	// 早期版本用 external content + trigram + 命令式 'delete' 触发器维护索引，
	// 在写入时会把虚拟表写坏（SQLITE_CORRUPT_VTAB / 267），存量损坏库里这些触发器
	// 还在。新方案改用写入后整表重建（见 rebuildNoteIndex）、不再依赖触发器，
	// 但这里必须显式 DROP 掉残留的旧触发器——否则下面的迁移 UPDATE notes 仍会触发
	// 它们再次写坏 notes_fts，启动即 267。IF EXISTS 保证全新库也能安全跳过。
	for _, tr := range []string{"notes_ai", "notes_ad", "notes_au"} {
		if _, err := d.conn.Exec(`DROP TRIGGER IF EXISTS ` + tr); err != nil {
			return fmt.Errorf("删除旧笔记索引触发器 %s 失败: %w", tr, err)
		}
	}

	// 结构升级：旧版 notes_fts 是 external content / contentless 表（DDL 里带 content=）。
	// 上面 ftsTables 用的是 CREATE VIRTUAL TABLE IF NOT EXISTS，遇到已存在的旧表会直接
	// 跳过，旧结构就残留了——外部内容表不自己存正文，后续整表重灌 / 删除语义完全不同，
	// 而且正是 267 的根源。必须在这里按 DDL 判定并 DROP 重建为普通内容表。
	// 新的普通内容表 DDL 不含 content=，判定不会误伤；rebuildNoteIndex 末尾会重新灌入。
	var existingFtsDDL string
	err := d.conn.QueryRow(`SELECT COALESCE(sql,'') FROM sqlite_master WHERE type='table' AND name='notes_fts'`).Scan(&existingFtsDDL)
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("读取 notes_fts 定义失败: %w", err)
	}
	if regexp.MustCompile(`(?i)content\s*=`).MatchString(existingFtsDDL) {
		if _, err := d.conn.Exec(`DROP TABLE notes_fts`); err != nil {
			return fmt.Errorf("删除旧结构 notes_fts 失败: %w", err)
		}
		if _, err := d.conn.Exec(notesFtsDDL); err != nil {
			return fmt.Errorf("重建 notes_fts 失败: %w", err)
		}
		logger.I("[db] 笔记全文索引结构升级：external content → 普通内容表")
	}

	// 回填存量条目：只补索引里缺的 rowid，重复启动不会重灌。
	d.conn.Exec(`INSERT INTO items_fts(rowid, id, name, value)
		SELECT rowid, id, name, value FROM items
		WHERE NOT EXISTS (SELECT 1 FROM items_fts WHERE items_fts.rowid = items.rowid)`)
	return nil
}

// migrateColumns 为旧库补齐新增列（幂等），集中记录本次实际补了哪些列。
func (d *Database) migrateColumns() error {
	// 安全兜底：为旧数据库补齐新增列。
	// 使用统一 helper，任何一步的"检查列"或"ALTER"失败都立即返回，
	// 避免错误被后续步骤覆盖（原实现共用一个 err 变量，前一步错误会被后一步
	// 成功的查询覆盖，导致不完整的 schema 被当作迁移成功）。
	type colMig struct {
		table, col, colType string
	}
	columnMigrations := []colMig{
		// 任务状态（WP17）：老库补成空串 —— 没有清单的会话行为与升级前完全一致，
		// 不会凭空多出一段「续跑」提示。
		{"ai_conversations", "goal", "TEXT NOT NULL DEFAULT ''"},
		{"ai_conversations", "plan", "TEXT NOT NULL DEFAULT ''"},
		{"ai_conversations", "plan_status", "TEXT NOT NULL DEFAULT ''"},
		// 后台任务归属会话：老库补成空串（未归属），升级后面板按当前会话过滤时
		// 这些历史行自然不再出现，但行本身与日志都保留，仍由 PurgeAIJobs 到期清理。
		{"ai_jobs", "conv_id", "TEXT NOT NULL DEFAULT ''"},
		// 后台任务用途短句：复用模型工具参数里的 _activeForm；老库补成空串，面板回退显示命令。
		{"ai_jobs", "label", "TEXT NOT NULL DEFAULT ''"},
		// 邮件中心按文件夹离线正文开关：老库补 0（维持按需拉取）。
		{"mail_folders", "offline", "INTEGER NOT NULL DEFAULT 0"},
		{"mail_messages", "message_id", "TEXT NOT NULL DEFAULT ''"},
		{"mail_messages", "in_reply_to", "TEXT NOT NULL DEFAULT ''"},
		{"mail_messages", "refs", "TEXT NOT NULL DEFAULT ''"},
		{"ssh_hosts", "jump_host_id", "TEXT NOT NULL DEFAULT ''"},
		// SSH 增强（2026-11-13）：9 列一次性补齐。默认值全部对齐升级前行为——
		// MCP 授权默认关、ProxyCommand 默认不启用、保活仍是 45 秒，
		// 升级后不会出现「莫名多开了一个监听」或「Agent 突然能连生产机」。
		{"ssh_hosts", "mcp_allowed", "INTEGER NOT NULL DEFAULT 0"},
		{"ssh_hosts", "tags", "TEXT NOT NULL DEFAULT ''"},
		{"ssh_hosts", "color", "TEXT NOT NULL DEFAULT ''"},
		{"ssh_hosts", "icon", "TEXT NOT NULL DEFAULT ''"},
		{"ssh_hosts", "post_login_command", "TEXT NOT NULL DEFAULT ''"},
		{"ssh_hosts", "auto_reply_sudo", "INTEGER NOT NULL DEFAULT 0"},
		{"ssh_hosts", "proxy_command", "TEXT NOT NULL DEFAULT ''"},
		{"ssh_hosts", "proxy_command_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"ssh_hosts", "keepalive_interval", "INTEGER NOT NULL DEFAULT 45"},
		{"clipboard_entries", "copy_count", "INTEGER DEFAULT 0"},
		{"clipboard_entries", "image_hash", "TEXT"},
		{"clipboard_entries", "note", "TEXT DEFAULT ''"},
		{"clipboard_entries", "text_type", "TEXT DEFAULT ''"},
		{"plugins", "installed_at", "TEXT NOT NULL DEFAULT ''"},
		{"plugins", "updated_at", "TEXT NOT NULL DEFAULT ''"},
		{"plugins", "category", "TEXT DEFAULT ''"},
		{"plugins", "capabilities", "TEXT DEFAULT '[]'"},
		{"plugins", "permissions", "TEXT DEFAULT '{}'"},
		{"plugins", "icon", "TEXT DEFAULT ''"},
		{"plugins", "usage_count", "INTEGER DEFAULT 0"},
		{"usage_frecency", "type", "TEXT NOT NULL DEFAULT ''"},
		{"usage_frecency", "label", "TEXT NOT NULL DEFAULT ''"},
		{"usage_frecency", "description", "TEXT NOT NULL DEFAULT ''"},
		{"usage_frecency", "input", "TEXT NOT NULL DEFAULT ''"},
		{"todos", "start_time", "TEXT DEFAULT ''"},
		{"todos", "end_time", "TEXT DEFAULT ''"},
		{"todos", "reminder_time", "TEXT DEFAULT ''"},
		{"todos", "reminder_sent", "INTEGER DEFAULT 0"},
		// todos: 标签系统 + 重复任务
		{"todos", "tags", "TEXT DEFAULT ''"},
		{"todos", "recurrence", "TEXT DEFAULT ''"},
		// monitors: 旧表只有 last_checked_at TEXT，新增 INTEGER 列供精确计算间隔
		{"monitors", "last_checked_ts", "INTEGER NOT NULL DEFAULT 0"},
		{"monitors", "last_checked_at", "TEXT DEFAULT ''"},
		{"monitors", "skip_tls_verify", "INTEGER NOT NULL DEFAULT 0"},
		// monitors: SSL 证书到期提醒 + 内容匹配检测
		{"monitors", "cert_warn_days", "INTEGER NOT NULL DEFAULT 14"},
		{"monitors", "cert_expires_at", "INTEGER NOT NULL DEFAULT 0"},
		{"monitors", "last_cert_warned", "INTEGER NOT NULL DEFAULT 0"},
		{"monitors", "content_match_type", "TEXT NOT NULL DEFAULT 'none'"},
		{"monitors", "content_match_pattern", "TEXT NOT NULL DEFAULT ''"},
		// monitors: 误报抑制（连续 N 次失败才告警）
		{"monitors", "down_alert_threshold", "INTEGER NOT NULL DEFAULT 1"},
		{"monitors", "consecutive_down", "INTEGER NOT NULL DEFAULT 0"},
		// monitors: 分组（列表分区展示）+ 延迟告警阈值（0=关闭；
		// 与连续失败阈值构成「连续 N 次失败且延迟>Xms」多条件告警）
		{"monitors", "group_name", "TEXT NOT NULL DEFAULT ''"},
		{"monitors", "latency_alert_ms", "INTEGER NOT NULL DEFAULT 0"},
		// monitors: 多类型探活（tcp / process / cmd）。默认 'http' 让老库升级后
		// 完全按原行为跑——不加默认值的话老行的 kind 会是 NULL，scan 到空串再归一化也行，
		// 但 SQL 里 `WHERE kind='http'` 这类查询会把老行漏掉，不如在迁移时就定死。
		{"monitors", "kind", "TEXT NOT NULL DEFAULT 'http'"},
		{"monitors", "target", "TEXT NOT NULL DEFAULT ''"},
		// todos: 子任务层级（单层级 checklist）+ 状态字段（status 权威，done 派生）
		{"todos", "parent_id", "TEXT DEFAULT ''"},
		{"todos", "status", "TEXT DEFAULT 'todo'"},
		// ai_messages: reasoning_content（思考过程）
		{"ai_messages", "reasoning_content", "TEXT DEFAULT ''"},
		// ai_messages: 按轮拆开的思考（JSON 数组，见 AIMessage.ReasoningRounds）
		{"ai_messages", "reasoning_rounds", "TEXT DEFAULT ''"},
		// ai_messages: 一次性动作名（空 = 普通对话）
		{"ai_messages", "action", "TEXT DEFAULT ''"},
		// ai_messages: images（图片引用 JSON 数组，仅 user 消息；字节落盘不落库）
		{"ai_messages", "images", "TEXT DEFAULT ''"},
		// ai_messages: 用户插入的文件（JSON 数组，只存 name/path，字节不落库）
		{"ai_messages", "attached_files", "TEXT DEFAULT ''"},
		// ai_conversations: token 用量统计
		{"ai_conversations", "prompt_tokens", "INTEGER DEFAULT 0"},
		{"ai_conversations", "completion_tokens", "INTEGER DEFAULT 0"},
		// ai_conversations: 用量统计按模型拆分所需（model=本次使用的模型名，
		// request_count=该会话累计问答次数 —— token 是累加的，光靠 SUM 推不出请求数）
		{"ai_conversations", "model", "TEXT NOT NULL DEFAULT ''"},
		{"ai_conversations", "request_count", "INTEGER NOT NULL DEFAULT 0"},
		// ai_conversations: 星标（置顶收藏）。0/1 而不是 TEXT：只在 WHERE/排序里用，
		// 而 SQLite 的布尔就是整数，存 'true' 反而要和前端来回转换。
		{"ai_conversations", "starred", "INTEGER NOT NULL DEFAULT 0"},
		// ai_usage: 输入中命中前缀缓存的部分（不含独立单价就是算不准钱的根因）
		{"ai_usage", "cached_tokens", "INTEGER NOT NULL DEFAULT 0"},
		// ai_messages: 单条回复自己那一次调用的用量，用于「回答下方那一行小字」
		// （原实现只有前端内存里的 statMap，刷新或换会话就看不到了）
		{"ai_messages", "model", "TEXT NOT NULL DEFAULT ''"},
		{"ai_messages", "prompt_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"ai_messages", "completion_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"ai_messages", "cached_tokens", "INTEGER NOT NULL DEFAULT 0"},
		// ai_messages: 上下文占用估算（write-time，统计弹窗 SUM 这一列）
		{"ai_messages", "estimated_tokens", "INTEGER NOT NULL DEFAULT 0"},
		// ai_conversations: 上一发请求的实测输入 token（重启后仍沿用）
		{"ai_conversations", "measured_request_tokens", "INTEGER NOT NULL DEFAULT 0"},
		// ai_messages: stopped（这条回复被用户中断，内容是半截的）
		// 中断时后端会把已收到的部分落库，但没有这个标记的话，刷新后看到一句
		// 没说完的话，用户分不清「模型就答了这些」还是「我自己点了停止」。
		{"ai_messages", "stopped", "INTEGER NOT NULL DEFAULT 0"},
		// ai_messages: 工具调用记录与轮次（内置 agent 的审计面）
		{"ai_messages", "tool_calls", "TEXT NOT NULL DEFAULT ''"},
		{"ai_messages", "tool_rounds", "INTEGER NOT NULL DEFAULT 0"},
		// ai_messages: 这条回复自己的任务清单（plan_update 产出的完整 JSON）。
		// 会话级的 ai_conversations.plan 只有一份，重启后分不清是哪条回复创建的，
		// 卡片就会「归到最后一条回答」；消息级落一份才能跟着创建它的回复走。
		{"ai_messages", "plan", "TEXT DEFAULT ''"},
		// ai_messages: 这条用户消息发出时真正挂上的技能名（JSON 数组）。
		// 只为了在聊天里标出来：技能本身是提示词里的「名字 + 路径」，模型读了
		// SKILL.md 也只留一条普通工具行，用户看不出自己选的技能生效了没有。
		// 只写在 user 消息上；老消息为空串 = 不显示（不回填，那时的选择已不可考）。
		{"ai_messages", "skills", "TEXT NOT NULL DEFAULT ''"},
		// ai_conversations: 这个对话绑定的工作目录（用户选的文件夹，绝对路径；空=没绑定）。
		// 存库而不是只放前端内存：换个页面回来、或者重启应用，AI 还得知道自己该在哪个
		// 目录里读文件、改代码。绑在会话上而不是全局设置，是因为同时开两个项目对话是常态。
		{"ai_conversations", "cwd", "TEXT NOT NULL DEFAULT ''"},
		// ai_conversations: 任务归属的空间，以及创建时选定的模式。
		// 老会话 space_id 为空 = 普通任务（侧栏「任务」组）；mode 默认 chat，
		// 与「以前没这个概念时的行为」一致，不需要回填。
		{"ai_conversations", "space_id", "TEXT NOT NULL DEFAULT ''"},
		{"ai_conversations", "mode", "TEXT NOT NULL DEFAULT 'chat'"},
		// ai_conversations: 这条对话选中的技能名（JSON 数组）。空串 = 从未选过，
		// 走 skills.json 的全局默认——老会话因此保持升级前的行为。
		// 技能做成会话级而不是全局开关：「这一步要用翻译技能」是这条任务的事，
		// 不该让另一个对话也跟着变。
		{"ai_conversations", "skills", "TEXT NOT NULL DEFAULT ''"},
		// ai_conversations: 这条对话的执行权限。空串 = 默认权限（敏感操作逐个确认），
		// 'full' = 用户在这个对话里按过「允许完全访问」。
		//
		// 空串当默认值而不是 'default'：老会话升级后自然是空串，不必回填，
		// 而「默认」本来就该是没写过的样子——多一个要校验的取值只会多一处漏判。
		{"ai_conversations", "permission", "TEXT NOT NULL DEFAULT ''"},
		// ai_conversations: 这条任务选中的模型档案 id。老会话补成空串 = 从未单独
		// 选过 → 继续用全局 ai_active_profile，升级不会把用户已经在用的模型换掉。
		{"ai_conversations", "profile_id", "TEXT NOT NULL DEFAULT ''"},
		// ai_conversations: Worktree 隔离工作区。worktree_path 是这条任务独占的
		// git worktree 目录（开任务时建的，空 = 没开），worktree_branch 记它基于
		// 哪个分支。两列都随会话走：关掉再打开、重启应用，工作区归属都还在。
		{"ai_conversations", "worktree_path", "TEXT NOT NULL DEFAULT ''"},
		{"ai_conversations", "worktree_branch", "TEXT NOT NULL DEFAULT ''"},
		// notes 笔记树：新增树形/标题/标签字段
		{"notes", "name", "TEXT DEFAULT ''"},
		{"notes", "parent_id", "TEXT DEFAULT ''"},
		{"notes", "is_folder", "INTEGER DEFAULT 0"},
		{"notes", "sort", "INTEGER DEFAULT 0"},
		{"notes", "tags", "TEXT DEFAULT ''"},
		{"notes", "is_note", "INTEGER DEFAULT 0"},
		{"notes", "format", "TEXT DEFAULT 'markdown'"},
		// scenes: 场景绑定的环境服务（JSON 数组：[{"runtime":"mysql","version":"8.4.3"}]）
		{"scenes", "env", "TEXT NOT NULL DEFAULT ''"},
		// scenes/collections: 侧栏分组（空=未分组）。group 是 SQL 保留字，列名用 group_name。
		{"scenes", "group_name", "TEXT DEFAULT ''"},
		{"collections", "group_name", "TEXT DEFAULT ''"},
		// items: 条目绑定的运行时版本（JSON 数组，与 scenes.env 同形），
		// 打开条目时把对应版本 bin 前置到子进程 PATH（项目级版本切换）
		{"items", "env", "TEXT DEFAULT ''"},
		// activity: 启用操作流水时补齐的三列（老库里该表只有 id/text/created_at）
		{"activity", "kind", "TEXT NOT NULL DEFAULT ''"},
		{"activity", "ref_id", "TEXT NOT NULL DEFAULT ''"},
		{"activity", "created_ts", "INTEGER NOT NULL DEFAULT 0"},
		// activity: 操作来源（ui=用户自己点 / mcp=AI 通过 MCP 工具触发）。
		// 老库的历史记录没有来源信息，一律补成 ui——它们绝大多数确实是手动操作，
		// 且「无法追溯」比「随便标一个 mcp」安全得多（后者会让人以为 AI 动过手）。
		{"activity", "source", "TEXT NOT NULL DEFAULT 'ui'"},
		// tombstones: 回收站启用时补齐的展示名与恢复载荷（老表只有三元主键）
		{"tombstones", "label", "TEXT NOT NULL DEFAULT ''"},
		{"tombstones", "payload", "TEXT NOT NULL DEFAULT ''"},
		// monitors: POST/PUT/PATCH 探测需要的请求头与请求体
		{"monitors", "http_headers", "TEXT NOT NULL DEFAULT ''"},
		{"monitors", "http_body", "TEXT NOT NULL DEFAULT ''"},
		// monitors: 软删（进回收站，与定时任务一致）+ 维护窗口（暂停检测到某 unix 秒）。
		// 老库删除会直接抹掉，升级后改为打标，留出"误删可恢复"的余地。
		{"monitors", "deleted_at", "TEXT DEFAULT ''"},
		{"monitors", "maintenance_until", "INTEGER NOT NULL DEFAULT 0"},
		// monitors: 告警静默窗口（继续探测、只压推送），与维护窗口互补。
		{"monitors", "mute_until", "INTEGER NOT NULL DEFAULT 0"},
		// 内容变化基线：老库补空串/0，第一次检测只建基线不告警。
		{"monitors", "content_hash", "TEXT NOT NULL DEFAULT ''"},
		{"monitors", "content_changed_at", "INTEGER NOT NULL DEFAULT 0"},
		{"monitor_logs", "changed", "INTEGER NOT NULL DEFAULT 0"},
		// scheduled_tasks: 通知渠道拆成 CSV（system=系统通知 / webhook=机器人）。
		// 老库一律补成「两个都要」，与升级前"notify 一开就双发"的行为一致。
		{"scheduled_tasks", "notify_channels", "TEXT NOT NULL DEFAULT 'system,webhook'"},
		// scheduled_tasks: 失败重试次数（0 = 不重试，与升级前行为一致）。
		{"scheduled_tasks", "retry_count", "INTEGER NOT NULL DEFAULT 0"},
		// scheduled_tasks: 标准 cron 表达式 + monthly 的「每月几号」。
		// 存量行拿到 '' / 0，分别代表「不是 cron」与「沿用旧的创建日口径」。
		{"scheduled_tasks", "cron_expr", "TEXT NOT NULL DEFAULT ''"},
		{"scheduled_tasks", "day_of_month", "INTEGER NOT NULL DEFAULT 0"},
		// AI 定时任务与通用调度增强（2026-11-13）。默认值与建表语句逐字一致，
		// 尤其 notify_policy='always'：老任务升级后不能突然收不到通知。
		{"scheduled_tasks", "ai_mode", "TEXT NOT NULL DEFAULT ''"},
		{"scheduled_tasks", "ai_scope", "TEXT NOT NULL DEFAULT 'new'"},
		{"scheduled_tasks", "valid_from", "TEXT NOT NULL DEFAULT ''"},
		{"scheduled_tasks", "valid_until", "TEXT NOT NULL DEFAULT ''"},
		{"scheduled_tasks", "notify_policy", "TEXT NOT NULL DEFAULT 'always'"},
		// 定时跑出来的 AI 会话：未读标记 + 来源任务 id。
		{"ai_conversations", "unread", "INTEGER NOT NULL DEFAULT 0"},
		{"ai_conversations", "schedule_id", "TEXT NOT NULL DEFAULT ''"},
		// AI 能力档：老库补成空串 → 读取时按 mode 推导（tutorial 走 assistant、
		// plan 走只读），升级后工具面与升级前一致，不需要一次全表回填。
		{"ai_conversations", "scene", "TEXT NOT NULL DEFAULT ''"},
		// 定时任务专属空间：kind/task_id 两列。老库补成空串，已有空间一律是普通空间，
		// 升级后不会凭空冒出闹钟图标；第一个 AI 任务保存时才建带标记的新空间。
		{"ai_spaces", "kind", "TEXT NOT NULL DEFAULT ''"},
		{"ai_spaces", "task_id", "TEXT NOT NULL DEFAULT ''"},
		// agent_nodes: DAG 显式编排。stage 是拓扑层级，depends_on 是 JSON 数组
		// 存前驱节点 id。老库的树形节点 stage=0、depends_on='' = 按 parent_id 解释。
		{"agent_nodes", "stage", "INTEGER NOT NULL DEFAULT 0"},
		{"agent_nodes", "depends_on", "TEXT NOT NULL DEFAULT ''"},
		// ai_usage: 多 agent 编排的成本归集维度（老数据为空 = 不属于任何 run）。
		{"ai_usage", "run_id", "TEXT NOT NULL DEFAULT ''"},
		{"ai_usage", "node_id", "TEXT NOT NULL DEFAULT ''"},
		// kb_sources: 知识库分组归属。老库补成空串，由下面的数据迁移统一
		// 归到默认库——注意顺序：补列在前、建索引在后、写数据最后，
		// 挪动任意一步都会在升级路径上炸。
		{"kb_sources", "library_id", "TEXT NOT NULL DEFAULT ''"},
		// 笔记修改时间：老库补成空串，由 migrate 末尾统一回填成 created_at，
		// 升级后「最近编辑」不会把所有历史笔记都挤到 1970。
		{"notes", "updated_at", "TEXT NOT NULL DEFAULT ''"},
		// ai_messages.wire: 这次提问里真正发给模型的工具对话原文
		// （assistant.tool_calls + tool 结果，JSON 数组）。只为下次提问重建历史时
		// 保住上游前缀缓存，老库补成空串 = 退回旧行为（历史里不含工具轮）。
		{"ai_messages", "wire", "TEXT NOT NULL DEFAULT ''"},
		// dl_tasks: 下载历史。status 为空的存量行（升级前只登记过元数据）在
		// 读取时按「状态未知」处理，不假装成已完成。
		{"dl_tasks", "status", "TEXT NOT NULL DEFAULT ''"},
		{"dl_tasks", "total", "INTEGER NOT NULL DEFAULT 0"},
		{"dl_tasks", "completed", "INTEGER NOT NULL DEFAULT 0"},
		{"dl_tasks", "error", "TEXT NOT NULL DEFAULT ''"},
		{"dl_tasks", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
		{"dl_tasks", "finished_at", "INTEGER NOT NULL DEFAULT 0"},
		// scripts.watch_path：事件触发监听的路径（空 = 不监听）。
		// 老库补空串 = 关闭，升级后行为与之前一致。
		{"scripts", "watch_path", "TEXT NOT NULL DEFAULT ''"},
		// 单脚本监听开关：全局总闸（trigger.json 的 WatchEnabled）管「监听循环开不开」，
		// 这一列管「这条脚本参不参与」。默认 1 = 升级后行为不变（有路径就监听）。
		{"scripts", "watch_enabled", "INTEGER NOT NULL DEFAULT 1"},
		// 逐脚本 HTTP 触发授权 + 每脚本独立触发凭证。默认 0 / '' 表示
		// 「升级前没有这个能力」：老用户拿到的是更严的边界，不会凭空多出一个入口。
		{"scripts", "http_allowed", "INTEGER NOT NULL DEFAULT 0"},
		{"scripts", "trigger_id", "TEXT NOT NULL DEFAULT ''"},
		// Ctrl+K 搜索排除标记（1 = 不出现在命令面板结果里）。四张表同一个语义：
		// 老库补 0 表示照旧参与搜索，升级后搜索结果不会突然变少。
		{"workspaces", "no_search", "INTEGER NOT NULL DEFAULT 0"},
		{"scenes", "no_search", "INTEGER NOT NULL DEFAULT 0"},
		{"collections", "no_search", "INTEGER NOT NULL DEFAULT 0"},
		{"items", "no_search", "INTEGER NOT NULL DEFAULT 0"},
		// notifications：结构化 i18n 文案（前端按语言渲染；老记录空串退回 title/body）。
		{"notifications", "i18n", "TEXT NOT NULL DEFAULT ''"},
		// file_shelf.group_name：置物架分组。老库补空串 = 全部落在「未分组」，
		// 与升级前的单层清单完全一致（列表按 group_name 优先排序，空串排最前）。
		{"file_shelf", "group_name", "TEXT NOT NULL DEFAULT ''"},
		// scenes 的最近使用排序（与 collections 同口径）；老库补 0 / NULL，行为与升级前一致。
		{"scenes", "recent", "INTEGER DEFAULT 0"},
		{"scenes", "recent_at", "TEXT"},
	}
	var addedCols []string
	for _, m := range columnMigrations {
		added, aerr := d.addColumnIfMissing(m.table, m.col, m.colType)
		if aerr != nil {
			return aerr
		}
		if added {
			addedCols = append(addedCols, m.table+"."+m.col)
		}
	}
	// 只有旧库升级才会补齐列：留痕可确认「新版本字段是否真的落到用户库」，
	// 正常启动不产生日志（避免每次开机刷屏）。
	if len(addedCols) > 0 {
		logger.I("[db] 旧库结构升级：补齐 %d 个缺失列 %v", len(addedCols), addedCols)
	}
	return nil
}

// migratePostIndexes 补列之后才能创建的索引（顺序契约见内注释）。
func (d *Database) migratePostIndexes() error {
	// 补列之后才能建的索引。
	//
	// 顺序契约：所有索引都放这里，不放进 baseTables。
	// baseTables 里 CREATE TABLE IF NOT EXISTS 对已存在的老表是空操作，
	// 老表的列可能比建表语句少（新增列靠下面的 columnMigrations 补），
	// 索引若紧跟建表语句执行，引用的新列此时还不存在，直接报
	// `SQL logic error: no such column: xxx` 并让整个迁移失败 ——
	// 应用起不来，而日志里只有一句 SQL 报错，完全看不出是顺序问题。
	// v0.0.25 的 activity.created_ts 就是这么崩的。
	postMigrations := []string{
		`CREATE INDEX IF NOT EXISTS idx_dl_tasks_created_at ON dl_tasks(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_items_collection ON items(collection_id)`,
		`CREATE INDEX IF NOT EXISTS idx_clipboard_created_at ON clipboard_entries(created_at)`,
		// 列表默认排序与「按类型筛选后再排序」是两条固定形态，条目上万后没有索引
		// 就是每次全表扫 + filesort；搜索下推后端后这两条路径都变频繁了。
		`CREATE INDEX IF NOT EXISTS idx_clipboard_order ON clipboard_entries(is_pinned DESC, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_clipboard_type_order ON clipboard_entries(content_type, text_type, is_pinned DESC, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_clipboard_dedup_text ON clipboard_entries(content_type, text_content)`,
		`CREATE INDEX IF NOT EXISTS idx_clipboard_dedup_image ON clipboard_entries(content_type, image_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_monitor_logs_mid_ts ON monitor_logs(monitor_id, checked_ts)`,
		`CREATE INDEX IF NOT EXISTS idx_plugin_exec_logs_ts ON plugin_exec_logs(executed_ts)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_messages_conv ON ai_messages(conv_id, created_at)`,
		// 面板每次打开/轮询都按 conv_id 取当前会话的任务，没有这条就是全表扫。
		`CREATE INDEX IF NOT EXISTS idx_ai_jobs_conv ON ai_jobs(conv_id, started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_usage_at ON ai_usage(created_at)`,
		// run 级成本归集：按 run 汇总 token 走这条索引（前端不查全表）。
		`CREATE INDEX IF NOT EXISTS idx_ai_usage_run ON ai_usage(run_id)`,
		// 事件增量拉取是「按 run + seq 递增」的固定形态（500ms 轮询），
		// 没有索引就是每次全表扫 + 排序。
		//
		// UNIQUE 而不是普通索引：seq 的唯一性本来由「同事务内 MAX+1」保证，
		// 但那是代码约定，不是数据库事实。加唯一约束后，未来谁把 AppendAgentEvent
		// 改成「先算后插」的并发写法，会在写入那一刻报错，而不是悄悄产生两条 seq=3
		// ——后者表现为「前端轮询偶尔丢一半事件」，几乎无法从现象反推到原因。
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_events_run_seq ON agent_events(run_id, seq)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_nodes_run ON agent_nodes(run_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_runs_conv ON agent_runs(conv_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_parent ON ssh_hosts(parent_id, sort)`,
		// 删跳板机时要找出「谁引用了它」并解绑，没这条索引就是全表扫。
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_jump ON ssh_hosts(jump_host_id)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_created_ts ON activity(created_ts DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_schedule_runs_task_ts ON schedule_runs(task_id, created_ts DESC)`,
		// 回收站过期清理按 deleted_at 比较，没索引就是每次全表扫 + 把整份 payload 读一遍。
		`CREATE INDEX IF NOT EXISTS idx_tombstones_deleted_at ON tombstones(deleted_at)`,
		// 待办提醒扫描（每 10s 一次）：WHERE reminder_sent=0 AND status<>'done'
		// AND reminder_time<=?，提醒列上有索引就不用全表扫。
		`CREATE INDEX IF NOT EXISTS idx_todos_reminder ON todos(reminder_sent, reminder_time)`,
		// 回滚点：列表按 (conv_id, seq DESC) 取，seq 的唯一性同时由这条索引兜住
		// ——CreateAICheckpoint 用 MAX+1 分配编号，撞车时靠约束报错触发重试，
		// 没有唯一约束就会静默产生两条同号回滚点（表现为「回滚到第 3 步」结果不确定）。
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_checkpoints_conv ON ai_checkpoints(conv_id, seq)`,
		// 审批明细按时间区间聚合「哪个工具老是被拦」，日期列必须有索引：
		// 这张表条数不少（一次提问可能问好几次），而统计永远是按天扫。
		`CREATE INDEX IF NOT EXISTS idx_ai_approvals_created ON ai_approvals(created_at)`,
		// 互链：正向列表按 (src_type,src_id) 取，反链按 (dst_type,dst_id) 取；
		// 唯一索引让「同一篇笔记正文里重复写 [[X]]」只落一条边。
		// 命令片段列表按分类分组后按 sort / 使用次数排，没有这条就是全表扫 + filesort。
		`CREATE INDEX IF NOT EXISTS idx_ssh_commands_order ON ssh_commands(category, sort, usage_count DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_entity_links_uniq ON entity_links(src_type,src_id,dst_type,dst_id,dst_label,kind)`,
		`CREATE INDEX IF NOT EXISTS idx_entity_links_dst ON entity_links(dst_type,dst_id)`,
		`CREATE INDEX IF NOT EXISTS idx_entity_links_src ON entity_links(src_type,src_id)`,
		// 专注统计固定按时间区间扫（今日/7 天/30 天），按任务累计则按 todo_id 分组。
		`CREATE INDEX IF NOT EXISTS idx_focus_sessions_started ON focus_sessions(started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_focus_sessions_todo ON focus_sessions(todo_id)`,
		`CREATE INDEX IF NOT EXISTS idx_feed_entries_source ON feed_entries(source_id, fetched_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_feed_sources_due ON feed_sources(enabled, last_fetch_ts)`,
		// 知识库：切片永远按来源取（重建索引时整份删、预览时整份列），没有这条
		// 就是每次全表扫。source_id+idx 的唯一性已由建表的 UNIQUE 约束保证。
		`CREATE INDEX IF NOT EXISTS idx_kb_chunks_source ON kb_chunks(source_id, idx)`,
		// 向量补齐靠「vec IS NULL」找待办，扫描全库时按 embed_model 判是否过期。
		`CREATE INDEX IF NOT EXISTS idx_kb_chunks_vec ON kb_chunks(embed_model)`,
		`CREATE INDEX IF NOT EXISTS idx_kb_sources_status ON kb_sources(status)`,
		// 分组视图按 library_id 过滤，删除知识库时也靠它找「这个库有哪些源」。
		`CREATE INDEX IF NOT EXISTS idx_kb_sources_library ON kb_sources(library_id, name)`,
		// 密码库：浏览器扩展按 host 精确匹配、内部弹层按 kind 过滤，两条都是高频只读路径。
		`CREATE INDEX IF NOT EXISTS idx_credentials_host ON credentials(host)`,
		`CREATE INDEX IF NOT EXISTS idx_credentials_kind ON credentials(kind, favorite DESC, last_used_at DESC)`,
		// 笔记「最近编辑」按 updated_at 倒序取；修订列表按单篇 + 时间倒序分页。
		`CREATE INDEX IF NOT EXISTS idx_notes_updated_at ON notes(updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_note_revisions_note ON note_revisions(note_id, created_at DESC)`,
		// 脚本：唯一索引是 UpsertScriptEnv 的 ON CONFLICT 靶子 —— 没有它，
		// 保存同名变量会插出两行，运行时的 env 合并就会「后写覆盖先写」，
		// 表现为「改了 Cookie 但脚本用的还是旧值」。
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_script_envs_uniq ON script_envs(script_id, env_key)`,
		// 列表默认「置顶 + 手动排序」，运行历史按脚本 + 时间倒序取，都是固定形态。
		`CREATE INDEX IF NOT EXISTS idx_scripts_order ON scripts(pinned DESC, sort ASC)`,
		`CREATE INDEX IF NOT EXISTS idx_script_runs_script ON script_runs(script_id, started_at DESC)`,
		// 并发闸门与启动时的 running 收尾都按 status 过滤。
		`CREATE INDEX IF NOT EXISTS idx_script_runs_status ON script_runs(status)`,
	}
	for _, sql := range postMigrations {
		if _, err := d.conn.Exec(sql); err != nil {
			return fmt.Errorf("创建索引失败: %w", err)
		}
	}
	return nil
}

// migrateDataBackfills 幂等瀑布式数据回填（用量折算、状态归一、分类补齐等）。
func (d *Database) migrateDataBackfills() error {
	// 数据迁移：AI 用量明细表刚建立时，把老版本累加在会话上的 token 折成一条历史记录。
	//
	// 老数据只有「会话累计」，没有逐次明细，所以一条会话最多折一行、日期取会话最后活跃日、
	// 模型取该会话记下的最后一个 —— 只能保证「总额不丢」，无法还原真实分布。
	// 幂等条件：该会话在 ai_usage 里没有任何行。新版本每次问答都会同时写两边，
	// 所以有明细的会话不会被重复折算。
	if _, err := d.conn.Exec(`
		INSERT INTO ai_usage (id, conv_id, model, kind, prompt_tokens, completion_tokens, created_at)
		SELECT c.id || '-legacy', c.id, COALESCE(c.model, ''), 'legacy',
		       COALESCE(c.prompt_tokens, 0), COALESCE(c.completion_tokens, 0), c.updated_at
		FROM ai_conversations c
		WHERE (COALESCE(c.prompt_tokens, 0) > 0 OR COALESCE(c.completion_tokens, 0) > 0)
		  AND NOT EXISTS (SELECT 1 FROM ai_usage u WHERE u.conv_id = c.id)`); err != nil {
		return fmt.Errorf("折算历史 AI 用量失败: %w", err)
	}

	// 数据迁移：notes 用 keyword 回填 name（幂等；旧 snippets 表已重命名为 notes）
	if _, err := d.conn.Exec(`UPDATE notes SET name = keyword WHERE (name IS NULL OR name = '')`); err != nil {
		return fmt.Errorf("回填 notes.name 失败: %w", err)
	}

	// 数据迁移：待办状态口径归一 —— status 为权威字段，done/completed_at 全部由它派生。
	// 历史 bug：早期版本两字段各自写入（ToggleTodo 只改 done、看板拖拽只改 status），
	// 出现过 status='done' 但 done=0、或 done=1 但 status 为空的行，列表与筛选结果互相矛盾。
	// 三步全幂等，可重复执行：① status 缺失/非法 → 按 done 回填；② 按 status 重算 done；③ completed_at 对齐。
	if _, err := d.conn.Exec(
		`UPDATE todos SET status = CASE WHEN done = 1 THEN 'done' ELSE 'todo' END
		 WHERE status IS NULL OR status NOT IN ('todo','doing','done')`); err != nil {
		return fmt.Errorf("回填待办 status 失败: %w", err)
	}
	if _, err := d.conn.Exec(
		`UPDATE todos SET done = CASE WHEN status = 'done' THEN 1 ELSE 0 END`); err != nil {
		return fmt.Errorf("按 status 重算待办 done 失败: %w", err)
	}
	now := time.Now().Format(time.RFC3339)
	if _, err := d.conn.Exec(
		`UPDATE todos SET completed_at = '' WHERE status <> 'done' AND completed_at <> ''`); err != nil {
		return fmt.Errorf("清理待办 completed_at 失败: %w", err)
	}
	if _, err := d.conn.Exec(
		`UPDATE todos SET completed_at = ? WHERE status = 'done' AND (completed_at IS NULL OR completed_at = '')`, now); err != nil {
		return fmt.Errorf("回填待办 completed_at 失败: %w", err)
	}

	// 数据迁移：CMD 终端工具参数 /c → /k，使命令型项目运行后窗口停留，
	// 可见执行结果/报错，避免静默失败（"无感"）。仅匹配旧值，幂等可重复执行。
	if _, err := d.conn.Exec(`UPDATE tools SET args = '/k {{command}}' WHERE path = 'cmd' AND args = '/c {{command}}'`); err != nil {
		return fmt.Errorf("迁移 CMD 工具参数失败: %w", err)
	}

	// 数据迁移：修复图片条目 created_at 缺失。
	// 历史 bug：InsertClipboardImageEntry 新插入时复用了 findAndBumpLocked 返回的 now，
	// 而该值在“未命中（新插入）”时为 0，导致图片 created_at 被写成 0，
	// ORDER BY created_at DESC 时永远垫底，且会被 DeleteExpiredClipboardEntries
	// 按 created_at < cutoff 误删。此处回填 created_at<=0 的行，按 rowid 保留相对顺序，
	// 幂等可重复执行。
	if _, err := d.conn.Exec(
		`UPDATE clipboard_entries SET created_at = ? + rowid WHERE created_at <= 0`,
		time.Now().UnixMilli(),
	); err != nil {
		return fmt.Errorf("回填 clipboard_entries.created_at 失败: %w", err)
	}

	// 数据迁移：为存量文本条目补齐 text_type 智能分类（入库分类的前置补偿）。
	// 新条目在 InsertClipboardEntry 时已写入；这里只补老数据，幂等。
	if err := d.backfillClipboardTextType(); err != nil {
		return fmt.Errorf("回填 clipboard_entries.text_type 失败: %w", err)
	}
	// 图片条目的 text_type 兼作「OCR 文字 / 用户复制的路径」标记：
	// 升级前已经写好 OCR 文字的行没有这个标记，复制时会把识别文字当文件路径。
	if err := d.backfillClipboardOCRMarker(); err != nil {
		return fmt.Errorf("回填图片 OCR 标记失败: %w", err)
	}

	// 数据迁移：知识库分组。
	//
	// 两步都幂等：① 只在 kb_libraries 为空时建默认库——用户把库全删了再启动
	// 不会莫名其妙多出一个空库；② 只补 library_id 为空的行，已经是别的库的
	// 源不会被抢回来。默认库的 name 故意留空，界面按当前语言显示，
	// 免得英文界面里冒出一个写死的中文库名。
	if _, err := d.conn.Exec(`INSERT INTO kb_libraries (id, name, icon, sort, created_at, updated_at)
		SELECT ?, '', '📚', 0, ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM kb_libraries)`,
		KBLibraryDefaultID, now, now); err != nil {
		return fmt.Errorf("初始化知识库默认分组失败: %w", err)
	}
	if _, err := d.conn.Exec(`UPDATE kb_sources SET library_id = ?
		WHERE library_id IS NULL OR library_id = ''`, KBLibraryDefaultID); err != nil {
		return fmt.Errorf("回填知识库分组失败: %w", err)
	}

	// 老库新增的 updated_at 是空串，用 created_at 兜底。放在所有数据迁移之后：
	// notes_fts 已改用「写入后整表重建」（不再有 notes_au 触发器），这些迁移
	// UPDATE 不会碰索引；末尾的 rebuildNoteIndex 会一次性按最终正文灌入，
	// 顺序不必严格。回填本身也不改 name/content/tags。
	if _, err := d.conn.Exec(`UPDATE notes SET updated_at = created_at
		WHERE updated_at IS NULL OR updated_at = ''`); err != nil {
		return fmt.Errorf("回填 notes.updated_at 失败: %w", err)
	}
	return nil
}

// ensureFtsIndexes 全文索引行数比对与损坏自愈（正常启动只做一次 COUNT）。
func (d *Database) ensureFtsIndexes() error {
	// notes_fts 是普通内容表（trigram）：存量库在触发器创建之前就已有笔记行，
	// 那些行不会自动进索引；更早的损坏库里 notes_fts 本身可能已经 267（虚拟表损坏）。
	// 这里统一交给 rebuildNoteIndex：它先 DELETE 再整表重灌，若表已损坏则 DROP 重建
	// （自愈）。只在不一致 / 损坏时才重建，正常启动跳过不重扫正文。
	// 调用方需持 d.mu；migrate 已持锁（见函数开头）。
	var noteRows, ftsRows int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM notes`).Scan(&noteRows); err != nil {
		return fmt.Errorf("统计 notes 行数失败: %w", err)
	}
	corrupt := false
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM notes_fts`).Scan(&ftsRows); err != nil {
		// 计数都读不出来，说明 notes_fts 已损坏（267 等）——交给 rebuildNoteIndex 自愈。
		logger.W("[db] 笔记全文索引统计失败，将重建自愈: %v", err)
		corrupt = true
		ftsRows = -1
	}
	if corrupt || ftsRows != noteRows {
		if err := d.rebuildNoteIndex(); err != nil {
			return fmt.Errorf("重建笔记全文索引失败: %w", err)
		}
		logger.I("[db] 重建笔记全文索引：notes=%d fts=%d corrupt=%v", noteRows, ftsRows, corrupt)
	}

	// clipboard_fts 与 notes_fts 同口径：存量库（索引创建前已有的剪贴板行）或
	// 损坏库统一自愈；正常启动只做一次 COUNT，不重扫正文。
	var clipRows, clipFtsRows int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM clipboard_entries`).Scan(&clipRows); err != nil {
		return fmt.Errorf("统计 clipboard_entries 行数失败: %w", err)
	}
	clipCorrupt := false
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM clipboard_fts`).Scan(&clipFtsRows); err != nil {
		logger.W("[db] 剪贴板全文索引统计失败，将重建自愈: %v", err)
		clipCorrupt = true
		clipFtsRows = -1
	}
	if clipCorrupt || clipFtsRows != clipRows {
		if err := d.rebuildClipboardIndex(); err != nil {
			return fmt.Errorf("重建剪贴板全文索引失败: %w", err)
		}
		logger.I("[db] 重建剪贴板全文索引：clipboard=%d fts=%d corrupt=%v", clipRows, clipFtsRows, clipCorrupt)
	}
	return nil
}

// migrateWorkspaceData 老库工作空间数据归并 + 标签页持久化键去工作空间化。
func (d *Database) migrateWorkspaceData() error {
	// 数据迁移：应用已去掉工作空间切换，老库里非默认工作空间再也点不到，
	// 里面的数据等于失联。一次性把它们并入默认空间（旧「书签」空间的场景类型补成
	// 「书签」）。幂等：合并完空间就没了，下次启动直接跳过。
	if err := d.mergeWorkspacesIntoDefaultLocked(); err != nil {
		return fmt.Errorf("合并工作空间失败: %w", err)
	}

	// 数据迁移：标签页持久化键去工作空间化（openedSceneIds:<wsId> → openedSceneIds）。
	// 12-05 删工作空间时前端改用裸键，但键值白名单只登记过带后缀的旧形态，
	// 裸键读写全被拒——标签页恢复失效、启动日志刷 ERR（12-09 发现并修白名单）。
	// 这里把遗留值搬进裸键：裸键已有非空值则以它为准（新链路写的就是它），
	// 否则取 rowid 最新的一条遗留值；随后删光遗留键。两步都幂等，可重复执行。
	if _, err := d.conn.Exec(`
		INSERT OR REPLACE INTO app_state (key, value)
		SELECT 'openedSceneIds',
		       COALESCE(
		           (SELECT value FROM app_state WHERE key = 'openedSceneIds' AND value <> ''),
		           (SELECT value FROM app_state WHERE key LIKE 'openedSceneIds:%'
		            ORDER BY rowid DESC LIMIT 1))
		WHERE COALESCE((SELECT value FROM app_state WHERE key = 'openedSceneIds'), '') = ''
		  AND EXISTS (SELECT 1 FROM app_state WHERE key LIKE 'openedSceneIds:%')`); err != nil {
		return fmt.Errorf("迁移标签页持久化键失败: %w", err)
	}
	if _, err := d.conn.Exec(`DELETE FROM app_state WHERE key LIKE 'openedSceneIds:%'`); err != nil {
		return fmt.Errorf("清理标签页遗留键失败: %w", err)
	}
	return nil
}
