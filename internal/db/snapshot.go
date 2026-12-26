package db

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ---- 快照 ----

// ListSnapshots 只取列表要显示的元信息，不带 payload。
//
// payload 是整库导出的 JSON（几 MB 到几十 MB），设置页的快照列表一个字段都不用；
// 原来每打开一次列表就把所有历史快照的完整备份读进内存再通过 Wails 序列化给前端，
// 快照攒到十几个时这一步能到上百 MB。需要内容时走 GetSnapshot 按 id 单条取。
// mapToSnapshot 对缺失的 payload 会填成空串，返回结构与生成绑定都不变。
func (d *Database) ListSnapshots() ([]Snapshot, error) {
	rows, err := d.Query("SELECT id, kind, label, note, size, created_at FROM snapshots ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToSnapshot), nil
}

func (d *Database) GetSnapshot(id string) (*Snapshot, error) {
	row, err := d.QueryOne("SELECT id, kind, label, note, payload, size, created_at FROM snapshots WHERE id = ?", id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, fmt.Errorf("快照不存在")
	}
	s := mapToSnapshot(row)
	return &s, nil
}

func (d *Database) CreateSnapshot(s *Snapshot) error {
	return d.BulkInsert("snapshots", []map[string]interface{}{structToMap(s)})
}

func (d *Database) DeleteSnapshot(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec("DELETE FROM snapshots WHERE id = ?", id)
	return err
}

// restoreCoreTables 核心表：恢复时无条件清空后再写入（历史行为，保持兼容）。
// 顺序与外键/依赖无关，仅保持确定性。
var restoreCoreTables = []struct {
	name string
	sql  string
}{
	{"items", "DELETE FROM items"},
	{"collections", "DELETE FROM collections"},
	{"scenes", "DELETE FROM scenes"},
	{"workspaces", "DELETE FROM workspaces"},
	{"tools", "DELETE FROM tools"},
}

// syncExtraTables 参与备份的扩展表（核心表之外的用户数据与配置）。
//
// 选择标准：用户自己创造或配置、丢了会心疼的内容。刻意排除：
//   - 日志类：activity / monitor_logs / plugin_exec_logs
//   - 隐私且量大：clipboard_entries
//   - 会自我嵌套：snapshots
//   - 机器绑定：app_state（存 sync_config / webdav_config，密码为本机密钥加密，换机解不开）
//   - 下载任务：dl_tasks（gid 与磁盘上的 .aria2 控制文件绑定，换机即失效；
//     未完成任务靠 aria2.session 恢复，故快照里不登记这张表）
//   - 密码库：credentials（密文由本机 DPAPI 的 DEK 加密，搬过去也解不开，
//     走独立的便携包，见 internal/credentials）
//   - 派生索引：*_fts 及其影子表（恢复后按主表重建，见 rebuildKBChunkIndex）
//
// 这些表行数多、列随版本演进（CREATE TABLE + ALTER 叠加），故不做强类型映射，
// 统一走 SnapshotPayload.Tables 的通用通道。
var syncExtraTables = []string{
	"notes", // 笔记树
	// 修订历史跟笔记主体一起走：换机后正文回来了、能回滚的版本全丢了，
	// 比不做修订还糟（用户会以为有历史）。
	"note_revisions",  // 笔记修订历史
	"todos",           // 待办 / 看板
	"scheduled_tasks", // 定时任务
	"monitors",        // 站点监控
	// 订阅源与抓下来的条目：用户自己加的源和攒下来的文章，换机不该丢。
	"feed_sources",
	"feed_entries",
	"plugins",        // 已装插件记录与配置（不含插件文件）
	"plugin_data",    // 插件写入的数据
	"usage_frecency", // 使用频率（影响列表排序）
	// 提示词库：自己攒的话术，换台机器应该还在。
	// 内置条目也一起带过去——source_key 相同，恢复后种子不会重复插。
	"ai_prompts",
	// 置物架：只存路径，换机后路径可能失效但清单本身要保留。
	"file_shelf",
	// 互链边：用户在「条目 ↔ 笔记 ↔ 待办」之间建的关联与正文解析出的 wiki 边，
	// 是独立的用户数据、不随任何主体表重建。这里漏一个表名，快照/云备份就会
	// 完全丢关联（恢复时主体回来了、边全没了），且现象很难联想到白名单。
	"entity_links",
	// 命令片段是用户自己攒的，换机器不该丢（与 ai_prompts 同理）。
	"ssh_commands",
	// 剪贴板常用语：用户攒的常用文本片段，与命令片段同理跟快照走。
	"clipboard_phrases",
	// 专注会话历史：用户攒下来的时间记录，换机器不该丢。
	"focus_sessions",
	// 知识库：分组 → 源 → 切片，顺序即插入顺序，父表必须排在子表之前
	// （kb_sources.library_id 指向 kb_libraries，kb_chunks.source_id 指向 kb_sources）。
	// 只带索引，不带原文件：源路径在换机后可能失效，但分组归属、切片正文
	// 与向量都是用户花时间建的，丢了要重新解析 + 重新 embedding。
	// kb_chunks_fts 不在其中：它是派生索引，恢复后由 rebuildKBChunkIndex 重灌。
	"kb_libraries",
	"kb_sources",
	"kb_chunks",
	// 脚本任务的元数据（策略 / 入口 / 依赖声明）。正文仍在 dataDir/scripts/<id>/，
	// 目录本身不随快照走；换机后记录能回来，脚本文件要靠导出 zip 补。
	"scripts",
}

// restorePayload 将完整快照载荷写回数据库（在事务内调用）。
// RestoreSnapshot 与 RestoreFromJSON 共用此逻辑，避免两份恢复代码漂移。
//
// 核心表一律走 structToMap + 按当前库实际列取交集（insertRow），与扩展表同一套机制：
// 手写 INSERT 的列清单曾经漏过 scenes.env / items.env —— 恢复后场景与条目的运行时
// 版本绑定被静默清空。改成动态列之后，实体结构体新增字段无需再同步这里。
func restorePayload(tx *sql.Tx, payload *SnapshotPayload) error {
	for _, t := range restoreCoreTables {
		if _, err := tx.Exec(t.sql); err != nil {
			return fmt.Errorf("清除%s失败: %w", t.name, err)
		}
	}

	insertAll := func(table string, rows []map[string]interface{}) error {
		cols, err := tableColumnsTx(tx, table)
		if err != nil {
			return fmt.Errorf("读取%s表结构失败: %w", table, err)
		}
		// 同构行（列交集一致）共用一条 prepared statement：事务内 prepare 一次、
		// 逐行 Exec，省掉每行重新拼 SQL + 编译。快照恢复动辄几千行，这笔开销可观。
		// 键是最终 SQL 串：同一张表里不同行的列交集可能不同（老快照缺列），
		// 按 SQL 串分组天然覆盖这种情况。与 KB 切片导入同款做法。
		stmts := map[string]*sql.Stmt{}
		defer func() {
			for _, s := range stmts {
				_ = s.Close()
			}
		}()
		for _, row := range rows {
			query, values, err := buildInsertRow(table, row, cols)
			if err != nil {
				return fmt.Errorf("恢复%s失败: %w", table, err)
			}
			if query == "" {
				continue
			}
			stmt, ok := stmts[query]
			if !ok {
				stmt, err = tx.Prepare(query)
				if err != nil {
					return fmt.Errorf("恢复%s失败: %w", table, err)
				}
				stmts[query] = stmt
			}
			if _, err := stmt.Exec(values...); err != nil {
				return fmt.Errorf("恢复%s失败: %w", table, err)
			}
		}
		return nil
	}

	workspaces := make([]map[string]interface{}, len(payload.Workspaces))
	for i := range payload.Workspaces {
		workspaces[i] = structToMap(&payload.Workspaces[i])
	}
	if err := insertAll("workspaces", workspaces); err != nil {
		return fmt.Errorf("恢复工作空间失败: %w", err)
	}

	scenes := make([]map[string]interface{}, len(payload.Scenes))
	for i := range payload.Scenes {
		scenes[i] = structToMap(&payload.Scenes[i])
	}
	if err := insertAll("scenes", scenes); err != nil {
		return fmt.Errorf("恢复场景失败: %w", err)
	}

	collections := make([]map[string]interface{}, len(payload.Collections))
	for i := range payload.Collections {
		collections[i] = structToMap(&payload.Collections[i])
	}
	if err := insertAll("collections", collections); err != nil {
		return fmt.Errorf("恢复集合失败: %w", err)
	}

	items := make([]map[string]interface{}, len(payload.Items))
	for i := range payload.Items {
		items[i] = structToMap(&payload.Items[i])
	}
	if err := insertAll("items", items); err != nil {
		return fmt.Errorf("恢复项目失败: %w", err)
	}

	tools := make([]map[string]interface{}, len(payload.Tools))
	for i := range payload.Tools {
		tools[i] = structToMap(&payload.Tools[i])
	}
	if err := insertAll("tools", tools); err != nil {
		return fmt.Errorf("恢复工具失败: %w", err)
	}

	// 扩展表：只有备份中确实带了这张表（map 中存在该 key）才清空并写入。
	// 旧版备份没有 Tables 字段，此时不动这些表，避免把用户后来的笔记 / 待办等清空。
	for _, name := range syncExtraTables {
		rows, ok := payload.Tables[name]
		if !ok {
			continue
		}
		if err := replaceTable(tx, name, rows); err != nil {
			return err
		}
	}
	return nil
}

// replaceTable 在事务内用 rows 覆盖整表：先清空，再按当前库的实际列逐行插入。
// 备份中来自其他版本的未知列会被忽略，因此对新旧库的列差异免疫。
func replaceTable(tx *sql.Tx, table string, rows []map[string]interface{}) error {
	if err := validateTable(table); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM " + table); err != nil {
		return fmt.Errorf("清除%s失败: %w", table, err)
	}
	if len(rows) == 0 {
		return nil
	}
	cols, err := tableColumnsTx(tx, table)
	if err != nil {
		return fmt.Errorf("读取%s表结构失败: %w", table, err)
	}
	for _, row := range rows {
		if err := insertRow(tx, table, row, cols); err != nil {
			return fmt.Errorf("恢复%s失败: %w", table, err)
		}
	}
	return nil
}

