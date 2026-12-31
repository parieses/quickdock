package ai

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/services"
)

// ---- 会话 CRUD（委托 db） ----

// AIListConversations 列出会话
func (a *AIService) AIListConversations() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	list, err := a.App.DB.ListAIConversations()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(list)
}

// AIListConversationsPage 分页列会话（bound），给侧栏"加载更多"用。
func (a *AIService) AIListConversationsPage(limit, offset int) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	list, err := a.App.DB.ListAIConversationsPage(limit, offset)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(list)
}

// AIGetMessagesPage 分页读某会话消息（bound）：取较早的一页。
// beforeRow<=0 表示取最新一页；>0 时只取 rowid 更早的消息（"加载更早"）。
// 返回正序，与全量接口一致，前端可直接 prepend。
func (a *AIService) AIGetMessagesPage(convID string, limit, beforeRow int) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	msgs, err := a.App.DB.ListAIMessagesPage(convID, limit, beforeRow)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(msgs)
}

// ---- 空间 ----

// AIListSpaces 列出全部空间
func (a *AIService) AIListSpaces() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	list, err := a.App.DB.ListAISpaces()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(list)
}

// AICreateSpace 新建空间：绑定一个目录，把后续任务收在它下面。
//
// 同一目录只建一个空间：用户换一种写法（大小写、结尾斜杠、盘符）再选一次，
// 不该凭空多出一个并行空间——否则同一个项目在侧栏里出现两次，谁也不知道该进哪个。
// 命中已有空间时直接返回它，而不是报错：用户的心智是「我要在这个目录里干活」，
// 不是「我要新建一个空间」。
//
// 目录必须是真实存在的文件夹：把不存在的路径存进空间，之后每条任务的工具调用
// 都会以「找不到文件」告终，而用户看不出根因在这里。
func (a *AIService) AICreateSpace(name, cwd string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return services.FailMsg("请先选择一个目录")
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return services.FailMsg("目录路径无法解析：" + err.Error())
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return services.FailMsg("选中的不是文件夹或目录打不开：" + abs)
	}
	abs = filepath.Clean(abs)
	if exist, err := a.App.DB.FindAISpaceByCwd(abs); err == nil && exist != nil {
		return services.Ok(exist)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = filepath.Base(abs)
	}
	if utf8.RuneCountInString(name) > 40 {
		name = string([]rune(name)[:40]) + "…"
	}
	s, err := a.App.DB.CreateAISpace(name, abs)
	if err != nil {
		return services.Fail(err)
	}
	logger.I("[ai] 新建空间 %s → %s", s.ID, abs)
	return services.Ok(s)
}

// AIRenameSpace 改空间名（保留绑定目录）。
func (a *AIService) AIRenameSpace(id, name string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	id, name = strings.TrimSpace(id), strings.TrimSpace(name)
	if id == "" {
		return services.FailMsg("空间不存在")
	}
	if name == "" {
		return services.FailMsg("名称不能为空")
	}
	if utf8.RuneCountInString(name) > 40 {
		name = string([]rune(name)[:40]) + "…"
	}
	if err := a.App.DB.UpdateAISpaceMeta(id, name, ""); err != nil {
		return services.Fail(err)
	}
	return services.Ok(name)
}

// AIDeleteSpace 删除空间：连同它下面的全部任务与消息一起进回收站。
//
// 危险度比删单个任务高得多（一次带走十几条对话），所以提示语里要把数量说清楚，
// 让用户在点确认前就知道这会带走什么。
func (a *AIService) AIDeleteSpace(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return services.FailMsg("空间不存在")
	}
	if err := a.App.DB.DeleteAISpaceToRecycle(id); err != nil {
		return services.Fail(err)
	}
	logger.I("[ai] 空间 %s 已删除（进回收站）", id)
	return services.Ok(nil)
}

// ---- 任务 ----

