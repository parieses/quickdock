package db

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/internal/sysutil"
)

// expandItemVars 打开 item 前替换值/参数中的内置占位符（与文本片段变量一致）：
// {date} {time} {username} {clipboard}。剪贴板读取失败时置空，不阻塞打开。
// 作用范围：命令的 value、网页/快速链接的 URL 等一切进入打开链路的目标文本。
func expandItemVars(s string) string {
	if !strings.Contains(s, "{") {
		return s
	}
	now := time.Now()
	s = strings.NewReplacer(
		"{date}", now.Format("2006-01-02"),
		"{time}", now.Format("15:04:05"),
		"{username}", os.Getenv("USERNAME"),
	).Replace(s)
	if strings.Contains(s, "{clipboard}") {
		s = strings.ReplaceAll(s, "{clipboard}", platform.GetClipboardText())
	}
	return s
}

// itemCols 是 items 的显式列清单（ListAllItems / SearchAllItems / GetMostUsedItems 共用）。
// 必须含 no_search：这几条路径返回的 CollectionItem 曾一律 NoSearch=0，导致 Ctrl+K 与
// MCP 对「单条不参与搜索」的过滤全部空转——勾了开关却照样搜得到。
const itemCols = "id, workspace_id, collection_id, name, type, value, working_directory, tool_id, tool, args, icon, color, remark, plugin_data, no_search, usage_count, sort, created_at, updated_at, env"

// ---- 项目 ----

func (d *Database) ListItems(collectionID string) ([]CollectionItem, error) {
	rows, err := d.ListTableWhere("items", "collection_id = ?", collectionID)
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToItem), nil
}

// fts5MatchQuery 把用户输入转成 FTS5 MATCH 表达式：每个词写成 `"词"*`。
//
// 【为什么必须加引号】MATCH 右侧不是「搜索词」而是一门查询语言，旧实现靠枚举
// 特殊字符替换，漏掉三个就整条 SQL 失败：
//   - `C:\Users`、`E:/pp` 里的 `:` 是列过滤 → no such column: C / E
//   - `/` 属于 NEAR 语法 → fts5: syntax error near "/"
//   - `v1.2.3`、`main.ts` 里的 `.` → fts5: syntax error near "."
//
// 命令面板里贴路径、文件名、版本号是常态，每敲一个字符就发一次检索，
// 于是日志里连刷 W，面板也只剩前端全量池的结果。双引号内一切都是字面量，
// 从语法层面免疫，不必再维护一张永远会漏项的黑名单。
//
// 【为什么 * 必须放在引号外】`"词*"` 里的星号会被字面化：实测 `quick*` 能命中
// `quickdock`，`"quick*"` 一条都命中不了；只有 `"词"*` 才是前缀短语，与改造前
// 「每词加 *」的语义一致，中文前缀（`"数据库"*`）同样成立。
//
// 双引号翻倍是唯一需要的转义（FTS5 用 `""` 表示一个字面 `"`）。空格分词保留 =
// 隐式 AND，与改造前的多词行为一致；AND/OR/NOT/NEAR 在引号内已是字面量，
// 不需要再剥离，顺带也能搜到名字就叫 AND 的项目。
func fts5MatchQuery(query string) string {
	var parts []string
	for _, tok := range strings.Fields(query) {
		parts = append(parts, `"`+strings.ReplaceAll(tok, `"`, `""`)+`"*`)
	}
	return strings.Join(parts, " ")
}

// SearchAllItems 跨全部工作空间搜索项目（使用 FTS5 全文索引）
// query 为空时返回空结果（前端请使用 GetMostUsedItems 获取热数据）
func (d *Database) SearchAllItems(query string) ([]CollectionItem, error) {
	if query == "" {
		return nil, nil
	}

	// FTS5 前缀匹配：每个词 `"词"*`（构造规则见 fts5MatchQuery）。
	// 空串只可能是输入全为空白，此时不查库，前端已有最近使用兜底。
	ftsQuery := fts5MatchQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}

	// items_fts 虚拟表自身含 id/name/value 列，与 items 表同名，SELECT 必须加 items. 前缀限定
	// 只读路径用读锁（RLock）：命令面板全量池扫描不再阻塞写操作（OpenItem 的 usage_count 自增等）。
	// LIMIT 500（原 200）：统一检索层加了每组「查看全部」展开后，面板真正消费的
	// 条数变多了；FTS5 按 rank 排序取头部，扩到 500 的额外成本只是序列化。
	d.mu.RLock()
	rows, err := d.conn.Query(`SELECT `+("items."+strings.ReplaceAll(itemCols, ", ", ", items."))+`
		FROM items_fts JOIN items ON items.rowid = items_fts.rowid
		WHERE items_fts MATCH ?
		ORDER BY rank
		LIMIT 500`, ftsQuery)
	if err != nil {
		d.mu.RUnlock()
		return nil, err
	}
	defer rows.Close()
	items, serr := d.scanItems(rows)
	d.mu.RUnlock()
	if serr == nil {
		d.persistExtractedIcons(items)
	}
	return items, serr
}