// insertRow 按「当前库实际列」与 row 的交集插入一行：
// 备份中来自其他版本的未知列会被忽略，因此对新旧库的列差异免疫。
// cols 由调用方一次性取好（整表插入时避免每行都 PRAGMA）。
func insertRow(tx *sql.Tx, table string, row map[string]interface{}, cols map[string]string) error {
	query, values, err := buildInsertRow(table, row, cols)
	if err != nil || query == "" {
		return err
	}
	_, err = tx.Exec(query, values...)
	return err
}

// buildInsertRow 由 row 与实际列的交集拼出 INSERT 语句与参数值。
// row 没有任何有效列时返回空串（无字段可插）。
// 供 insertRow 与快照恢复的 prepared statement 复用两条路径共用。
func buildInsertRow(table string, row map[string]interface{}, cols map[string]string) (string, []interface{}, error) {
	pairs := make([]kvPair, 0, len(row))
	for col, val := range row {
		declType, ok := cols[col]
		if !ok {
			continue
		}
		pairs = append(pairs, kvPair{col, decodeBlobValue(declType, val)})
	}
	if len(pairs) == 0 {
		return "", nil, nil
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].col < pairs[j].col })

	names := make([]string, len(pairs))
	values := make([]interface{}, len(pairs))
	placeholders := make([]string, len(pairs))
	for i, p := range pairs {
		names[i] = p.col
		values[i] = p.val
		placeholders[i] = "?"
	}
	query := "INSERT INTO " + table + " (" + strings.Join(names, ", ") +
		") VALUES (" + strings.Join(placeholders, ", ") + ")"
	return query, values, nil
}

