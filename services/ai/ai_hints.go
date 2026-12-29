package ai

// 两条行为约束提示（WP18 / WP19）。
//
// 为什么写在系统提示而不是只改工具描述：工具描述回答「这个工具能干什么」，
// 而「什么时候该用它」「文件该放哪」是行为约束。模型对工具描述的遵循度
// 明显低于系统提示（见 planHint 的同一段判断）。
//
// 两条都按需追加：没有写权限就别提 quickdock/ 目录，没挂 spawn_agent
// 就别讲派活——system 里每一句都在每轮付费，讲不存在的能力只会让模型
// 对着一个看不见的工具反复重试。

import (
	"fmt"
	"strings"
	"time"
)

// workdirHint 「辅助文件放哪」的约定（WP18 / 实机反馈 U1）。
//
// 问题：AI 为跑任务写的一次性脚本（.js / .py / .ps1）直接落在项目根，
// 混进 git status，用户得自己分辨哪些是自己的、哪些是 AI 留下的。
//
// 判据刻意是「文件性质」而不是路径：有些任务确实要在 src/ 下新建组件，
// 硬拦成「只能写 quickdock/」会把正当需求挡掉。
const workdirHint = "\n\n[工作文件]\n" +
	"- 临时脚本、中间产物、调试输出一律写到 `.quickdock/tmp/` 子目录里（不存在就先建），" +
	"不要放在项目根或源码目录。\n" +
	"- 只有「项目本身要交付的东西」才用真实路径（改 src/ 下的代码、在指定位置新建文件等）。\n" +
	"- 判断依据是文件性质而不是路径：跑一次就丢的脚本属于 `.quickdock/tmp/`，会被提交的代码属于项目路径。\n" +
	"- 你留在 `.quickdock/tmp/` 里的文件要能被用户找到：收尾时说一句它是什么、能删还是留。\n" +
	"- 需要改多个文件或同一文件多处时，把互不依赖的 file_edit / file_write 放在**同一轮**里一次性发出（一条 assistant 消息带多条 tool_calls），" +
	"别一次只改一处、等结果回来再改下一处——每多一轮就多一次完整模型往返，几秒到几十秒。只有后一处依赖前一处的产出（比如要先看清改完的内容才能改下一处）才分轮。\n"

// scaleHint 「任务规模」的判断（WP19 / 实机反馈 U2）。
//
// 问题：spawn_agent 早就挂上了，但模型几乎不用。原描述把它框成
// 「**并行**拆分」——于是「串行分治的大任务」被读成「不适合派」，
// 结果全在主循环里硬跑，轮次与上下文一起涨。
//
// 这里补的是「什么时候值得派」，并把「不要求能并行」写清楚。
//
// 另一个实测问题（2026-11-19）：并发上限从 3 提到 7 之后，模型仍然稳定只派 3 个——
// 库里 agent_events 显示它一轮只发 3 条 spawn_agent，后台并没有拦。原因是旧文案里
// 只举了「一个查后端、一个查前端」的例子，等于给了个「两三个就够」的锚点，
// 而它根本不知道额度是多少。所以把两个上限按常量写进提示：敢派是前提，知道边界
// 才不会派超了撞报错。
var scaleHint = fmt.Sprintf("\n\n[任务规模]\n"+
	"- 超过三步、或要分别看多个目录/多个问题/多个文件的任务：先 plan_update 拆清单，然后**默认把能独立完成的条目派出去**，"+
	"自己只留需要串起来判断的部分。\n"+
	"- 能独立完成、边界清楚的条目（分头调研、分别排查几个目录、独立审阅几个文件、独立改动不同模块的代码）交给 spawn_agent。"+
	"**串行分治也算**，不要求它们能同时跑。\n"+
	"- **拆成几块就派几个**：一轮里最多可以同时派 %d 个，本次编排合计最多 %d 个子任务（含已经派过的）。"+
	"别因为「怕慢/怕失败」只派两三个把剩下的活留给自己干；条目彼此独立时就在同一轮里一次性全派出去"+
	"（一轮多条 tool_calls），别一次只派一个、等它回来再派下一个。到上限就自己收尾汇总。\n"+
	"- **派活前先把清单拿到手**：要按「改了哪些文件」分工时，自己先跑一次 git_status + git_diff（stat 即可），"+
	"把**文件名与增删行数**直接写进每个 task。子 agent 看不到你的对话，也不该自己全仓 grep 去猜改了哪些文件"+
	"——实测那样每个子任务要几十次工具调用、几十万 token。\n"+
	"- 按条目性质选角色（"+agentRoleNames()+"）：排查/审阅/安全审计用只读角色，"+
	"跑测试、查环境用 tester / ops，写文档用 writer，动手改代码的独立条目用 code。"+
	"**别因为「怕它改文件」就把改代码的活全留给自己**——分头推进本来就是这类任务更快的做法。"+
	"只读角色现在也能看目录、看 git 改动（git_status / git_diff / dir_list），不必再让它们绕道 grep。\n"+
	"- 不派：需要你来判断的取舍、需要跟用户确认的事、一句话就能答完的问题。\n",
	agentMaxParallel, agentMaxNodes-1)