// GetMostUsedItems 返回最常使用的项目（按 usage_count 降序，用于命令面板「最近使用」）
func (d *Database) GetMostUsedItems(limit int) ([]CollectionItem, error) {
	if limit <= 0 {
		limit = 30
	}
	d.mu.RLock()
	rows, err := d.conn.Query("SELECT "+itemCols+" FROM items ORDER BY usage_count DESC, updated_at DESC LIMIT ?", limit)
	if err != nil {
		d.mu.RUnlock()
		return nil, err
	}
	defer rows.Close()
	items, serr := d.scanItems(rows)
	d.mu.RUnlock()
	if serr == nil {
		d.persistExtractedIcons(items)
	}
	return items, serr
}

// ListAllItems 返回工作空间的项目（用于命令面板的全量匹配池）。
// 命令面板改用前端对全量池做拼音/子串权威匹配（见 useCommandSearch），
// 避免后端 FTS5 前缀匹配导致拼音与子串搜索完全失效。
//
// 上限 listAllItemsLimit：正常库远不会到这个数，且 FTS5 搜索（SearchAllItems）覆盖其余查询，
// 截断尾部对体验无影响，却能避免条目无界增长时整表读进内存 + scanItems 的开销失控。
const listAllItemsLimit = 5000

func (d *Database) ListAllItems() ([]CollectionItem, error) {
	d.mu.RLock()
	rows, err := d.conn.Query("SELECT "+itemCols+" FROM items ORDER BY usage_count DESC, updated_at DESC LIMIT ?", listAllItemsLimit)
	if err != nil {
		d.mu.RUnlock()
		return nil, err
	}
	defer rows.Close()
	items, serr := d.scanItems(rows)
	d.mu.RUnlock()
	if serr == nil {
		d.persistExtractedIcons(items)
	}
	return items, serr
}