// AICreateConversation 新建任务。
//
// mode 是创建时选定的任务类型（对话/翻译/总结/解释/使用教程），存库后跟着这个
// 任务走：之前模式只是前端一个 ref，切走再回来就掉回「对话」，于是「这条是用来
// 翻译的」这个最关键的属性丢了。
// 非法 mode 直接回落 chat 而不是报错：模式只是一个提示词分支，为它拦下整个创建
// 流程不值得，而且旧客户端可能传空串。
func (a *AIService) AICreateConversation(title, mode, spaceID string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	mode = strings.TrimSpace(mode)
	if aiModePrompts[mode] == "" {
		mode = "chat"
	}
	spaceID = strings.TrimSpace(spaceID)
	if spaceID != "" {
		if _, err := a.App.DB.GetAISpace(spaceID); err != nil {
			// 空间已被删（比如在另一个窗口里）时按「普通任务」创建，而不是让新建失败：
			// 用户此刻的意图是开一条对话，不是维护空间引用完整性。
			logger.W("[ai] 空间 %s 不存在，任务按普通任务创建: %v", spaceID, err)
			spaceID = ""
		}
	}
	c, err := a.App.DB.CreateAIConversation(db.NewAIConversation{
		Title:   title,
		Mode:    mode,
		SpaceID: spaceID,
	})
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(c)
}

