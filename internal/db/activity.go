package db

import (
	"sync"
	"sync/atomic"
	"time"
)

// 操作流水的种类。前端按 kind 选图标与配色，不反解 text——
// 文案会随 i18n 或措辞调整变，kind 是稳定契约。
const (
	ActivityItemOpened   = "item"      // 打开了项目/条目
	ActivitySshConnected = "ssh"       // 连上了远程主机
	ActivityPluginRun    = "plugin"    // 执行了插件命令
	ActivityScheduleRun  = "schedule"  // 触发了定时任务
	ActivitySshBatch     = "ssh_batch" // 向多台主机批量执行了同一条命令
)

// 操作来源：这条流水是谁触发的。
//
// 为什么需要：AI 通过 MCP 工具打开项目、跑插件命令，与用户自己点，写的是同一张表、
// 同一种动作。时间线里不标来源时，用户看到「打开 xxx」会以为是自己点的——
// 尤其 AI 连着开了好几个项目之后，人的记忆与流水会直接对不上。
const (
	ActivitySourceUI  = "ui"  // 用户自己操作（界面点击 / 快捷键）
	ActivitySourceMCP = "mcp" // AI 通过 MCP 工具调用触发
)

// Activity 一条操作流水。
//
// Text 存的是对象名而不是整句：动作词由 Kind 在前端按当前语言渲染
// （「打开『x』」/「Opened “x”」）。若在这里存中文整句，英文界面会直接
// 露出中文，而流水一旦落库就没法回头改语言了。
type Activity struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	RefID     string `json:"refId"`     // 关联对象 id，供前端将来做跳转
	Text      string `json:"text"`      // 对象名（项目名 / 主机名 / 插件命令名）
	Source    string `json:"source"`    // ActivitySourceUI / ActivitySourceMCP
	CreatedAt string `json:"createdAt"` // RFC3339，人读与排查用
	CreatedTs int64  `json:"createdTs"` // Unix 毫秒，排序 + 前端直接 new Date
}

// maxActivityRows 保留上限。流水只是「最近做过什么」，
// 不是审计账本，无限增长只会拖慢查询、也没什么人会翻到三个月前。
const maxActivityRows = 800

// activityTrimInterval 每多少次插入才检查一次裁剪。
// 与 plugin_exec_logs 同一套考量：把 O(n) 的 COUNT(*) 从「每写必查」
// 降为低频抽查，避免高频操作把流水表当成写放大源。
const activityTrimInterval = 50

var activityTrimTick int64

// activityDedupWindow 同一对象的重复记录抑制窗口。
//
// 为什么需要：打开项目、连接主机这类动作，用户很容易在十几秒内
// 连点两三次（双击、重试、切标签回来再点）。不去重的结果是时间线
// 被「打开 xxx」刷成一屏，真正有价值的其他动作被挤出去。
// 90 秒足够挡住手滑，又不会把「隔一会儿真的又用了一次」吞掉。
const activityDedupWindow = 90 * time.Second

// activitySeen 记录每个 kind:refID 上次落库的时刻。
//
// 条目规模受「项目数 + 主机数 + 插件命令数」限制，不会随时间无限增长，
// 所以不做淘汰。用 sync.Map 是因为埋点跑在任意 goroutine 上（终端连接、
// 调度器、UI 点击各一条路径），读数远多于写数。
var activitySeen sync.Map // string -> int64（UnixNano）

// AddActivity 记录一条操作流水，来源按「用户自己操作」处理。
// 需要区分来源（如 MCP 工具触发）时用 AddActivityFrom。
func (d *Database) AddActivity(kind, refID, name string) error {
	return d.AddActivityFrom(kind, refID, name, ActivitySourceUI)
}