// ItemAuthDirs 返回快捷项里「能当授权目录用」的目录：类型为 dir 的条目，以及任意
// 条目上登记的工作目录。
//
// 为什么不能复用 ListAllItems：后者为了菜单图标回填（persistExtractedIcons）会在返回前
// 对整个结果集做一条大 UPDATE，还要按 usage_count 排序扫 18 列。fsguard 每个工具调用
// 都要问一次授权目录，走那条路等于每次 file_read 都搭上一次全表读 + 一次写事务，
// 与流式落库抢写锁——表现为回答中途卡一下。
//
// 不带 LIMIT：条目总量本身有界，而这里一旦截断就是「排在后面的目录突然没权限」，
// 用户完全无从理解。
func (d *Database) ItemAuthDirs() ([]string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	rows, err := d.conn.Query(
		`SELECT value, working_directory FROM items
		 WHERE (LOWER(type) = 'dir' AND TRIM(value) <> '') OR TRIM(working_directory) <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var value, wd sql.NullString
		if err := rows.Scan(&value, &wd); err != nil {
			return nil, err
		}
		if s := strings.TrimSpace(value.String); s != "" {
			out = append(out, s)
		}
		if s := strings.TrimSpace(wd.String); s != "" {
			out = append(out, s)
		}
	}
	return out, rows.Err()
}

// scanItems 通用 items 行扫描器。
// 调用方必须已持有 d.mu（本方法只被持锁的查询方法调用）。
// 提取成功的图标只在内存里回填 item.Icon，不做 DB 写回——写回归入 persistExtractedIcons，
// 避免在高频只读路径（命令面板全量池扫描）持写锁做磁盘 I/O 从而阻塞全部 DB 访问
// （含 OpenItem 的 usage_count 自增等写操作）。
func (d *Database) scanItems(rows *sql.Rows) ([]CollectionItem, error) {
	var items []CollectionItem
	for rows.Next() {
		var item CollectionItem
		// items 表里只有 id / workspace_id / collection_id / name / value /
		// created_at / updated_at 是 NOT NULL；其余列即便写了 DEFAULT，只要有人
		// 显式 INSERT NULL（或整库合并把旧包的 NULL 带进来）就会是 NULL。
		// 直接 Scan 进 string/int 会让**整批**查询失败——一条脏数据就能让
		// Ctrl+K 全量池、最近使用、FTS 搜索同时空掉。这里统一经 Null* 兜底。
		var (
			typ, workingDir, toolID, tool, args  sql.NullString
			icon, color, remark, pluginData, env sql.NullString
			noSearch, usageCount, sort           sql.NullInt64
		)
		if err := rows.Scan(
			&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Name,
			&typ, &item.Value, &workingDir, &toolID, &tool, &args,
			&icon, &color, &remark, &pluginData, &noSearch,
			&usageCount, &sort, &item.CreatedAt, &item.UpdatedAt, &env,
		); err != nil {
			return nil, err
		}
		item.Type = typ.String
		item.WorkingDirectory = workingDir.String
		item.ToolID = toolID.String
		item.Tool = tool.String
		item.Args = args.String
		item.Icon = icon.String
		item.Color = color.String
		item.Remark = remark.String
		item.PluginData = pluginData.String
		item.Env = env.String
		if noSearch.Valid {
			item.NoSearch = int(noSearch.Int64)
		}
		if usageCount.Valid {
			item.UsageCount = int(usageCount.Int64)
		}
		if sort.Valid {
			item.Sort = int(sort.Int64)
		}
		item.iconFresh = enrichItemIcon(&item)
		items = append(items, item)
	}
	return items, rows.Err()
}

// persistExtractedIcons 把扫描时新提取的图标写回 DB（仅在 icon 为空时），
// 单独走写锁，避免在只读查询热路径持写锁做 I/O。
// WHERE icon = ” 防止并发覆盖用户手动设置的图标；与扫描读之间即便有并发写也安全。
//
// 只收 iconFresh 的项：其余条目的 Icon 是 DB 读出来的既有值，再写一遍既不可能命中
// 也不会改变任何状态，却要为它构造参数、拿写锁，与 AI 流式落库/剪贴板写入抢锁。
func (d *Database) persistExtractedIcons(items []CollectionItem) {
	ids := make([]string, 0, len(items))
	iconVals := make([]string, 0, len(items))
	for i := range items {
		if !items[i].iconFresh || items[i].Icon == "" {
			continue
		}
		ids = append(ids, items[i].ID)
		iconVals = append(iconVals, items[i].Icon)
	}
	if len(ids) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	qs := strings.Repeat("?,", len(ids))
	qs = qs[:len(qs)-1]
	// CASE id WHEN id1 THEN icon1 WHEN id2 THEN icon2 ... → 参数 interleave (id1,icon1,id2,icon2,...)
	_, _ = d.conn.Exec(
		`UPDATE items SET icon = CASE id `+strings.Repeat("WHEN ? THEN ? ", len(ids))+`ELSE icon END
		 WHERE id IN (`+qs+`) AND icon = ''`,
		append(iconValsArgs(ids, iconVals), toIFaceSlice(ids)...)...)
}

// iconValsArgs 生成 `CASE id WHEN id THEN icon ...` 的展开参数（interleave id,icon,...）。
func iconValsArgs(ids, icons []string) []interface{} {
	out := make([]interface{}, 0, len(ids)*2)
	for i := range ids {
		out = append(out, ids[i], icons[i])
	}
	return out
}

// toIFaceSlice 把 []string 转为 []interface{}。
func toIFaceSlice(s []string) []interface{} {
	out := make([]interface{}, len(s))
	for i := range s {
		out[i] = s[i]
	}
	return out
}

// CreateItem 新建条目；workspace_id 由唯一默认空间决定，调用方不再传。
func (d *Database) CreateItem(collectionID, name, itemType, value string) (*CollectionItem, error) {
	name = validateName(name)
	if name == "" {
		return nil, fmt.Errorf("项目名称不能为空")
	}
	if collectionID == "" {
		return nil, fmt.Errorf("集合 ID 不能为空")
	}
	// 条目挂集合，workspace_id 只是冗余归属（导出 / 备份 / 反查会读），仍要写实，
	// 否则那些按空间取的路径会漏掉这一条。
	workspaceID, err := d.defaultWorkspaceID()
	if err != nil {
		return nil, err
	}
	exists, err := d.nameExists("items", "collection_id = ? AND name = ?", collectionID, name)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, fmt.Errorf("名称已存在")
	}

	item := &CollectionItem{
		ID:           newID(),
		WorkspaceID:  workspaceID,
		CollectionID: collectionID,
		Name:         name,
		Type:         itemType,
		Value:        value,
		CreatedAt:    now(),
		UpdatedAt:    now(),
	}
	// 图标解析分两类：应用/exe/lnk 读的是本地文件（毫秒级，同步做）；
	// 网页/快速链接要发网络请求，站点不可达时会把「保存条目」卡住好几秒。
	// 后者先落库，图标在后台补——用户点保存立刻返回，图标回来再回写并通知前端。
	needsNetIcon := itemType == "网页" || itemType == "快速链接"
	if !needsNetIcon {
		if icon := resolveItemIcon(itemType, value); icon != "" {
			item.Icon = icon
		}
	}
	err = d.BulkInsert("items", []map[string]interface{}{structToMap(item)})
	if err == nil && needsNetIcon {
		d.fillItemIconAsync(item.ID, itemType, value)
	}
	return item, err
}

// ItemIconUpdatedHook 图标后台回填完成后的通知。
// 由 services 层注入（db 是叶子包，不认识 Wails 事件），前端据此就地换图标，
// 不必重拉整张列表。
var ItemIconUpdatedHook func(itemID, icon string)

// fillItemIconAsync 后台解析并回写图标（仅网页/快速链接走这条）。
//
// 写回是单列 UPDATE（不碰 updated_at）：补图标不算用户编辑，不该把这行
// 排到「最近更新」前面，也不该让正在编辑的界面看到 updated_at 变化。
func (d *Database) fillItemIconAsync(itemID, itemType, value string) {
	go func() {
		defer logger.RecoverToLog("db:fillItemIcon")
		icon := resolveItemIcon(itemType, value)
		if icon == "" {
			return
		}
		if err := d.ExecuteParams("UPDATE items SET icon = ? WHERE id = ?", []interface{}{icon, itemID}); err != nil {
			logger.W("QuickDock: 回写条目图标失败 id=%s: %v", itemID, err)
			return
		}
		if ItemIconUpdatedHook != nil {
			ItemIconUpdatedHook(itemID, icon)
		}
	}()
}

// SaveUrlAsItem 将 URL 保存为「网页」项目，落入默认空间下的
// 「默认」场景 / 「网页」集合（find-or-create）。命令面板为独立窗口，
// 无法感知主窗口当前选中的集合，故使用固定落点，避免跨窗口状态传递。
// 各辅助方法内部已加锁，此处不持锁。
func (d *Database) SaveUrlAsItem(rawURL string) (*CollectionItem, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("不是有效的 http/https URL")
	}

	// 早期这里会 ensureWorkspace("剪贴板收藏")，等于凭空造出第二个空间——
	// 侧栏没有切空间的入口，这些收藏品等于失联。统一落默认空间。
	sceneID, err := d.ensureScene("默认")
	if err != nil {
		return nil, err
	}
	colID, err := d.ensureCollection(sceneID, "网页")
	if err != nil {
		return nil, err
	}
	return d.CreateItem(colID, u.Host, "网页", rawURL)
}

// 以下 ensure* 均为幂等 find-or-create：并发下若创建因重名失败，回退为查询已有记录。
func (d *Database) ensureWorkspace(name string) (string, error) {
	row, err := d.QueryOne("SELECT * FROM workspaces WHERE name = ?", name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if row != nil {
		return str(row["id"]), nil
	}
	ws, err := d.CreateWorkspace(name)
	if err != nil {
		if row2, e2 := d.QueryOne("SELECT * FROM workspaces WHERE name = ?", name); e2 == nil && row2 != nil {
			return str(row2["id"]), nil
		}
		return "", err
	}
	return ws.ID, nil
}

func (d *Database) ensureScene(name string) (string, error) {
	scenes, err := d.ListScenes()
	if err != nil {
		return "", err
	}
	if len(scenes) > 0 {
		return scenes[0].ID, nil
	}
	sc, err := d.CreateScene(name, "通用", "")
	if err != nil {
		if scenes2, e2 := d.ListScenes(); e2 == nil && len(scenes2) > 0 {
			return scenes2[0].ID, nil
		}
		return "", err
	}
	return sc.ID, nil
}

func (d *Database) ensureCollection(sceneID, name string) (string, error) {
	cols, err := d.ListCollections(sceneID)
	if err != nil {
		return "", err
	}
	if len(cols) > 0 {
		return cols[0].ID, nil
	}
	col, err := d.CreateCollection(sceneID, name, "目录集合", "", "")
	if err != nil {
		if cols2, e2 := d.ListCollections(sceneID); e2 == nil && len(cols2) > 0 {
			return cols2[0].ID, nil
		}
		return "", err
	}
	return col.ID, nil
}

func (d *Database) UpdateItem(id string, updates map[string]interface{}) error {
	if id == "" {
		return fmt.Errorf("id 不能为空")
	}
	newName, newNameOK := updates["name"].(string)
	if _, ok := updates["name"]; ok {
		if newNameOK && validateName(newName) == "" {
			return fmt.Errorf("项目名称不能为空")
		}
	}
	// 改名回写要拿旧名，必须在 updateByID 覆盖前读；updateByID 自带写锁，
	// 这里走带读锁的 QueryOne，不会与它重入。
	var oldName string
	if newNameOK {
		if row, e := d.QueryOne("SELECT name FROM items WHERE id = ?", id); e == nil && row != nil {
			oldName = str(row["name"])
		}
	}
	// 应用/exe/lnk 类型：未显式设置图标且 value/type 变化时，尝试自动提取图标
	var asyncIcon bool
	var iconType, iconValue string
	if _, iconSet := updates["icon"]; !iconSet {
		asyncIcon, iconType, iconValue = d.autoFillItemIcon(id, updates)
	}
	updates["updated_at"] = now()
	if err := d.updateByID("items", id, updates); err != nil {
		return err
	}
	if asyncIcon {
		d.fillItemIconAsync(id, iconType, iconValue)
	}
	// 条目改名会让 [[item:旧名]] 立刻变成悬空链接；与笔记/待办同口径回写。
	// 派生数据失败只记日志，不回滚已经落库的条目编辑。
	if newNameOK && oldName != "" && oldName != newName {
		d.mu.Lock()
		if e := d.rewriteWikiRefsLocked(oldName, newName, "item"); e != nil {
			logger.W("[item] 改名回写 wiki 引用失败 %q -> %q: %v", oldName, newName, e)
		}
		d.mu.Unlock()
	}
	return nil
}

// resolveItemIcon 按类型/值解析应填充的图标：
//   - 网页 / 快速链接：抓取 favicon.ico
//   - 应用 或 .exe/.lnk：提取文件图标
//   - 其它类型：不设置（交由前端回退到类型默认图标）
func resolveItemIcon(itemType, value string) string {
	switch {
	case itemType == "网页" || itemType == "快速链接":
		return platform.FetchFavicon(value)
	case isAppLike(itemType, value):
		return platform.ExtractItemIcon(itemType, value)
	default:
		return ""
	}
}

// enrichItemIcon 读取时自愈：item 无图标且为应用/exe/lnk 类型时，尝试补提取一次。
// 仅对缺失图标的条目生效；ExtractIconBase64 内部有磁盘缓存，二次读取几乎零成本。
// 用于修复「保存时图标提取偶发失败导致 icon 字段永久为空」的历史数据。
// enrichItemIcon 读取时自愈：item 无图标且为应用/exe/lnk 类型时，尝试补提取一次。
// 返回 true 表示「本次真的提取到了图标」，供调用方决定是否需要回写 DB。
func enrichItemIcon(item *CollectionItem) bool {
	if item.Icon != "" || !isAppLike(item.Type, item.Value) {
		return false
	}
	if icon := platform.ExtractItemIcon(item.Type, item.Value); icon != "" {
		item.Icon = icon
		return true
	}
	return false
}

// isAppLike 判断是否为需要提取文件图标的类型（应用 或 exe/lnk 路径）
func isAppLike(itemType, value string) bool {
	if itemType == "应用" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(value))
	return ext == ".exe" || ext == ".lnk"
}

// autoFillItemIcon 在编辑 item（且未显式设置 icon）时，按更新后的类型/值自动处理图标：
//   - 类型或值发生变化：按最新类型/值重新确定（网页→favicon，应用/exe/lnk→文件图标，其它→清空）
//   - 无变化且已有图标：保留，不覆盖
//   - 无变化且无图标：尝试补齐（历史/早期创建的 item）
//
// 网页/快速链接不在这里同步抓 favicon：它要发网络请求，会让「保存」按钮卡住。
// 这种情况返回 async=true，由调用方在落库后交给 fillItemIconAsync 补图标；
// 旧图标保持不动，避免用户只改了个名字就把图标改没了。
func (d *Database) autoFillItemIcon(id string, updates map[string]interface{}) (async bool, iconType, iconValue string) {
	row, err := d.QueryOne("SELECT type, value, icon FROM items WHERE id = ?", id)
	if err != nil || row == nil {
		return false, "", ""
	}
	itemType := str(row["type"])
	value := str(row["value"])
	typeChanged := false
	if t, ok := updates["type"].(string); ok && t != "" && t != itemType {
		itemType = t
		typeChanged = true
	}
	valChanged := false
	if v, ok := updates["value"].(string); ok && v != "" && v != value {
		value = v
		valChanged = true
	}
	// 无变化且已有图标：保留，不覆盖
	if !typeChanged && !valChanged && str(row["icon"]) != "" {
		return false, "", ""
	}
	if itemType == "网页" || itemType == "快速链接" {
		return true, itemType, value
	}
	// 按最新类型/值重新确定图标（本地读取，同步）
	updates["icon"] = resolveItemIcon(itemType, value)
	return false, "", ""
}

// DeleteItem 删除项目（先拍墓碑进回收站，再真删）。
// 捕获失败即放弃删除：误删不可恢复比「删不掉」严重得多。
func (d *Database) DeleteItem(id string) error {
	d.mu.RLock()
	rows, err := captureRows(d.conn, "items", "id = ?", id)
	d.mu.RUnlock()
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil // 本来就不存在，无需墓碑
	}
	if err := d.AddTombstone(RecycleItem, id, rowLabel(rows[0]),
		map[string][]map[string]interface{}{"items": rows}); err != nil {
		return err
	}
	return d.DeleteWhere("items", "id = ?", id)
}

// BatchMoveItems 把 ids 里的条目移动到目标集合，返回成功数与因同名跳过的名字。
//
// items.name 在集合内是业务唯一键（CreateItem 也按它拒绝重名）。批量移动时
// 同名项一律跳过、不覆盖目标端已有内容；否则一次勾选移动就会静默造出两条
// 同名条目，搜索[[item:名字]]也分不清指哪条。已经在目标集合里的项走同一分支。
func (d *Database) BatchMoveItems(ids []string, targetCollectionID string) (int, []string, error) {
	if targetCollectionID == "" {
		return 0, nil, fmt.Errorf("目标集合 ID 不能为空")
	}
	row, err := d.QueryOne("SELECT id FROM collections WHERE id = ?", targetCollectionID)
	if err != nil {
		return 0, nil, err
	}
	if row == nil {
		return 0, nil, fmt.Errorf("目标集合不存在")
	}
	targets, err := d.ListItems(targetCollectionID)
	if err != nil {
		return 0, nil, err
	}
	taken := make(map[string]bool, len(targets))
	nextSort := 0
	for _, it := range targets {
		taken[it.Name] = true
		if it.Sort > nextSort {
			nextSort = it.Sort
		}
	}

	moved := 0
	skipped := []string{}
	for _, id := range ids {
		if id == "" {
			continue
		}
		r, err := d.QueryOne("SELECT name FROM items WHERE id = ?", id)
		if err != nil {
			return moved, skipped, err
		}
		if r == nil {
			continue // 已被其它路径删掉，批量操作不该因此中断
		}
		name := str(r["name"])
		if taken[name] {
			skipped = append(skipped, name)
			continue
		}
		nextSort++
		if err := d.UpdateItem(id, map[string]interface{}{
			"collection_id": targetCollectionID,
			"sort":          nextSort,
		}); err != nil {
			return moved, skipped, err
		}
		taken[name] = true
		moved++
	}
	return moved, skipped, nil
}

// BatchDeleteItems 逐条删除（每条都先拍墓碑进回收站，成本与单条删除相同）。
// 单条失败即停：回收站必须能完整还原这一批，删一半再报错最难收拾。
func (d *Database) BatchDeleteItems(ids []string) (int, error) {
	deleted := 0
	for _, id := range ids {
		if id == "" {
			continue
		}
		if err := d.DeleteItem(id); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

// ---- 打开项目 ----

// resolveItemTool 解析条目级打开工具。
//
//   - toolID 为空，或指向已删除/不存在的工具 → 返回零值 OpenTool（系统默认，
//     execOpen 按 openWithSystemDefault 跟随操作系统打开）；
//   - 命中工具 → 返回该工具（「系统默认」哨兵工具 Path 为空，同样会走系统默认）。
//
// 刻意不回落到 is_default=1 的全局默认工具：「设为默认」的语义只是新建条目时的
// 预设打开工具（前端 getDefaultToolForType），不能把存量空 tool_id 条目悄悄换掉。
func (d *Database) resolveItemTool(toolID string) OpenTool {
	toolID = strings.TrimSpace(toolID)
	if toolID == "" {
		return OpenTool{}
	}
	row, err := d.QueryOne("SELECT * FROM tools WHERE id = ?", toolID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			logger.W("QuickDock: 读取自定义打开工具失败: %v", err)
		}
		return OpenTool{}
	}
	return mapToOpenTool(row)
}

// OpenItem 按 id 打开条目，返回被打开的条目（供调用方记操作流水）。
//
// 只接受 id 是刻意的：旧签名收整个 CollectionItem，等于把「命令 / type / value / args」
// 的解释权交给了调用方——前端（或任何能调绑定的本地进程）传一条
// {type:"命令", value:"calc"} 就能让宿主任意执行命令，完全绕过编辑校验。
// 现在所有字段都从库里按 id 读回，调用方只能选「打开哪一条」，不能决定「打开什么」。
//
// query 只用于替换条目值里的 {query} 占位符（命令面板的行内快捷项），
// 仍然只作用在「库里读出来的那条模板」上，不能新增或改写命令结构。
func (d *Database) OpenItem(id, query string) (*CollectionItem, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("条目 id 不能为空")
	}
	row, err := d.QueryOne("SELECT * FROM items WHERE id = ?", id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("条目不存在或已被删除")
		}
		return nil, err
	}
	item := mapToItem(row)
	if q := strings.TrimSpace(query); q != "" {
		item.Value = strings.ReplaceAll(item.Value, "{query}", q)
	}

	// 打开工具：空 tool_id / 指向已删除工具 ⇒ 零值 OpenTool（execOpen 会走
	// openWithSystemDefault，即「系统默认」跟随操作系统打开）。不能回落到
	// is_default=1 的全局默认工具：条目编辑器里空选项写的是「系统默认」，
	// 一旦用户在设置里把「QuickDock 编辑器」设为默认，所有空 tool_id 的条目
	// （含 exe 应用）会被静默改成用编辑器打开。
	tool := d.resolveItemTool(item.ToolID)

	if err := execOpen(&item, tool); err != nil {
		return &item, err
	}
	// 只在真正打开成功后累加：打不开的条目不该在「最常用」里越排越前。
	d.ExecuteParams("UPDATE items SET usage_count = usage_count + 1 WHERE id = ?", []interface{}{item.ID})
	return &item, nil
}

// OpenAllInCollection 批量打开集合内全部项目。query 非空时替换 Value 里的 {query}
// 占位符，与单项 OpenItem(id, query) 同口径——否则批量打开会把模板原样送进工具。
// 优化点：默认工具只查一次 + usage_count 单条批量累加（原实现 N 项 = 3N 次串行查库）。
func (d *Database) OpenAllInCollection(collectionID, query string) error {
	// 条目级 tool_id 为空：回落到系统默认（见 resolveItemTool）。
	// 不再预查全局默认工具，否则删除「默认」工具后整批空 tool_id 条目会换打开方式。

	rows, err := d.Query("SELECT * FROM items WHERE collection_id = ? ORDER BY sort, created_at", collectionID)
	if err != nil {
		return err
	}

	var firstErr error
	opened := make([]string, 0, len(rows))
	for _, row := range rows {
		item := mapToItem(row)
		if query != "" {
			item.Value = strings.ReplaceAll(item.Value, "{query}", query)
		}
		// 仅当 item 指定自定义工具时才查库（命中），否则直接用系统默认（零值 tool）
		tool := d.resolveItemTool(item.ToolID)
		if err := execOpen(&item, tool); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		opened = append(opened, item.ID)
	}

	// 批量累加 usage_count：只记真正打开成功的那些，仍用一条 UPDATE。
	if len(opened) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(opened)), ",")
		args := make([]interface{}, len(opened))
		for i := range opened {
			args[i] = opened[i]
		}
		d.ExecuteParams("UPDATE items SET usage_count = usage_count + 1 WHERE id IN ("+ph+")", args)
	}
	return firstErr
}

func execOpen(item *CollectionItem, tool OpenTool) error {
	value := expandItemVars(item.Value)
	itemType := item.Type

	// 校验前置到入口，且与「用哪个工具打开」无关：
	// 旧实现只在 openWithSystemDefault 里校验，配了自定义工具（chrome / cmd / 终端）
	// 就整条绕过 javascript: / ms-msdt: 的协议黑名单。
	if err := validateOpenTarget(itemType, value); err != nil {
		return err
	}
	// 内置打开器（qd://editor）：不解析可执行文件，交回宿主开独立窗口。
	// 放在校验之后：网页/命令类型的协议黑名单对内置打开器同样有效（不该因为
	// 换了打开方式就绕过 javascript:/ms-msdt: 的拦截）。
	if scheme, ok := builtinScheme(tool.Path); ok {
		if builtinOpener == nil {
			return fmt.Errorf("内置打开器未就绪：%s", tool.Path)
		}
		return builtinOpener(scheme, value, item.WorkingDirectory)
	}
	// 项目级版本切换：条目绑定过运行时版本时，把对应 bin 目录前置到子进程 PATH。
	// 由宿主注入的解析器算出实际目录（db 不认识 env 包）；未注入/未绑定则为空。
	pathDirs := itemPathDirs(item)

	// 条目级附加参数（items.args）：命令行类型追加到命令尾，其余类型追加到工具参数尾。
	// 这一列以前只有存储没有消费方——编辑器里没入口，打开链路也不读，等于死字段。
	extra := strings.TrimSpace(expandItemVars(item.Args))
	if extra != "" && itemType == "命令" {
		value = value + " " + extra
	}

	if tool.Path == "" || tool.Name == "系统默认" {
		return openWithSystemDefault(value, itemType, item.WorkingDirectory)
	}

	args := tool.Args
	if args == "" {
		args = "{{path}}"
	}
	if itemType == "网页" || itemType == "快速链接" {
		args = strings.ReplaceAll(args, "{{url}}", value)
		args = strings.ReplaceAll(args, "{{path}}", value)
	} else if itemType == "命令" {
		// 终端类工具（cmd/powershell/wt/wsl）需把整条命令经 Windows SysProcAttr.CmdLine
		// 原样传给解释器（路径含空格/括号要二次引号），否则会被重新解析而静默失败。
		// 平台差异隔离在 tryTerminalTool（_windows / _unix 文件）；非 Windows 恒返回 done=false。
		if done, err := tryTerminalTool(tool, value, item.WorkingDirectory, pathDirs); done {
			return err
		}
		args = expandToolArgs(args, value)
	} else {
		args = expandToolArgs(args, value)
	}

	// 非命令类型：附加参数接在工具模板参数之后（命令类型上文已并进 value）
	if extra != "" && itemType != "命令" {
		args = strings.TrimSpace(args) + " " + extra
	}

	argList := splitArgs(args)
	// 裸名工具（chrome/code…）先经 PATH/App Paths/安装目录解析成绝对路径：
	// Windows 桌面程序安装后不写 PATH，直接 exec 裸名必然报 not found in %PATH%。
	// 解析失败返回原名，保持旧报错行为不变。
	toolPath := resolveExecutable(tool.Path)
	cmd := sysutil.Command(toolPath, argList...)
	if item.WorkingDirectory != "" {
		cmd.Dir = item.WorkingDirectory
	}
	applyPathDirs(cmd, pathDirs)
	return startDetached(cmd)
}

// validOpenSchemes 允许通过 ShellExecute 打开的 URL 协议白名单。
var validOpenSchemes = map[string]bool{
	"http": true, "https": true, "mailto": true, "ftp": true, "file": true,
}

// validateOpenTarget 校验用户存储的打开目标，防止 javascript:/ms-powershell: 等
// 危险协议被 ShellExecute 直接触发（存储型协议注入）。
func validateOpenTarget(itemType, value string) error {
	if value == "" {
		return fmt.Errorf("打开目标为空")
	}
	lower := strings.ToLower(value)
	// 危险协议黑名单（直接拒绝）
	dangerous := []string{
		"javascript:", "vbscript:", "ms-powershell:", "powershell:",
		"cmd:", "ms-msdt:", "msdt:", "wscript:", "cscript:",
	}
	for _, p := range dangerous {
		if strings.HasPrefix(lower, p) {
			return fmt.Errorf("拒绝危险协议: %s", p)
		}
	}
	// 网页/快速链接只允许 http/https/mailto/ftp 协议；无协议的裸域名按 https 处理，
	// 避免误拒用户已有的条目（如 github.com）。
	if itemType == "网页" || itemType == "快速链接" {
		u, err := url.Parse(value)
		if err != nil {
			return fmt.Errorf("无效的链接: %s", value)
		}
		if u.Scheme == "" {
			if u, err = url.Parse("https://" + value); err != nil {
				return fmt.Errorf("无效的链接: %s", value)
			}
		}
		if !validOpenSchemes[u.Scheme] {
			return fmt.Errorf("不支持的链接协议: %s", u.Scheme)
		}
	}
	return nil
}

func openWithOSDefault(value string) error {
	switch goruntime.GOOS {
	case "windows":
		// 经 explorer 中转打开，让目标进程脱离 QuickDock 作业、主程序退出后继续存活。
		return sysutil.OpenDetached(value, "")
	case "darwin":
		return sysutil.Command("open", value).Start()
	default:
		return sysutil.Command("xdg-open", value).Start()
	}
}

func openCommand(value, workingDir string) error {
	argList := splitArgs(value)
	if len(argList) == 0 {
		return fmt.Errorf("命令内容为空")
	}
	cmd := sysutil.Command(argList[0], argList[1:]...)
	if workingDir != "" {
		cmd.Dir = workingDir
	}
	return startDetached(cmd)
}

func openWithSystemDefault(value, itemType string, workingDir string) error {
	// 校验已在 execOpen 入口做过（与之无关的工具分支同样受管），此处不再重复。
	switch itemType {
	case "网页", "快速链接", "目录", "文件":
		return openWithOSDefault(value)
	case "命令":
		return openCommand(value, workingDir)
	default:
		if goruntime.GOOS == "windows" {
			// 应用类型：经 explorer 中转打开，脱离 QuickDock 作业、主程序退出后继续存活。
			return sysutil.OpenDetached(value, workingDir)
		}
		cmd := sysutil.Command(value)
		return startDetached(cmd)
	}
}

// expandToolArgs 将工具参数模板中的 {{path}}/{{command}}/{{url}} 占位符替换为 value。
// 仅当 value 含空白且模板未自行给占位符加引号时，才自动加双引号，
// 避免「模板已带引号 + 自动加引号」造成双重引号被 splitArgs 拆错。
func expandToolArgs(args, value string) string {
	v := value
	if strings.ContainsAny(v, " \t") && !placeholderAlreadyQuoted(args) {
		v = `"` + v + `"`
	}
	args = strings.ReplaceAll(args, "{{path}}", v)
	args = strings.ReplaceAll(args, "{{command}}", v)
	args = strings.ReplaceAll(args, "{{url}}", v)
	return args
}

// placeholderAlreadyQuoted 检测模板中占位符是否已被双引号包裹（如 "{{path}}"）
func placeholderAlreadyQuoted(args string) bool {
	for _, ph := range []string{"{{path}}", "{{command}}", "{{url}}"} {
		if strings.Contains(args, `"`+ph+`"`) {
			return true
		}
	}
	return false
}

func splitArgs(args string) []string {
	var result []string
	var current []byte
	inQuotes := false

	for i := 0; i < len(args); i++ {
		c := args[i]
		switch {
		case c == '"':
			inQuotes = !inQuotes
		case c == ' ' && !inQuotes:
			if len(current) > 0 {
				result = append(result, string(current))
				current = current[:0]
			}
		default:
			current = append(current, c)
		}
	}
	if len(current) > 0 {
		result = append(result, string(current))
	}
	return result
}

// startDetached 启动外部程序并异步回收进程句柄，避免僵尸/句柄泄漏
// （exec.Command.Start 之后若不 Wait，Windows 上内核句柄不会被释放）
// Windows 上隐藏控制台 + 脱离父进程组/作业（sysutil.StartDetached）：
// 确保 QuickDock 退出时，用户通过它打开的第三方软件不会随之被杀。
func startDetached(cmd *exec.Cmd) error {
	if goruntime.GOOS == "windows" {
		return sysutil.StartDetached(cmd)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