// AIDeleteConversation 删除任务（进回收站，可恢复）。
//
// 走回收站而不是硬删：一条任务里攒着几十轮对话，误删等于丢掉一整段上下文。
func (a *AIService) AIDeleteConversation(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if err := a.App.DB.DeleteAIConversationToRecycle(id); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// AIPurgeTempConversation 硬删临时对话（不进回收站，ai_usage 花费照常保留）。
// 临时对话的内容只在本次使用期间存在，切走即清；但调用产生的 token 费用
// 仍要计入成本报表，所以不能走 DeleteAIConversationToRecycle（会留墓碑/可恢复）。
func (a *AIService) AIPurgeTempConversation(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if err := a.App.DB.DeleteAIConversation(id); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// AIForkConversation 从一条会话的指定消息处分叉出新会话（bound）。
//
// 前端入口在历史消息的气泡菜单上：从某个回答分一条支线，沿用到此为止的
// 全部上下文继续问，原会话不动。标题自动带「分叉·」前缀，方便在侧栏认出
// 这两条是同源分支。
func (a *AIService) AIForkConversation(convID, messageID string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	nc, n, err := a.App.DB.ForkAIConversation(convID, messageID)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(map[string]any{"convId": nc.ID, "title": nc.Title, "copied": n})
}

// AIMessageView 一条消息 + 它的费用估算。
//
// 为什么不把 Cost 加到 db.AIMessage 上：那个结构是表列映射，
// 多出来的字段会被写库路径当成一列（structToMap 连零值也转），
// 而 ai_messages 表里没有 cost 列。费用是「按当前价目表算出来的」，不该落库
// —— 价目表一改，历史回复的价格就该跟着重算，而不是停留在我写它那天的价格。
//
// 匿名嵌入让 JSON 与原结构完全同形（字段提升到同一层），前端不用改读取方式。
type AIMessageView struct {
	db.AIMessage
	// Cost 为 nil 表示没法给出可信金额。到底为什么没法给出，由下面两个标记区分：
	// 未收录价目表 → 前端显示「未计价」；上游没回 usage → 显示「费用未知」。
	// 历史刷新没有 SSE 事件，标记必须随消息一起下发，否则刷新后三态又塌成一态。
	Cost          *float64 `json:"cost,omitempty"`
	PricingMissed bool     `json:"pricingMissed,omitempty"`
	CostUnknown   bool     `json:"costUnknown,omitempty"`
}

// aiMessageViewsWithCost 给一批消息补上费用估算（AIMessageView 的构造只此一处）。
func aiMessageViewsWithCost(msgs []db.AIMessage) []AIMessageView {
	views := make([]AIMessageView, 0, len(msgs))
	for _, m := range msgs {
		v := AIMessageView{AIMessage: m}
		// 只有助手回复才有用量；用户消息行的 token 列恒为 0。
		if m.Role == "assistant" {
			// 历史消息按它自己的时间来判峰谷：翻一周前的对话时，
			// 每条气泡下方的钱数要跟当时实际情况一致，而不是跟「现在几点」一致。
			peak := isPeakForPricing(parseUsageTime(m.CreatedAt))
			if m.PromptTokens == 0 && m.CompletionTokens == 0 {
				v.CostUnknown = true
			} else if cost, ok := estimateCost(m.Model, m.PromptTokens, m.CompletionTokens, m.CachedTokens, peak); ok {
				v.Cost = &cost
			} else {
				v.PricingMissed = true
			}
		}
		views = append(views, v)
	}
	return views
}

// AIGetMessages 读取某会话的全部消息（附带每条回复的费用估算）。
//
// 现状：AIPage 的首屏与「搜索命中跳转」都已改走分页 / 定位接口
// （AIGetMessagesPage / AIGetMessagesAround，都带 row_id 游标）；这里还剩
// 编辑器 AI 面板在用——它一次要显示整条对话，自己没做翻页。新调用方不要再
// 按全量接，长会话的传输量与 JSON 解析随消息数线性涨。
func (a *AIService) AIGetMessages(convID string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	msgs, err := a.App.DB.ListAIMessages(convID)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(aiMessageViewsWithCost(msgs))
}

// AIGetMessagesAround 取包含目标消息的一段窗口（搜索命中跳转用，bound）。
//
// 窗口以目标消息为中心、前后各半页，每条带 row_id：前端据此定位到目标，
// 再用最旧一条的 row_id 当「加载更早」的游标，不必把整段会话拉回来。
// 目标消息已不在（被压缩掉 / 被删）时返回空数组，由前端决定落点。
func (a *AIService) AIGetMessagesAround(convID, msgID string, limit int) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	msgs, err := a.App.DB.ListAIMessagesAround(strings.TrimSpace(convID), strings.TrimSpace(msgID), limit)
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(aiMessageViewsWithCost(msgs))
}

// AISetConversationMode 改任务的模式（bound）。
//
// 模式本来是「创建时选定的属性」，但计划模式打破了这一点：计划只能想不能做，
// 用户要动手就必须把这条任务切回对话模式。不落库的话，切走再回来
// （selectConv 以库里的 mode 为准）又变回计划模式，工具面继续只有只读的，
// 模型会一边说「我来改」一边什么都调不动。
func (a *AIService) AISetConversationMode(convID, mode string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	convID, mode = strings.TrimSpace(convID), strings.TrimSpace(mode)
	if convID == "" {
		return services.FailMsg("任务不存在")
	}
	// 与创建时同一套校验：认不出的模式直接拒绝。这里不能像发送那样回落 chat——
	// 回落会把用户的「计划模式任务」悄悄改成普通对话，而用户看不出发生过什么。
	if aiModePrompts[mode] == "" {
		return services.FailMsg("未知模式：" + mode)
	}
	if err := a.App.DB.SetAIConversationMode(convID, mode); err != nil {
		return services.Fail(err)
	}
	return services.Ok(mode)
}

// AISetConversationPermission 切换这条对话的执行权限（bound），三档：
// "" = 默认（敏感操作逐个确认）、"readonly" = 只读、'full' = 完全访问。
//
// 合并前这里只认 full，只读是另一个「能力档」标记、另一个入口。两个开关都影响
// 「AI 能不能动手」，却要用户自己在脑子里组合，实际用起来就是没人切只读。
// 合成一条从紧到松的轴之后，一个下拉就是全部语义。
//
// 与技能选择不同，这个一按就落库：权限档位决定「接下来会问、还是直接做」，
// 界面上那个标记和库里的值必须一直是同一个。否则下次打开这条对话时显示
// 「默认权限」、实际执行却按「完全访问」走——那是这类开关最坏的一种不一致。
//
// 只影响之后发出的消息：正在跑的这一轮用它是开始时的值（见 approvalGate.fullAccess），
// 不会中途换口径，否则同一轮里前后的调用按两套规则走，事后没人说得清
// 「那次 rm 到底批准过没有」。
func (a *AIService) AISetConversationPermission(convID, permission string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return services.FailMsg("任务不存在")
	}
	p := aiNormalizePermission(permission)
	if err := a.App.DB.SetAIConversationPermission(convID, p); err != nil {
		return services.Fail(err)
	}
	a.emitAI("ai:conv", map[string]interface{}{"id": convID, "permission": p})
	return services.Ok(p)
}