// bigTaskHint 「大任务」的文本清单协议（原 aiStyleHint 的 [大任务] 段）。
//
// 放在风格段而不是单开「计划」模式：用户要的是「AI 自己把活儿拆开、
// 一件件做完」，不是一个只能读不能写的模式——后者拿到清单后还得再点
// 一次「开始执行」，等于把同一件事问两遍。
//
// 只在 plan_update **未挂载**时注入（bigTaskHintFor）：挂了清单工具就该用
// plan_update（实时勾选、落库、续跑），planHint 也明说「不要用正文里的
// `- [ ]` 代替它」——两段同时在场等于两套协议打架，模型每轮既维护正文
// 清单又调工具，两份还经常不同步。
const bigTaskHint = "\n\n[大任务]\n" +
	"- 一件事需要三步以上动作（改多个文件、按顺序跑几条命令、分几个阶段）时，先在开头用 `- [ ]` 列出步骤，再按顺序做。\n" +
	"- 每完成一步就在清单里标成 `- [x]`，接着做下一步，不要在中间反复请示；只有遇到与清单不符、或不可逆动作时才停下来说明。\n" +
	"- 一次对话里同一份清单不要重复贴。后续轮次只贴变化的那几行（或一句「已完成第 2 步，接着做第 3 步」）。\n" +
	"- 两步以内就能做完的事不要列清单，直接做完给结果。\n"

// bigTaskHintFor 挂了 plan_update 就闭嘴，让位给 planHint 的工具清单协议。
func bigTaskHintFor(tools []map[string]any) string {
	if hasToolPayload(tools, "plan_update") {
		return ""
	}
	return bigTaskHint
}

// finishHint 「收尾口径」的行为约束（实机反馈 2026-12-01）。
//
// 问题：一个故事任务跑了 6 轮 8 分半，收尾还写了一大段「我做了哪些步骤」的
// 过程解说；合并多个子任务结论时还专门写了个 merge.js 跑一遍——合并文本
// 本来一步就能做完，为它写脚本等于白付两轮。
//
// 只在带工具的 agent 运行里追加（finishHintFor）：纯问答没有「收尾交付物」
// 的语境，讲这些是纯噪音。
const finishHint = "\n\n[收尾口径]\n" +
	"- 最终回复只交结果：结论、交付物、关键数据在前；不要复述「我做了哪些步骤」的过程解说" +
	"（过程界面上的过程条已经展示了）。\n" +
	"- 最终回复要让用户**不展开任何工具卡**也能看懂：关键结论、改动/新建了哪些文件、" +
	"遇到的报错与没做完的部分，都要写在正文里，不能只留在工具调用参数里。\n" +
	"- 合并/汇总各子任务的结论时直接自己拼好交付，**不要为合并写一次性脚本再跑一遍**" +
	"（merge.js 这类）；只有真的需要计算/转换才用脚本。\n" +
	"- 收尾不引入新工作：不再派子任务、不开新的排查方向。没做完的部分如实说没做，别含糊也别抢答。\n"

// finishHintFor 带工具的 agent 运行才追加收尾口径。
func finishHintFor(tools []map[string]any) string {
	if len(tools) == 0 {
		return ""
	}
	return finishHint
}

// toolChoiceHint 「工具选型」的行为约束。
//
// 问题：run_command 能跑任何命令，模型遇到「批量改名、算个 diff」这类活时
// 倾向于直接写脚本跑，绕过专用工具——专用工具带白名单、脱敏与审批语义，
// 绕过它们等于绕过整套安全设计。只在挂了 run_command 的运行里注入：
// 只读对话没有这个绕路的口子。
const toolChoiceHint = "\n\n[工具选型]\n" +
	"- 能用专用工具完成的事不要绕道 run_command 写脚本：读文件用 file_read、改文件用 file_edit、" +
	"看版本用 git_status / git_diff，除非确有专用工具覆盖不了的部分。\n" +
	"- 写一次性脚本前先问一句「这值不值得一个脚本」：一次计算、一段文本合并，直接自己做比写脚本再跑快。\n" +
	"- 只有真的需要计算/转换、或要重复多次的动作才落脚本，且放在临时目录里，不要混进项目源码。\n"

func toolChoiceHintFor(tools []map[string]any) string {
	if !hasToolPayload(tools, "run_command") {
		return ""
	}
	return toolChoiceHint
}

// freshnessHint 「时效性信息」的行为约束。
//
// 训练语料有截止日期，库版本、价格、API 签名这类事实会过期；凭记忆断言的
// 症状是「一本正经地给出已经废弃的写法」。只在挂了 web_search / web_fetch
// 的运行里注入：没有查证手段时讲「先查证」是空话，只需治「编造」。
const freshnessHint = "\n\n[时效性信息]\n" +
	"- 库版本、依赖版本、价格、API 签名这类会过期的信息，先 web_search 搜出来源、web_fetch 读正文查证，不凭训练记忆断言。\n" +
	"- 查不到或不确定就明说不确定，不要编造版本号、参数名或来源。\n"