// kvPair 一列名与列值，用于按列名排序后再拼 SQL（map 遍历顺序随机）。
type kvPair struct {
	col string
	val interface{}
}

// decodeBlobValue 还原 JSON 通道丢掉的 BLOB 类型。
//
// encoding/json 把 []byte 编成 base64 字符串（全库只有 kb_chunks.vec 是 BLOB）。
// 原样当 TEXT 绑回去会被存成文本：长度对不上 dim*4，向量检索会把这一行
// 静默跳过（BuildIndex 只按 Dim 过滤），语义搜索就此失效且没有任何报错。
// 只在目标列声明为 BLOB 时解码，TEXT 列的字符串原样返回。
func decodeBlobValue(declType string, val interface{}) interface{} {
	if !strings.EqualFold(declType, "BLOB") {
		return val
	}
	s, ok := val.(string)
	if !ok {
		return val
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return val
	}
	return raw
}

// tableColumnsTx 读取表在当前库中的实际列集合（列名 → 声明类型，表名须先经 validateTable 校验）。
// 用 PRAGMA 而非硬编码白名单：列集合即真实结构，新增/删除列无需同步维护。
// 带上声明类型是为了恢复时把 JSON 里的 base64 字符串还原成 BLOB（见 decodeBlobValue）。
func tableColumnsTx(tx *sql.Tx, table string) (map[string]string, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols := map[string]string{}
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, ctype      string
			dflt             interface{}
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = ctype
	}
	return cols, rows.Err()
}