// AIMarkConversationRead 用户点开一条会话时清掉未读。
//
// 定时任务在后台跑完会把产出的会话标成未读（MarkAIScheduledConversation），
// 这是「跑了但你还没看」的唯一提示。清未读必须发生在「真的切进去看」这一步，
// 不能在列表刷新时做——那样用户只是路过 AI 页，红点就没了。
//
// 失败不返回错误给前端：未读只是提示，为了一个点弹 toast 比留着这个点更烦。
func (a *AIService) AIMarkConversationRead(convID string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return services.Ok(nil)
	}
	if err := a.App.DB.SetAIConversationRead(convID); err != nil {
		return services.Fail(err)
	}
	// 让别的窗口/面板同步消点；本窗口已在 selectConv 里就地改了本地数组。
	a.emitAI("ai:conv", map[string]interface{}{"id": convID, "unread": false})
	return services.Ok(nil)
}

// AISetConversationProfile 记下这条任务选中的模型档案，并同步全局「最后选择」。
//
// 一次调用写两处是有意的：会话列决定「切走再回来还用它」，全局 ai_active_profile
// 决定插件、SSH 屏显、笔记问答这些没有模型选择器的页面用哪家网关。用户在聊天页
// 亲手挑过一次模型，那些页面就该跟着变；分成两个前端调用的话，中途失败会让
// 「界面显示的」和「别的页面实际用的」长期对不上。
//
// 反过来，切换会话时前端只是把选择显示回来，不调这里——否则翻一条老任务
// 就会把全局最后选择悄悄改掉。
func (a *AIService) AISetConversationProfile(convID, profileID string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return services.FailMsg("任务不存在")
	}
	pid := strings.TrimSpace(profileID)
	if _, found := a.findStoredProfile(pid); !found {
		return services.FailMsg("模型档案不存在或已被删除")
	}
	if err := a.App.DB.SetAIConversationProfile(convID, pid); err != nil {
		return services.Fail(err)
	}
	if err := a.App.DB.SetSetting(aiActiveKey, pid); err != nil {
		return services.Fail(err)
	}
	a.invalidateAICache()
	a.emitAI("ai:conv", map[string]interface{}{"id": convID, "profileId": pid})
	return services.Ok(pid)
}

// AIRenameConversation 手动改会话标题。
//
// 与 AIRegenerateTitle 分开而不是给它加个「可选标题」参数：
// 这个不调模型、不计费、不碰 openai，语义上是纯粹的本地改名；
// 合进一个方法会让「点了会不会花钱」变成需要读代码才能回答的问题。
func (a *AIService) AIRenameConversation(convID, title string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return services.FailMsg("会话不存在")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return services.FailMsg("标题不能为空")
	}
	// 侧栏一行放不下更长的标题；这里截断而不是拒绝，改名时被弹回去更烦人。
	if utf8.RuneCountInString(title) > 60 {
		title = string([]rune(title)[:60]) + "…"
	}
	if err := a.App.DB.UpdateAIConversationMeta(convID, title, ""); err != nil {
		return services.Fail(err)
	}
	// 与自动生成标题发同一个事件：侧栏/列表只需监听一处就能都刷到。
	a.emitAI("ai:conv", map[string]interface{}{"id": convID, "title": title})
	return services.Ok(title)
}

// errNoAIMessages / errEmptyAITitle 起标题的两类可预期失败，供调用方区分提示。
var (
	errNoAIMessages = errors.New("会话暂无消息")
	errEmptyAITitle = errors.New("标题生成失败")
)