// AddActivityFrom 记录一条带来源的操作流水。name 为对象名（不是整句，见 Activity.Text），
// source 取 ActivitySourceUI / ActivitySourceMCP（其它值一律归一为 ui——
// 「来源不明」时按用户自己操作处理，比标成 AI 更安全）。
//
// 全部埋点都是「主流程的旁路」：失败只返回 error，调用方一律忽略——
// 记不上一条动态绝不该让用户打开不了项目。
func (d *Database) AddActivityFrom(kind, refID, name, source string) error {
	if name == "" {
		return nil
	}
	if source != ActivitySourceMCP {
		source = ActivitySourceUI
	}
	now := time.Now()

	if refID != "" {
		key := kind + ":" + refID
		if last, ok := activitySeen.Load(key); ok {
			if ts, ok := last.(int64); ok && now.Sub(time.Unix(0, ts)) < activityDedupWindow {
				return nil
			}
		}
		activitySeen.Store(key, now.UnixNano())
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.conn.Exec(
		`INSERT INTO activity (id, kind, ref_id, text, created_at, created_ts, source)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		newID(), kind, refID, name, now.Format(time.RFC3339), now.UnixMilli(), source,
	); err != nil {
		return err
	}
	if atomic.AddInt64(&activityTrimTick, 1)%activityTrimInterval != 0 {
		return nil
	}
	var cnt int
	if err := d.conn.QueryRow("SELECT COUNT(*) FROM activity").Scan(&cnt); err != nil {
		return err
	}
	if cnt > maxActivityRows {
		_, err := d.conn.Exec(
			`DELETE FROM activity WHERE id NOT IN (
				SELECT id FROM activity ORDER BY created_ts DESC LIMIT ?)`, maxActivityRows)
		return err
	}
	return nil
}

// ListActivity 返回最近 limit 条操作流水（新的在前）。
func (d *Database) ListActivity(limit int) ([]Activity, error) {
	if limit <= 0 {
		limit = 100
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(
		`SELECT id, kind, ref_id, text, source, created_at, created_ts
		 FROM activity ORDER BY created_ts DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Activity, 0, limit)
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Kind, &a.RefID, &a.Text, &a.Source, &a.CreatedAt, &a.CreatedTs); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ClearActivity 清空全部操作流水（用户手动清理，与自动裁剪无关）。
func (d *Database) ClearActivity() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec("DELETE FROM activity")
	return err
}

// ClearActivityWhere 按「来源 + 时间」批量清除操作流水。
// kind 为空表示不限来源；sinceTs<=0 表示不限时间（等价于全清）。
// 两者都给了就是「清除当前筛选结果」——筛选界面上的批量清除走这条，
// 而不是只有全清一个档位。
func (d *Database) ClearActivityWhere(kind string, sinceTs int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	query := "DELETE FROM activity WHERE 1=1"
	var args []interface{}
	if kind != "" {
		query += " AND kind = ?"
		args = append(args, kind)
	}
	if sinceTs > 0 {
		query += " AND created_ts >= ?"
		args = append(args, sinceTs)
	}
	_, err := d.conn.Exec(query, args...)
	return err
}

// ---- 洞察：活跃分布 / 沉寂条目 ----
//
// 两项都只读 activity 与 usage_frecency，不新增表、不新增写入。
// 口径与已知失真见 services/activity.go 的说明，前端必须标注「估算」。

// ActivityBucket 一类操作在窗口内的估算驻留。
type ActivityBucket struct {
	Kind   string `json:"kind"`
	Ms     int64  `json:"ms"`     // 相邻事件间隔求和（已封顶）
	Events int    `json:"events"` // 参与计算的有效间隔数
}

// ActivityDistribution 活跃分布载荷。
type ActivityDistribution struct {
	Days    int              `json:"days"`
	Buckets []ActivityBucket `json:"buckets"`
	TotalMs int64            `json:"totalMs"`
	Events  int              `json:"events"` // 有效间隔总数
	Enough  bool             `json:"enough"` // 事件数够不够展示（<20 没意义）
}

const (
	activityGapMaxMs = 2 * 60 * 60 * 1000 // 超过 2h 视为「人不在」，不计入驻留
	activityGapCapMs = 30 * 60 * 1000     // 单段封顶 30min，防一条离群值吃掉全图
	activityEnoughN  = 20                 // 低于此事件数不展示分布
)