// collectSnapshotPayload 收集全部业务表为快照载荷。
func (d *Database) collectSnapshotPayload() (*SnapshotPayload, error) {
	workspaces, err := d.ListWorkspaces()
	if err != nil {
		return nil, fmt.Errorf("收集工作空间失败: %w", err)
	}
	sceneRows, err := d.ListTable("scenes")
	if err != nil {
		return nil, fmt.Errorf("收集场景失败: %w", err)
	}
	scenes := mapSlice(sceneRows, mapToScene)
	collectionRows, err := d.ListTable("collections")
	if err != nil {
		return nil, fmt.Errorf("收集集合失败: %w", err)
	}
	collections := mapSlice(collectionRows, mapToCollection)
	itemRows, err := d.ListTable("items")
	if err != nil {
		return nil, fmt.Errorf("收集项目失败: %w", err)
	}
	items := mapSlice(itemRows, mapToItem)
	tools, err := d.ListTools()
	if err != nil {
		return nil, fmt.Errorf("收集工具失败: %w", err)
	}

	// 扩展表按真实表名收集（不做类型映射）。即使表为空也要写入 key，
	// 这样恢复时能识别「备份确实包含这张表」，从而正确清空目标表。
	tables := make(map[string][]map[string]interface{}, len(syncExtraTables))
	for _, name := range syncExtraTables {
		rows, err := d.ListTable(name)
		if err != nil {
			return nil, fmt.Errorf("收集%s失败: %w", name, err)
		}
		tables[name] = rows
	}

	return &SnapshotPayload{
		Workspaces:  workspaces,
		Scenes:      scenes,
		Collections: collections,
		Items:       items,
		Tools:       tools,
		Tables:      tables,
	}, nil
}

func (d *Database) CreateFullSnapshot(label, note string) (*Snapshot, error) {
	payload, err := d.collectSnapshotPayload()
	if err != nil {
		return nil, err
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("序列化快照失败: %w", err)
	}

	s := &Snapshot{
		ID:        newID(),
		Kind:      "full",
		Label:     label,
		Note:      note,
		Payload:   string(payloadBytes),
		Size:      int64(len(payloadBytes)),
		CreatedAt: now(),
	}

	if err := d.CreateSnapshot(s); err != nil {
		return nil, fmt.Errorf("保存快照失败: %w", err)
	}

	return s, nil
}

func (d *Database) RestoreSnapshot(id string) error {
	s, err := d.GetSnapshot(id)
	if err != nil {
		return err
	}

	var payload SnapshotPayload
	if err := json.Unmarshal([]byte(s.Payload), &payload); err != nil {
		return fmt.Errorf("解析快照载荷失败: %w", err)
	}

	if err := d.Transaction(func(tx *sql.Tx) error {
		return restorePayload(tx, &payload)
	}); err != nil {
		return err
	}
	// notes 在事务里被 replaceTable 整表覆盖，而 notes_fts 已无触发器可自动同步
	// （items_fts 靠 external-content 触发器能自同步，notes_fts 是普通内容表不行）。
	// kb_chunks 同理：kb_chunks_fts 没有任何触发器，整表换行后 rowid 全变，
	// 不重灌索引会指向旧行（甚至读到别的切片）。
	// 事务提交、写锁释放后再重建一次，让索引与恢复后的正文一致。重建失败不回滚
	// 已恢复的数据（正文是主体，索引是派生），下次启动 migrate 也会按行数差异自愈。
	if err := d.rebuildNoteIndexWithLock(); err != nil {
		return err
	}
	return d.rebuildKBChunkIndexWithLock()
}

// rebuildKBChunkIndexWithLock 给「调用方没持 d.mu」的恢复入口用（快照 / JSON 整库覆盖）。
func (d *Database) rebuildKBChunkIndexWithLock() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return rebuildKBChunkIndex(d.conn)
}

// ExportFullDataAsJSON 导出全部数据为 JSON 字符串（不创建快照记录）
func (d *Database) ExportFullDataAsJSON() (string, error) {
	payload, err := d.collectSnapshotPayload()
	if err != nil {
		return "", err
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("序列化数据失败: %w", err)
	}
	return string(payloadBytes), nil
}

// RestoreFromJSON 从 JSON 数据恢复（与 RestoreSnapshot 相同逻辑）
func (d *Database) RestoreFromJSON(jsonStr string) error {
	var payload SnapshotPayload
	if err := json.Unmarshal([]byte(jsonStr), &payload); err != nil {
		return fmt.Errorf("解析数据失败: %w", err)
	}

	if err := d.Transaction(func(tx *sql.Tx) error {
		return restorePayload(tx, &payload)
	}); err != nil {
		return err
	}
	// 同 RestoreSnapshot：事务内整表覆盖了 notes / kb_chunks，提交后重建全文索引。
	if err := d.rebuildNoteIndexWithLock(); err != nil {
		return err
	}
	return d.rebuildKBChunkIndexWithLock()
}
