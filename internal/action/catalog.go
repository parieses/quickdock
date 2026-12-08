// Package action 统一动作目录：深链与 MCP 共用的白名单执行面。
//
// 为什么要它：同一个意图（建待办、跑脚本、问 AI）此前没有一个共同的说法——
// 深链按 URL 段解析、HTTP 触发按路径里的脚本 id、MCP 每个工具各自定参数名。
// 三套入口各写一遍校验，边界很快就会分叉（一个允许空标题、另一个拒绝），
// 而「谁该拦」也说不清。这里把「动作 id + 参数 + 权限等级 + 执行器」收成
// 一张表，入口退化成 transport：只负责把外部输入翻译成 (id, params)。
//
// 依赖方向：本包**不 import services**，执行器由 main 用闭包注入（只有那里
// 同时握有各领域门面）。因此 internal/deeplink 与 services/mcp 都能引用它，
// 不会和 services 之间形成环。
package action

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Level 动作的危险等级。与 MCP 的 LevelRead/Write 同语义，但刻意不复用那个
// 常量：本包要被 services 之外的 internal 包引用，引 services 会造成反向依赖。
type Level int

const (
	LevelRead Level = iota
	LevelWrite
	LevelExec
)

// String 给 action_list 的输出用。返回数字会让模型与用户都看不懂
// 「level: 2」是什么意思，尤其是它和 MCP 的等级同名不同值域。
func (l Level) String() string {
	switch l {
	case LevelWrite:
		return "write"
	case LevelExec:
		return "exec"
	default:
		return "read"
	}
}

// 参数长度上限。深链来自浏览器地址栏，MCP 来自模型生成的 JSON——两者都可能
// 携带整段文章，但没有一个合法动作需要超过这个量级（问 AI 的 q 单独放宽到 8KB）。
const (
	defaultMaxLen = 2048
	askMaxLen     = 8192
)

// Param 一个动作参数。
type Param struct {
	Name     string `json:"name"`
	Desc     string `json:"desc"`
	Required bool   `json:"required"`
	MaxLen   int    `json:"maxLen,omitempty"`
}

// Source 调用来源。同一个动作从不同入口进来时，信任模型不一样：
// 深链来自地址栏/文档，MCP 来自 AI 客户端，两者对「脚本能不能跑」的授权位
// 是分开的（http_allowed / mcp_allowed）。执行器需要知道自己是哪条路径进来的，
// 否则只能取并集——那等于「给 AI 开了就等于对所有人开了」。
type Source int

const (
	// SourceDeepLink quickdock:// 链接。
	SourceDeepLink Source = iota
	// SourceMCP MCP 的 action_dispatch 工具。
	SourceMCP
)

// Source 的字符串形式（日志与错误消息用）。
func (s Source) String() string {
	if s == SourceMCP {
		return "mcp"
	}
	return "deeplink"
}

// Action 一个可执行动作。
type Action struct {
	ID      string
	Summary string
	Level   Level
	Params  []Param
	// MCP 是否允许通过 MCP 的 dispatch 工具调用。open 这类「让用户界面跳转」
	// 的动作对模型没有意义（它看不到界面），暴露只会让模型以为自己能点按钮。
	MCP bool
	// Run 执行器。params 已过必填与长度校验，但**未**做业务授权
	// （例如脚本的 mcpAllowed）——那属于执行器自己的职责，因为只有它知道
	// 这条动作背后是哪个资源、以及当前是哪个入口进来的。
	Run func(src Source, params map[string]string) (any, error)
}

// Meta 目录里的一条元数据（给 MCP 的 dispatch 描述与自检输出用）。
type Meta struct {
	ID      string  `json:"id"`
	Summary string  `json:"summary"`
	Level   string  `json:"level"`
	Params  []Param `json:"params,omitempty"`
}

// Catalog 动作注册表。只读并发安全：所有注册在 main 启动阶段完成，
// 之后只查不改，因此不加锁。
type Catalog struct {
	actions map[string]*Action
}

// New 创建空目录。
func New() *Catalog {
	return &Catalog{actions: make(map[string]*Action, 8)}
}

// Register 注册一个动作。id 重复直接 panic：这是装配期错误（main 里两次写了
// 同一个 id），启动即暴露远好于运行期某条入口静默走错执行器。
func (c *Catalog) Register(a Action) {
	if strings.TrimSpace(a.ID) == "" {
		panic("action: 注册了空 id")
	}
	if a.Run == nil {
		panic("action: " + a.ID + " 没有执行器")
	}
	if _, dup := c.actions[a.ID]; dup {
		panic("action: 重复注册 " + a.ID)
	}
	c.actions[a.ID] = &a
}

// Get 按 id 取动作。
func (c *Catalog) Get(id string) (*Action, bool) {
	a, ok := c.actions[id]
	return a, ok
}

// List 列出全部动作，按 id 排序保证输出稳定。
func (c *Catalog) List() []Meta {
	out := make([]Meta, 0, len(c.actions))
	for _, a := range c.actions {
		out = append(out, Meta{ID: a.ID, Summary: a.Summary, Level: a.Level.String(), Params: a.Params})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ListMCP 列出允许 MCP 调用的动作。
func (c *Catalog) ListMCP() []Meta {
	out := make([]Meta, 0, len(c.actions))
	for _, a := range c.actions {
		if !a.MCP {
			continue
		}
		out = append(out, Meta{ID: a.ID, Summary: a.Summary, Level: a.Level.String(), Params: a.Params})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Dispatch 校验参数并执行。未知 id 一律拒绝——白名单是唯一的入口集合，
// 不做「没找到就按名字猜个函数」的兜底。
func (c *Catalog) Dispatch(src Source, id string, params map[string]string) (any, error) {
	a, ok := c.actions[id]
	if !ok {
		return nil, fmt.Errorf("未知动作：%s", id)
	}
	clean, err := validate(a, params)
	if err != nil {
		return nil, err
	}
	// 只传声明过的参数：多余键是调用方写错或恶意夹带，留着会让执行器
	// 的「有这个键就当用户指定了」分支被外部输入左右。
	return a.Run(src, clean)
}

// DispatchMCP 与 Dispatch 相同，但额外要求该动作对 MCP 开放。
func (c *Catalog) DispatchMCP(id string, params map[string]string) (any, error) {
	a, ok := c.actions[id]
	if !ok {
		return nil, fmt.Errorf("未知动作：%s", id)
	}
	if !a.MCP {
		return nil, fmt.Errorf("动作 %s 不开放给 MCP", id)
	}
	return c.Dispatch(SourceMCP, id, params)
}

// validate 逐参数校验并返回只含声明键的副本。
func validate(a *Action, in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(a.Params))
	for _, p := range a.Params {
		v := strings.TrimSpace(in[p.Name])
		if v == "" {
			if p.Required {
				return nil, fmt.Errorf("动作 %s 缺少参数 %s", a.ID, p.Name)
			}
			continue
		}
		max := p.MaxLen
		if max <= 0 {
			max = defaultMaxLen
		}
		if utf8.RuneCountInString(v) > max {
			return nil, fmt.Errorf("参数 %s 超过 %d 字符上限", p.Name, max)
		}
		// 控制字符（含换行）一律拒绝：这些值会被拼进事件载荷、待办标题与
		// 命令行参数，换行是「一条输入变成两条指令」的经典载体。
		if strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return nil, fmt.Errorf("参数 %s 含非法控制字符", p.Name)
		}
		out[p.Name] = v
	}
	return out, nil
}