func freshnessHintFor(tools []map[string]any) string {
	if !hasToolPayload(tools, "web_search") && !hasToolPayload(tools, "web_fetch") {
		return ""
	}
	return freshnessHint
}

// destructiveHint 「破坏性操作」的行为约束。
//
// 与 evalRisk / 审批闸门互补：闸门在执行层拦单条命令，这里引导模型在动手
// 之前把批量/不可逆动作先摊开来给用户确认，而不是一条条撞闸。
// 挂载条件与 workdirHintFor 相同：有工作目录且可能写盘，只读对话讲删除是纯噪音。
const destructiveHint = "\n\n[破坏性操作]\n" +
	"- 批量删除 / 清理 / 覆盖类任务，先扫描并把待删清单（路径 + 数量 + 总大小）报告给用户，等确认再动手。\n" +
	"- 删除优先走回收站而不是直接删；确需直接删时先备份一份再删。\n" +
	"- 批量操作小批执行（每批不超过 10 个），每批核对结果，出错立即停，不要失败后继续跑剩余批次。\n" +
	"- 涉及个人目录（桌面 / 下载 / 文档）的整理类任务，第一步永远是只读扫描出报告，不直接移动或删除。\n"

func destructiveHintFor(cwd string, tools []map[string]any) string {
	if strings.TrimSpace(cwd) == "" || !hasAnyToolPayload(tools, writeToolNames...) {
		return ""
	}
	return destructiveHint
}

// activeFormHint 「进行时状态」协议。
//
// 让模型在每个工具调用的参数里自带一句进行时短句，前端取它当 spinner /
// 工具卡标题，取不到回退工具名。文案由模型按当前动作现写，比前端硬编码
// 「正在执行 file_read」贴合得多。_ 前缀与 _cwd / _scope 同族：宿主内部键，
// 执行前剥掉，工具永远看不到。
const activeFormHint = "\n\n[进行时状态]\n" +
	"- 发起每个工具调用时，在参数里附带一个 _activeForm 字段：一句不超过 24 个字的中文短句，说明这一步在做什么，" +
	"界面会把它显示为工具卡标题。命令类工具必须概括这条命令的用途（如「复核 SA1019 清零」「运行全量 Go 测试」），" +
	"不要只写「正在执行命令」；其余工具写具体动作（如「正在读取配置」）。只写当下这一步，不要写完整计划。\n"

func activeFormHintFor(tools []map[string]any) string {
	if len(tools) == 0 {
		return ""
	}
	return activeFormHint
}

// weekdayNames time.Weekday 的中文星期，时间提示用。
var weekdayNames = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// aiNow 时间源，单独拎出来是为了测试里能固定时钟。
var aiNow = time.Now

// timeHint 当前时间行，贴在最后一条用户消息的材料块里（不进 system）。
//
// 没有它，「今天 / 明天 / 这周」全靠模型拿训练语料里的日期猜，日期计算必错。
// 不进 system 的原因：system 是跨请求共享的前缀，时间每分钟都变，放进去等于
// 每次请求让前缀缓存全量作废——与 resumeHint 挪出 system 是同一个结论。
// 一行不到 30 token，值回票价。
func timeHint() string {
	now := aiNow()
	return fmt.Sprintf("\n\n[当前时间]\n%s（%s），时区跟随本机。\n",
		now.Format("2006-01-02 15:04"), weekdayNames[now.Weekday()])
}

// writeToolNames 会写盘的 agent 工具名。用来判断「这条对话准不准动文件」。
var writeToolNames = []string{"file_write", "file_edit", "run_command"}

// hasAnyToolPayload 本次挂给模型的工具里有没有其中任意一个。
func hasAnyToolPayload(tools []map[string]any, names ...string) bool {
	for _, n := range names {
		if hasToolPayload(tools, n) {
			return true
		}
	}
	return false
}

// workdirHintFor 按「有没有工作目录 + 有没有写权限」决定要不要追加提示。
//
// 三个都不满足时返回空串：只读对话里说「把脚本写到 quickdock/」是纯噪音，
// 还可能诱导模型去尝试一个它根本调不到的工具。
func workdirHintFor(cwd string, tools []map[string]any) string {
	if strings.TrimSpace(cwd) == "" {
		return ""
	}
	if !hasAnyToolPayload(tools, writeToolNames...) {
		return ""
	}
	return workdirHint
}

// scaleHintFor 只在 spawn_agent 真的挂给模型时才讲派活。
//
// 与 planHint 的同一类问题：讲一个不存在的工具名，模型会对着它反复重试。
func scaleHintFor(tools []map[string]any) string {
	if !hasToolPayload(tools, spawnAgentToolName) {
		return ""
	}
	return scaleHint
}