// generateTitleFor 调一次廉价档模型给会话起标题（不落库、不发事件）。
//
// 手动「重新生成标题」与首轮后的自动起标题共用这一份：提示词、只喂尾部、
// 清洗与截断口径必须一致，否则同一个会话点按钮与自动生成会得到两种风格。
func (a *AIService) generateTitleFor(cfg AIProfile, convID string) (string, db.TokenUsage, error) {
	msgs, err := a.App.DB.ListAIMessagesTail(convID, aiTitleMaxMsgs)
	if err != nil {
		return "", db.TokenUsage{}, err
	}
	if len(msgs) == 0 {
		return "", db.TokenUsage{}, errNoAIMessages
	}
	var b strings.Builder
	b.WriteString("用不超过 15 个汉字给下面的对话起一个简洁标题，只输出标题本身，不要引号、标点或任何解释：\n\n")
	// 只喂最近的一小段（见 aiTitleMaxMsgs / aiTitleMaxRune 的说明）：
	// 标题需要的只是「这段对话现在在说什么」，不是全部历史。
	// 从后往前累积，先保证最新的内容一定在，超预算就停——
	// 反过来从前往后截断，会把最近的话题砍掉，标题反而会答非所问。
	tail := msgs
	if len(tail) > aiTitleMaxMsgs {
		tail = tail[len(tail)-aiTitleMaxMsgs:]
	}
	used := 0
	kept := make([]db.AIMessage, 0, len(tail))
	for i := len(tail) - 1; i >= 0; i-- {
		line := tail[i].Role + ": " + tail[i].Content + "\n"
		used += len([]rune(line))
		if used > aiTitleMaxRune && len(kept) > 0 {
			break
		}
		kept = append(kept, tail[i])
	}
	if len(kept) < len(tail) {
		b.WriteString("（以下为这个会话最近的一部分）\n\n")
	}
	for i := len(kept) - 1; i >= 0; i-- {
		b.WriteString(kept[i].Role + ": " + kept[i].Content + "\n")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// 起标题不经过 runAgent，手上没有 ctx 上的会话标识：用会话兜底，
	// 别让这次调用在网关上变成「未提供会话标识」。
	ctx = withSessionInfo(ctx, a.sessionInfoForConversation(convID))
	// WP11：起标题不需要主模型的智力，换廉价档（没配就是原样）。
	cfg = aiCheapProfile(cfg)
	title, usage, err := a.callAIOnce(ctx, cfg, []map[string]string{
		{"role": "system", "content": "你是标题生成器，输出极简。"},
		{"role": "user", "content": b.String()},
	})
	if err != nil {
		return "", usage, err
	}
	// 生成标题也是一次完整计费的调用（输入通常是整段对话），不记就会系统性少算
	a.recordAIUsage(convID, usageKindTitle, cfg, usage)
	title = strings.TrimSpace(title)
	title = strings.Trim(title, "\"'")
	title = strings.Trim(title, "。！？.!?")
	if utf8.RuneCountInString(title) > 30 {
		title = string([]rune(title)[:30]) + "…"
	}
	if title == "" {
		return "", usage, errEmptyAITitle
	}
	return title, usage, nil
}

// AIRegenerateTitle 调用模型，根据对话内容生成短标题
func (a *AIService) AIRegenerateTitle(convID string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	cfg, ok := a.getActiveAIProfile()
	if !ok || (cfg.APIKey == "" && profileNeedsKey(cfg)) {
		return services.FailMsg("missing api key")
	}
	title, _, gerr := a.generateTitleFor(cfg, convID)
	if gerr != nil {
		switch {
		case errors.Is(gerr, errNoAIMessages):
			return services.FailMsg("会话暂无消息")
		case errors.Is(gerr, errEmptyAITitle):
			return services.FailMsg("标题生成失败")
		default:
			return services.Fail(gerr)
		}
	}
	if err := a.App.DB.UpdateAIConversationMeta(convID, title, ""); err != nil {
		return services.Fail(err)
	}
	a.emitAI("ai:conv", map[string]interface{}{"id": convID, "title": title})
	return services.Ok(title)
}

// scheduleAutoTitle 首轮回答结束后，用廉价档异步把临时标题换成模型起的标题。
//
// 两个边界：
//   - 占位标题（截断的首句）只在「标题还是它」时才替换（CAS）：这一轮里用户
//     手动改了名、或定时任务把标题写成了任务名，都不该被异步结果覆盖；
//   - 失败保持占位不变——标题是派生展示数据，不值得为它弹错或重试。
func (a *AIService) scheduleAutoTitle(cfg AIProfile, convID, placeholder string) {
	if a == nil || a.App == nil || a.App.DB == nil || convID == "" || placeholder == "" {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.W("[ai] 自动起标题 panic conv=%s: %v", convID, r)
			}
		}()
		title, _, err := a.generateTitleFor(cfg, convID)
		if err != nil {
			logger.I("[ai] 自动起标题失败 conv=%s: %v", convID, err)
			return
		}
		if title == placeholder {
			return
		}
		if err := a.App.DB.UpdateAIConversationTitleIf(convID, placeholder, title); err != nil {
			logger.W("[ai] 自动标题写库失败 conv=%s: %v", convID, err)
			return
		}
		// 只有真的替换成功才通知前端（CAS 未命中时标题仍是别人的，别乱发事件）。
		if cur, cerr := a.App.DB.GetAIConversation(convID); cerr == nil && cur != nil && cur.Title == title {
			a.emitAI("ai:conv", map[string]interface{}{"id": convID, "title": title})
		}
	}()
}