// ActivityDistributionOf 按相邻事件的间隔估算各类操作的驻留时长。
//
// 不是真实停留时间：activity 只记事件点且有 90s 去重与 800 行裁剪，
// 用户在页面里静止的分钟会被算给上一个事件。取「相邻间隔归属前一条」，
// 过滤 >2h 的长空闲，单段封顶 30min。
func (d *Database) ActivityDistributionOf(days int) (*ActivityDistribution, error) {
	if days <= 0 {
		days = 7
	}
	since := time.Now().AddDate(0, 0, -days).UnixMilli()

	rows, err := d.Query(
		`WITH seq AS (
			SELECT kind, created_ts,
			       LEAD(created_ts) OVER (ORDER BY created_ts) AS next_ts
			FROM activity
			WHERE created_ts > 0 AND created_ts >= ?
		)
		SELECT kind,
		       SUM(CASE WHEN next_ts > created_ts AND next_ts - created_ts <= ?
		                THEN MIN(next_ts - created_ts, ?) ELSE 0 END) AS ms,
		       SUM(CASE WHEN next_ts > created_ts AND next_ts - created_ts <= ?
		                THEN 1 ELSE 0 END) AS events
		FROM seq GROUP BY kind ORDER BY ms DESC`,
		since, activityGapMaxMs, activityGapCapMs, activityGapMaxMs)
	if err != nil {
		return nil, err
	}

	out := &ActivityDistribution{Days: days, Buckets: make([]ActivityBucket, 0, len(rows))}
	for _, r := range rows {
		b := ActivityBucket{
			Kind:   str(r["kind"]),
			Ms:     int64(integer(r["ms"])),
			Events: integer(r["events"]),
		}
		if b.Ms <= 0 {
			continue
		}
		out.Buckets = append(out.Buckets, b)
		out.TotalMs += b.Ms
		out.Events += b.Events
	}
	out.Enough = out.Events >= activityEnoughN
	return out, nil
}

// DormantItem 用过但久未再用的网页条目（与「从未打开」的 stale 互斥）。
type DormantItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Value      string `json:"value"`
	LastUsedTs int64  `json:"lastUsedTs"`
	UsageCount int    `json:"usageCount"`
}

// DormantItemsOf 查 usage_count>0 且最后一次使用早于 days 天的网页条目。
//
// 最后使用时间取两处最大值：usage_frecency.last_used（命令面板路径）与
// activity(kind=item).created_ts（工作区点开路径）——只取前者会把工作区
// 常用、面板不用的书签误判成沉寂。两者都没有记录时跳过（宁可少报）。
//
// 已知盲区：activity 有 800 行裁剪与 90s 去重，很久以前的一次打开可能已
// 被裁掉；usage_count 本身是可靠的「用过」信号，但不含时间。因此这里给
// 的是「近期没见过的用过条目」，不是精确的最后打开时间。
func (d *Database) DormantItemsOf(days int, limit int) ([]DormantItem, error) {
	if days <= 0 {
		days = 90
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	cutoff := time.Now().AddDate(0, 0, -days).UnixMilli()

	rows, err := d.Query(
		`WITH last_use AS (
			SELECT i.id, i.name, i.value, i.usage_count,
			       MAX(
			         COALESCE((SELECT uf.last_used FROM usage_frecency uf
			                   WHERE uf.key = 'item:' || i.id), 0),
			         COALESCE((SELECT MAX(a.created_ts) FROM activity a
			                   WHERE a.kind = 'item' AND a.ref_id = i.id), 0)
			       ) AS last_used_ts
			FROM items i WHERE i.type = '网页' AND i.usage_count > 0
		)
		SELECT id, name, value, usage_count, last_used_ts
		FROM last_use
		WHERE last_used_ts > 0 AND last_used_ts < ?
		ORDER BY last_used_ts ASC LIMIT ?`, cutoff, limit)
	if err != nil {
		return nil, err
	}

	out := make([]DormantItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, DormantItem{
			ID:         str(r["id"]),
			Name:       str(r["name"]),
			Value:      str(r["value"]),
			UsageCount: integer(r["usage_count"]),
			LastUsedTs: int64(integer(r["last_used_ts"])),
		})
	}
	return out, nil
}
