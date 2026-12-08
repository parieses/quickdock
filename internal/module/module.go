// Package module 定义 QuickDock 的「后台模块」：谁在跑、关掉会影响什么。
//
// 存在的理由：导航显隐（useNavPrefs）只是前端偏好，把 RSS 从侧栏藏起来
// 并不会让抓取循环停下——用户以为关掉了，实际还在每分钟联网、轮询、占内存。
// 这一层把「界面可见」与「后台运行」绑到同一个 ID 上，让「轻量模式」成真。
//
// 刻意与导航项不是一一对应：
//   - 一个导航页可能对应零个后台循环（笔记、知识库没有常驻任务）；
//   - 一个后台模块也可能不属于任何页面（更新检查没有界面）；
//   - 页面与模块的关系是多对多，所以用 Pages 显式列出，而不是从 nav id 反推。
//
// 文案不放这里：标签、描述、关闭后果都在 i18n 字典里按 `mod_<id>` /
// `mod_<id>Desc` / `mod_<id>Impact<n>` 拼出来。语言切换由前端负责，
// 后端只需要告诉它「有哪些模块」。
package module

// ID 是模块标识。与 app_state 里持久化的键、前端开关的 key 共用，
// 一旦发版就不能改——改了等于所有用户的开关状态被重置成默认。
type ID string

const (
	Feed           ID = "feed"
	BookmarkHealth ID = "bookmarkHealth"
	Monitor        ID = "monitor"
	Update         ID = "update"
	// Env 环境管理的上游版本列表巡检。它不写库、没有页面状态机，
	// 但会每小时对二十多个上游地址发只读请求，属于典型的「后台自主联网」，
	// 用户理应能在设置里关掉、也能在网络活动里看见。
	Env      ID = "env"
	Schedule ID = "schedule"
	Reminder ID = "reminder"
	Script   ID = "script"
)

// Spec 一个可独立启停的后台模块。
type Spec struct {
	ID ID
	// Pages 受这个模块影响的页面 id（与 pages/registry.ts 对齐）。
	// 关掉后这些页面需要给出提示，否则用户只会觉得「功能坏了」。
	Pages []string
	// Network 该模块是否会在后台自主发起网络请求。
	// 网络活动面板用它把「功能 → 域名」的归属讲清楚，也用它决定
	// 哪些模块能在「一键禁用联网」里被关掉。
	Network bool
}

// specs 顺序即设置页里的显示顺序：先联网的，再本地的。
var specs = []Spec{
	// Pages 只用于「关掉这个模块时，在哪些页顶部说明一句」。
	// feed 并进书签页之后（前端 ReadingPage），要指到 bookmarks，
	// 否则订阅被关掉时那句提示永远不会出现——用户看到的是「订阅空了」。
	{ID: Feed, Pages: []string{"bookmarks"}, Network: true},
	{ID: BookmarkHealth, Pages: []string{"bookmark"}, Network: true},
	{ID: Monitor, Pages: []string{"monitor"}, Network: true},
	// Env 关掉不会让环境管理页失效，只是版本清单退回内置推荐列表（可能滞后），
	// 所以 Pages 仍然指到 environments：那句提示要出现，否则用户会以为「检测不到版本」。
	{ID: Env, Pages: []string{"environments"}, Network: true},
	{ID: Update, Pages: nil, Network: true},
	{ID: Schedule, Pages: []string{"schedule"}, Network: false},
	{ID: Reminder, Pages: []string{"todo"}, Network: false},
	{ID: Script, Pages: []string{"script"}, Network: false},
}

// All 返回全部模块（副本，调用方改不动包内清单）。
func All() []Spec {
	out := make([]Spec, len(specs))
	copy(out, specs)
	return out
}

// Get 按 ID 取一条。
func Get(id ID) (Spec, bool) {
	for _, s := range specs {
		if s.ID == id {
			return s, true
		}
	}
	return Spec{}, false
}

// Valid 判断 id 是不是已知模块。用于挡掉前端传来的任意字符串。
func Valid(id ID) bool {
	_, ok := Get(id)
	return ok
}