// AISetConversationStar 设置/取消星标。
//
// 与改名同理：不调模型、不计费，语义是本地标记。前端不做乐观更新，
// 而是等这里返回后再落状态 —— 侧栏排序（星标组在前）依赖真值，
// 二次点击取消时若先翻转再回滚，列表会闪一下。
func (a *AIService) AISetConversationStar(convID string, starred bool) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return services.FailMsg("会话不存在")
	}
	if err := a.App.DB.SetAIConversationStar(convID, starred); err != nil {
		return services.Fail(err)
	}
	a.emitAI("ai:conv", map[string]interface{}{"id": convID, "starred": starred})
	return services.Ok(starred)
}

// AISummarizeConversation 调用模型生成「这段对话在干什么」的摘要。
//
// 与 AIRegenerateTitle 分开：两者输入的取法一样但产物与服务对象不同 ——
// 标题是给侧栏一行字用的，摘要要能回答「我上次聊到哪了」，
// 所以提示词要求分条、要写出结论与待办，长度上限也不同。
//
// 摘要写进 ai_conversations.summary（这个列一直在，此前只被上下文压缩用过）。
// 不自动触发：它是按输入量计费的调用，不该在用户没要求时花他的钱。
func (a *AIService) AISummarizeConversation(convID string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	cfg, ok := a.getActiveAIProfile()
	if !ok || (cfg.APIKey == "" && profileNeedsKey(cfg)) {
		return services.FailMsg("missing api key")
	}
	msgs, err := a.App.DB.ListAIMessagesTail(convID, aiDigestMaxMsgs)
	if err != nil {
		return services.Fail(err)
	}
	if len(msgs) == 0 {
		return services.FailMsg("会话暂无消息")
	}
	// 与标题一样取尾部：往前往后各截一半会让「已经聊完的部分」占满预算，
	// 而用户问的是「现在到哪了」。
	tail := msgs
	if len(tail) > aiDigestMaxMsgs {
		tail = tail[len(tail)-aiDigestMaxMsgs:]
	}
	used := 0
	kept := make([]db.AIMessage, 0, len(tail))
	for i := len(tail) - 1; i >= 0; i-- {
		line := tail[i].Role + ": " + tail[i].Content + "\n"
		used += len([]rune(line))
		if used > aiDigestMaxRune && len(kept) > 0 {
			break
		}
		kept = append(kept, tail[i])
	}
	var b strings.Builder
	b.WriteString("把下面的对话总结成 3-6 条要点，每条不超过 30 字，只输出要点本身（以「- 」开头），不要开场白、不要标题：\n")
	b.WriteString("要说清：在解决什么问题、已经得出哪些结论、还有哪些没做完。\n\n")
	if len(kept) < len(tail) {
		b.WriteString("（以下为这个会话最近的一部分）\n\n")
	}
	for i := len(kept) - 1; i >= 0; i-- {
		b.WriteString(kept[i].Role + ": " + kept[i].Content + "\n")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// 同标题生成：这条也绕开了 runAgent，用会话兜底。
	ctx = withSessionInfo(ctx, a.sessionInfoForConversation(convID))
	summary, usage, err := a.callAIOnce(ctx, cfg, []map[string]string{
		{"role": "system", "content": "你是对话摘要器，输出紧凑的要点列表。"},
		{"role": "user", "content": b.String()},
	})
	if err != nil {
		return services.Fail(err)
	}
	// 生成摘要同样是一次完整计费的调用，归到 summary 这一类（与上下文压缩同口径），
	// 否则用量面板里「摘要」这一项会系统性少算。
	a.recordAIUsage(convID, usageKindSummary, cfg, usage)
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return services.FailMsg("摘要生成失败")
	}
	if err := a.App.DB.UpdateAIConversationMeta(convID, "", summary); err != nil {
		return services.Fail(err)
	}
	a.emitAI("ai:conv", map[string]interface{}{"id": convID, "summary": summary})
	return services.Ok(summary)
}
