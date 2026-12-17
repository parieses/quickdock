<script setup lang="ts">
import { ref, computed, reactive, onMounted, onUnmounted, onActivated, onDeactivated, inject, watch, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { KEEP_ALIVE } from '../pages/keepAlive'
import {
  Copy, Image as ImageIcon, X, Download, MessageSquare,
  Languages, FileText, ScanSearch, Lightbulb,
} from '@lucide/vue'
import { Marked } from 'marked'
import { unwrap } from '../utils/api'
import { registerAiCacheProbe } from '../utils/memoryDiag'
import AiSidePanel from './AiSidePanel.vue'
import AiConversationSidebar from './AiConversationSidebar.vue'
import AiToolbar from './AiToolbar.vue'
import AiTraceDrawer from './AiTraceDrawer.vue'
import AiContextDialog from './AiContextDialog.vue'
import AiSessionStatsDialog from './AiSessionStatsDialog.vue'
import AiDigestPanel from './AiDigestPanel.vue'
import AiCheckpointTimeline from './AiCheckpointTimeline.vue'
import AiJobsPanel from './AiJobsPanel.vue'
import AiHero from './AiHero.vue'
import AiComposer from './AiComposer.vue'
import HooksEditorDialog from './HooksEditorDialog.vue'
import AiMessageList from './AiMessageList.vue'
import AiRoundBar from './AiRoundBar.vue'
import AiSchedRunBar from './AiSchedRunBar.vue'
import ScheduleRunHistoryDialog from './ScheduleRunHistoryDialog.vue'
import AiJobsBar from './AiJobsBar.vue'
import AiJobDoneCard from './AiJobDoneCard.vue'
import AiApprovalBar from './AiApprovalBar.vue'
import AiApprovalRulesDialog from './AiApprovalRulesDialog.vue'
import AiClarifyCard from './AiClarifyCard.vue'
import { SetAIPageVisible, RunScheduledTaskNow, ListScheduledTasks } from '../../bindings/quickdock/services/appservice'
import type { ScheduledTask } from '../../bindings/quickdock/internal/db/models'
import { copyToClipboard } from '../utils/clipboard'
import { getErrorMessage } from '../utils/error'
import { friendlyAiError } from '../utils/aiError'
import { fmtCost, fmtTokens, tokenSegments } from '../utils/format'
import { downloadText, safeFileName } from '../utils/download'
import { useAiMarkdownBlocks } from '../composables/useAiMarkdownBlocks'
import { useAiAttachments } from '../composables/useAiAttachments'
import { useAiAttachedFiles, hasDocFiles, type AttachedFile } from '../composables/useAiAttachedFiles'
import { useAiMention } from '../composables/useAiMention'
import { useAiRuns } from '../composables/useAiRuns'
import type { PlanCardState } from '../composables/useAiRuns'
import { useAiSlashSkill } from '../composables/useAiSlashSkill'
import { isMathFenceLang, mathExtension, renderMath } from '../utils/mathMarkdown'
import { enhanceTables, sortTableByColumn } from '../utils/tableEnhance'
import {
  handleMermaidToolbarClick,
  isMermaidFenceLang,
  mermaidPlaceholder,
  renderMermaidIn,
  setMermaidFolded,
  setMermaidSourceMode,
  type MermaidLabels,
} from '../utils/mermaidMarkdown'
import { copyElementAsImage, downloadBlob, serializeMermaidSvg, svgToPngBlob, resolveBackground } from '../utils/elementImage'
// 代码块语法高亮：common 子集覆盖 AI 常见语言（js/ts/python/go/bash/json/sql/html...），
// 比全量包小很多。主题配色见 styles/hljs-theme.css（跟随 <html data-theme>）。
import hljs from 'highlight.js/lib/common'
import '../styles/hljs-theme.css'
import { logErr } from '../utils/logger'
import { writeStored } from '../utils/storage'
import { useFloatMenu } from '../composables/useFloatMenu'
import { useThemeName } from '../composables/useThemeName'
import { useSaveAs } from '../composables/useSaveAs'
import { aiGenerating, aiFinishedUnread, pendingTarget, pendingAskText, pendingNewAiTask } from '../composables/bridge'
import { resolveConvDir } from '../utils/aiConvDir'
import { profileNeedsKey } from '../utils/aiKey'
import { pickActiveRun } from '../utils/aiRuns'
import type { AIRun } from '../utils/aiRuns'
import type { PendingImage, ToastAPI } from '../types'
import type { AIProfile } from '../../bindings/quickdock/services/ai/models'
import type { AIConvHit, AIHooksInfo, AIProfilesResult } from '../types/ai'
import type {
  AIArtifact, AICheckpointDiffView, AICheckpointView, AIConnector, AIConversation, AIJobDoneEvent, AIJobRow, AIMessage, AIMsgImage,
  AIRuleFile, AISkill, AISpace, AIToolCall, OutlineItem, AIPrompt, AIMentionItem,
} from '../types/ai'
import { artifactsFromCalls, artifactsOf, shortPath, toolList } from '../utils/aiTools'


import { AIContextStats } from '../../bindings/quickdock/services/ai/aiservice'
import {
  AIListProfiles,
  AISetActiveProfile,
  AIStreamInfo,
  AIRegenerateTitle,
  AISetConversationStar,
  AIMarkConversationRead,
  AISummarizeConversation,
  AIRenameConversation,
  AIListConversationsPage,
  AIDeleteConversation,
  AIForkConversation,
  AIGetMessagesPage,
  AIGetMessagesAround,
  AILoadImage,
  AIListSpaces,
  AICreateSpace,
  AIRenameSpace,
  AIDeleteSpace,
  AIApproveToolCallEx,
  AIAnswerClarify,
  AILatestRun,
  AIAddApprovalGrant,
  AIListApprovalGrants,
  AIDeleteApprovalGrant,
  AICleanScratch,
  AIListCheckpoints,
  AIReadCheckpointDiff,
  AIRestoreCheckpoint,
  AISearchMessages,
  AISetConversationMode,
  AISetConversationPermission,
  AISetConversationProfile,
  AISetConversationModel,
  AISetProfileModel,
  AIGetHooks,
  AISetHooksApproved,
  AIGetGitBranch,
  AIGitBranches,
  AIWorktreeRemove,
  AIGetSkills,
  AIGetPrompts,
  AISuggestMentions,
  AIGetExtServers,
  AISetExtServerEnabled,
  AIJobsList,
  AIJobLog,
  AISessionTimeline,
} from '../../bindings/quickdock/services/ai/aiservice'
import { PickFolderPath } from '../../bindings/quickdock/services/plugin/pluginservice'
import { RevealInExplorer } from '../../bindings/quickdock/services/system/systemservice'
import { EditorOpenAiDiff, EditorOpenWindow } from '../../bindings/quickdock/services/editor/editorservice'

import { reportError } from '../utils/reportError'
import { makeThumb } from '../utils/aiImage'
// 这个 name 是 App.vue 里 <KeepAlive :include> 的匹配依据，改它等于让 AI 页失去保活。
// 为什么必须显式声明：页面是经 defineAsyncComponent(import(...)) 注册的，而 KeepAlive 判断
// 异步组件时读的是 `vnode.type.__asyncResolved`（内层 SFC 定义）上的名字 ——
// 在包装器上赋 name 完全无效，不声明就永远匹配不上，切页照样销毁组件。
// name 的唯一来源：pages/keepAlive.ts（与 KeepAlive 白名单共用同一常量）。
defineOptions({ name: KEEP_ALIVE.ai })

const { t, locale } = useI18n()
const toast = inject<ToastAPI>('toast')!
const sa = useSaveAs()

const emit = defineEmits<{ (e: 'open-settings', page?: string): void }>()

const conversations = ref<AIConversation[]>([])
// 会话分页：每页 50 条，按更新时间倒序（与全量版同排序，翻页不会跳位）。
// loadConversations 总是从 offset=0 重取第一页并重置这两个值；
// 「加载更多」才往后翻。hasMoreConv 用「取满一页」推断，末页不足 50 即停。
const CONV_PAGE_SIZE = 50
const convOffset = ref(0)
const hasMoreConv = ref(false)
const loadingMoreConv = ref(false)
// 消息首屏只取最新 50 条。「加载更早」按旧游标（最旧一条的 row_id）向前翻页，
// 不再扩大窗口重取——每次只传新的一页，长会话不再反复拉越来越长的前缀。
const MSG_PAGE_SIZE = 50
/** 更早消息的游标：当前列表最旧一条的 row_id；0 表示已无更早。 */
const olderCursor = ref(0)
const hasMoreEarlier = ref(false)
const loadingEarlier = ref(false)
const spaces = ref<AISpace[]>([])
/** 空间列表拉取失败：不清空已有空间，改用就地横条给出重试入口。 */
const spacesFailed = ref(false)
const activeId = ref('')
const messages = ref<AIMessage[]>([])
// 会话切换过渡：切走时先让消息区淡出，等新会话的数据 + 视口都就绪再淡入。
// 长的历史会话加载要解图片、渲染上百条 markdown，这段卡顿藏在淡出期间，
// 用户看到的是平滑换页而不是「卡一下然后啪地换内容」。
const msgSwitching = ref(false)
// 每次切会话自增：连点多个会话时只有最后一次有权淡入，前面的迟到回调不能
// 抢先摘掉 is-switching，否则新会话的数据还在加载就露出来了。
let convSwitchGen = 0
// 骨架遮罩的范围：只盖消息区，不压工具栏和输入区。工具栏/输入区高度都不固定，
// 写死 top/bottom 会错位。几何由 ResizeObserver 被动量好后缓存在这里，切会话时
// 只读缓存——绝不能在点击的同步路径里调 getBoundingClientRect：有任务在跑时
// DOM 每帧都在变，同步量布局会强制浏览器做完所有 pending reflow，点击就"没反应"。
const aiMainRef = ref<HTMLElement | null>(null)
const convLoadingStyle = ref<Record<string, string>>({})
const input = ref('')
const mode = ref('chat')
// —— 「哪几条在跑」——
//
// 一条任务一条流：切会话不再打断回答（见 selectConv），而且**允许多条任务同时跑**。
// 所以流式状态不能是几个全局 ref，必须按会话各存一份：
//
//   全局单缓冲的那些年，第二条流一开就把第一条的字拼进来（同一个 text、同一个
//   streamTools），所以只能在 send 门口硬拦「另一条对话还在生成」。用户被拦住的
//   场景恰恰最需要它——长任务在跑，他想顺手问另一件事。
//
// now：每条流只写自己这个对象；界面画的是「当前打开的那条」对应的 run（见
// activeRun / liveXxx）。切走的那条继续在后台跑，内容由后端落库，切回来照常读库。
//
// AIRun 的定义已移到 utils/aiRuns.ts：消息区（AiMessageList）直接读它画流式气泡，
// 定义留在这里会让那个组件反向依赖页面。

/** 本页是否在前台（KeepAlive 下切到别的导航页时为 false） */
const pageActive = ref(true)

const runs = ref<AIRun[]>([])
/** 从落地页发起、还没拿到会话 id 的那条：落地页上「当前这条」就是它 */
const draftRunId = ref('')

// —— 任务清单卡片（plan_update 工具，见 services/ai/tools/plan.go） ——
//
// 大任务由 AI 自己拆成步骤、边做边勾（这就是「计划」模式去掉之后的行为）。
// 清单挂在**会话 id**上而不是 run 上：回答结束、run 被回收之后清单还没看完的
// 情况不少，跟着 run 一起消失太急；切走的会话切回来也还在。
const planCards = reactive(new Map<string, PlanCardState>())

// 清单卡本身已抽成 AiPlanCard.vue，挂在各自那条回复里：本会话内由 SSE 固化时
// 写到 m.plan，刷新后由 loadMessages 回填到最后一条 assistant 消息。
// 这里不再需要「当前页那张卡」的状态与折叠控制——每张卡自带折叠。

// —— 清单恢复（WP17） ——
//
// 后端每次 plan_update 都把整份清单写进 ai_conversations.plan。这里在切会话 /
// 加载列表时读一次，于是刷新、重启、切走再回来，清单都还在——此前它只是一个
// SSE 事件，页面一刷新就没了，中断之后更是无从恢复。
//
// 边界：内存里已有这张卡就不覆盖。那说明这一轮正在实时更新它，库里的可能更旧
// （plan 的写库与 SSE 是同一个回调里发出的，但 SSE 先到）。

/** 把库里的清单 JSON 解析成卡片状态；坏数据当作没有。 */
function parsePlanCard(raw: string | undefined): PlanCardState | null {
  if (!raw) return null
  try {
    const v = JSON.parse(raw) as { items?: Array<{ text?: string; status?: string }>; note?: string }
    const items = Array.isArray(v?.items)
      ? v.items
          .map((it) => ({ text: String(it?.text || ''), status: String(it?.status || 'todo') }))
          .filter((it) => it.text)
      : []
    if (!items.length) return null
    return { items, note: String(v?.note || '') }
  } catch {
    // 历史版本写下的形状 / 手改过的库：当作没有清单。
    // 清理不掉的脏清单比没有清单更糟——它会一直显示并且挡在输入框上面。
    return null
  }
}

/** 会话记录里带清单就补进内存（已有则不动）。 */
function hydratePlanOf(conv: { id: string; plan?: string } | null | undefined) {
  if (!conv?.id || !conv.plan) return
  if (planCards.has(conv.id)) return
  const card = parsePlanCard(conv.plan)
  if (card) planCards.set(conv.id, card)
}

function runOf(convId: string): AIRun | undefined {
  if (!convId) return undefined
  return runs.value.find((r) => r.convId === convId)
}

/** 当前打开的那条任务对应的 run（没有则为 null）。模板里所有流式状态都从它取。 */
const activeRun = computed<AIRun | null>(
  () => pickActiveRun(runs.value, activeId.value, draftRunId.value) || null,
)
/** 当前这一页是否正在生成（后台跑别的任务时不算） */
const streamingHere = computed(() => !!activeRun.value)
/** 有没有任意一条在跑：侧栏转圈、页面保活标记这类「全局有没有活儿」的地方用它 */
const streaming = computed(() => runs.value.length > 0)

/** 某条会话上一次失败的报错。键是会话 id，落地页/新任务用空串。 */
const convErrors = ref<Record<string, string>>({})
/** 页面级错误（拉档案 / 搜消息 / 拉会话列表失败）：不属于任何一条任务。 */
const pageError = ref('')
/** 触发上面那条错误的加载：落地页错误横条的「重试」据此重调对应 load 函数。 */
const pageErrorRetry = ref<(() => void) | null>(null)
function setConvError(convId: string, msg: string) {
  if (msg) convErrors.value[convId] = msg
  else delete convErrors.value[convId]
}
const errorMsg = computed(() => {
  const r = activeRun.value
  const raw = r?.error || convErrors.value[activeId.value] || pageError.value || ''
  // 网关原文（dial tcp / HTTP 401…）只进日志，界面上给能指导下一步的提示。
  return friendlyAiError(raw, t)
})
/** 落地页错误横条的「重试」：重跑失败的那次加载，成功则横条自然消失。 */
function retryPageLoad() {
  pageError.value = ''
  const fn = pageErrorRetry.value
  pageErrorRetry.value = null
  if (fn) fn()
}

// 每条会话的运行状态，只用来给左栏画一个点：
//   running = 还在生成（用户已经切走了，或者正看着）
//   done    = 生成完了，但用户还没回到这条会话
//   error   = 后台那条失败了（用户切回来才看得到报错，所以先给个红点）
// 点进这条会话就删掉 —— 这个点的含义就是「有结果你没看」，看过了它就该消失。
type ConvRunState = 'running' | 'done' | 'error'
const convRunState = ref<Record<string, ConvRunState>>({})
function markConvRunning(id: string) {
  if (id) convRunState.value[id] = 'running'
}
function markConvFinished(id: string, failed = false) {
  if (!id) return
  // 用户正停在它上面（而且确实在这一页上）：内容就在眼前，不需要任何标记。
  // pageActive 也要算：切去别的导航页时 AI 页被 KeepAlive 保活，activeId 没变，
  // 但用户根本看不见那条回答——这时候该留点。
  if (activeId.value === id && pageActive.value) delete convRunState.value[id]
  else convRunState.value[id] = failed ? 'error' : 'done'
}

// 新建任务的待定归属：选了目录就有 spaceId，没选就是普通任务。
//
// 只在「任务还没发出第一条消息」这段时间内存在 —— 会话是首次发送时由后端创建的，
// 在那之前没有 id 可写，只能先记在前端，发送时随请求带过去。
const pendingSpaceId = ref('')
// 侧栏里展开了的空间 id（默认收起：空间一多，全展开等于没有分组）。
const expandedSpaces = ref<string[]>([])

// 本次对话绑定的工作目录（绝对路径，空 = 没绑定）。
//
// 存后端而不是只放前端：切页/重启后 AI 还得知道该在哪个目录里干活。
// 新会话在发送前还没有 id，所以这里允许「先选、发送时随请求带过去」——
// 后端建会话时会把它写进 ai_conversations.cwd。
const convCwd = ref('')
// 目录名只显示最后一段（完整路径放 title），否则 toolbar 会被长路径撑开。
// 没绑目录时是空串，工具栏那一处据此整块不显示。
const cwdLabel = computed(() => {
  const p = convCwd.value.trim()
  if (!p) return ''
  const parts = p.replace(/\\/g, '/').split('/').filter(Boolean)
  return parts.length ? parts[parts.length - 1] : p
})

// —— 项目钩子（C3）——
// cwd 变了就要重读：<cwd>/.quickdock/hooks.json 是随仓库走的文件，换项目
// 换机器批准状态都不一样。只在 found 且未批准时出提示条：已批准的钩子不吭声
// ——它的产出已经挂在工具卡片里了，批准状态不是用户每次都要再确认一遍的事。
const aiHooks = ref<AIHooksInfo | null>(null)
const hooksEditorOpen = ref(false)
let aiHooksSeq = 0
async function loadAIHooks() {
  const dir = convCwd.value.trim()
  if (!dir) { aiHooks.value = null; return }
  const seq = ++aiHooksSeq
  try {
    const r = unwrap(await AIGetHooks(dir))
    // 后发的请求可能先回：列表停在上一个目录的钩子上比没有钩子更糟。
    if (seq === aiHooksSeq) aiHooks.value = r as AIHooksInfo
  } catch (e) {
    logErr('ai.loadAIHooks', e)
    aiHooks.value = null
  }
}
// 钩子编辑弹窗保存后只负责重读：批准仍由 approveHooks 走 AISaveHooks 之外的独立入口。
async function onHooksSaved() {
  await loadAIHooks()
}
async function approveHooks(on: boolean) {
  const dir = convCwd.value.trim()
  if (!dir) return
  try {
    unwrap(await AISetHooksApproved(dir, on))
    // 批准/撤销批准后重新读一次，而不是把 aiHooks 置空：
    // 置空会让 found 变 false，「编辑钩子」这个常驻入口随之消失（AiComposer 的
    // v-if 看的就是 found），用户想再改命令就只剩翻目录一条路。
    // 重读后 approved 跟着变：批准时警告条消失、入口留下；撤销时警告条回来。
    await loadAIHooks()
  } catch (e) {
    // 静默会让「钩子明明点了批准却仍不生效」变成一个没有出口的困惑，必须给可见反馈。
    reportError(e, 'ai.approveHooks')
  }
}

// —— 当前目录的 git 分支探测（gitRepo / gitBranch / effectiveDir / loadGitBranch /
//    对应的 watch）—— 定义见下方「新建空间」声明之后。effectiveDir 引用了 newTaskSpace /
//    newTaskDir / NEW_SPACE（892 行才声明），整块必须放在它们之后：否则 setup 阶段 Vue 给
//    watch 取旧值时会同步求值 effectiveDir，命中 TDZ（Cannot access 'newTaskSpace' before
//    initialization），整页 setup 崩溃。
watch(convCwd, loadAIHooks, { immediate: true })

// —— Markdown 分块增量渲染 ——
// 性能根因：流式期间若每帧都对全文做 md.parse + v-html 整段替换，成本随回复
// 变长线性上升（实测 15KB 全文单帧 md.parse 约 10.5ms，其中 lexer 占 5ms），
// 而 v-html 的 innerHTML 赋值会销毁并重建该消息的全部 DOM 节点。
// 两者叠加，就是「AI 一直在回复但界面发卡」的根因。
// 改为按顶层块增量渲染：
//   · 文本以「围栏代码块外的空行」为界切块，块内结构不跨空行拆散
//   · 每块的 HTML 单独缓存；已完成块复用同一字符串引用 → Vue 判定值未变，不写 DOM
//   · 每帧只重新解析最后一个未完成块（实测 10.5ms/帧 → 0.75ms/帧，约 14×）
// 流式态与完成态使用完全相同的 DOM 结构（都是 .ai-md-block 列表），
// 因此排版逐像素一致，消息落地时不会出现视觉跳变。
// 工具卡片、规则文件、思维链、正文缓冲都挂在 run 上（见 AIRun）：两条任务同时跑时
// 各写各的，切走的那些 token / 卡片一直在自己那份里长，不会串到眼前这条上。

// —— 流式状态只在页面内部用，不再穿过模板 ——
//
// blocks / reasoning / rules 这几个字段每帧都在变，**绝不能进这一页的模板**：
// 一旦模板读了它们，父组件的 render 就跟着流式节奏每帧失效，4200 行模板整份 diff。
// 消息区（AiMessageList）现在自己从 runs 里取（传数组 + 会话 id），读取发生在
// 子组件内部，失效范围只有那棵子树。
//
// 留在页面里的只有「不随 token 变」的那部分：审批条（只在工具事件时变）与
// 产物面板（同理）。
const NO_TOOLS: AIToolCall[] = []
const liveTools = computed(() => activeRun.value?.tools ?? NO_TOOLS)
// 流式期的产物：file_write 返回的当下就挂出来，等 done 再显示会让
// 「文件已经写完了」和「看得见」之间隔一整轮回答。
const liveArtifacts = computed(() => artifactsFromCalls(liveTools.value))

// 审批条要展示的那一条：取第一个还等着答复的调用。
//
// 为什么是「第一条」而不是「全部」：后端是一次一条地等（回完一条才下发下一条），
// 同时堆积多条只是前端事件顺序造成的短暂现象，条数用 count 标出来就够了。
const pendingApproval = computed(() => liveTools.value.find((tc) => tc.approval === 'pending') || null)
const pendingApprovalCount = computed(() => liveTools.value.filter((tc) => tc.approval === 'pending').length)

// —— 待答澄清卡：悬浮在输入框上方，而不是留在消息流里 ——
//
// clarify 工具在顶层对话里会挂起这一轮（见 services/ai/ai_clarify.go）：
// 用户在卡上提交后，答案作为工具结果回到模型，同一轮继续跑。
//
// 所以「待答」不再靠「最后一条 assistant 消息后面有没有 user 消息」判断——
// 挂起式不会产生那条 user 消息。待答 = run 里那张卡还持有 clarifyKey
// （后端在等）；一旦答过/跳过，键被清掉，卡片自动回到消息流里变终态。
const dockClarifyCalls = computed<AIToolCall[]>(() =>
  liveTools.value.filter(
    (tc) => tc.name === 'clarify' && !!tc.clarifyKey && !tc.clarifyAnswered && !tc.clarifySkipped,
  ),
)
// 真正挂出来才算「被接管」：审批待决期间让位的那张仍回到消息流里，
// 否则会出现「dock 没画、消息里也没有」的凭空消失。
const clarifyDockVisible = computed(
  () => dockClarifyCalls.value.length > 0 && !(pendingApproval.value && streamingHere.value),
)
const dockClarifyIds = computed(() => (clarifyDockVisible.value ? dockClarifyCalls.value.map((tc) => tc.id) : []))

// —— 产物预览 / 右侧面板 ——
// 面板本体（标签页、CodeMirror、文件读写）已收进 AiSidePanel；页面只留开合状态，
// 因为工具栏按钮的 is-active 与 Ctrl+Shift+B 都要读它。
const sideOpen = ref(false)
const sidePanelRef = ref<InstanceType<typeof AiSidePanel> | null>(null)

// convArtifacts 本任务全部回复的产物合集（跨条消息去重，后写的覆盖先写的 op）。
//
// 必须把流式期的产物也并进来：file_write 一返回，消息还挂在 run 上没落库，
// 侧栏这时读到的会是上一轮的旧列表——「产物明明多了，打开侧栏还是那几条」。
// 两条来源按 path 去重，live 放后面覆盖同名旧条目（op / callId 取最新的）。
const convArtifacts = computed<AIArtifact[]>(() => {
  const map = new Map<string, AIArtifact>()
  for (const m of messages.value) {
    for (const a of artifactsOf(m)) map.set(a.path, a)
  }
  for (const a of liveArtifacts.value) map.set(a.path, a)
  return [...map.values()]
})

function toggleSidePanel() {
  sideOpen.value = !sideOpen.value
  // 首次打开送一个首页标签页，避免一块空白
  if (sideOpen.value) sidePanelRef.value?.ensureTab()
}

// 消息区产物条（含流式产物）点击：打开面板并直接跳到那个文件。
function openArtifactInPanel(a: AIArtifact) {
  if (!sideOpen.value) {
    sideOpen.value = true
    sidePanelRef.value?.ensureTab()
  }
  void sidePanelRef.value?.openArtifact(a)
}

// ---- 工具卡片的展示 ----
//
// 直接把 toolName + 原始参数 JSON 铺在卡片上是最省事的写法，也是最难看的：
// 一行 `file_edit` 后面跟一坨 {"path":..., "old_string":...}，用户得在 JSON 里
// 找自己关心的那一个值。所以卡片读的是「动作 + 目标」两件事：
// 图标与动词说清做了什么，后面那一句说清对谁做的。

// 编辑回滚点（A3）：这条会话改过哪些文件、能退到哪一步。
const checkpoints = ref<AICheckpointView[]>([])
// 检查点时间线浮层的开关：入口在 AiToolbar（有目录绑定才显示）。
const cpTimelineOpen = ref(false)
// 按需拉取的「改前 → 改后」对比（按 seq 索引）与在途标记。收起时间线不清空：
// 用户展开→收起→再展开同一步时不必重新读几 MB 的快照。
const cpDiffs = ref<Record<number, AICheckpointDiffView | undefined>>({})
const cpDiffLoading = ref<Record<number, boolean | undefined>>({})
let cpDiffConvId = ''

async function loadCheckpoints(convID: string) {
  if (!convID) { checkpoints.value = []; cpDiffs.value = {}; cpDiffConvId = ''; return }
  // seq 只在会话内唯一：切到别的会话必须清掉上一会话按 seq 索引的缓存，
  // 否则展开第 3 步会看到另一个会话第 3 步的内容。
  if (cpDiffConvId !== convID) {
    cpDiffs.value = {}
    cpDiffLoading.value = {}
    cpDiffConvId = convID
  }
  try {
    const list = unwrap<AICheckpointView[]>(await AIListCheckpoints(convID))
    // 只在还停在同一个会话时写入：请求在途时用户可能已经切走，
    // 把 A 会话的回滚点画到 B 会话的卡片上，是那种「怎么都对不上」的 bug。
    if (activeId.value === convID) checkpoints.value = list ?? []
  } catch {
    // 拉不到回滚点不该弹错：它是附加能力（比如老库还没迁移完），
    // 拿它打扰正常对话不值得，卡片上少一个按钮即可。
    // 但同样要校验会话：切到 B 之后 A 的请求失败，不能把 B 已拿到的回滚点清掉。
    if (activeId.value === convID) checkpoints.value = []
  }
}

// inspectCheckpoint 展开某一步时按需拉取它的前后对比。
//
// 不随列表一起拉：一次会话可能有几十个快照、每个几 MB，全读进来会让时间线
// 打开的瞬间卡住，而用户多半只想看最近改的那一步。失败只在该条内联提示，
// 不弹 toast——这是附加的查看能力，不该打断正常对话。
async function inspectCheckpoint(cp: AICheckpointView) {
  if (cpDiffs.value[cp.seq] || cpDiffLoading.value[cp.seq] || !activeId.value) return
  cpDiffLoading.value[cp.seq] = true
  try {
    const data = unwrap<AICheckpointDiffView>(await AIReadCheckpointDiff(activeId.value, cp.seq))
    if (activeId.value) cpDiffs.value[cp.seq] = data ?? undefined
  } catch {
    // 组件内已有「读取失败」占位；这里不弹 toast，避免查看动作干扰对话。
  } finally {
    cpDiffLoading.value[cp.seq] = false
  }
}

// cpForCall 这条工具调用有没有对应的回滚点。
//
// 按 tool_call_id 匹配而不是「取最近一个」：一轮里可能并发改两个文件，
// 按时间取会让按钮挂到错的那张卡片上——而那个按钮的后果是直接改磁盘。
function cpForCall(tc: AIToolCall): AICheckpointView | undefined {
  if (!tc.id) return undefined
  return checkpoints.value.find((c) => c.tool_call_id === tc.id)
}

// restoreCheckpoint 把文件退回到某一步之前。
//
// 必须二次确认，且把「哪些文件会变」写进确认文案：这是整个 AI 页里唯一
// 一个不经过模型、直接覆盖磁盘现有内容的按钮。
async function restoreCheckpoint(cp: AICheckpointView) {
  const names = cp.files.map((f) => shortPath(f.path)).join('、')
  // 回滚是「退回到这一步之前」，会连带撤销它之后的步骤。这个数字必须摆在确认框里：
  // 用户点的是「第 3 个点」，但如果后面还有 5 步，实际被撤销的是 6 步。
  const steps = checkpoints.value.filter((c) => c.seq >= cp.seq).length || 1
  if (!(await toast.confirm(t('aiCheckpointConfirm', { n: steps, files: names })))) return
  try {
    const res = unwrap<{ restored: number; note?: string }>(await AIRestoreCheckpoint(activeId.value, cp.seq))
    toast.success(res?.note || t('aiCheckpointDone', { n: res?.restored ?? 0 }))
    // 文件内容变了：卡片上的「+N/-M」与工具结果已经与磁盘不符，
    // 重拉消息让界面回到与事实一致的状态（否则用户会对着旧 diff 判断）。
    if (activeId.value) {
      await loadMessages(activeId.value)
      void loadCheckpoints(activeId.value)
    }
  } catch (e) {
    reportError(e, 'AIPage.restoreCheckpoint')
  }
}

// jobIdOf 从 run_command 的结果里挑出后台任务 id（没有则空串）。
//
// 结果串是后端 JSON 化后的文本，这里只认带引号的 "jobId"：
// 同步执行的结果里没有这个键，返回空串就等于「不是后台任务」，
// 卡片上因此不会多出一行跟它无关的提示。

// approveTool 对一条待确认的工具调用作出决定（见后端 ai_approval.go）。
//
// 点完立刻把本地状态改成终态、不等后端回执：审批期间宿主整条流是阻塞的，
// 中间没有任何进度可显示；按钮不变灰的话用户会连点，而第二次在后端只会被
// 丢掉（缓冲区已满），表现出来就是「点了没反应」。
// 出错要把状态退回去——否则这一次点完就再也没有机会同意了。
async function approveTool(tc: AIToolCall, decision: 'allow' | 'deny', remember = false, skipEdits: number[] = [], note?: string, command?: string) {
  if (tc.approval !== 'pending') return
  tc.approval = decision === 'allow' ? 'allowed' : 'denied'
  // 拒绝要留痕：随后的 tool_result 事件会把它写进卡片与库里，刷新后还能看到
  // 「已拒绝」而不是一条普通的红色报错。
  if (decision === 'deny') tc.denied = true
  try {
    // skipEdits：逐 hunk 审批勾掉的编辑序号（file_patch）。空数组传空串，
    // 后端按「没有排除」处理——旧前端与新调用点都不必关心这个参数。
    // note / command 是新增的可选输入：拒绝理由给模型换方案，改过的命令按新串执行。
    unwrap(await AIApproveToolCallEx(
      tc.approvalConvId || activeId.value,
      tc.approvalKey || tc.id,
      decision, remember,
      skipEdits.length ? JSON.stringify(skipEdits) : '',
      note || '',
      command || '',
    ))
    if (command) toast.success(t('aiApprovalCmdEdited'))
  } catch (e) {
    tc.approval = 'pending'
    tc.denied = false
    reportError(e, 'AIPage.approveTool')
  }
}

/** 审批卡 → 消息流：工具调用在流内、审批卡在流外，用这条把两处接起来。 */
function jumpApprovalTool() {
  const tc = pendingApproval.value
  if (!tc) return
  msgListRef.value?.jumpToTool(tc.approvalKey || tc.id)
}

/** 消息流 → 审批卡：反向锚点，只抢焦点让浮层亮起来（它不在滚动流里）。 */
function focusApproval() {
  approvalBarRef.value?.focus()
}

/** 倒计时归零：告诉用户为什么卡片消失，再替他按拒绝，后端不必再空等。 */
function onApprovalTimeout() {
  const tc = pendingApproval.value
  if (!tc || tc.approval !== 'pending') return
  tc.timedOut = true
  toast.error(t('aiApprovalTimedOut'))
  void approveTool(tc, 'deny')
}

/** 拦截规则速查弹框：审批卡上的「查看拦截规则」就地弹出，不再跳设置页。 */
const rulesOpen = ref(false)

/** 审批卡上的撤销入口：直接撤掉这条工具已沉淀的放行规则，不必跳设置页翻列表。 */
async function revokeApprovalGrant() {
  const tc = pendingApproval.value
  if (!tc) return
  try {
    const list = unwrap<any[]>(await AIListApprovalGrants()) || []
    const scope = (tc.grantScope || '').trim()
    const matched = list.filter((g: any) => {
      if (String(g.tool || '') !== tc.name) return false
      return !scope || String(g.value || '') === scope
    })
    for (const g of matched) {
      unwrap(await AIDeleteApprovalGrant(
        String(g.tool || ''), String(g.kind || ''), String(g.value || ''),
        String(g.scope || ''), String(g.workspace || ''),
      ))
    }
    toast.success(matched.length ? t('aiApprovalRevoked') : t('aiApprovalNoGrant'))
  } catch (e) {
    reportError(e, 'AIPage.revokeApprovalGrant')
  }
}

// 「以后都允许」（WP6）：先落一条沉淀规则，再按允许处理这次调用。
//
// 粒度是这个按钮的全部意义：
//   - run_command 用 grantScope（命令首词），也就是「npm 开头的命令不再问」；
//   - 文件类没有安全的「族」概念，退到「这个目录」——用当前工作目录。
// 没有工作目录时不能沉淀目录规则，退回「本次会话都允许」并在日志里说明，
// 而不是偷偷落一条 workspace="" 的规则（那会变成全局放行）。
async function rememberGrantAndAllow(tc: AIToolCall) {
  if (tc.approval !== 'pending') return
  const isCmd = tc.name === 'run_command'
  const dir = (convCwd.value || '').trim()
  // 命令类：粒度是命令族（npm）；文件类：粒度是**目标目录**（后端 GrantKey 给的
  // grantScope）。后者为空才回落到会话工作目录——早先这里一律用 dir，导致审批卡
  // 上写的是「以后都允许 <子目录>」、实际存的是整个工作目录，两处说法不一致。
  const value = isCmd ? (tc.grantScope || '').trim() : ((tc.grantScope || '').trim() || dir)
  if (!value) {
    logErr('ai:rememberAlways', new Error(`缺少可沉淀的粒度 name=${tc.name} scope=${tc.grantScope || ''}`))
    await approveTool(tc, 'allow', true)
    return
  }
  try {
    const res = await AIAddApprovalGrant(tc.name, isCmd ? 'prefix' : 'path', value, 'workspace', dir)
    unwrap(res)
  } catch (e) {
    // 沉淀失败就不放行这次：用户点的是「以后都允许」，规则没落成却执行了，
    // 等于点了一个只有一次效果、下次照样弹的按钮。
    reportError(e, 'ai:addApprovalGrant')
    return
  }
  await approveTool(tc, 'allow', true)
}
// 计划相关动作（开始执行 / 批准 / 改一项 / 跳过）最终都是切回 chat 模式，
// 把人的决定当作一条 user 消息发回模型：决策本身不是执行，真正动手的仍是模型，
// 这样它有机会解释为什么跳过了某一步。模式要落库（AISetConversationMode），
// 否则切走再回来又被 selectConv 读回 plan；留在计划模式里发，工具面还是只读的。
//
// 同一会话还在生成时不弹「这条任务还在生成」的错误：把这句话排进「等待插入」
// 队列，当前回答结束后自动作为下一条消息发出（也可在横条上点「立即发送」）。
// 先切模式再排队：补发时后端按会话存的 mode 选工具面。
async function dispatchPlanMessage(text: string, tag: string) {
  const convID = activeId.value
  if (convID) {
    try {
      unwrap(await AISetConversationMode(convID, 'chat'))
      const c = conversations.value.find((x) => x.id === convID)
      if (c) c.mode = 'chat'
    } catch (e) {
      reportError(e, tag)
      return
    }
  }
  mode.value = 'chat'
  const placed = queueInjectText(convID, text)
  if (placed !== 'none') {
    toast.success(t('aiPlanDecisionQueued'))
    return
  }
  // 没有在跑的轮次：借用输入框走正常发送（与 continueGeneration 同款写法，
  // send 组装完立刻把用户正在打的草稿还回去，不等流结束）。
  const draft = input.value
  input.value = text
  const sending = send()
  input.value = draft
  await sending
}

async function runPlan(m: AIMessage) {
  // 前缀与计划之间空两行：模型对「指令」和「材料」的边界靠空行判断，
  // 挤在一起容易把计划里的第一句当成指令的一部分。
  await dispatchPlanMessage(`${t('aiPlanRunPrefix')}\n\n${m.content}`, 'AIPage.runPlan')
}

// 清单卡的三档决策：批准整份 / 改一项 / 跳过一项。
async function planDecision(m: AIMessage | null, action: 'approve' | 'revise' | 'skip', item?: { id?: string; text: string }) {
  const prefix = action === 'approve' ? t('aiPlanApproveMsg')
    : action === 'revise' ? t('aiPlanReviseMsg') : t('aiPlanSkipMsg')
  const planText = m?.content || activeRun.value?.plan?.items.map((i) => i.text).join('\n') || ''
  const text = item ? `${prefix}：${item.text}\n\n${planText}` : `${prefix}\n\n${planText}`
  await dispatchPlanMessage(text, 'AIPage.planDecision')
}

/** 按 id 找澄清调用：流式期在 run 里，历史卡在消息的 tool_calls 里。 */
function findClarifyCall(id: string): AIToolCall | undefined {
  const fromRun = runs.value.find((r) => r.convId === activeId.value)?.tools.find((t) => t.id === id)
  if (fromRun) return fromRun
  for (const m of messages.value) {
    const hit = toolList(m).find((t) => t.id === id)
    if (hit) return hit
  }
  return undefined
}

/** 本地收敛：两条来源都写（run 与消息里的 tool_calls），刷新后状态仍在。 */
function markClarifyLocal(id: string, patch: Partial<AIToolCall>) {
  const run = runs.value.find((r) => r.convId === activeId.value)
  const targets: AIToolCall[] = []
  const fromRun = run?.tools.find((t) => t.id === id)
  if (fromRun) targets.push(fromRun)
  for (const m of messages.value) {
    const hit = toolList(m).find((t) => t.id === id)
    if (hit) targets.push(hit)
  }
  for (const tc of targets) Object.assign(tc, patch)
}

// 澄清卡的「回答」：把答案交回后端正在等的那一轮（见 services/ai/ai_clarify.go）。
//
// 不再拼成一条 user 消息发出去——那样模型会把答案当成新的用户诉求重新理解
// 一遍上下文，而它其实只是这一轮里一个工具的参数。交回去之后模型在同一轮里
// 接着执行，卡片收敛成已回答，输入框不参与。
async function answerClarify(id: string, text: string) {
  const payload = text.trim()
  if (!payload) return
  const tc = findClarifyCall(id)
  if (!tc?.clarifyKey) {
    // 已经答过 / 已超时（卡片残留）：别让用户对着死卡反复点。
    toast.error(t('aiClarifyExpired'))
    return
  }
  try {
    unwrap(await AIAnswerClarify(tc.clarifyConvId || activeId.value, tc.clarifyKey, payload, false))
    markClarifyLocal(id, { clarifyAnswered: true, clarifyKey: '' })
  } catch (e) {
    reportError(e, 'AIPage.answerClarify')
  }
}

/**
 * 澄清卡跳过：告诉后端「用户没答」，让模型自己选方向继续同一轮。
 *
 * 与回答同一条 binding，只把 skipped 置真——后端据此给模型一句
 * 「用户跳过了，按你认为合理的方向继续」，而不是把空白当成答案。
 */
function onClarifySkip(id: string, timedOut: boolean) {
  const tc = findClarifyCall(id)
  if (tc?.clarifyKey) {
    void AIAnswerClarify(tc.clarifyConvId || activeId.value, tc.clarifyKey, '', true).catch((e) =>
      reportError(e, 'AIPage.onClarifySkip'),
    )
  }
  markClarifyLocal(
    id,
    timedOut
      ? { clarifySkipped: true, clarifyTimedOut: true, clarifyKey: '' }
      : { clarifySkipped: true, clarifyKey: '' },
  )
  if (timedOut) toast.success(t('aiClarifyTimeout'))
}

// 被中断/停止的回复旁「继续生成」：把「继续」当作一条新 user 消息发下去。
// 后端 ai_resume.go 的 isResumeCommand 认识中文「继续」，会接着上一段回答续写，
// 不需要任何新 binding。沿用 send() 本身：它已经处理了「同会话正在跑就插话」、
// 附件/技能快照、以及新会话首次发言时要先建会话这些路径。
async function continueGeneration() {
  if (runOf(activeId.value)) {
    toast.error(t('aiSameConvRunning'))
    return
  }
  // 这是发给后端的续写触发词，会作为用户气泡显示。后端 isResumeCommand 同时识别
  // 中英文（「继续」/「continue」等），所以可以走 t()，不必写死中文。
  // 输入框只是「借」给触发词用一下：send() 组装完消息会清空它。用户正在打的草稿
  // 先收起来，send 取走触发词后立刻还回去——不等流式结束，否则生成期间草稿一直消失。
  const draft = input.value
  input.value = t('aiContinueWord')
  const sending = send()
  input.value = draft
  await sending
}

// —— Mermaid 图渲染调度 ——
// 图不是同步渲染出来的：marked 只吐源码占位块，真正画图要等 DOM 挂上后走异步 API。
// 这个调度点用 nextTick 合并同一批更新（流式每帧都会触发，语义上只需要「这帧之后扫一遍」）。
let mermaidScanPending = false

function skipStreamTail(el: HTMLElement): boolean {
  // 流式尾块的围栏还没闭合，此时渲染必然失败；等它变成普通块（下一帧或回答结束）再画
  const block = el.closest('.ai-md-block') as HTMLElement | null
  if (!block || !block.closest('.ai-msg.streaming')) return false
  return block === block.parentElement?.lastElementChild
}

let scannedMermaidCount = 0
function scheduleMermaidScan() {
  if (mermaidScanPending) return
  mermaidScanPending = true
  nextTick(() => {
    mermaidScanPending = false
    const root = msgListRef.value?.contentEl() || null
    if (root && runs.value.length > 0) {
      // 流式每帧只把新出现的占位块交给渲染器：长会话里整棵消息树扫一遍
      // 的 querySelectorAll 开销随消息数线性增长，而这些帧里 99% 是已完成块。
      const all = Array.from(root.querySelectorAll<HTMLElement>('.md-mermaid'))
      const fresh = all.slice(scannedMermaidCount).filter((el) => !el.hasAttribute('data-mermaid-done'))
      scannedMermaidCount = all.length
      if (fresh.length) renderMermaidIn(null, { skip: skipStreamTail, roots: fresh })
    } else {
      scannedMermaidCount = root?.querySelectorAll('.md-mermaid').length || 0
      renderMermaidIn(root, { skip: skipStreamTail })
    }
    autoEmbedWidgets(root)
    enhanceTables(root, {
      exportLabel: t('aiExportCsv'),
      onExported: (name) => toast.success(t('aiDownloadOk', { name })),
    })
  })
}

// 本地 AI 流式服务信息（端口 + 随机令牌，通过 Header 传递）
const aiStreamPort = ref(0)
const aiStreamToken = ref('')

// —— 滚动跟随（已下沉到 AiMessageList） ——
// 滚动状态与消息容器 DOM 是一件事：贴底判定、ResizeObserver、"回到底部"按钮
// 都跟着容器走。留在父组件里就得靠事件回传互相读对方状态，反而更容易漏。
// 这里只保留三个转发入口，父组件在「发送 / 切会话 / 流式跟帧」时调用。
const msgListRef = ref<InstanceType<typeof AiMessageList> | null>(null)
const approvalBarRef = ref<InstanceType<typeof AiApprovalBar> | null>(null)

// 遮罩贴着消息区而不是整个主区：工具栏与输入区高度都不固定（审批条会出现、
// 免责声明会换行），写死偏移迟早错位。
// 用 ResizeObserver 在布局稳定后被动量一次，结果存进 convLoadingStyle。
// 不能在 selectConv 的同步路径里量：任务在跑时 DOM 每帧都在变，同步
// getBoundingClientRect 会强制 reflow，几百条消息的重新布局就是「点了没反应」。
let convSkeletonRO: ResizeObserver | null = null
watch([aiMainRef, msgListRef], () => {
  convSkeletonRO?.disconnect()
  const main = aiMainRef.value
  // 必须用组件暴露的 areaEl()，不能用 $el：script-setup 组件的 $el 在某些
  // 挂载时序下不是 DOM 节点（实测点侧栏会话时拿到非 HTMLElement，
  // getBoundingClientRect is not a function，一次点击就一条 vue crash 日志）。
  const msg = msgListRef.value?.areaEl()
  // 双重守卫：watch 的 post 回调可能在组件切换中间态跑到，ref 指向的
  // 是正在卸载的实例/空壳，不是 Element。observe 一个非 Element 会直接抛
  // "parameter 1 is not of type 'Element'"，比不量更糟——那就退回 inset:0。
  if (!(main instanceof Element) || !(msg instanceof Element)) return
  convSkeletonRO = new ResizeObserver(() => {
    // RO 触发时 msg 可能已被卸载（组件切换），元素脱离 DOM 后 rect 全 0，
    // 会把遮罩压成一条。此时跳过更新，等下一次 watch 重建 observer。
    if (!main.isConnected || !msg.isConnected) return
    const mr = main.getBoundingClientRect()
    const sr = msg.getBoundingClientRect()
    convLoadingStyle.value = {
      top: `${Math.max(0, sr.top - mr.top)}px`,
      bottom: `${Math.max(0, mr.bottom - sr.bottom)}px`,
    }
  })
  convSkeletonRO.observe(main)
  convSkeletonRO.observe(msg)
}, { flush: 'post' })

function scrollToBottom(smooth = false) {
  msgListRef.value?.scrollToBottom(smooth)
}

function followBottom() {
  msgListRef.value?.followBottom()
}

const aiProfiles = ref<AIProfile[]>([])
// 用哪个档案（网关 / Key / 系统提示）：跟着会话走，存的是 ai_conversations.profile_id。
const aiActive = ref('')
// 这条会话在档案内选中的具体模型：与 aiActive 是两个维度。
//
// 档案决定「走哪家网关」，模型决定「这家网关下用哪个型号」。以前二级选择直接改
// 档案的全局 ModelID，同一条档案下的 A、B 两个会话会互相串——A 切成推理模型，
// B 跟着变。现在按会话落覆盖（后端 qd_ai_model_<convId>），这里只镜像它。
//
// 空 = 这条会话没单独选过，跟随档案自己的 ModelID；落地页（无会话）也是空。
const convModel = ref('')

// 会话级模型覆盖的还原值：取这条会话上次实际用过的模型名（conv.model，后端
// 每次问答都会写），并校验它仍在当前档案的启用列表里——档案改过、模型下线、
// 或残留了旧档案的 id 时一律清空，回落到档案默认值，免得下拉框显示空白。
function restoreConvModel(conv: AIConversation | undefined, profileId: string): string {
  const own = (conv?.model || '').trim()
  if (!own) return ''
  const p = aiProfiles.value.find((x) => x.id === profileId)
  if (p?.models?.length && !p.models.some((m) => m.id === own)) return ''
  return own
}
const hasKey = computed(() => {
  const p = aiProfiles.value.find((x) => x.id === aiActive.value)
  if (!p) return false
  // 本地 Ollama / 回环网关不需要 Key：模型配好就该能发，
  // 不要拿「有没有 Key」当对话开关（否则本地模型永远提示去配 Key）。
  return !!p.apiKey || !profileNeedsKey(p)
})
// 侧栏任务图标按历史 mode 值取（老会话可能是 explain/translate...），所以表里保留全量。
// 落地页不再摆模式入口：默认就是普通对话；解释/翻译/总结/审阅这类话术属于提示词，
// 统一从输入框左侧 + 面板的「提示词」取（见 internal/db/prompt.go）。
const actionIcons: Record<string, typeof MessageSquare> = {
  chat: MessageSquare,
  explain: Lightbulb,
  translate: Languages,
  summarize: FileText,
  review: ScanSearch,
}

// 侧栏任务行前面的小图标：不标出来，「这条任务是翻译还是闲聊」只能点进去看内容。
function modeIcon(m?: string) {
  return actionIcons[m || 'chat'] || MessageSquare
}

// —— 图片附件 ——
// attachments（待发送预览）与选择/粘贴/拖拽的交互都在 useAiAttachments 里，
// 这里只留能力判定所需的输入源：imageInputMode 来自当前激活档案的声明。

// 当前激活档案的 imageInput 能力；空（旧档案）按 both 处理，与后端 normalizeImageInput 一致。
const imageInputMode = computed<string>(() => {
  const p = aiProfiles.value.find((x) => x.id === aiActive.value)
  const v = (p?.imageInput || 'both').toLowerCase()
  if (v === 'url' || v === 'base64') return v
  return 'both'
})
const {
  attachments, allowFileImage, allowUrlImage,
  removeAttachment, attachmentsFromImages,
  onInputPaste, onInputDrop,
  urlInputOpen, urlDraft, fileInputEl,
  onPickFiles, openFilePicker, toggleUrlInput, confirmUrlImage,
} = useAiAttachments({ imageInputMode, toast, t })

// —— 插入文件（本地文档 → 后端按后缀解析成文本）——
const { attachedFiles, pickFiles: pickAttachedFiles, addDroppedFiles, removeFile: removeAttachedFile } = useAiAttachedFiles({ toast, t })

// 粘贴 / 拖入文档文件 → 走插入文件通道；图片 / 纯文本仍交回原 handler。
// WebView 里粘贴的 File 没有本地路径，只有字节，所以读成 data URL 发给后端临时落盘解析。
// 注意 preventDefault 必须在同步阶段做——FileReader 是异步的，等读完再拦就晚了。
function onPasteWithDocs(e: ClipboardEvent) {
  const files: File[] = []
  for (const it of Array.from(e.clipboardData?.items ?? [])) {
    if (it.kind === 'file') {
      const f = it.getAsFile()
      if (f) files.push(f)
    }
  }
  if (files.length && hasDocFiles(files)) {
    e.preventDefault()
    // 文档进插入文件通道；addDroppedFiles 内部已处理读取失败与提示。
    void addDroppedFiles(files)
  }
  // 同一批里夹带的图片交回图片附件通道，别被文档通道一起吞掉。
  // onInputPaste 只看 image/*，纯图片/纯文本路径与原来完全一致。
  onInputPaste(e)
}
function onDropWithDocs(e: DragEvent) {
  const files = Array.from(e.dataTransfer?.files ?? [])
  if (files.length && hasDocFiles(files)) {
    e.preventDefault()
    void addDroppedFiles(files)
  }
  // 同上：文档已收下，图仍走原图片附件通道。
  onInputDrop(e)
}

// —— @ 引用 ——
// 补全弹层、@token 识别、会话/文件候选与方向键交互都在 useAiMention 里，
// 这里只把输入框与工作目录这两份状态注入进去。
const {
  mentions, mentionItems, mentionIdx, mentionOpen, lastMentions,
  pickMention, addMention, removeMention, onMentionKey,
// 传 streamingHere 而不是 streaming：后台在跑别的会话时，这条会话照样能 @ 引用
} = useAiMention({ input, streaming: streamingHere, hasKey, conversations, convCwd })

// 历史消息图片懒加载：把后端存盘（file 类）的路径读回缩略图 dataUrl，回填到消息的
// imgList。url 类直发链接，无需加载。
//
// 内存口径：
//   · 列表里只放「长边 400 的缩略图」，原图点开时再按 path 读一次（见 openImgViewer），
//     关闭查看器即释放 imgViewerFull；
//   · 缩略图按总字节做 LRU，上限从 128MB 收到 24MB——原图 dataUrl 动辄几 MB 一张，
//     多会话常驻时 128MB 只是给贴过图的会话留着；
//   · 切会话时 retainImgCache 只留当前会话的 AIMsgImage（见 loadMessages / 清空任务）。
//
// 加载时机：不再在 resolveMessageImages 里把整页图片一次性并发读盘——消息列表的
// IntersectionObserver 只在消息进入视口（含 240px 预取边距）时发 need-images，
// 这里用并发上限 2 的队列逐张读盘 + 生成缩略图，滚得远的历史不会提前占内存。
const IMG_CACHE_BUDGET = 24 * 1024 * 1024
const IMG_LOAD_CONCURRENCY = 2
// 按最近使用从旧到新排列。只记「哪些 img 对象挂着缩略图」，不复制 dataUrl 字符串。
const imgCache: { img: AIMsgImage; bytes: number }[] = []
let imgCacheBytes = 0
// 缩略图回填是异步的，而 AiMessageList 的 v-memo 只按 imgList.length 判断重绘，
// 不跟踪 dataUrl。没有这个版本号，LRU 淘汰 / 重试回填后气泡不会刷新（图看着还是坏的）。
const imgVersion = ref(0)

// dataUrl 是 base64，实际字节数约为字符数的 3/4；用 ceiling 保守估算。
function dataUrlBytes(s: string) {
  return Math.ceil((s.length * 3) / 4)
}

// 记入 LRU 并回填。超预算时清空最旧那一张的 dataUrl——气泡会显示「图片不可用」，
// 该消息滚回视口时会重新读盘，不会永久丢图。
function cacheThumb(img: AIMsgImage, dataUrl: string) {
  const i = imgCache.findIndex((e) => e.img === img)
  if (i >= 0) {
    imgCacheBytes -= imgCache[i].bytes
    imgCache.splice(i, 1)
  }
  img.dataUrl = dataUrl
  const bytes = dataUrlBytes(dataUrl)
  imgCache.push({ img, bytes })
  imgCacheBytes += bytes
  while (imgCacheBytes > IMG_CACHE_BUDGET && imgCache.length) {
    const old = imgCache[0]
    // 当前这张自己就超预算时不能把自己清掉，否则等于白读
    if (old.img === img) break
    imgCache.shift()
    imgCacheBytes -= old.bytes
    old.img.dataUrl = ''
  }
  // dataUrl 变了（回填或淘汰清空），通知消息列表重绘。不加这行 v-memo 会命中旧缓存。
  imgVersion.value++
}

// 刚看过的图移到最后，避免 LRU 把大图优先踢掉。
function touchImgCache(img: AIMsgImage) {
  const i = imgCache.findIndex((e) => e.img === img)
  if (i < 0) return
  const [e] = imgCache.splice(i, 1)
  imgCache.push(e)
}

// retainImgCache 只保留 msgs 里引用的 img 对象对应的缩略图，其余清空 dataUrl 释放。
// 切会话时消息列表整体替换（resolveMessageImages 会重新解析出新的 AIMsgImage），
// 不裁剪的话旧会话缩略图会一直躺在 LRU 里直到被挤掉。
function retainImgCache(msgs: AIMessage[]) {
  const keep = new Set<AIMsgImage>()
  for (const m of msgs) for (const img of m.imgList ?? []) keep.add(img)
  let removed = false
  for (let i = imgCache.length - 1; i >= 0; i--) {
    const e = imgCache[i]
    if (keep.has(e.img)) continue
    imgCacheBytes -= e.bytes
    e.img.dataUrl = ''
    imgCache.splice(i, 1)
    removed = true
  }
  if (removed) imgVersion.value++
}

// —— 图片加载队列（并发 2 + 代次守卫） ——
// 切换会话 / 清空任务时 imgLoadGen++：旧会话还在飞的读盘结果会被丢弃，不写进
// 新会话的缓存，也不弹错；还没开始的旧任务直接丢掉，早点腾出并发槽。
let imgLoadGen = 0
const failedImgPaths = new Set<string>()
const imgQueuedPaths = new Map<string, number>()
let imgActive = 0
interface ImgBatch { pending: number; failed: number; lastErr: unknown }
interface ImgJob { path: string; imgs: AIMsgImage[]; gen: number; batch: ImgBatch }
const imgQueue: ImgJob[] = []

function pumpImageJobs() {
  while (imgActive < IMG_LOAD_CONCURRENCY && imgQueue.length) {
    const job = imgQueue.shift()!
    imgActive++
    void runImageJob(job)
  }
}

async function runImageJob(job: ImgJob) {
  let failed = false
  let err: unknown
  try {
    if (job.gen === imgLoadGen) {
      const full = unwrap<string>(await AILoadImage(job.path))
      if (!full) throw new Error('empty image payload')
      // 切会话后不再花 CPU 生成缩略图：结果反正会被代次守卫丢弃。
      if (job.gen !== imgLoadGen) return
      const thumb = await makeThumb(full)
      if (job.gen === imgLoadGen) {
        for (const img of job.imgs) cacheThumb(img, thumb)
      }
    }
  } catch (e) {
    failed = true
    err = e
    if (job.gen === imgLoadGen) {
      // 失败路径也记下来：滚动反复经过同一条消息时不再自动重试（用户可点「重试」）。
      failedImgPaths.add(job.path)
      reportError(e, 'AIPage.loadVisibleImages', { silent: true })
    }
  } finally {
    if (imgQueuedPaths.get(job.path) === job.gen) imgQueuedPaths.delete(job.path)
    imgActive--
    if (job.gen === imgLoadGen) {
      job.batch.pending--
      if (failed) {
        job.batch.failed++
        job.batch.lastErr = err
      }
      // 同一批可见请求里多张失败只弹一条（逐条已在日志里），避免一屏失效图刷屏。
      if (job.batch.pending <= 0 && job.batch.failed > 0) {
        reportError(job.batch.lastErr, 'AIPage.loadVisibleImages', {
          message: `${t('aiImageLoadFailed')} (${job.batch.failed})`,
        })
      }
    }
    pumpImageJobs()
  }
}

// loadVisibleImages 由 AiMessageList 在消息进入视口时触发；只排队还没加载过的 file 图。
function loadVisibleImages(imgs: AIMsgImage[]) {
  if (!imgs.length) return
  const batch: ImgBatch = { pending: 0, failed: 0, lastErr: null }
  const byPath = new Map<string, AIMsgImage[]>()
  for (const img of imgs) {
    if (img.kind !== 'file' || !img.path || img.dataUrl) continue
    if (failedImgPaths.has(img.path)) continue
    if (imgQueuedPaths.get(img.path) === imgLoadGen) continue
    const list = byPath.get(img.path)
    if (list) list.push(img)
    else byPath.set(img.path, [img])
  }
  for (const [path, list] of byPath) {
    imgQueuedPaths.set(path, imgLoadGen)
    imgQueue.push({ path, imgs: list, gen: imgLoadGen, batch })
    batch.pending++
  }
  if (batch.pending) pumpImageJobs()
}

// resetImagesFor 切会话 / 清空任务时调用：丢弃旧会话的排队任务与失败记录，
// 并裁掉不属于新消息列表的缩略图。
function resetImagesFor(msgs: AIMessage[]) {
  imgLoadGen++
  failedImgPaths.clear()
  if (imgQueue.length) {
    for (const job of imgQueue) {
      if (imgQueuedPaths.get(job.path) === job.gen) imgQueuedPaths.delete(job.path)
    }
    imgQueue.length = 0
  }
  retainImgCache(msgs)
}

// resolveMessageImages 只解析消息里的图片 / 插入文件引用（挂到 imgList / attachedList）。
// 读盘不在这里：由消息可见性触发 loadVisibleImages（见上方说明）。
function resolveMessageImages(msgs: AIMessage[]) {
  for (const m of msgs) {
    if (!m.images) { m.imgList = []; } else {
      let arr: AIMsgImage[] = []
      try {
        const raw = JSON.parse(m.images)
        if (Array.isArray(raw)) {
          arr = raw.map((x: any) => ({ kind: x.kind, url: x.url, path: x.path, name: x.name }))
        }
      } catch { arr = [] }
      m.imgList = arr
    }
    // 插入文件：库里只存 name/path 的 JSON，解析出来给气泡渲染 chip。
    // 失败就当没有——历史记录不该因为一条坏 JSON 整个加载不出来。
    m.attachedList = []
    if (m.attached_files) {
      try {
        const rawFiles = JSON.parse(m.attached_files)
        if (Array.isArray(rawFiles)) {
          m.attachedList = rawFiles
            .filter((x: any) => x && typeof x.name === 'string' && x.name)
            .map((x: any) => ({ name: x.name, path: typeof x.path === 'string' ? x.path : '' }))
        }
      } catch { m.attachedList = [] }
    }
  }
}

// 远程图片 404 时先把原 URL 暂存：清空 img.url 才能让模板走「图片不可用 · 重试」
// 分支，不清就一直是浏览器破图。用 WeakMap 而不是给 img 加字段，避免污染落库结构。
const failedUrlImgs = new WeakMap<AIMsgImage, string>()
function markUrlImageFailed(img: AIMsgImage) {
  if (!img.url) return
  failedUrlImgs.set(img, img.url)
  img.url = ''
  // v-memo 不跟踪 img.url 内部变化，必须靠版本号触发重绘。
  imgVersion.value++
}

/** 气泡上「图片不可用」的重试入口：文件可能还在（LRU 淘汰 / 瞬时读失败）。 */
async function retryImage(img: AIMsgImage) {
  // 远程链接的重试就是把 URL 放回去；再次失败会再次进 markUrlImageFailed，
  // 直到用户放弃——不弹 toast，避免网络抖动时刷屏。
  const origin = failedUrlImgs.get(img)
  if (origin) {
    failedUrlImgs.delete(img)
    img.url = origin
    imgVersion.value++
    return
  }
  if (!img.path) return
  const gen = imgLoadGen
  try {
    const full = unwrap<string>(await AILoadImage(img.path))
    if (!full || gen !== imgLoadGen) return
    const thumb = await makeThumb(full)
    if (gen !== imgLoadGen) return
    failedImgPaths.delete(img.path)
    cacheThumb(img, thumb)
  } catch (e) {
    // 这次是用户主动点的，直接弹提示，让他知道重试失败而不是又静默回到坏图。
    reportError(e, 'AIPage.retryImage', { fallback: t('aiImageBroken') })
  }
}

// —— Markdown 渲染 ——
// 用独立 Marked 实例（而非全局 marked），避免污染 NoteManagerPage 的全局配置，
// 同时便于扩展 code renderer：给代码块加语言标签 + 复制按钮。
import { MARKED_OPTIONS } from '../utils/markdownConfig'
const md = new Marked(MARKED_OPTIONS)

// 流程图工具栏的文案。utils 层是纯函数、没有 i18n 上下文，所以由这里翻好再传下去；
// 做成函数而不是常量，切语言后新渲染的图能立刻用上新文案。
function mermaidLabels(): MermaidLabels {
  return {
    error: t('aiMermaidError'),
    loadError: t('aiMermaidLoadError'),
    retry: t('aiMermaidRetry'),
    source: t('aiMermaidSource'),
    diagram: t('aiMermaidDiagram'),
    fold: t('aiMermaidFold'),
    expand: t('aiMermaidExpand'),
    zoomIn: t('aiMermaidZoomIn'),
    zoomOut: t('aiMermaidZoomOut'),
    zoomReset: t('aiMermaidZoomReset'),
  }
}

// 数学公式：AI 回答里的公式一律是 LaTeX 源码，没有这一步就会被当成正文原样吐出来。
// 规则与边界见 utils/mathMarkdown.ts（含流式半截公式的降级处理）。
md.use(mathExtension())

// DOMPurify 默认白名单已包含 button / svg / pre / code，且默认放行 data-* 属性
// （ALLOW_DATA_ATTR=true）与 aria-*（ALLOW_ARIA_ATTR=true），
// 因此复制按钮可以安全地写在 v-html 里，用事件委托处理点击。
// 注意：viewBox 在白名单里是全小写 'viewbox'，DOMPurify 会把属性名统一转小写后比对，
// 故 SVG 必须用小写 viewbox 才能通过。
// highlightAuto 的候选语言集：只试 AI 高频输出的语言，长代码块的自动猜语言
// 从「几十种语言逐个打分」降到十种，首渲卡顿随之消失。
const AUTO_HL_LANGS = ['javascript', 'typescript', 'python', 'go', 'rust', 'java', 'bash', 'json', 'sql', 'css']

md.use({
  renderer: {
    code(token: { text: string; lang?: string }) {
      const lang = (token.lang || '').split(/\s+/)[0] || ''
      // ```latex / ```math 这类围栏装的是公式而不是代码：渲染成公式，
      // 也不再给「复制代码」按钮——复制一段 LaTeX 源码回聊天框没有意义。
      if (isMathFenceLang(lang)) return renderMath(token.text, true)
      // ```mermaid 装的是图定义：先吐源码占位块，等 DOM 挂上后再异步渲染成 SVG。
      // 为什么不能在这里直接渲染：Mermaid 只有异步 API，而这条链路是同步的（详见 utils/mermaidMarkdown.ts）。
      if (isMermaidFenceLang(lang)) return mermaidPlaceholder(token.text, mermaidLabels())
      const codeText = token.text.replace(/\n$/, '')
      const label = lang || 'text'
      // 语法高亮：已知语言走精确高亮，未知语言交给 highlightAuto（按内容猜）。
      // hljs 返回的 value 已是「转义后 + <span class="hljs-*" >」的 HTML，无需再 escapeHtml。
      let body: string
      try {
        const langLower = lang.toLowerCase()
        body = lang && hljs.getLanguage(langLower)
          ? hljs.highlight(codeText, { language: langLower }).value
          // highlightAuto 不传 subset 会用全部公共语言逐个试探，几百行的
          // 未知语言代码块首渲可卡数百毫秒。限制到 AI 常输出的语言集合。
          : hljs.highlightAuto(codeText, AUTO_HL_LANGS).value
      } catch {
        body = escapeHtml(codeText)
      }
      // html / svg 代码块给两个动作：「内嵌渲染」把组件直接画在消息里（画中画
      // iframe，点再收起），「预览」弹全屏沙箱（模型给的示例页只有真的跑起来
      // 才知道对不对，存成文件再双击打开太绕）。执行都在 opaque origin 的
      // 沙箱 iframe 里，见 toggleHtmlEmbed / openHtmlPreview。
      const runnable = /^(html?|svg)$/i.test(lang)
      const embedBtn = runnable
        ? `<button type="button" class="md-code-run" data-md-embed="1" title="${escapeHtml(t('aiEmbedRender'))}" aria-label="${escapeHtml(t('aiEmbedRender'))}">` +
            `<svg viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="5" width="18" height="14" rx="2"></rect><rect x="12" y="11" width="7" height="6" rx="1"></rect></svg>` +
          `</button>`
        : ''
      const runBtn = runnable
        ? `<button type="button" class="md-code-run" data-md-run="1" title="${escapeHtml(t('aiPreviewHtml'))}" aria-label="${escapeHtml(t('aiPreviewHtml'))}">` +
            `<svg viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="6 3 20 12 6 21 6 3"></polygon></svg>` +
          `</button>`
        : ''
      return `<div class="md-code" data-md-code>` +
        `<div class="md-code-bar">` +
          `<span class="md-code-lang">${escapeHtml(label)}</span>` +
          `<span class="md-code-actions">` +
            embedBtn +
            runBtn +
            `<button type="button" class="md-code-copy" data-md-copy="1" title="${escapeHtml(t('copyCode'))}" aria-label="${escapeHtml(t('copyCode'))}">` +
              `<svg viewbox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"></rect><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"></path></svg>` +
            `</button>` +
          `</span>` +
        `</div>` +
        `<pre><code${lang ? ` class="language-${escapeHtml(lang)}"` : ''}>${body}</code></pre>` +
      `</div>`
    },
    // 任务清单：- [ ] / - [x]（GitHub 风格）渲染成带样式的勾选框，而非原生 <input>。
    // 原生 <input> 会被 DOMPurify 默认白名单剥掉（表单元素），勾选框就消失了；
    // 改成 <span> 既能被 DOMPurify 放行，又能用 CSS 画出方框与对勾、并对已完成项加删除线。
    // AI 在回复里维护这份清单、每完成一步把 [ ] 改成 [x]，界面随之实时打勾。
    checkbox(token: { checked?: boolean }) {
      const done = !!token.checked
      const label = done ? t('aiTaskDone') : t('aiTaskTodo')
      return `<span class="ai-task-box${done ? ' is-done' : ''}" role="img" aria-label="${label}"></span>`
    },
    listitem(token: { tokens?: any[]; task?: boolean; checked?: boolean }) {
      const body = this.parser.parse(token.tokens ?? [])
      if (token.task) {
        return `<li class="ai-task-item${token.checked ? ' is-done' : ''}">${body}</li>`
      }
      return `<li>${body}</li>`
    },
  },
})

function escapeHtml(s: string): string {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

// markdown 分块渲染内核（缓存/切块/增量）已抽到 composables/useAiMarkdownBlocks。
// 必须放在 md 装配之后：md 是 const，提前引用会命中 TDZ。
const {
  renderBlock,
  clearLiveCache,
  renderMessageBlocks,
  renderLiveBlocks,
  primeMessageBlocks,
  pruneMessageBlocks,
  cacheStats: blockCacheStats,
} = useAiMarkdownBlocks({ md })

async function loadProfiles() {
  try {
    const res = unwrap<AIProfilesResult>(await AIListProfiles())
    if (!res) return
    aiProfiles.value = res.profiles ?? []
    // 服务端返回的 active 是全局「最后选过的模型」：落地页、以及插件 / SSH
    // 屏显这些没有模型选择器的页面都用它，切模型失败时还原的也是它。
    lastActiveProfile = res.active || (aiProfiles.value[0]?.id ?? '')
    aiActive.value = lastActiveProfile
    // 已经打开一条任务时，那条任务自己的选择优先。否则从设置页返回、
    // 档案列表重新拉一次，就会把当前任务的模型悄悄换回全局默认。
    // 存过的 id 若已被删掉同样回落，免得下拉框显示成空白。
    if (activeId.value) {
      const own = (conversations.value.find((c) => c.id === activeId.value)?.profile_id || '').trim()
      if (own && aiProfiles.value.some((p) => p.id === own)) aiActive.value = own
      // 档案列表刷新后，会话级模型覆盖也要按新列表重新校验一遍：
      // 用户在设置页删掉了某个模型，这里就该立刻回落到档案默认值。
      convModel.value = restoreConvModel(
        conversations.value.find((c) => c.id === activeId.value),
        aiActive.value,
      )
    }
  } catch (e) {
    aiProfiles.value = []
    pageError.value = getErrorMessage(e)
    pageErrorRetry.value = () => { void loadProfiles() }
  }
}

// ---- 会话搜索 / 分批渲染 ----
// 列表一次全量拉、全量渲染：上百个会话时侧栏本身就成了负担，而真正要找的
// 往往是最近几条。搜 + 分批显示，两个毛病一起解决。
const convQuery = ref('')
// 折叠阈值：超过就只显示前 N 条，其余由「展开 / 收起」控制。
//
// 取「一屏放得下」的量级——侧栏是导航不是列表页，几十条任务全铺开会把当前任务挤出
// 可视区。原来是「显示更多」只增不减，展开一次就收不回去了，条目一多照样难用。
const FOLD_TASKS = 10
const FOLD_SPACES = 8
const FOLD_SPACE_TASKS = 8

// 整组是否展开（「任务 (n)」「空间 (n)」标题可点）。组里的东西一多，
// 先收起一整组往往比在里面翻找更快。
const tasksOpen = ref(true)
const spacesOpen = ref(true)
// 组内是否越过阈值全展开
const tasksExpanded = ref(false)
const spacesExpanded = ref(false)
// 空间内任务全展开的空间 id：与「组是否展开」分开记——一个空间也可能挂几十条任务，
// 展开空间不等于要把它下面全部任务都铺出来。
const expandedSpaceTasks = ref<string[]>([])

// 搜索同时覆盖任务与空间：空间是任务的容器，只搜任务会让「我记得放在某个空间里了」
// 这种最常见的查找方式失效。搜到空间时把它的任务一并算作命中。
function matchConv(c: AIConversation, q: string): boolean {
  return (c.title || '').toLowerCase().includes(q)
}

// 任务组：只列 不属于任何空间 的任务。空间下的任务归在空间那一组里，
// 否则同一个任务在侧栏出现两次，用户分不清点哪个才是同一个。
const taskConversations = computed(() => {
  const q = convQuery.value.trim().toLowerCase()
  return conversations.value.filter((c) => !(c.space_id || '').trim() && (!q || matchConv(c, q)))
})
const shownTaskConversations = computed(() =>
  tasksExpanded.value ? taskConversations.value : taskConversations.value.slice(0, FOLD_TASKS))

// 空间组：命中的空间（自身名字匹配，或它下面有任务匹配）+ 每个空间下的任务。
//
// 空间自己不匹配但下属任务匹配时也要显示这个空间：只把任务挑出来平铺，
// 用户就看不到「这条任务是哪个项目的」——而那正是空间要回答的问题。
const shownSpaces = computed(() => {
  const q = convQuery.value.trim().toLowerCase()
  const out: { space: AISpace; tasks: AIConversation[] }[] = []
  for (const s of spaces.value) {
    const tasks = conversations.value.filter((c) => (c.space_id || '') === s.id)
    const selfHit = !q || (s.name || '').toLowerCase().includes(q)
    const hits = q ? tasks.filter((c) => matchConv(c, q)) : tasks
    if (!q) {
      out.push({ space: s, tasks })
      continue
    }
    if (selfHit) out.push({ space: s, tasks })
    else if (hits.length) out.push({ space: s, tasks: hits })
  }
  return out
})

// 实际渲染的空间：在搜索命中的全集之上再叠一层折叠（命中本身也可能很多）
const visibleSpaces = computed(() =>
  spacesExpanded.value ? shownSpaces.value : shownSpaces.value.slice(0, FOLD_SPACES))

// 空间内的任务同样按阈值折叠
function spaceTasksShown(g: { space: AISpace; tasks: AIConversation[] }): AIConversation[] {
  return expandedSpaceTasks.value.includes(g.space.id) ? g.tasks : g.tasks.slice(0, FOLD_SPACE_TASKS)
}

function toggleSpaceTasks(id: string) {
  expandedSpaceTasks.value = expandedSpaceTasks.value.includes(id)
    ? expandedSpaceTasks.value.filter((x) => x !== id)
    : [...expandedSpaceTasks.value, id]
}

// 总数给「任务 (n) / 空间 (n)」用：搜索时显示命中数而不是总数，
// 否则「搜到 2 条」的标题上却写着「任务 (57)」。
const totalMatched = computed(() => taskConversations.value.length + shownSpaces.value.reduce((n, s) => n + s.tasks.length, 0))

// 换搜索词回到折叠态：搜索结果通常比全量少，沿用上一次的展开状态会显得莫名其妙。
watch(convQuery, () => {
  tasksExpanded.value = false
  spacesExpanded.value = false
})

// ---- 正文搜索 ----
// 标题匹配是内存里的一次 includes（会话列表本来就在手），正文匹配必须查库：
// 几十万条消息全读进前端不可行，所以这一段走 bound 方法。
const msgHits = ref<AIConvHit[]>([])
const msgHitsOpen = ref(true)
const msgHitsLoading = ref(false)
let msgSearchTimer: ReturnType<typeof setTimeout> | undefined
// 定时任务在后端无头跑完一轮后广播；用 On 返回的 off 单独注销。
// 不能用 Events.Off('schedule:run-updated')：它按事件名整体移除，会顺手
// 把定时任务页与运行历史弹窗的监听一起清掉。
let offScheduleRunUpdated: (() => void) | null = null
// 执行期步骤事件（见 services/schedule_ai.go 的 ScheduleRunProgressEvent）。
// 与上面那条分开注销，原因同上：Off 按名字整体移除会互删。
let offScheduleRunProgress: (() => void) | null = null
// 记忆整理的用量事件（见 services/ai/ai_memory_auto.go 的 recordMemoryUsage）。
// 它比回答晚到（回答结束后后台才跑），所以不能只靠「消息里已经带着」——
// 不把这条增量加进消息行，输入框下方的 token 胶囊就要等下次打开会话才更新。
let offMemoryUsage: (() => void) | null = null
// 后发的请求可能先回（库在忙时尤其明显），用代数把过期结果丢掉——
// 否则列表会停在上一两个关键词的命中上，看起来像「搜错了」。
let msgSearchGen = 0

async function runMsgSearch(kw: string) {
  const gen = ++msgSearchGen
  msgHitsLoading.value = true
  try {
    const list = unwrap<AIConvHit[]>(await AISearchMessages(kw, 20)) ?? []
    if (gen === msgSearchGen) msgHits.value = list
  } catch (e) {
    if (gen === msgSearchGen) {
      msgHits.value = []
      pageError.value = getErrorMessage(e)
      pageErrorRetry.value = () => { void runMsgSearch(kw) }
    }
  } finally {
    if (gen === msgSearchGen) msgHitsLoading.value = false
  }
}

// 300ms 去抖：逐字符发请求会在长会话库上把读锁打满，而打一个词的间隔通常就在这个量级。
watch(convQuery, (v) => {
  const kw = v.trim()
  if (msgSearchTimer) clearTimeout(msgSearchTimer)
  msgHitsOpen.value = true
  // 一个字不查库（后端同样判），但必须清掉上一轮的命中：
  // 删到只剩一个字时，列表还挂着上一个关键词的结果会被当成「它在搜这个字」。
  if (kw.length < 2) {
    msgSearchGen++
    msgHits.value = []
    msgHitsLoading.value = false
    return
  }
  msgSearchTimer = setTimeout(() => { void runMsgSearch(kw) }, 300)
})

async function loadSpaces() {
  try {
    spaces.value = (unwrap<AISpace[]>(await AIListSpaces()) ?? []) as AISpace[]
    spacesFailed.value = false
  } catch (e) {
    // 拉失败不等于「没有空间」：保留已有的列表，给出就地重试入口。
    // 以前静默清空会让人以为空间全没了，还可能误删/误建。
    spacesFailed.value = true
    reportError(e, 'AIPage.loadSpaces')
  }
}

/** 空间横条的重试：重新拉一次，成功时上面的 loadSpaces 会自己收起横条。 */
function retrySpaces() {
  void loadSpaces()
}

async function loadConversations() {
  try {
    // 分页版只取第一页；侧栏「加载更多」走 loadMoreConversations 往后翻。
    // 长会话库上全量 ListAIConversations 要扫整张表，这正是分页要消掉的开销。
    const list = unwrap<AIConversation[]>(await AIListConversationsPage(CONV_PAGE_SIZE, 0)) ?? []
    convOffset.value = list.length
    hasMoreConv.value = list.length === CONV_PAGE_SIZE
    conversations.value = list
    // 列表里带回来的清单一次性补进内存：刷新后停在某条会话、或点了「新建任务」
    // 再切回来时，清单不必等一次点击才出现。
    for (const c of conversations.value) hydratePlanOf(c)
  } catch (e) {
    pageError.value = getErrorMessage(e)
    pageErrorRetry.value = () => { void loadConversations() }
  }
}

// 侧栏「加载更多」：往后翻一页并 append，按 id 去重（后端翻页期间可能有新会话插入，
// offset 会漂移，去重能避免同一条在列表里出现两次）。
async function loadMoreConversations() {
  if (loadingMoreConv.value || !hasMoreConv.value) return
  loadingMoreConv.value = true
  try {
    const next = unwrap<AIConversation[]>(await AIListConversationsPage(CONV_PAGE_SIZE, convOffset.value)) ?? []
    const seen = new Set(conversations.value.map((c) => c.id))
    for (const c of next) {
      if (seen.has(c.id)) continue
      seen.add(c.id)
      conversations.value.push(c)
      hydratePlanOf(c)
    }
    convOffset.value += next.length
    // 取满一页才可能有下一页；不足即已到末尾，把「加载更多」收掉。
    hasMoreConv.value = next.length === CONV_PAGE_SIZE
  } catch (e) {
    reportError(e, 'AIPage.loadMoreConversations')
  } finally {
    loadingMoreConv.value = false
  }
}

let messagesGen = 0
async function loadMessages(convID: string, targetMsgId = '') {
  const gen = ++messagesGen
  // 每次进入会话都从首屏重新开始，游标也归零（旧会话的游标不能带过来）。
  // 搜索命中跳转传 targetMsgId：按目标 rowid 取前后各半页，不再全量拉整段。
  olderCursor.value = 0
  hasMoreEarlier.value = false
  try {
    const msgs = targetMsgId
      ? unwrap<AIMessage[]>(await AIGetMessagesAround(convID, targetMsgId, MSG_PAGE_SIZE))
      : unwrap<AIMessage[]>(await AIGetMessagesPage(convID, MSG_PAGE_SIZE, 0))
    if (gen !== messagesGen) return // 已有更新的会话选择，丢弃过期响应
    const list = msgs ?? []
    // 游标 = 当前最旧一条的 row_id（后端按 rowid 正序返回，首条最旧）。
    // 取满一页才认为「还有更早的」；取不满说明窗口已覆盖到会话开头。
    olderCursor.value = list.length ? Number(list[0].row_id || 0) : 0
    // 首屏取满一页才认为「还有更早的」；搜索命中跳转是居中窗口，两侧都可能没取满，
    // 只要还有更旧的游标就先亮着入口（点一次若为空会自动收起）。
    hasMoreEarlier.value = olderCursor.value > 0 && (targetMsgId ? list.length > 0 : list.length >= MSG_PAGE_SIZE)
    // 先把引用结构挂好，再清掉上一会话的缩略图与排队任务；读盘由消息进入视口后触发
    // （AiMessageList 的 need-images → loadVisibleImages）。
    resolveMessageImages(list)
    resetImagesFor(list)
    // 清单跟着「生成它的回复」走：后端把清单 JSON 落在每条回复上（ai_messages.plan），
    // 这里逐条解析成卡片对象；老会话没有消息级清单时才回落到旧口径——
    // 把会话级 plan 挂到最后一条 assistant 消息上（它分不清创建者是谁）。
    let sawMsgPlan = false
    for (const m of list) {
      if (m.role !== 'assistant') continue
      const raw = (m as unknown as { plan?: unknown }).plan
      if (typeof raw !== 'string' || !raw) continue
      const card = parsePlanCard(raw)
      ;(m as unknown as { plan_raw?: string }).plan_raw = raw
      m.plan = card ?? undefined
      if (card) sawMsgPlan = true
    }
    const convForPlan = conversations.value.find((c) => c.id === convID)
    const restored = parsePlanCard(convForPlan?.plan)
    if (restored && !sawMsgPlan) {
      for (let i = list.length - 1; i >= 0; i--) {
        const m = list[i]
        if (m.role === 'assistant') {
          if (!m.plan) m.plan = restored
          break
        }
      }
    }
    messages.value = list
  } catch (e) {
    if (gen !== messagesGen) return
    // 失败时必须清空：侧栏/标题/模型已经切到新会话了，留着上一条的消息
    // 会让人以为看的就是这条会话的历史，还可能在上面做引用与回滚。
    messages.value = []
    checkpoints.value = []
    pageError.value = getErrorMessage(e)
    pageErrorRetry.value = () => { void loadMessages(convID, targetMsgId) }
    reportError(e, 'AIPage.loadMessages')
    return
  }
  // 只保留当前会话的消息缓存：按 id 记忆化没有容量上限，
  // 若不清理，反复切换长会话会让缓存无限增长（这是内存问题，不是性能问题）。
  pruneMessageBlocks(messages.value)
  pruneStatMap(messages.value)
  // 切换会话后强制贴底（用户主动切会话，期望看最新一条）
  scrollToBottom()
  // 历史消息里可能有 ```mermaid（图不是同步渲染的，得在 DOM 挂上后补扫一遍）
  scheduleMermaidScan()
}

// 「加载更早」：按游标（当前最旧一条的 row_id）精确向前翻一页。
// 后端 ListAIMessagesPage 走 `rowid < beforeRow ORDER BY rowid DESC LIMIT n`，
// 每次只传回新的一页；不再像旧实现那样 50→100→150 重取越来越长的前缀。
async function loadEarlierMessages() {
  const convID = activeId.value
  if (!convID || loadingEarlier.value || !hasMoreEarlier.value || olderCursor.value <= 0) return
  loadingEarlier.value = true
  const gen = messagesGen
  try {
    const page = unwrap<AIMessage[]>(await AIGetMessagesPage(convID, MSG_PAGE_SIZE, olderCursor.value)) ?? []
    if (gen !== messagesGen || activeId.value !== convID) return // 期间切了会话，丢弃
    // 只取「还没在列表里」的更旧消息：page 是正序（旧→新），新出现的必在头部。
    // 用 existing id 去重而不是整段替换，是为了保住窗口外由流式刚 append 的消息。
    const existing = new Set(messages.value.map((m) => m.id))
    const older = page.filter((m) => !existing.has(m.id))
    if (older.length) {
      resolveMessageImages(older)
      messages.value = [...older, ...messages.value]
      // 游标前移到这一页最旧的一条；没拿到 row_id 就停掉入口（避免点了没反应）。
      olderCursor.value = Number(older[0].row_id || 0)
    }
    // 取满一页才可能还有更早；不足即到头。新一页为空同样视为到头。
    hasMoreEarlier.value = page.length >= MSG_PAGE_SIZE && olderCursor.value > 0
  } catch (e) {
    reportError(e, 'AIPage.loadEarlierMessages')
  } finally {
    loadingEarlier.value = false
  }
}

async function selectConv(id: string, msgId?: string) {
  // 不再打断正在生成的回答：切换的是「我在看哪条」，不是「停掉哪条」。
  // 停有显式的停止按钮，不拿「切换」当停止的替代品——用户只是想去翻一眼别的
  // 任务，回来时半截回答没了，那是最难受的一种丢内容。
  // 换会话先淡出消息区；真正的数据加载与几百条 markdown 渲染都在不可见期完成，
  // 末尾数据就绪后再淡入。只在同一会话被重复点开（id 未变）时跳过，避免无谓闪烁。
  const switchGen = ++convSwitchGen
  // 切走之前先把当前输入按「原来那条会话」存起来，后面才知道该还原谁的草稿。
  const fromConvId = activeId.value
  if (activeId.value !== id) {
    // 几何已由 ResizeObserver 提前量好，这里只读缓存、不碰 DOM 布局。
    msgSwitching.value = true
  }
  activeId.value = id
  try {
    // 看过就消：绿点的含义是「有结果你没看」，人已经在里面了就不该再挂着。
    // 但正在跑的那条不能删——删了之后再切走，就再也看不出它还在生成了。
    if (runOf(id)) convRunState.value[id] = 'running'
    else delete convRunState.value[id]
    const conv = conversations.value.find((c) => c.id === id)
    // 切进来先把清单补上：它可能是在别的设备/上次进程里规划好的（WP17）。
    hydratePlanOf(conv)
    // 轨迹入口也要补：刷新页面后手上没有 done 事件，只能从库里取最近一次 run。
    // 不 await——它只影响那个小圆点，不该让切会话等一次往返。
    // 定时任务在后台跑完的会话带未读点：人已经切进来了就消。
    // 先改本地数组再发请求，避免后端往返期间点还在闪；写失败只留日志，
    // 不弹 toast——未读只是提示，不该打断一次正常的切会话。
    if (conv?.unread) {
      conv.unread = false
      void AIMarkConversationRead(id).catch((e) => logErr('ai:markRead', e))
    }
    // 工作目录跟着任务走：两条对话可以绑不同项目，切回来时要还原成它自己的那个。
    convCwd.value = (conv?.cwd || '').trim()
    // 模式是这个任务创建时选定的属性，切回来要还原——否则「这条是用来翻译的」
    // 在切走再回来之后就丢了。
    mode.value = (conv?.mode || 'chat').trim() || 'chat'
    // 权限跟着任务走：这条对话开过完全访问、或设成只读，切回来要还原成它自己的档位。
    permLevel.value = restorePermLevel(conv)
    // 模型也是任务属性，不是全局开关：A 任务用 flash、B 任务用 reasoning，
    // 两边切来切去不该互相串。老会话没存过，或存的档案已被删掉，就回落到
    // 全局「最后选择」——否则 <select> 的 value 匹配不到任何 option，会显示空白。
    const ownProfile = (conv?.profile_id || '').trim()
    aiActive.value = ownProfile && aiProfiles.value.some((p) => p.id === ownProfile)
      ? ownProfile
      : lastActiveProfile
    // 档案内选中的模型同样按会话还原：同一条档案下 A 任务可能用快模型、
    // B 任务用推理模型，切回来必须显示各自的，不能跟着上一页走。
    convModel.value = restoreConvModel(conv, aiActive.value)
    // 工作区同样跟着任务走：已开的不再显示开关，只显示「基于哪条分支 + 移除」；
    // 没开的把草稿状态清干净，免得上一条任务的勾选黏到这一条上。
    worktreeBranchOpen.value = false
    if ((conv?.worktree_path || '').trim()) {
      worktreeEnabled.value = true
      worktreeBranch.value = (conv?.worktree_branch || '').trim()
    } else {
      worktreeEnabled.value = false
      worktreeBranch.value = ''
    }
    // 已有会话的归属以库里的为准，新建待定值在这里作废。
    pendingSpaceId.value = ''
    // 流式缓冲不用清：每条流各存一份（见 AIRun），切过来看到的就是这条会话
    // 自己的半截回答，别的 run 一个字节都不会漏到这一页。
    // 待发送草稿跟着会话走：先把 A 的正文/附件存到 A 名下，再取 B 自己的那份。
    // 不这么做的话，A 里没发出去的半句话会原样留在 B 的输入框里，回车就发错会话。
    // 同一个会话被重复点开（fromConvId === id）时不能动输入框，只清 @ 引用。
    if (fromConvId !== id) {
      stashComposerDraft(fromConvId)
      restoreComposerDraft(id)
    } else {
      mentions.value = []
      mentionItems.value = []
    }
    pageError.value = ''
    // 从搜索命中点进来时按目标 rowid 取前后各半页（不再整段全量拉取）。
    await loadMessages(id, msgId || '')
    // 切回一条「还在跑」的会话时补一次流式渲染。
    //
    // 后台那条 run 的 flush 刻意不画（见 flushStream：只画用户正看着的那条），
    // 所以它的 blocks 停在切走那一刻。不补的话，模型正在跑工具（可能几十秒
    // 没有新 token）时切回来，看到的是缺了后半截的回答，甚至整个气泡空白。
    const back = runOf(id)
    if (back) {
      // 定时 flush 可能还没到点，先把缓冲并进正文再重画。
      if (back.buf) { back.text += back.buf; back.buf = '' }
      if (back.reasonBuf) { back.reasoning += back.reasonBuf; back.reasonBuf = '' }
      renderLiveBlocks(back.text, back.blocks)
      scheduleMermaidScan()
      followBottom()
    }
    // 回滚点跟着会话走：切回来要能看到这条对话改过哪些文件。
    // 与消息分开拉而不是塞进消息接口：回滚点是「另一张表的东西」，
    // 混进消息响里会让那个接口为一张很少用到的表付出每次查询的代价。
    void loadCheckpoints(id)

    // 从搜索命中点进来的：落到那句话上，而不是落在底部让用户自己翻。
    // 命中可能早于「默认只挂最近 200 条」的窗口，交给 ensureRendered 先补渲染。
    if (msgId) {
      await nextTick()
      // 上面那条「还在跑就补渲染 + followBottom」会把视口拉到底，跳转必须排在它之后。
      const ok = await msgListRef.value?.ensureRendered(msgId)
      if (!ok) {
        // 找不到（消息在这期间被删了 / 换了会话）就停在原处，不提示——
        // 用户看到的是这条对话本身，位置只差一次滚动。
        followBottom()
      }
    }
  } finally {
    // 中途任何一步抛错也必须摘掉遮罩，否则消息区停在 opacity:0 +
    // pointer-events:none，界面看起来就是「切过去一片空白、点什么都没反应」。
    // nextTick 等新 DOM 挂上；只有最后一次切换有权复位，迟到的旧回调不许抢。
    if (switchGen === convSwitchGen) {
      await nextTick()
      if (switchGen === convSwitchGen) msgSwitching.value = false
    }
  }
}

// 打开当前任务的工作目录：AI 生成的文件都在里面。
// 只开不换——换目录的入口在新建任务时选空间。
async function openCwd() {
  if (!convCwd.value) return
  try {
    unwrap(await RevealInExplorer(convCwd.value))
  } catch (e) {
    reportError(e, 'AIPage.openCwd')
  }
}

// 侧栏右键菜单要的目录：会话 cwd 优先，空则回退所属空间目录。
// 规则本身放在 utils/aiConvDir.ts（纯函数、有测试）——它必须与后端
// 「cwd 恒等于此刻真正在干活的目录（含隔离工作区）」这一口径保持一致。
function convDir(c: AIConversation): string {
  return resolveConvDir(c, spaces.value)
}

// 侧栏右键：在资源管理器打开某个目录。
// 与顶栏 openCwd 的区别只在于「作用于哪一个」——那个按钮只认当前会话，
// 想看另一条任务（或某个空间）的文件得先切过去，而这个右键菜单不用。
async function openDir(dir: string) {
  if (!dir) {
    toast.error(t('aiConvNoDir'))
    return
  }
  try {
    unwrap(await RevealInExplorer(dir))
  } catch (e) {
    reportError(e, 'AIPage.openDir')
  }
}

// 复制路径而不是复制标题：打开资源管理器之后常要 cd 过去，
// 路径能直接粘进终端；标题粘出去没有用处。
async function copyPath(dir: string) {
  if (!dir) {
    toast.error(t('aiConvNoDir'))
    return
  }
  // 与同页 copy() 共用一个入口：navigator.clipboard 在 WebView2 里权限受限，
  // 直接 writeText 会静默失败；copyToClipboard 走 Go 桥写剪贴板，并以 navigator 兜底。
  const ok = await copyToClipboard(dir)
  if (ok) toast.success(t('copied'))
  else toast.error(t('copyFailed'))
}

// ---- 新建任务（落地页，不是弹窗）----
//
// 原来点「新建任务」弹一个框让你先定类型再定目录，定完才出现输入框，等于把
// 「提一个问题」拆成三步。现在改成主区直接变成落地页：输入框、下面一行选归属
// 空间/模型——边选边打字，回车就走。
//
// 提示词（解释/翻译/总结/审阅那一批）不在落地页单独摆了：它们是提示词库里的
// 内置条目，统一从输入框左侧的 + 面板取；所有任务一律按普通对话发出。
// 空间仍随首条请求带过去落库；不改就是默认（普通任务）。
// 归属空间：'' = 普通任务；已有空间的 id = 直接用它；NEW_SPACE = 新建（这时才要选目录）。
//
// 下拉优先而不是「一律选目录」：空间按目录唯一，重复选同一个目录后端也只是返回
// 同一个空间，让用户每次都开一次文件对话框去撞这个幂等，等于白跑一趟。
const NEW_SPACE = '__new__'
const newTaskSpace = ref('')
const newTaskDir = ref('')

// —— 当前目录的 git 分支（输入框下方实时显示）——
// 与钩子同理：cwd 变了就要重读。非仓库 / 没装 git 一律 repo=false（后端不报错，
// 前端也就不弹错），只是那一行分支提示不显示而已。
// 整块特意放在 newTaskSpace / newTaskDir / NEW_SPACE 声明之后：effectiveDir 计算属性
// 引用了它们，而 Vue 的 watch 在 setup 阶段会先跑一次 getter 取旧值来建依赖，若放在
// 它们声明之前就会命中 TDZ（Cannot access 'newTaskSpace' before initialization），
// 整页 setup 崩溃。放在这里求值即安全。
const gitRepo = ref(false)
const gitBranch = ref('')
let gitSeq = 0
// 探测 git 分支用的「有效目录」：进了会话就用会话工作目录；还在落地页（没进会话）
// 就看当前选中的空间目录（或新建空间时挑的目录）——这样落地页那个输入框也能显示分支。
async function loadGitBranch() {
  const dir = effectiveDir.value.trim()
  if (!dir) { gitRepo.value = false; gitBranch.value = ''; return }
  const seq = ++gitSeq
  try {
    const data = unwrap(await AIGetGitBranch(dir)) as { repo?: boolean; branch?: string } | null
    if (seq !== gitSeq) return
    gitRepo.value = !!data?.repo
    gitBranch.value = data?.branch || ''
  } catch {
    if (seq === gitSeq) { gitRepo.value = false; gitBranch.value = '' }
  }
}
const effectiveDir = computed(() => {
  const c = convCwd.value.trim()
  if (c) return c
  if (newTaskSpace.value === NEW_SPACE) return newTaskDir.value.trim()
  if (newTaskSpace.value) {
    const sp = spaces.value.find((s) => s.id === newTaskSpace.value)
    return (sp?.cwd || '').trim()
  }
  // 普通任务也能指定目录（见 resolveNewTaskTarget）；没选就是空 = 后端自动分配。
  return newTaskDir.value.trim()
})
// 这条 watch 必须在 newTaskSpace 等声明之后建立（本块位置即保证）；首次探测由
// onMounted 里的 loadGitBranch() 负责，这里只响应后续 cwd / 空间变化。
watch(effectiveDir, loadGitBranch)

// 离开「选目录新建空间」就清掉暂存的目录：选完目录又改选「普通任务」时，
// 留着它会让任务悄悄带上一个目录、却没建成空间——又回到「选了目录没成空间任务」。
watch(newTaskSpace, (v) => {
  if (v !== NEW_SPACE) newTaskDir.value = ''
})

// ---- 「+ 技能和连接器」----
//
// 两组作用域不同：
//   - 技能是**这一条消息的指令**：选中即在输入框上方挂一枚胶囊（见 useAiSlashSkill），
//     发送时把名字数组带给后端。没有第二套「勾选状态」——胶囊本身就是唯一的选择记录。
//   - 连接器是**全局开关**（装着进程、占着工具名额），点一下即写 mcp.json。
const plusOpen = ref(false)
const skills = ref<AISkill[]>([])
const skillsDir = ref('')
const connectors = ref<AIConnector[]>([])

// ---- 执行权限（输入框右下角）----
//
// 三档，一条从紧到松的轴：readonly（只读，写类工具不挂）/ ''（默认，敏感操作
// 逐个确认）/ 'full'（完全访问，不再问）。
//
// 合并前这里是两个开关：权限（问不问）+ 能力档（有没有这只手）。它们都在回答
// 「AI 这次能动多少」，却要用户自己组合，实际结果是没人切只读、想「别动手」只能关工具。
//
// 不同「只对这条消息生效」的临时开关混着用：权限一旦临时化，用户就无法回答
// 「刚那条 rm 到底批准过没有」。它跟着会话走（ai_conversations.permission），
// 切换即落库，切回来看到的就是上次真正生效的那个。
const permLevel = ref('')

/**
 * restorePermLevel 从库里存的值推出这条会话的权限档。
 *
 * 老会话只有 scene 列（合并前的能力档）：里面的 readonly 要平移成新的只读档，
 * 否则升级后那些任务会突然长出写操作的手。推断只在权限为空时发生，
 * 用户切过一次之后就以库为准。
 */
function restorePermLevel(conv?: { permission?: string; scene?: string; mode?: string }): string {
  const p = (conv?.permission || '').trim().toLowerCase()
  if (p === 'full' || p === 'readonly') return p
  const legacy = (conv?.scene || '').trim().toLowerCase()
  if (legacy === 'readonly') return 'readonly'
  // 遗留的计划模式当年是隐式只读。
  if ((conv?.mode || '').trim() === 'plan') return 'readonly'
  return ''
}

// 每次切换递增。回滚只认最新一次的结果——连点两次（默认→完全→默认）时，
// 先发的请求失败后按旧值回滚，会把界面写成与用户最新意图相反的值。
// 这是安全开关：界面写着「完全访问」而库里是默认档（或反之）比切不动更危险。
let permissionSeq = 0

/** 切换权限：有会话就立刻落库（界面标记必须和库一致），落地页则等第一句随请求带上。 */
async function onChangePermission(level: string) {
  const next = level === 'full' ? 'full' : level === 'readonly' ? 'readonly' : ''
  const prev = permLevel.value
  permLevel.value = next
  const id = activeId.value
  if (!id) return
  const seq = ++permissionSeq
  try {
    // 默认档送 'default' 这个显式值（后端归一成空串）：送空串等于「没表态」，
    // 后端会回落到会话上存的档位，从完全访问切回默认就切不动了。
    unwrap(await AISetConversationPermission(id, next === '' ? 'default' : next))
  } catch (e) {
    // 已经有更新的一次切换在飞：它的结果才代表用户最后的意图，这次失败不要插手。
    if (seq !== permissionSeq) return
    // 落库失败就退回原状：留在「界面写着完全访问、实际每条都在问」的状态里，
    // 比切不成功更让人困惑。
    permLevel.value = prev
    reportError(e, 'AIPage.onChangePermission')
  }
}

// ---- 隔离工作区（git worktree，见 AiWorktreeToggle 与后端 ai_worktree.go）----
//
// 状态分两层，别合并：
//   · worktreeEnabled / worktreeBranch —— 「这条消息要不要开、基于哪条分支」，
//     只在**还没开**时有意义，随发送带给后端。
//   · 会话上的 worktree_path —— 「这条任务已经在工作区里跑了」，由后端落库。
// 一旦第二条成立，后端后续每个轮次都复用同一个工作区，与开关无关
// （关开关不等于拆工作区，拆要走显式移除）。
const worktreeEnabled = ref(false)
const worktreeBranch = ref('')
const worktreeBranches = ref<string[]>([])
const worktreeBranchOpen = ref(false)

// activeConv 在下方（摘要区附近）已有一份定义，这里直接复用，别重复声明。
const worktreeActive = computed(() => !!(activeConv.value?.worktree_path || '').trim())
const worktreePath = computed(() => (activeConv.value?.worktree_path || '').trim())

async function loadWorktreeBranches() {
  const dir = effectiveDir.value.trim()
  if (!dir) { worktreeBranches.value = []; return }
  try {
    const data = unwrap(await AIGitBranches(dir)) as { branches?: string[] } | null
    worktreeBranches.value = data?.branches || []
  } catch (e) {
    // 拉不到分支只是下拉空着，不该打断输入
    logErr('AIPage:loadWorktreeBranches', e)
    worktreeBranches.value = []
  }
}

/** 勾选/取消 Worktree：勾上时顺手把分支预置成当前分支并拉一次列表。 */
function onWorktreeToggle(on: boolean) {
  worktreeEnabled.value = on
  worktreeBranchOpen.value = false
  if (on) {
    if (!worktreeBranch.value) worktreeBranch.value = gitBranch.value
    void loadWorktreeBranches()
  }
}

function toggleWorktreeBranch() {
  worktreeBranchOpen.value = !worktreeBranchOpen.value
  if (worktreeBranchOpen.value) void loadWorktreeBranches()
}

function pickWorktreeBranch(name: string) {
  worktreeBranch.value = name
  worktreeBranchOpen.value = false
}

/**
 * 移除这条任务的工作区。
 *
 * 后端在「有未提交改动」时默认拒绝，前端拿到拒绝后必须再问一次——工作区里可能
 * 是模型刚写了一半的代码，静默 force 删掉等于替用户做了「这些改动不要了」的决定。
 */
async function removeWorktree() {
  const id = activeId.value
  if (!id) return
  try {
    unwrap(await AIWorktreeRemove(id, false))
    toast.success(t('aiWorktreeRemoved'))
  } catch (e) {
    const msg = getErrorMessage(e)
    if (!(await toast.confirm(msg + '\n\n' + t('aiWorktreeForceConfirm')))) return
    try {
      const data = unwrap(await AIWorktreeRemove(id, true)) as { cwd?: string } | null
      if (data?.cwd) convCwd.value = data.cwd
      toast.success(t('aiWorktreeRemoved'))
    } catch (e2) {
      reportError(e2, 'AIPage:removeWorktree')
      return
    }
  }
  // 工作区没了，会话上的 cwd 与记录都变了：重拉列表让 chips 立刻回到「可再开」状态
  void loadConversations()
  worktreeEnabled.value = false
  worktreeBranch.value = ''
}

// 「/ 选技能」补全：斜杠只是输入方式，选中后变成输入框里的一枚行内胶囊。
const pickedSkills = ref<string[]>([])
const {
  slashItems, slashIdx, slashOpen, slashQuery, onSlashKey, stripSkillTokens,
} = useAiSlashSkill({
  // 同上：按「这一页在不在生成」判断，后台跑别的会话不该锁住这里的补全
  input, streaming: streamingHere, hasKey, skills,
  picked: pickedSkills,
  onPick: (sk) => onPickSkill(sk),
})

// 上一次真正发出去的技能名：失败重试时输入框与胶囊都已经清空，
// 靠它沿用上一次的选择（与 @ 引用同一口径，见 send()）。
const lastSkills = ref<string[]>([])

function applySkills(data: { dir?: string; skills?: AISkill[] } | null) {
  if (!data) return
  skillsDir.value = data.dir || skillsDir.value
  skills.value = data.skills || []
}

async function loadSkills() {
  try {
    applySkills(unwrap(await AIGetSkills()) as { dir?: string; skills?: AISkill[] } | null)
  } catch (e) {
    reportError(e, 'AIPage.loadSkills')
  }
}

// ---- + 面板「引用」：和手打 @ 走同一条链路 ----
//
// 这里只负责把「本对话里出现过的文件」找出来；选中后一律落到 mentions（chip），
// 发送时由后端按 path 读内容展开。前端绝不读文件、也绝不把文件名写进正文——
// 那样会绕过 fsguard 与行数预算，用户还看不出自己引用了什么。
const cwdMentionFiles = ref<AIMentionItem[]>([])

const convFiles = computed<AIMentionItem[]>(() => {
  const map = new Map<string, AIMentionItem>()
  const add = (kind: string, name: string, path: string) => {
    if (!path) return
    const key = kind + '|' + path.replace(/\\/g, '/')
    if (!map.has(key)) map.set(key, { kind: kind as AIMentionItem['kind'], name, path })
  }
  // AI 写过 / 改过的文件（含流式期）：刚生成的那个通常就是下一句要接着问的。
  for (const a of convArtifacts.value) add('file', a.name, a.path)
  // 之前 @ 引用过的：发出去后 chip 已清空，靠 lastMentions 把「老材料」留在手边。
  for (const m of lastMentions.value) if (m.kind !== 'conv') add(m.kind, m.name, m.path)
  // 当前已挂上的 chip：面板要能标「已引用」并支持再点一次摘掉。
  for (const m of mentions.value) if (m.kind !== 'conv' && m.path) add(m.kind, m.name, m.path)
  return [...map.values()]
})

const pickedFilePaths = computed(() =>
  mentions.value.filter((m) => m.kind !== 'conv' && m.path).map((m) => m.path!),
)

// 工作目录候选与 @ 补全同源（AISuggestMentions），只是把 prefix 留空一次取回，
// 交给面板本地过滤。不跟着搜索词反复发 RPC：列表在面板打开期间不会变，
// 真变了下次打开会重取。没有 cwd / 目录失效时静默降级，本对话那组照样能用。
async function loadMentionFiles() {
  cwdMentionFiles.value = []
  if (!convCwd.value) return
  try {
    cwdMentionFiles.value = unwrap<AIMentionItem[]>(await AISuggestMentions(convCwd.value, '')) || []
  } catch {
    // 与 useAiMention.loadMentionItems 同口径：这是状态不是错误，不弹提示。
  }
}

// 选中 = 挂一枚 chip；已挂上的再点一次摘掉（与技能胶囊同口径）。
// 用 addMention 而不是 pickMention：后者会删掉输入框末尾的 @token，
// 但从 + 面板点进来时用户压根没打 @，末尾可能是邮箱、路径等正文。
function onPickFile(it: AIMentionItem) {
  const i = mentions.value.findIndex(
    (m) => m.kind === it.kind && (m.path || '') === (it.path || ''),
  )
  if (i >= 0) removeMention(i)
  else addMention(it)
  plusOpen.value = false
  // 遮罩吃掉了这次点击的焦点，选完把光标还回输入框，接着就能打字。
  nextTick(() => (activeId.value ? composerRef.value : heroRef.value)?.focus())
}

// ---- 提示词库 ----
//
// 与技能是两套东西：技能插的是输入框里的胶囊（告诉模型「有这套路」），
// 提示词插的是一段可继续编辑的正文（用户自己的话术）。见 internal/db/prompt.go。
const prompts = ref<AIPrompt[]>([])

// 打开面板时才拉：用户刚在设置里加过一条，挂载时缓存一份就会显示不出来。
async function loadPrompts() {
  try {
    const data = unwrap(await AIGetPrompts()) as { prompts?: AIPrompt[] } | null
    prompts.value = data?.prompts || []
  } catch (e) {
    reportError(e, 'AIPage:loadPrompts')
  }
}

// 模板变量在插入那一刻展开：日期取今天、时间取此刻、选区取刚才选中的正文。
//
// 选区从富输入框取（takeSelectedText），不能直接读 window.getSelection()：
// 点 + 面板时焦点已经移到按钮上，浏览器把选区清空了，这里读到的永远是空串。
//
// 没有选区时保留 {{selection}} 字面量，而不是换成空串：静默变空等于模板少了一半，
// 用户会以为是提示词本身写漏了；留着占位符至少一眼看得见要补什么。
function expandPromptVars(content: string, selection: string): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  const date = `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
  const time = `${p(d.getHours())}:${p(d.getMinutes())}`
  const sel = selection.trim()
  let out = content.replace(/\{\{date\}\}/g, date).replace(/\{\{time\}\}/g, time)
  if (sel) out = out.replace(/\{\{selection\}\}/g, sel)
  return out
}

// 选提示词 = 把正文填进输入框（普通文本，不是胶囊），收起面板并把焦点交回输入框，
// 用户接着补上下文就能发。
function onPickPrompt(p: AIPrompt) {
  plusOpen.value = false
  const target = activeId.value ? composerRef.value : heroRef.value
  if (!target) return
  target.insertPromptText(expandPromptVars(p.content, target.takeSelectedText()))
}

function managePrompts() {
  plusOpen.value = false
  emit('open-settings', 'ai:prompts')
}

// 外部 MCP 服务器：+ 菜单只要「名字 / 状态 / 工具数」。command 与 env 属于设置页，
// 摆进对话里的菜单只会变成一屏看不懂的配置。
function mapConnectors(raw: unknown): AIConnector[] {
  const list = Array.isArray(raw) ? raw : []
  return list.map((s) => {
    const o = s as {
      name?: string; status?: string; toolCount?: number; error?: string
      config?: { disabled?: boolean }
    }
    return {
      name: o.name || '',
      status: o.status || '',
      toolCount: o.toolCount || 0,
      disabled: !!o.config?.disabled || o.status === 'disabled',
      error: o.error || '',
    }
  })
}

async function loadConnectors() {
  try {
    connectors.value = mapConnectors(unwrap(await AIGetExtServers()))
  } catch (e) {
    reportError(e, 'AIPage.loadConnectors')
  }
}

// 打开时才拉：技能目录与 mcp.json 都可能被用户在资源管理器里改过，
// 挂载时缓存一份，会在「刚拷进一个技能」时显示不出来。
async function togglePlus() {
  plusOpen.value = !plusOpen.value
  if (plusOpen.value) {
    // 两个弹层贴在同一个位置，重叠着谁也看不清：显示层用 `slashOpen && !plusOpen` 抑制，
    // 这里不用再动 slashItems（它已是只读 computed）。
    await Promise.all([loadSkills(), loadConnectors(), loadPrompts(), loadMentionFiles()])
    return
  }
  // 收起后把焦点还给输入框：面板外面罩着一层遮罩，用户点输入框那一下
  // 只会关掉面板、焦点落在 body 上，还得再点第二次才能真正打字。
  nextTick(() => (activeId.value ? composerRef.value : heroRef.value)?.focus())
}

// 第一次打 / 时技能清单可能还没加载过（用户没开过 + 面板）：补拉一次。
// 之后每次「弹层从关到开」也重拉：技能列表没有别的失效通知（设置页改的、
// 资源管理器里拷的都不经过本页），只用「列表为空」判断的话，改完技能回来
// 打 / 看到的还是上一次的旧清单——正是「选技能时不是最新的」的来源。
// query 从 null 变非 null 才触发：弹层开着继续打过滤词不会反复扫盘。
watch(slashQuery, (q, old) => {
  if (q !== null && (old === null || old === undefined || !skills.value.length)) void loadSkills()
})


async function toggleConnector(c: AIConnector) {
  try {
    connectors.value = mapConnectors(unwrap(await AISetExtServerEnabled(c.name, c.disabled)))
  } catch (e) {
    reportError(e, 'AIPage.toggleConnector')
  }
}

// 「安装技能」= 打开 skills 目录。安装方式就是「把一个技能目录拷进去」：
// 技能是纯文本说明，用户能先看清里面写了什么再决定装不装；
// 做成 zip 一键装反而让人不知道刚刚往系统里放了什么。
async function installSkill() {
  plusOpen.value = false
  try {
    if (!skillsDir.value) await loadSkills()
    if (!skillsDir.value) return
    unwrap(await RevealInExplorer(skillsDir.value))
    toast.success(t('aiInstallSkillHint'))
  } catch (e) {
    reportError(e, 'AIPage.installSkill')
  }
}

function manageConnectors() {
  plusOpen.value = false
  emit('open-settings', 'ai:mcp')
}

const heroRef = ref<InstanceType<typeof AiHero> | null>(null)
const composerRef = ref<InstanceType<typeof AiComposer> | null>(null)

// 选中技能 = 在输入框里插一枚行内胶囊（插在光标处）。光标由富输入框自己放回胶囊后面，
// 这里不再额外 focus()：那一下会把光标从胶囊后甩到末尾，正文长时看得见。
function onPickSkill(sk: AISkill) {
  const target = activeId.value ? composerRef.value : heroRef.value
  target?.insertSkill(sk.name)
}

// 输入框里的胶囊变了（插入 / 点 × / 退格整颗删 / 清空）：同步一份给面板标「已选」。
// 真源始终是 DOM 里的胶囊，这里只是投影，不要反过来去改它。
function onSkillsChange(names: string[]) {
  pickedSkills.value = names
}

// 落地页上的示例问题：点一下填进输入框，省得对着空白框想「能问什么」。
// 选项池比实际展示多（「多几个」），每次落地页出现都从池子里随机挑 4 个。
const HERO_TIP_POOL = [
  'aiHeroTip1', 'aiHeroTip2', 'aiHeroTip3', 'aiHeroTip4',
  'aiHeroTip5', 'aiHeroTip6', 'aiHeroTip7', 'aiHeroTip8',
  'aiHeroTip9', 'aiHeroTip10',
]
const HERO_TIPS_SHOWN = 4
const heroTips = ref<string[]>([])
function reshuffleHeroTips() {
  const pool = HERO_TIP_POOL
  const n = Math.min(HERO_TIPS_SHOWN, pool.length)
  const idxs = [...pool.keys()]
  for (let i = idxs.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1))
 ;[idxs[i], idxs[j]] = [idxs[j], idxs[i]]
  }
  heroTips.value = idxs.slice(0, n).map(i => pool[i])
}
// 首屏随机取一批；之后每次落地页重新出现（点「新建任务」回到空态）都再随机换一批。
reshuffleHeroTips()
// 「换一批」按钮：手动重新随机一批示例。
function shuffleHeroTips() { reshuffleHeroTips() }

// 空态 = 还没进入任何任务。此时主区渲染落地页而不是「空消息区 + 底部输入框」。
// 判的是 streamingHere（这一页在不在生成）而不是 streaming：后台还有一条会话在跑时，
// 用户点了「新建任务」就该看到落地页，而不是被那条会话的流式状态锁在消息区。
const isNewTask = computed(() =>
  !activeId.value && messages.value.length === 0 && !streamingHere.value)

// 落地页再次出现（点「新建任务」回到空态）时，open 模式再换一批示例。
watch(isNewTask, (v) => { if (v) reshuffleHeroTips() })

// —— 运行轨迹入口（WP1） ——
//
// runId 是「这一次执行」的标识：运行中从当前 run 的工具记录取，结束后回落到
// 最后一条带 run_id 的工具记录。全程不额外调后端——这两个字段前端本来就有。
const traceOpen = ref(false)
/** 同一抽屉的两个入口：轨迹（run + session）/ 子任务（整段会话的子 agent 汇总）。 */
const traceView = ref<'trace' | 'children'>('trace')
function openTrace(view: 'trace' | 'children' = 'trace') {
  traceView.value = view
  traceOpen.value = true
}
/** 上下文详情弹框（WP2）：从会话用量那行点开。 */
const ctxOpen = ref(false)

// —— 清理辅助文件（WP18）——
//
// 两次点击 = 一次确认：第一次上膛、3 秒后自动复位，第二次才真的删。
// 不用 window.confirm：它是浏览器级模态，在 WebView 里样式与整个应用不一致，
// 而且这个动作的破坏面很明确（只删 `<cwd>/quickdock/`），一个上膛态足够。
const scratchArmed = ref(false)
let scratchTimer: ReturnType<typeof setTimeout> | null = null

function disarmScratch() {
  scratchArmed.value = false
  if (scratchTimer) {
    clearTimeout(scratchTimer)
    scratchTimer = null
  }
}

const scratchBusy = ref(false)
async function cleanScratch() {
  // 请求期间禁止重入：连点四下（两次上膛）会并发发两个删除请求，
  // 第二个通常返回「目录不存在」，用户看到一次莫名其妙的失败 toast。
  if (scratchBusy.value) return
  if (!scratchArmed.value) {
    disarmScratch()
    scratchArmed.value = true
    scratchTimer = setTimeout(disarmScratch, 3000)
    return
  }
  disarmScratch()
  scratchBusy.value = true
  try {
    const msg = unwrap<string>(await AICleanScratch(convCwd.value))
    toast.success(msg || t('aiScratchCleanDone'))
  } catch (e) {
    reportError(e, 'ai:cleanScratch')
  } finally {
    scratchBusy.value = false
  }
}

/** 从工具调用 JSON 里取最后一个 run_id；坏数据一律当作没有。 */
function lastRunIdOf(raw: string | undefined): string {  if (!raw) return ''
  try {
    const list = JSON.parse(raw) as Array<{ run_id?: string }>
    if (!Array.isArray(list)) return ''
    for (let i = list.length - 1; i >= 0; i--) {
      const id = list[i]?.run_id
      if (typeof id === 'string' && id) return id
    }
  } catch {
    // 老消息 / 手改过的库都可能有非法 JSON。轨迹入口退化成「没有记录」，
    // 绝不能因为解析失败让整页炸掉。
  }
  return ''
}

// 轨迹 runId 的三个来源（WP1 修复）：
//   1. 工具结果里的 run_id —— 只有 spawn_agent 会写，普通对话永远没有；
//   2. runIds（composable 里的会话映射）：done 事件带回的 runId，最准；
//   3. lastRunId：从库里补的最近一次 run（刷新页面 / 切回会话时用）。
//
// 为什么用一张表而不是 watch run 对象：这一轮结束时 run 会被从 runs 里摘掉，
// 而 watch 是异步的——等它跑起来，runId 已经随着 run 一起没了。
const liveRunId = computed(() => (activeId.value ? runIds.value[activeId.value] ?? '' : ''))
const lastRunId = ref('')

// 代次守卫：快速切会话时后返回的旧请求不许覆盖新的结果。
// 与 loadMessages 的 messagesGen 同一个理由（见那里的注释）。
let latestRunGen = 0
async function loadLatestRunId(convId: string) {
  const gen = ++latestRunGen
  if (!convId) {
    lastRunId.value = ''
    return
  }
  // 不在 await 前清空：清空会让「本来有 run 的会话」在请求期间闪成空入口。
  try {
    const run = unwrap<{ id?: string } | null>(await AILatestRun(convId))
    if (gen !== latestRunGen) return
    lastRunId.value = run?.id ?? ''
  } catch (e) {
    if (gen === latestRunGen) lastRunId.value = ''
    logErr('ai:latestRun', e)
  }
}

// 上下文占用百分比：与弹框同一套口径（实测优先，分母用出站上限）。
//
// stored 是「最近一次算出来的值」：切会话时清空，跑完一轮后刷新。
// 用代次守卫防快速切会话时旧响应覆盖新会话的结果。
const ctxPercent = ref(0)
// 分项明细供输入区那个小 pill 悬停展示，口径与 AIContextStats 弹框完全一致。
const ctxDetail = ref<Record<string, number>>({})
let ctxGen = 0
async function refreshCtxPercent(convId: string) {
  const gen = ++ctxGen
  if (!convId) {
    ctxPercent.value = 0
    ctxDetail.value = {}
    return
  }
  try {
    const s = unwrap<Record<string, number> | null>(await AIContextStats(convId) as never)
    if (gen !== ctxGen) return
    const used = Number(s?.measured_tokens) > 0 ? Number(s?.measured_tokens) : Number(s?.estimated_tokens) || 0
    const total = Number(s?.ceiling) || Number(s?.window) || 0
    ctxPercent.value = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0
    ctxDetail.value = {
      system: Number(s?.system_tokens) || 0,
      tools: (Number(s?.builtin_tool_tokens) || 0) + (Number(s?.mcp_tool_tokens) || 0),
      message: Number(s?.message_tokens) || 0,
      skill: Number(s?.skill_tokens) || 0,
      measured: Number(s?.measured_tokens) || 0,
    }
  } catch (e) {
    if (gen === ctxGen) {
      ctxPercent.value = 0
      ctxDetail.value = {}
    }
    logErr('ai:ctxStatus', e)
  }
}
watch(activeId, (id) => { void refreshCtxPercent(id || '') }, { immediate: true })
// 一轮跑完（runs 数量变化）后重算：上下文是「这一轮结束时」的大小。
watch(() => runs.value.length, () => { if (activeId.value) void refreshCtxPercent(activeId.value) })
// 输入框下方的会话状态：轮 / 步 / token / 缓存命中。
//
// 数据全部来自已加载的消息，不额外请求；缺字段的旧消息按 0 算，
// 整条算不出来（新任务、空会话）就返回空串，界面上不留空行。
const convStatus = computed(() => {
  let rounds = 0
  let steps = 0
  let tokens = 0
  let promptTokens = 0
  let completionTokens = 0
  let cached = 0
  for (const m of messages.value) {
    rounds += Number((m as any).tool_rounds) || 0
    const raw = (m as any).tool_calls
    if (typeof raw === 'string' && raw) {
      try {
        const list = JSON.parse(raw)
        if (Array.isArray(list)) steps += list.length
      } catch {
        // 坏数据：不计步数，别让一行统计把整块界面弄崩
      }
    }
    const p = Number((m as any).prompt_tokens) || 0
    const o = Number((m as any).completion_tokens) || 0
    promptTokens += p
    completionTokens += o
    tokens += p + o
    cached += Number((m as any).cached_tokens) || 0
  }
  if (!rounds && !steps && !tokens) return ''
  const parts: string[] = []
  if (rounds || steps) parts.push(t('aiStatusRounds', { rounds, steps }))
  if (tokens) {
    const seg = tokenSegments(promptTokens, completionTokens, cached)
    parts.push(t('aiTokenSegments', {
      input: fmtTokens(seg.input), output: fmtTokens(seg.output),
      cached: fmtTokens(seg.cached), pct: seg.hitPct,
    }))
  }
  // 输出速度：只算「首字之后的生成时间」，否则等工具的时间会把速度拉低到失真。
  let genMs = 0
  let outTok = 0
  for (const m of messages.value) {
    const st = statMap.get(m.id)
    if (!st || st.completionTokens <= 0) continue
    outTok += st.completionTokens
    genMs += Math.max(0, st.elapsedMs - st.firstTokenMs)
  }
  if (outTok > 0 && genMs >= 1000) {
    parts.push(t('aiStatusSpeed', { n: Math.round(outTok / (genMs / 1000)) }))
  }
  if (ctxPercent.value > 0) parts.push(t('aiStatusCtx', { n: ctxPercent.value }))
  return parts.join(' · ')
})

// 底部状态栏胶囊（对齐 DSH）：会话统计 / Token 用量 / 上下文，三个都留。
// 每个标签从上面的聚合里取，避免重复遍历消息；详情数字交给弹框从后端拉。
// 「本轮用量」是第四处入口，挂在每条 assistant 回复末尾（openMessageUsage），不占状态栏。
const statusPills = computed(() => {
  let rounds = 0, steps = 0, tokens = 0, promptTokens = 0, completionTokens = 0, cached = 0
  for (const m of messages.value) {
    rounds += Number((m as any).tool_rounds) || 0
    const raw = (m as any).tool_calls
    if (typeof raw === 'string' && raw) {
      try {
        const list = JSON.parse(raw)
        if (Array.isArray(list)) steps += list.length
      } catch { /* 坏数据不计步数 */ }
    }
    const p = Number((m as any).prompt_tokens) || 0
    const o = Number((m as any).completion_tokens) || 0
    promptTokens += p
    completionTokens += o
    tokens += p + o
    cached += Number((m as any).cached_tokens) || 0
  }
  // 流式期间当前 run 的工具还没落库，先把它算进来——否则「轮/步」要等回答
  // 结束才跳一下，看起来像卡住。
  const live = activeRun.value
  if (live) {
    steps += live.tools.length
  }
  // 命中率的分母必须是**输入**（prompt）：缓存只能命中输入，输出永远不参与。
  // 以前这里用的是 prompt+completion，于是「输出越多、命中率越低」——同一段
  // 会话在胶囊上显示 77%、在弹框里显示 78%，对不上，也让人误以为缓存差一截。
  // 夹到 100：cached_tokens 偶尔大于 prompt（上游计数口径异常），
  // 不夹的话胶囊上会出现 "命中 137%"，看起来像统计坏了。
  const seg = tokenSegments(promptTokens, completionTokens, cached)
  return {
    session: t('aiStatusRounds', { rounds, steps }),
    tokens: t('aiTokenSegments', {
      input: fmtTokens(seg.input), output: fmtTokens(seg.output),
      cached: fmtTokens(seg.cached), pct: seg.hitPct,
    }),
    ctx: t('aiStatusCtx', { n: ctxPercent.value }),
  }
})

// 统计弹框：会话统计 / 本轮用量两页共用。
const statsOpen = ref(false)
const statsTab = ref<'session' | 'tokens'>('session')
// 从某条回复末尾「本轮用量」点开时带上这一条的 token 快照；
// 从底部「会话统计」胶囊点开时为 null（弹框按 convId 拉整段会话）。
const statsUsage = ref<{ model: string; total: number; uncached: number; cacheRead: number; output: number } | null>(null)
function openStats(tab: 'session' | 'tokens') {
  statsTab.value = tab
  statsUsage.value = null
  statsOpen.value = true
}
function openMessageUsage(m: AIMessage) {
  const st = msgStat(m)
  const prompt = st?.promptTokens ?? m.prompt_tokens ?? 0
  const completion = st?.completionTokens ?? m.completion_tokens ?? 0
  const cached = st?.cachedTokens ?? m.cached_tokens ?? 0
  statsUsage.value = {
    model: m.model || '',
    total: prompt + completion,
    uncached: Math.max(0, prompt - cached),
    cacheRead: cached,
    output: completion,
  }
  statsTab.value = 'tokens'
  statsOpen.value = true
}
const traceRunId = computed(() => {
  const runTools = activeRun.value?.tools ?? []
  for (let i = runTools.length - 1; i >= 0; i--) {
    const id = runTools[i]?.run_id
    if (id) return id
  }
  // 本次生成（done 事件）带来的 runId 优先于历史消息里的旧 run_id。
  //
  // 顺序反过来的后果：只要这个会话里用过一次 spawn_agent，之后每一轮点轨迹
  // 看到的都是那条**旧** run——用户想看的恰恰是眼前这次。
  if (liveRunId.value) return liveRunId.value
  for (let i = messages.value.length - 1; i >= 0; i--) {
    const id = lastRunIdOf(messages.value[i].tool_calls)
    if (id) return id
  }
  // 最后兜底：从库里补（刷新页面 / 切回会话时手上没有 done 事件）。
  return lastRunId.value
})

// 会话一变就把「库里最近一次 run」重取一遍。
//
// 不能只挂在 selectConv 上：自动选中、恢复上次会话、从搜索跳进来这些路径都不走
// 那个函数，于是入口一直是空的——用户看到的就是「轨迹只能看当前对话、换一个就没了」。
watch(activeId, (id) => { void loadLatestRunId(id || '') }, { immediate: true })

// 工具栏「子任务」入口的数量徽标：整段会话派出去的子 agent 总数。
// 口径与抽屉 children 视图一致（timeline 每条 run 的 children 求和），
// 复用切会话时已在拉的 timeline 数据形状，不新增后端接口。
// 运行时不 1Hz 轮询（徽标不必秒级实时），只在切会话与本页一轮生成结束时刷新。
const childTaskCount = ref(0)
let childCountGen = 0
async function loadChildTaskCount(convId: string) {
  const gen = ++childCountGen
  if (!convId) { childTaskCount.value = 0; return }
  try {
    const res = unwrap<{ runs?: { children?: number }[] } | null>(
      await AISessionTimeline(convId, 0) as never,
    )
    if (gen !== childCountGen) return
    childTaskCount.value = (res?.runs ?? []).reduce((n, r) => n + (r.children || 0), 0)
  } catch (e) {
    if (gen === childCountGen) childTaskCount.value = 0
    logErr('ai:childCount', e)
  }
}
watch(activeId, (id) => { void loadChildTaskCount(id || '') }, { immediate: true })
// 本页一轮生成结束：子任务可能刚跑完/刚登记，刷新一次徽标。
watch(streamingHere, (now, was) => { if (was && !now && activeId.value) void loadChildTaskCount(activeId.value) })

const traceState = computed<'empty' | 'running' | 'done'>(() => {
  if (!traceRunId.value) return 'empty'
  // 只有「这一页正在生成」才算运行中：后台别的会话在跑时不该让这里闪。
  return streamingHere.value ? 'running' : 'done'
})

const traceLabel = computed(() => {
  if (traceState.value === 'running') {
    return t('aiTraceRunning', { n: activeRun.value?.tools.length ?? 0 })
  }
  return t('aiTraceEntry')
})

function openNewTask() {
  // 不打断正在生成的回答：新建任务和「切到别的会话」是同一件事——换一个空白视图，
  // 不是把上一轮砍掉。发送时如果那条还在跑，会给一句明确提示（见 send）。
  // 下拉要列当前还存在的空间：从回收站恢复/删掉空间之后，挂载时那份列表就过期了。
  void loadSpaces()
  newTaskSpace.value = ''
  newTaskDir.value = ''
  beginBlankTask()
  nextTick(() => heroRef.value?.focus())
}

// 点示例问题：填进输入框并聚焦，用户接着改两个字就能发。
// 不直接发送——示例只是起点，直接发出去常常不是用户真想问的那句话。
function fillHeroTip(key: string) {
  input.value = t(key)
  nextTick(() => heroRef.value?.focus())
}

// 回车发送（**调用方已确认是回车**，见侧栏 @keydown.enter 的重命名输入框）。
// 这里只挡输入法组合：中文/日文输入中按回车是「确认候选词」，而 Chromium（WebView2 同源）
// 在这个回车照样派发 keydown（isComposing=true / keyCode 229）。之前用
// `@keydown.enter.exact.prevent="send"`，结果是打拼音时一按回车就把半截中文发出去，
// 候选词反而没了。同理 Shift/Ctrl/Alt/Meta + 回车留给换行与快捷键。
function onEnterSend(e: KeyboardEvent, fn: () => void) {
  if (e.isComposing || e.keyCode === 229) return
  if (e.shiftKey || e.ctrlKey || e.altKey || e.metaKey) return
  e.preventDefault()
  fn()
}

// 正文是否非空：技能已经是独立胶囊、不在正文里，所以这里只看正文（兜底剥残留 token）。
//
// 单独一个 `/` 不算正文：那是「我正在叫技能菜单」，不是我要说的话。
// 以前它会一路发出去，建出一条正文为空的任务，侧栏标题写着「/」，
// 每日记忆里也留下一串「用户：/」——没内容、还占着记忆注入的位置。
const canSendText = computed(() => !/^[\s/／]*$/.test(stripSkillTokens(input.value)))

// onComposerKey 是两个输入框（聊天区 / 落地页新建任务）唯一的 keydown 入口。
//
// 顺序即优先级：输入法组合 → / 弹层 → @ 弹层 → 回车发送。输入法组合必须最先挡，
// 原因见上面的 onEnterSend。
//
// `e.key !== 'Enter'` 必须排在 preventDefault 之前：AiRichInput 把**每个** keydown 都
// 抛上来（先给弹层找宿主），少了这条判定，字母数字这些普通按键会被一并吞掉。
//
// 不写成「两个监听器各算各的」（@keydown + @keydown.enter）：两个都会收到同一个
// 事件，谁先谁后取决于编译顺序，而「弹层先选中、发送后触发」就是一条发出去半截
// @xxx 的提问。一个函数里按优先级判定，顺序就是代码顺序。
function onComposerKey(e: KeyboardEvent, fn: () => void) {
  if (e.isComposing || e.keyCode === 229) return
  if (onSlashKey(e)) return
  if (onMentionKey(e)) return
  if (e.key !== 'Enter') return
  if (e.shiftKey || e.ctrlKey || e.altKey || e.metaKey) return
  e.preventDefault()
  fn()
}

// 落地页（新建任务）输入框的 keydown 入口：直接复用聊天区那一条。
//
// 以前这里自己写了一遍判定，但漏了 `e.key !== 'Enter'`，于是任何普通按键（字母、数字）
// 都会被 preventDefault 掉——中文还能靠输入法组合上屏，纯 ASCII 的数字就直接打不进去，
// 表现成「新建任务输入框打不了数字」。同一条链只留一个入口，少一处判定就少一种漏。
function onHeroKey(e: KeyboardEvent) {
  onComposerKey(e, heroSend)
}

// 产物去向：AI 生成的文件会写到哪。
//
// · 空间任务 —— 直接落在空间目录里（AI 能顺手改项目已有的文件，这也是空间的意义）；
// · 普通任务 —— 后端在首次发送时给它建一个专属目录（数据目录/ai/tasks/<任务 id 短码>），
//   没有目录的话写操作会被白名单直接拒绝，模型只能干瞪眼。
// 建任务时就说清楚，比等用户发现「AI 不肯写文件」再回头找原因强。
const newTaskOutHint = computed(() => {
  if (newTaskSpace.value === NEW_SPACE) {
    return newTaskDir.value ? t('aiNewTaskOutDir', { dir: newTaskDir.value }) : t('aiNewTaskOutDirPending')
  }
  if (newTaskSpace.value) {
    const sp = spaces.value.find((s) => s.id === newTaskSpace.value)
    return sp?.cwd ? t('aiNewTaskOutDir', { dir: sp.cwd }) : t('aiNewTaskOutDirPending')
  }
  // 普通任务选了目录：产物就落在那里；没选才走 ai/tasks 自动分配。
  if (newTaskDir.value.trim()) return t('aiNewTaskOutDir', { dir: newTaskDir.value.trim() })
  return t('aiNewTaskOutPlain')
})

// 目录比对用：Windows 上同一个目录会有盘符大小写、正斜杠、尾部斜杠的写法差异，
// 直接字符串相等会把「已存在的空间」判成不存在，于是又建一个同目录的。
function normDir(p: string): string {
  return p.replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase()
}

async function pickNewTaskDir() {
  // unwrap 在 code≠0 时是抛异常，不是返回带 ok 的结果：不包 try 的话，
  // 原生对话框出错会变成一条未处理的 Promise 拒绝，界面上什么都不会发生。
  let dir: string | null = null
  try {
    dir = unwrap<string | null>(await PickFolderPath(t('aiPickFolderTitle')))
  } catch (e) {
    reportError(e, 'AIPage.pickNewTaskDir')
    return
  }
  if (!dir) {
    // 取消选择：把下拉退回「不挂空间」，否则它会停在「新空间」上却没有目录，
    // 用户看着是选中态，直到发送才被告知「请先选择目录」。
    if (newTaskSpace.value === NEW_SPACE) newTaskSpace.value = ''
    return
  }
  // 选到的目录已经是某个空间：直接切到那个空间。后端同名幂等也能兜住，
  // 但那样用户看到的是「我选了目录，下拉却跳到别处」，不如当场说清楚。
  const hit = spaces.value.find((s) => normDir(s.cwd || '') === normDir(dir))
  if (hit) {
    newTaskSpace.value = hit.id
    newTaskDir.value = ''
    toast.success(t('aiSpaceAlreadyExists', { name: hit.name }))
    return
  }
  newTaskDir.value = dir
}

// 解析这条新任务该落在哪：归属三选一（已有空间 / 新建空间（选目录，后端按目录幂等）/
// 普通任务）。打包成一处，是因为「点创建」和「直接回车发送」两条路都要它。
async function resolveNewTaskTarget(): Promise<{ spaceId: string; dir: string }> {
  if (newTaskSpace.value === NEW_SPACE) {
    const dir = newTaskDir.value.trim()
    // 说了要新建空间却没选目录：不静默降级成普通任务，那样用户以为建了空间，
    // 结果任务落在普通组里。
    if (!dir) throw new Error(t('aiNewTaskDirRequired'))
    const sp = unwrap<AISpace>(await AICreateSpace('', dir))
    await loadSpaces()
    return { spaceId: (sp?.id || '').trim(), dir: (sp?.cwd || dir).trim() }
  }
  if (newTaskSpace.value) {
    // 已有空间：目录以库里为准，不拿前端缓存的路径去设工作目录。
    const sp = spaces.value.find((s) => s.id === newTaskSpace.value)
    // 空间在别处被删了（回收站、另一个窗口）：不能静默退回普通任务 ——
    // 用户以为任务挂在这个项目下，产物却去了 ai/tasks 里，事后只会觉得「文件找不到」。
    if (!sp) throw new Error(t('aiSpaceGone'))
    return { spaceId: sp.id, dir: (sp.cwd || '').trim() }
  }
  // 普通任务：目录可选。选了就用它当这条任务的工作目录（不建空间）；
  // 没选则空串，由后端在 ai/tasks 下建专属目录。
  return { spaceId: '', dir: newTaskDir.value.trim() }
}

// 任务落进某个空间时把它在侧栏展开，好让用户看到新任务排到哪了；
// 整组若被收起、或这个空间落在折叠线之外，也一并打开——否则「建完了侧栏那没有」
// 看起来像没建成。
//
// flash：从定时任务运行历史 / 通知跳进来的场合。展开只保证它「在列表里」，
// 侧栏几十条任务时用户还得自己翻，所以再滚进视口并亮一下。
const flashSpaceId = ref('')
let flashSpaceTimer = 0
function flashSpace(spaceId: string) {
  flashSpaceId.value = spaceId
  window.clearTimeout(flashSpaceTimer)
  flashSpaceTimer = window.setTimeout(() => { flashSpaceId.value = '' }, 1800)
  nextTick(() => {
    document.getElementById('ai-space-' + spaceId)?.scrollIntoView({ block: 'nearest' })
  })
}

function revealSpace(spaceId: string, opts?: { flash?: boolean }) {
  if (!spaceId) return
  spacesOpen.value = true
  toggleSpace(spaceId, true)
  if (spaces.value.findIndex((s) => s.id === spaceId) >= FOLD_SPACES) spacesExpanded.value = true
  if (opts?.flash) flashSpace(spaceId)
}

// 落地页里直接发送：先把归属与模式定下来（会话本身仍由后端在收到第一条消息时创建），
// 再走统一的 send()。失败就停在落地页，草稿还在。
async function heroSend() {
  if (!hasKey.value) return
  // 正文为空（只有空白、或只有一个正在叫技能菜单的 `/`）：不该发出一条空消息。
  // 但附件（图片 / 插入文件）本身就是内容——与输入框发送键的启用条件同口径，
  // 否则「只插文件」时按钮亮着，点下去在这里被拦成静默无反应。
  if (!canSendText.value && !attachments.value.length && !attachedFiles.value.length) return
  // 从落地页发起后 hero 会卸载、composer 挂载，面板状态是同一份——
  // 不收起的话，一进对话就顶着一个没被要求的弹层。
  plusOpen.value = false
  try {
    const target = await resolveNewTaskTarget()
    pendingSpaceId.value = target.spaceId
    convCwd.value = target.dir
    // 落地页发出的都是普通对话——指令已在正文里，模式恒为 chat。
    mode.value = 'chat'
    revealSpace(target.spaceId)
  } catch (e) {
    reportError(e, 'AIPage.heroSend')
    return
  }
  await send()
}

// 清出一条空任务：会话 id 置空后，下一条消息发出去时才由后端真正创建。
//
// 不在「新建」这一刻就建会话，是因为那样每点一次就多一条空对话——
// 用户往往是点了又改主意，空会话会越攒越多。
function beginBlankTask() {
  // 离开当前会话去空白页：还没发出去的正文/附件记在它名下，切回来还能接着写。
  stashComposerDraft(activeId.value)
  activeId.value = ''
  messages.value = []
  // 离开当前会话去空白页：旧会话的缩略图 / 图片加载队列一并释放。
  resetImagesFor([])
  // 后台可能还有别的任务在跑（用户新建任务前没有停它）：那些流各有各的 run，
  // 这里一个字节都碰不到。只把「当前这条」从草稿流上摘下来——否则上一条还没
  // 拿到会话 id 的新任务会继续替占着落地页，用户看不到刚点开的这张空白页。
  draftRunId.value = ''
  resetComposerState()
  pageError.value = ''
  // 落地页的报错只属于上一次那条草稿，别带到这一条上。
  setConvError('', '')
  // 回到落地页时必须是「干净的默认态」：沿用上一次选过的空间，
  // 下一条消息就会莫名其妙落进另一个项目的目录里（删掉一条任务后尤其容易中招）。
  newTaskSpace.value = ''
  newTaskDir.value = ''
  // 工作目录也要清：convCwd 是「开着的那条会话」的目录，回到落地页就没人认它了。
  // 不清的代价很直观——落地页明明写着「会给这个任务单独建目录」，左边却挂着上一条
  // 任务那个项目的分支（effectiveDir 退到 convCwd 上了），工作区勾选、@ 引用也在按
  // 上一个项目算。清掉之后，落地页的目录只由「归属空间」决定，没选就是没有。
  convCwd.value = ''
  // 隔离工作区同理：上一条任务的勾选不该黏到这一条上；分支下拉列的是旧目录的分支，
  // 目录一换（或没有目录）就是错的，一并清干净。
  worktreeEnabled.value = false
  worktreeBranch.value = ''
  worktreeBranchOpen.value = false
  // 权限同理：上一条对话开了完全访问（或设了只读），新建任务不该继承——
  // 「刚开始是默认权限」是这条功能的默认承诺，忘了切回来正是它最危险的失效方式。
  permLevel.value = ''
  // 模型同理：convModel 是「开着的那条会话选的型号」，落地页没有会话可挂，
  // 不清就会让上一条任务的型号挂着，而落地页的下拉其实该显示档案自己的默认。
  convModel.value = ''
}

// ---- 空间行上的「立即运行一次」----
//
// 定时任务跑完就堆在空间里，想再跑一次以前只能去定时任务页。空间行右侧给个按钮，
// 点一下就走后端同一条手动执行路径（不动 next_run / enabled）。
//
// AI 一轮可能好几分钟，后端 runAITaskAsync 是立即返回的，所以「执行中」只能等
// schedule:run-updated 事件来收尾；再加一个超时兜底（后端 10 分钟强制超时，
// 正常情况下事件一定比它早到，收不到事件时才靠它把按钮亮回来）。
const spaceRunBusy = ref<string[]>([])
const spaceRunTimers = new Map<string, number>()
const SPACE_RUN_BUSY_TIMEOUT = 10 * 60 * 1000

function markSpaceRunning(taskID: string) {
  if (!taskID) return
  if (!spaceRunBusy.value.includes(taskID)) spaceRunBusy.value = [...spaceRunBusy.value, taskID]
  const old = spaceRunTimers.get(taskID)
  if (old) window.clearTimeout(old)
  spaceRunTimers.set(taskID, window.setTimeout(() => clearSpaceRunning(taskID), SPACE_RUN_BUSY_TIMEOUT))
}

function clearSpaceRunning(taskID: string) {
  if (!taskID) return
  const t0 = spaceRunTimers.get(taskID)
  if (t0) {
    window.clearTimeout(t0)
    spaceRunTimers.delete(taskID)
  }
  if (spaceRunBusy.value.includes(taskID)) {
    spaceRunBusy.value = spaceRunBusy.value.filter((x) => x !== taskID)
  }
}

async function runTaskFromSpace(s: AISpace) {
  const taskID = (s.task_id || '').trim()
  // 没有 task_id 的空间不是定时任务空间（普通目录空间），按钮也不会显示；
  // 这里再挡一次，防的是「老库 kind 有、task_id 却空」这类脏数据打一趟空 RPC。
  // task_gone 同理：任务已删，空间只留历史。
  if (!taskID || s.task_gone || spaceRunBusy.value.includes(taskID)) return
  try {
    const r = await RunScheduledTaskNow(taskID)
    // code≠0 的文案是后端给的（例如「该任务正在执行中」），原样透出比前端猜一句准。
    if (r && r.code !== 0) {
      toast.error(r.msg || t('aiSpaceRunBusy'))
      return
    }
    markSpaceRunning(taskID)
    toast.success(t('aiSpaceRunStarted'))
  } catch (e) {
    reportError(e, 'AIPage.runTaskFromSpace')
  }
}

// ---- 空间 ----

function isSpaceExpanded(id: string): boolean {
  return expandedSpaces.value.includes(id)
}

function toggleSpace(id: string, force?: boolean) {
  const on = force !== undefined ? force : !isSpaceExpanded(id)
  if (on) {
    if (!isSpaceExpanded(id)) expandedSpaces.value = [...expandedSpaces.value, id]
    return
  }
  expandedSpaces.value = expandedSpaces.value.filter((x) => x !== id)
}

// 删空间比删任务危险得多：一次带走它下面全部任务。确认语里必须带数量。
async function delSpace(s: AISpace) {
  const n = conversations.value.filter((c) => (c.space_id || '') === s.id).length
  // 定时任务空间要说清楚「删的是对话，不是定时任务」：任务本身在定时任务页还在，
  // 下次执行会按原创建时间再建一个空空间。按普通空间的「连同 n 个任务」提示，
  // 用户会以为把定时任务也删了，或者以为历史还在。
  const msg = (s.kind === 'schedule' || s.task_id)
    ? t('aiDelScheduleSpaceConfirm', { name: s.name })
    : (n > 0 ? t('aiDelSpaceConfirmWithTasks', { name: s.name, n }) : t('aiDelSpaceConfirm', { name: s.name }))
  if (!(await toast.confirm(msg))) return
  // 空间里有正在流的任务：先掐流，否则后端会往一个已被删掉的会话里写内容。
  // 注意判的是「当前任务是否属于这个空间」而不是「当前任务是否正在流」：
  // 停在一个空闲任务上删空间时，后端已经把任务硬删了，界面却还留着它的消息，
  // 下一次发送只会得到一句「会话不存在或已被删除」——用户完全不知道自己在看一条幽灵任务。
  const activeInSpace = !!activeId.value &&
    conversations.value.some((c) => c.id === activeId.value && (c.space_id || '') === s.id)
  // 在跑的那条也可能就在这个空间里（用户已经切到别处看了）：同样要先掐。
  // 现在可能同时有好几条在跑，所以把所有落在这个空间里的都停掉。
  for (const r of runs.value.slice()) {
    if (conversations.value.some((c) => c.id === r.convId && (c.space_id || '') === s.id)) stop(r)
  }
  try {
    unwrap(await AIDeleteSpace(s.id))
    // 空间下的任务一起进了回收站：它们的清单展示缓存也清掉（否则 Map 里留下
    // 再也打不开的会话条目）。清单 Map 只在发新消息时删，删空间不会有人顺手清。
    for (const c of conversations.value) {
      if ((c.space_id || '') === s.id) planCards.delete(c.id)
    }
    if (activeInSpace) beginBlankTask()
    await Promise.all([loadConversations(), loadSpaces()])
    toast.success(t('aiMovedToRecycle'))
  } catch (e) {
    reportError(e, 'AIPage.delSpace')
  }
}

// 空间改名：与任务一样走行内编辑（双击名字或点铅笔）。
//
// 原来用的是 window.prompt —— 原生对话框在 WebView2 里是系统样式、不跟随主题，
// 中文输入法组合期间还容易丢字（同一个理由，SSH 分组命名早就改成了自建弹窗）。
// 一个短名字犯不上开弹窗，行内改完按回车就走。
const renamingSpaceId = ref('')
const spaceNameText = ref('')
const spaceNameInput = ref<HTMLInputElement | null>(null)

function startRenameSpace(s: AISpace) {
  renamingSpaceId.value = s.id
  spaceNameText.value = s.name || ''
  // 等 input 渲染出来再聚焦全选：不全选就得先手动删掉旧名字。
  nextTick(() => focusRenameInput(spaceNameInput.value))
}

function cancelRenameSpace() {
  renamingSpaceId.value = ''
  spaceNameText.value = ''
}

// Enter 与 blur 都会走到这里（Enter 后输入框随即失焦），所以进函数先清 id：
// 第二次调用读到空 id 直接返回，避免同一份名字提交两遍。
async function commitRenameSpace(s: AISpace) {
  const id = renamingSpaceId.value
  if (!id) return
  const name = spaceNameText.value.trim()
  renamingSpaceId.value = ''
  if (!name || name === (s.name || '')) return
  try {
    unwrap<string>(await AIRenameSpace(id, name))
  } catch (e) {
    reportError(e, 'AIPage.commitRenameSpace')
  }
  // 无论成败都重取：失败时界面若停在用户改过的样子，会与库里的名字不一致。
  await loadSpaces()
}

// 在某个空间里新建任务：省得每次都回落地页从「归属空间」下拉里翻。
function newTaskInSpace(s: AISpace) {
  openNewTask()
  newTaskSpace.value = s.id
  revealSpace(s.id)
}

// 清掉输入侧那些「属于上一条未发送草稿」的东西。
//
// 流式缓冲已经不用清了：它们挂在各自的 run 上（见 AIRun），run 结束即销毁。
// 这里清的是真正会黏到下一条任务上的：正文、附件、@ 引用 chip 与候选项。
// 只要「离开」这个动作发生（新建空白任务），输入框就该是空的；
// 「切去别的会话再切回来」不走这里，走草稿存取（见 stashComposerDraft）。
function resetComposerState() {
  input.value = ''
  attachments.value = []
  attachedFiles.value = []
  mentions.value = []
  mentionItems.value = []
}

// —— 未发送草稿（按会话，只存内存）——
// 之前切会话只清 @ 引用，正文和附件原样留着：在 A 打了一半切到 B，
// 那半句就在 B 的输入框里，顺手一回车就发进了错误的会话。
// 现在离开哪个会话就把草稿记在哪个会话名下，切回来再还原；
// 不落盘——草稿是临时态，重启后还在反而会让人以为「我什么时候写的这句话」。
type ComposerDraft = {
  input: string
  attachments: PendingImage[]
  attachedFiles: AttachedFile[]
}
const composerDrafts = new Map<string, ComposerDraft>()

function stashComposerDraft(convId: string) {
  // 落地页/空白任务没有会话 id，不占草稿位；它的清空由 beginBlankTask 负责。
  if (!convId) return
  if (!input.value.trim() && !attachments.value.length && !attachedFiles.value.length) {
    composerDrafts.delete(convId)
    return
  }
  composerDrafts.set(convId, {
    input: input.value,
    attachments: attachments.value.slice(),
    attachedFiles: attachedFiles.value.slice(),
  })
}

function restoreComposerDraft(convId: string) {
  const d = convId ? composerDrafts.get(convId) : undefined
  input.value = d?.input ?? ''
  attachments.value = d ? d.attachments.slice() : []
  attachedFiles.value = d ? d.attachedFiles.slice() : []
  // @ 引用仍不恢复：它绑的是那个会话当时的 cwd，路径在新上下文里未必还合法。
  mentions.value = []
  mentionItems.value = []
}

async function delConv(id: string) {
  // 提示语点明「可恢复」：后端已经把它连消息一起拍进回收站，
  // 说「删除」会让用户以为再也找不回来，从而不敢清理侧栏。
  if (!(await toast.confirm(t('aiDelTaskConfirm')))) return
  // 删的正是当前在跑的会话：先掐流再删。否则后端会先发现「会话已被删除」
  // 而把内容写失败，前端还会抱着一条指向已删会话的流继续读。
  // 判「这条会话有没有在跑」而不是 activeId：那条可能正在后台跑（用户已经切到别处了）。
  // 可能还有另一条也在跑，所以只掐这一条。
  if (runOf(id)) stop(id)
  try {
    unwrap(await AIDeleteConversation(id))
    // 会话没了，它那条 runId 映射也该跟着消失（见 forgetRun 的说明）。
    forgetRun(id)
    // 会话级展示缓存同样要清：planCards 只在「当前会话发新消息」时删，删会话不清会一直留着；
    // statMap 按消息 id 索引，顺带按当前消息列表剪一遍（被删会话的条目不在其中）。
    planCards.delete(id)
    pruneStatMap(messages.value)
    delete convRunState.value[id]
    if (activeId.value === id) beginBlankTask()
    // 会话进回收站后它的草稿也没有归宿了，别让内存里留着一份永远打不开的输入。
    composerDrafts.delete(id)
    await loadConversations()
    toast.success(t('aiMovedToRecycle'))
  } catch (e) {
    reportError(e, 'AIPage.delConv')
  }
}

// 会话分叉：从某条历史回答处复制上下文开新会话，原会话不动。
// 用途是「AI 跑偏了」的回溯：分一条支线从还健康的回答处重问，不必重发
// 前面的全部上下文。分完直接切进新会话，用户立刻能接着问。
async function forkConv(m: AIMessage) {
  const convId = activeId.value
  if (!convId) return
  try {
    const r = unwrap<{ convId: string; title: string; copied: number }>(await AIForkConversation(convId, m.id))
    if (!r) return
    toast.success(t('aiForkDone', { title: r.title, n: r.copied }))
    await loadConversations()
    await focusConv(r.convId)
  } catch (e) {
    reportError(e, 'AIPage.forkConv')
  }
}

// 全局「最后选过的模型」：落地页的默认值，也是切模型失败时的还原基准。
// 不还原的话，界面显示的是新模型、后端实际请求还是旧模型——
// 这种「看起来切了其实没切」的不一致是最难排查的一类问题。
let lastActiveProfile = ''

async function onModelChange() {
  const want = aiActive.value
  if (!want) return
  const convId = activeId.value
  // 失败时要还原到「切换前这条任务显示的那个」，不是无条件还原到全局值：
  // 一条老任务可能用的是和全局不同的档案。
  const restore = convId
    ? ((conversations.value.find((x) => x.id === convId)?.profile_id || '').trim() || lastActiveProfile)
    : lastActiveProfile
  try {
    if (convId) {
      // 有任务：一次调用同时写会话与全局。后者是给没有模型选择器的页面
      // （插件、SSH 屏显、笔记问答）用的「最后选择」，后端保证两者一起成功。
      unwrap(await AISetConversationProfile(convId, want))
      const c = conversations.value.find((x) => x.id === convId)
      if (c) c.profile_id = want
      // 换了档案：会话级型号只在仍属于新档案时保留，否则清掉、回落档案默认。
      //
      // 不清的后果：库里留着一个别的档案的型号名。后端会忽略它（withConvModelOverride
      // 校验列表），但界面切回来时下拉框会对不上任何选项——显示成空白，看起来像
      // 「模型没了」。清空是显式的，不靠后端兜底。
      //
      // 注意执行顺序：select 是「先 update:active → 再 pick-model → 再 model-change」。
      // 切到多模型档案并选中某个型号时，onModelPick 已把 convModel 改成新档案的型号，
      // 这里 keep 判定会通过、不会清；切到单模型档案时 pick-model 带空串早退，
      // 这里才清。两条路都没有并发写同一个键的问题。
      const next = aiProfiles.value.find((x) => x.id === want)
      const keep = !!convModel.value && (next?.models?.some((m) => m.id === convModel.value) ?? false)
      if (convModel.value && !keep) {
        convModel.value = ''
        if (c) c.model = ''
        void AISetConversationModel(convId, '').catch((e) => logErr('ai:clearConvModel', e))
      }
    } else {
      // 落地页还没建会话，只更新全局；发第一句时后端建会话会把这个值落库。
      unwrap(await AISetActiveProfile(want))
      convModel.value = ''
    }
    lastActiveProfile = want
  } catch (e: any) {
    reportError(e, 'AIPage.onModelChange')
    aiActive.value = restore
  }
}

// 档案内二级切模型：设置页勾选的多个模型在胶囊里展开成 optgroup。
//
// 有会话时落「会话级覆盖」（AISetConversationModel，后端键 qd_ai_model_<convId>），
// 不再改档案的全局 ModelID——否则共用同一档案的别的会话会跟着换模型。
// 落地页没有会话可挂，仍然写档案全局，作为下一句建会话时的默认（与升级前一致）。
async function onModelPick(modelId: string) {
  const pid = aiActive.value
  if (!pid || !modelId) return
  const p = aiProfiles.value.find((x) => x.id === pid)
  if (!p || (p.models?.length ?? 0) < 2) return
  const convId = activeId.value
  if (convId) {
    if ((convModel.value || '') === modelId) return
    if (!(p.models ?? []).some((m) => m.id === modelId)) return
    try {
      unwrap(await AISetConversationModel(convId, modelId))
      convModel.value = modelId
      // conv.model 同步改一份：切走再切回来时 restoreConvModel 读的就是它，
      // 不必等下一轮问答由后端回写（否则「选了没发就切走」会显示回旧值）。
      const c = conversations.value.find((x) => x.id === convId)
      if (c) c.model = modelId
      lastActiveProfile = pid
    } catch (e) {
      reportError(e, 'AIPage.onModelPick')
    }
    return
  }
  // 落地页：写档案全局（这条选择是「下一次新建任务的默认」）。
  if ((p.modelId || '') === modelId) return
  try {
    unwrap(await AISetProfileModel(pid, modelId))
    p.modelId = modelId
    p.model = modelId
    lastActiveProfile = pid
  } catch (e) {
    reportError(e, 'AIPage.onModelPick')
  }
}

// ---- 失败重试 ----
// 后端在调模型之前就把用户消息落库了（所以失败后历史不会丢），
// 但没有重试入口时用户只能手动重打一遍问题——图片还得重新贴。
// retryPending 让 send() 跳过再插一个 user 气泡：那条消息本来就在列表里，
// 后端 saveUserTurn 对「同内容 + 同图片」也是幂等的，重发不会产生重复行。
const retryPending = ref(false)

function canRetry(): boolean {
  if (runOf(activeId.value)) return false
  // 加载失败（搜索/拉会话）时可能一条 user 消息都没有，但横条仍需要重试按钮。
  if (pageError.value) return true
  return messages.value.some((m) => m.role === 'user')
}

function retryLast() {
  if (!canRetry()) return
  for (let i = messages.value.length - 1; i >= 0; i--) {
    const m = messages.value[i]
    if (m.role !== 'user') continue
    setConvError(activeId.value, '')
    pageError.value = ''
    retryPending.value = true
    // imgList 里历史图只有缩略图（见 resolveMessageImages），重发要还原成原图：
    // 否则重试一次就把模型收到的图降到 400px，细节全丢。读盘失败就退回缩略图。
    // 先读图再一次性灌进输入框 + 发送，避免 await 期间用户改了输入框却发出旧内容。
    const next = attachmentsFromImages(m.imgList)
    void (async () => {
      await Promise.all((m.imgList || []).map(async (img, i) => {
        if (img.kind !== 'file' || !img.path || !next[i]) return
        try {
          const d = unwrap<string>(await AILoadImage(img.path))
          if (d) next[i].dataUrl = d
        } catch { /* 原图读不到：沿用缩略图 */ }
      }))
      input.value = m.content
      attachments.value = next
      send()
    })()
    return
  }
}

/**
 * AiMessageList 错误横条的「重试」总入口。横条上的错误有两个来源，必须分流：
 * 生成失败（run.error / convErrors）重发上一句提问；pageError（搜索/拉会话失败）
 * 重跑那次加载。绝不能把加载失败的重试变成重发提问——那会凭空产生新费用。
 * 判定顺序与 errorMsg 的优先级保持一致。
 */
function retryFromError() {
  if (!activeRun.value?.error && !convErrors.value[activeId.value] && pageError.value) {
    retryPageLoad()
    return
  }
  retryLast()
}

async function regenTitle() {
  if (!activeId.value || runOf(activeId.value)) return
  try {
    const title = unwrap<string>(await AIRegenerateTitle(activeId.value))
    if (title) {
      const i = conversations.value.findIndex((c) => c.id === activeId.value)
      if (i >= 0) conversations.value[i].title = title
      else loadConversations()
    }
  } catch (e) {
    reportError(e, 'AIPage.regenTitle')
  }
}

// ---- 星标 ----
// 不做乐观更新：星标会改变侧栏分组（星标组在前），先翻转再回滚就是闪一下。
const starBusy = ref('')
const starredOpen = ref(true)

async function toggleStar(c: AIConversation) {
  if (starBusy.value) return
  starBusy.value = c.id
  const next = !c.starred
  try {
    unwrap(await AISetConversationStar(c.id, next))
    c.starred = next
  } catch (e) {
    reportError(e, 'AIPage.toggleStar')
  } finally {
    starBusy.value = ''
  }
}

// 星标组：横切所有空间，所以单独一组放在最上面。
// 刻意不从原位置移走 —— 星标是「快捷入口」，不是「搬到另一个文件夹」，
// 任务仍然应该留在它自己的空间里，否则用户会以为它被挪走了。
const starredConvs = computed(() => {
  const q = convQuery.value.trim().toLowerCase()
  return conversations.value.filter((c) => c.starred && (!q || matchConv(c, q)))
})

// ---- 对话大纲 / 摘要 ----
// 大纲是纯前端的：从消息里挑出用户提问，做成可点的目录。
// 「几十轮之后不知道聊到哪了」不需要模型来回答 —— 用户自己的问题就是最好的目录，
// 而且它零成本、即时、永远和当前消息一致。
const digestOpen = ref(false)
const digestBusy = ref(false)

// ---- 后台任务面板 ----
// 徽标要回答的是「现在还有东西在跑吗」，而面板可能一直没打开过，
// 所以数量单独轮询（20s，本地 sqlite 查询，成本可以忽略）。
// 面板自己按 2.5s 轮询明细，两者不共享定时器：面板关掉后徽标还得继续更新。
const jobsOpen = ref(false)
/**
 * 正在跑的后台任务。面板按 2.5s 拉自己的明细，这里这份只服务两个地方：
 * 工具栏徽标的数字，以及输入框上方那条「后台运行中」横条。
 *
 * 存整个列表而不只是数量：横条要显示「跑的是哪条命令、已经多久」，
 * 只留 count 的话横条只能喊一句「有任务在跑」，用户还是得点开面板才认得出是哪个。
 */
const runningJobList = ref<AIJobRow[]>([])
const runningJobs = computed(() => runningJobList.value.length)
/**
 * 全部最近任务（含已结束）：消息卡片要把 run_command 行从「后台任务 job_xxx」
 * 翻成「运行中 / 已结束 · 退出码 1」，只靠 running 那份不够——任务一结束
 * 整行就从列表里消失，卡片会一直停在最后一次看到的状态。
 */
const jobRows = ref<Map<string, AIJobRow>>(new Map())
/** jobRows 的版本号。Map 原地替换不会让 v-memo 失效，消息列表靠这个数字重渲染 */
const jobSeq = ref(0)
/** 面板要定位的任务 id：从消息卡片的「查看」进来时带上 */
const jobsFocus = ref('')
let jobsBadgeTimer: ReturnType<typeof setTimeout> | undefined
// 横条上的实时计时已搬进 AiJobsBar：父页不再持有 1Hz 的 ref，
// 否则每秒那次赋值会把整页模板（含侧栏与消息列表 props）重新 diff 一遍。

async function refreshJobBadge() {
  try {
    // 只取当前会话的任务：后台任务是在某次对话里让 AI 起的，切会话后不该
    // 还挂着别处的一串进程（既认不出，也容易误点终止）。徽标、横条、消息卡片
    // 三份状态都来自这次查询，过滤一次就全对齐了。
    const list = unwrap<AIJobRow[]>(await AIJobsList(activeId.value)) || []
    const map = new Map<string, AIJobRow>()
    for (const j of list) map.set(j.id, j)
    jobRows.value = map
    jobSeq.value++
    runningJobList.value = list
      .filter((j) => j.running)
      // 最近起的排最前：横条只放得下一条，用户关心的通常是刚点下去的那个
      .sort((a, b) => (Date.parse(b.startedAt) || 0) - (Date.parse(a.startedAt) || 0))
  } catch {
    // 徽标只是提示，查不到就保持上一次的结果，不打扰用户
  }
}

/** 消息卡片上的「查看」：开面板并定位到那条任务 */
function openJobsAt(id: string) {
  jobsFocus.value = id
  jobsOpen.value = true
  void refreshJobBadge()
}

// ---- 后台任务完成卡 ----
// 事件只负责「有一件事刚结束」；这张卡不再另存一份任务状态，
// 状态/命令/退出码都由事件带来，日志摘要异步补。刷新页面后卡片消失，
// 但通知中心和后台任务面板仍在，历史结果不会丢。
const jobDoneCards = ref<AIJobDoneEvent[]>([])
const currentJobDoneCards = computed(() => jobDoneCards.value.filter((c) => c.convId === activeId.value))
let offJobDone: (() => void) | null = null

function onJobDoneEvent(ev: any) {
  const data = (ev?.data ?? ev) as AIJobDoneEvent
  if (!data?.id) return
  void refreshJobBadge()
  if (!data.convId) return
  if (!jobDoneCards.value.some((x) => x.id === data.id)) {
    jobDoneCards.value = [data, ...jobDoneCards.value].slice(0, 6)
  }
  void fillJobDoneLogTail(data.id)
}

async function fillJobDoneLogTail(id: string) {
  try {
    const res = unwrap<{ output: string; truncated: boolean }>(await AIJobLog(id))
    const card = jobDoneCards.value.find((x) => x.id === id)
    if (card && !card.errMsg) card.logTail = (res?.output || '').trim().slice(-600)
  } catch (e) {
    logErr('ai:jobLogTail', e)
  }
}

function dismissJobDoneCard(id: string) {
  jobDoneCards.value = jobDoneCards.value.filter((x) => x.id !== id)
}

/**
 * 完成卡主按钮：把结果交回原会话，让 AI 接着做。
 * 与 continueGeneration 同款「借输入框」写法，send() 组装完会自己清空 input；
 * 用户正在打的草稿先收起来，send 取走触发词后立刻还回去。
 */
async function continueFromJob(card: AIJobDoneEvent) {
  const draft = input.value
  try {
    if (card.convId && card.convId !== activeId.value) await focusConv(card.convId)
    await nextTick()
    if (runOf(activeId.value)) {
      toast.error(t('aiSameConvRunning'))
      return
    }
    const status = card.status === 'failed'
      ? t('aiJobFailed')
      : card.status === 'killed'
        ? t('aiJobKilled')
        : t('aiJobDone')
    input.value = t('aiJobDonePrompt', { id: card.id, status, exit: card.exitCode, command: card.command })
    const sending = send()
    input.value = draft
    await sending
    dismissJobDoneCard(card.id)
  } catch (e) {
    input.value = draft
    reportError(e, 'AIPage.continueFromJob')
  }
}

/**
 * 轮询节奏跟着「有没有任务在跑」走：跑着的时候 3s（横条上的时长与「已经停了」都要跟得上），
 * 全空时 20s。用 setTimeout 自排而不是 setInterval：间隔要在每次查询后重算。
 */
function scheduleJobBadge() {
  if (jobsBadgeTimer) clearTimeout(jobsBadgeTimer)
  const delay = runningJobs.value ? 3000 : 20000
  jobsBadgeTimer = setTimeout(async () => {
    await refreshJobBadge()
    scheduleJobBadge()
  }, delay)
}

// 切会话要立刻丢掉旧会话的任务状态再重查：徽标/横条沿用上一个会话的数字，
// 哪怕只闪一帧，用户也会以为「我在 B 会话，怎么还有 A 的任务在跑」。
watch(activeId, () => {
  runningJobList.value = []
  jobRows.value = new Map()
  jobSeq.value++
  jobsFocus.value = ''
  void refreshJobBadge()
})

function toggleJobs() {
  jobsOpen.value = !jobsOpen.value
  if (jobsOpen.value) void refreshJobBadge()
}

// 两个浮层共用同一个右上角位置：同时打开时后开的会压在先开的上面，
// 用户点关闭关掉的是上面那个，下面那个还在——看起来像「关不掉」。
watch(digestOpen, (v) => {
  if (v) jobsOpen.value = false
})
watch(jobsOpen, (v) => {
  if (v) digestOpen.value = false
})
// 检查点时间线与上面两个浮层同位置互斥；打开时顺手重拉一次——
// 流式期间新产生的快照要到 done 之后才统一刷新，早一秒打开就早一秒看到。
watch(cpTimelineOpen, (v) => {
  if (v) {
    digestOpen.value = false
    jobsOpen.value = false
    if (activeId.value) void loadCheckpoints(activeId.value)
  }
})

const outlineItems = computed<OutlineItem[]>(() =>
  messages.value
    .filter((m) => m.role === 'user')
    .map((m) => {
      // 取第一行非空文本并压掉 markdown 记号：目录要能一眼扫完，
      // 不是把原消息再抄一遍。
      const line =
        (m.content || '')
          .split('\n')
          .map((l) => l.trim())
          .find((l) => l) || ''
      return { id: m.id, text: line.replace(/^[#>*\-\d.\s]+/, '').slice(0, 80) }
    })
    .filter((it) => it.text),
)

// 大纲里点一条：跳转本身归 AiMessageList（滚动容器在它手里），
// 跳成功才收起大纲——找不到那条消息（比如已被截断）时面板留在原地才有意义。
function jumpToMsg(id: string) {
  if (msgListRef.value?.jumpToMsg(id)) digestOpen.value = false
}

const activeConv = computed(() => conversations.value.find((c) => c.id === activeId.value) || null)
// 定时任务那条会话：消息列表要给每条用户消息标出执行时刻。
// 一个任务一条会话、每次执行往后追加，不标时间就分不清哪段回答属于哪一次运行。
const activeIsScheduled = computed(() => !!activeConv.value?.schedule_id)

// ---- 定时任务会话顶部的运行条 ----
//
// 一个定时空间里只有一条会话，用户点进来看到的是一段段问答，但「这个任务跑过几次、
// 上次什么时候、现在是不是正在跑」这三个问题，从消息流里读不出来。这条横条补上它，
// 顺手把「再跑一次 / 运行记录」搬到手指边——以前要么回定时任务页，要么点侧栏空间行。
const activeSchedSpace = computed(
  () => spaces.value.find((s) => s.id === (activeConv.value?.space_id || '')) || null,
)
const activeSchedTaskId = computed(() => (activeSchedSpace.value?.task_id || '').trim())
const schedTask = ref<ScheduledTask | null>(null)
const schedHistoryOpen = ref(false)
// 执行期步骤（来自 schedule:run-progress）。只记当前会话所属任务的，
// 别的任务在后台跑时不该在这条横条上串台。
const schedStep = ref('')
const schedStepArgs = ref('')
const schedTaskLoadedFor = ref('')

async function loadSchedTask() {
  const id = activeSchedTaskId.value
  if (!id) {
    schedTask.value = null
    schedTaskLoadedFor.value = ''
    return
  }
  if (schedTaskLoadedFor.value === id) return
  try {
    const list = unwrap<ScheduledTask[]>(await ListScheduledTasks()) ?? []
    schedTask.value = list.find((x) => x.id === id) || null
    schedTaskLoadedFor.value = id
  } catch (e) {
    // 任务列表读不到不影响看对话，横条降级成只有「运行记录」入口
    schedTask.value = null
    logErr('ai:loadSchedTask', e)
  }
}

// 切会话时重置步骤并重取任务快照：上一个任务的「正在读取文件」不该留在这一条上
watch(
  activeSchedTaskId,
  () => {
    schedStep.value = ''
    schedStepArgs.value = ''
    void loadSchedTask()
  },
  { immediate: true },
)

function runActiveSchedTask() {
  const sp = activeSchedSpace.value
  if (sp) void runTaskFromSpace(sp)
}

async function runDigest() {
  if (!activeId.value || digestBusy.value || runOf(activeId.value)) return
  digestBusy.value = true
  try {
    const text = unwrap<string>(await AISummarizeConversation(activeId.value))
    const i = conversations.value.findIndex((c) => c.id === activeId.value)
    // unwrap 的返回类型带 null（后端可能给空 data），而 summary 是非可空字符串
    if (i >= 0 && text) conversations.value[i].summary = text
  } catch (e) {
    reportError(e, 'AIPage.runDigest')
  } finally {
    digestBusy.value = false
  }
}

// ---- 导出 Markdown ----
// 导出当前任务的全部消息。工具调用只留「调了哪几个」一行：完整参数是执行细节，
// 复制出去给别人看时属于噪音，需要的话库里和界面上都还在。
function exportConvMarkdown() {
  const c = activeConv.value
  if (!c) return
  const lines: string[] = []
  lines.push(`# ${c.title || t('aiNewChat')}`, '')
  const meta: string[] = []
  if (c.updated_at) meta.push(`${t('aiUpdatedAt')}: ${c.updated_at}`)
  if (c.cwd) meta.push(`${t('aiCwdLabel')}: ${c.cwd}`)
  meta.push(`${t('aiMsgCount')}: ${messages.value.length}`)
  lines.push(`> ${meta.join(' · ')}`, '')
  if (c.summary) lines.push(`**${t('aiDigestTitle')}**`, '', c.summary, '')
  for (const m of messages.value) {
    const who = m.role === 'user' ? t('aiYou') : 'AI'
    const head = [who, m.model, m.created_at].filter(Boolean).join(' · ')
    lines.push(`## ${head}`, '')
    if (m.imgList?.length) lines.push(`*（${t('aiImgCount', { n: m.imgList.length })}）*`, '')
    lines.push((m.content || '').trim() || `_${t('aiExportEmpty')}_`, '')
    const tools = toolList(m)
    if (tools.length) {
      lines.push(`> ${t('aiToolCallsN', { n: tools.length })}: ${tools.map((x) => x.name).join(', ')}`, '')
    }
  }
  const stamp = (c.updated_at || '').slice(0, 10) || new Date().toISOString().slice(0, 10)
  downloadText(`${safeFileName(c.title || t('aiNewChat'))}-${stamp}.md`, lines.join('\n'), 'text/markdown')
  toast.success(t('aiExportMdOk'))
}

// ---- 会话改名 ----
//
// 自动生成的标题常常只是「大概意思」，用户想换成自己能记住的说法；而重生成
// 要再花一次模型调用（输入是整段对话），改两个字不该有这种代价。
// 底层 UpdateAIConversationMeta 一直都在（摘要压缩也在用它），此前只是没有对外入口。
//
// 做成行内编辑而不是弹窗：为一个短标题开一层模态框，输入成本比标题本身还高。
const renamingId = ref('')
const renameText = ref('')
const renameInput = ref<HTMLInputElement | null>(null)

function startRename(c: AIConversation) {
  renamingId.value = c.id
  renameText.value = c.title || ''
  // 等 input 渲染出来再聚焦并全选：不全选的话，用户得先手动删掉旧标题才能打新的。
  nextTick(() => focusRenameInput(renameInput.value))
}

// 聚焦并全选行内改名的输入框。
//
// 必须容错数组：v-for 里的字符串 ref 会被 Vue 收集成数组（哪怕同一时刻只渲染了一个），
// 直接 `ref.value?.focus()` 拿到的是 [input]，`.focus` 不存在 → nextTick 里抛 TypeError，
// 表现是「点了改名，输入框出来了但没有焦点，打字没反应」。
function focusRenameInput(r: unknown) {
  const el = (Array.isArray(r) ? r[0] : r) as HTMLInputElement | null
  el?.focus()
  el?.select()
}

function cancelRename() {
  renamingId.value = ''
  renameText.value = ''
}

/**
 * 提交改名。
 *
 * Enter 与 blur 都会走到这里（Enter 后输入框随即失焦），所以进函数先清 renamingId：
 * 第二次调用读到空 id 直接返回，避免同一份标题被提交两遍。
 */
async function commitRename(c: AIConversation) {
  const id = renamingId.value
  if (!id) return
  const title = renameText.value.trim()
  renamingId.value = ''
  // 没改或删空都当作放弃：后端会拒绝空标题，为「改到一半又不想改」弹个错误太吵。
  if (!title || title === (c.title || '')) return
  try {
    const saved = unwrap<string>(await AIRenameConversation(id, title))
    const i = conversations.value.findIndex((x) => x.id === id)
    if (i >= 0 && saved) conversations.value[i].title = saved
  } catch (e) {
    reportError(e, 'AIPage.commitRename')
    // 失败时拉回真实值：界面上的标题若停在用户改过的样子，会与库里不一致。
    await loadConversations()
  }
}

// 确保已拿到本地流式服务端口+令牌。
//
// refresh=true 用于服务重启（端口与令牌都会变）：清掉缓存重新取一次。
// 失败统一包成 name='AiStreamUnavailable' 的 Error，调用方据此提示去设置页，
// 而不是把「流式服务未启动」显示成通用操作失败。
async function ensureStreamInfo(refresh = false) {
  if (aiStreamPort.value && aiStreamToken.value && !refresh) return
  try {
    const info = unwrap<{ port: number; token: string }>(await AIStreamInfo())
    if (!info || !info.port || !info.token) throw new Error('empty stream info')
    aiStreamPort.value = info.port
    aiStreamToken.value = info.token
  } catch (e) {
    aiStreamPort.value = 0
    aiStreamToken.value = ''
    reportError(e, 'AIPage.ensureStreamInfo', { silent: true })
    const err = new Error(t('aiStreamServiceUnavailable'))
    err.name = 'AiStreamUnavailable'
    throw err
  }
}

// 单条回复的统计信息（耗时 / 首字延迟 / token 用量）。
// toolRounds 仍由流事件写入并落库（用量/排障要用），但 11-11 起不在界面展示轮数。
interface AIStreamStat {
  elapsedMs: number; firstTokenMs: number
  promptTokens: number; completionTokens: number; cachedTokens: number
  cost?: number; pricingMissed?: boolean; costUnknown?: boolean; toolRounds?: number
  profileMs?: number; contextMs?: number; buildMs?: number; compactMs?: number; traceIncomplete?: boolean
}
// messageId -> 统计。挂在消息对象上随消息一起渲染。
const statMap = reactive(new Map<string, AIStreamStat>())

// 只保留当前消息列表还在引用的统计缓存。
// statMap 只在流式收尾时写入（useAiRuns），此前没有任何清理：长驻进程里切换/删除
// 会话后，那些消息 id 的统计对象会一直留在 Map 里。与 pruneMessageBlocks 同生命周期：
// 换会话（messages 被整表替换）或删会话后调一次。
function pruneStatMap(list: { id: string }[]) {
  if (statMap.size === 0) return
  const alive = new Set(list.map((m) => m.id))
  for (const id of Array.from(statMap.keys())) {
    if (!alive.has(id)) statMap.delete(id)
  }
}

// 诊断页「内存」面板：AI 页面常驻缓存只导出条目数（不暴露数据本身）。
const offAiCacheProbe = registerAiCacheProbe(() => [
  { key: 'diagMemAiThumbs', entries: imgCache.length, bytes: imgCacheBytes },
  { key: 'diagMemAiMsgBlocks', entries: blockCacheStats().msgEntries },
  { key: 'diagMemAiLiveBlocks', entries: blockCacheStats().liveEntries },
  { key: 'diagMemAiStats', entries: statMap.size },
])

// 把统计渲染成一行小字。只展示有意义的项：
// 全耗时 + 首字延迟（用户能感知的等待）+ token 用量。
// 首字延迟为 0 说明是中断的回复（没等到首字），此时不展示该项。
function formatStat(stat: AIStreamStat): string {
  const parts: string[] = []
  // 耗时只在「本次会话刚生成」时才有（从库里读回来的消息没有），0 即隐藏
  if (stat.elapsedMs > 0) parts.push(t('aiStatElapsed', { ms: formatDuration(stat.elapsedMs) }))
  if (stat.firstTokenMs > 0) {
    parts.push(t('aiStatFirstToken', { ms: formatDuration(stat.firstTokenMs) }))
  }
  if (stat.promptTokens > 0 || stat.completionTokens > 0) {
    // 三段口径与状态栏 / 统计弹窗共用一处：未缓存输入 + 缓存 + 输出，
    // cached 已在 prompt 内，不能再加一遍。
    const seg = tokenSegments(stat.promptTokens, stat.completionTokens, stat.cachedTokens)
    parts.push(t('aiTokenSegments', {
      input: fmtTokens(seg.input), output: fmtTokens(seg.output),
      cached: fmtTokens(seg.cached), pct: seg.hitPct,
    }))
  }
  // 工具轮次不再展示（11-11 起）：和工具卡片摘要里的「N 轮」一起去掉，
  // 界面上不出现轮数。数据仍随流写入 statMap / 落库，用量统计要留着。
  // 费用由后端算（价目表只有 ai_pricing.go 一份）；「未计价/费用未知」由气泡尾部的
  // 费用行统一展示，这里不重复写。
  if (stat.cost && stat.cost > 0) parts.push(t('aiStatCost', { c: fmtCost(stat.cost) }))
  // 分段埋点只在真有压缩/组装时显示：正常一问一答不该被四个数字淹没。
  if (stat.profileMs || stat.buildMs || stat.compactMs) {
    parts.push(t('aiStatBreakdown', {
      p: formatDuration(stat.profileMs || 0),
      b: formatDuration(stat.buildMs || 0),
      c: formatDuration(stat.compactMs || 0),
    }))
  }
  return parts.join(' · ')
}

// 单条消息要显示的统计：优先用本次会话内存里的（含耗时/首字），
// 否则回落到消息自带的用量 —— 这样刷新页面或换会话回来，token 与缓存命中仍在。
function msgStat(m: AIMessage): AIStreamStat | null {
  const live = statMap.get(m.id)
  if (live) return live
  // 没有 token 用量就不显示这一行。工具轮次已不再展示，不能再当作「有内容」
  // 的依据：上游没回 usage（token 全 0）时会得到一条空白统计行。
  if (!m.prompt_tokens && !m.completion_tokens) return null
  return {
    elapsedMs: 0, firstTokenMs: 0,
    promptTokens: m.prompt_tokens || 0,
    completionTokens: m.completion_tokens || 0,
    cachedTokens: m.cached_tokens || 0,
    cost: m.cost || 0,
    pricingMissed: !!m.pricingMissed,
    costUnknown: !!m.costUnknown,
  }
}

// 毫秒 → 人类可读：<1s 用 ms，否则一位小数的秒
// 用时格式化：按量级分段，避免长任务一直堆「几百秒」不直观。
//   <1s   → 「540ms」（短暂任务，精确）
//   <1min → 「54s」（匹配截图「已处理 54s」）
//   <1h   → 「5m12s」（分:秒，实时每秒跳）
//   否则  → 「1h20m」
function formatDuration(ms: number): string {
  const totalSec = Math.max(0, Math.floor(ms / 1000))
  if (ms < 1000) return `${Math.max(0, Math.round(ms))}ms`
  if (totalSec < 60) return `${totalSec}s`
  const min = Math.floor(totalSec / 60)
  const sec = totalSec % 60
  if (min < 60) return `${min}m${sec.toString().padStart(2, '0')}s`
  const hr = Math.floor(min / 60)
  const mLeft = min % 60
  return `${hr}h${mLeft.toString().padStart(2, '0')}m`
}

// —— 流式状态机 ——
//
// send / 停止 / 运行中插入 / 收尾固化都在 useAiRuns 里（P4 从本文件搬出去，
// 原先占着下面七百多行）。runs 与 activeRun / streaming 留在这一页：模板与
// 输入框的 streaming 判断在 setup 阶段就要读它们，绕出去再传回来反而更绕。

const {
  send,
  stop,
  queueInjectText,
  pendingInjectsHere,
  rushInject,
  cancelInject,
  runIds,
  forgetRun,
} = useAiRuns({
  activeId, conversations, messages, runs, draftRunId,
  input, attachments, attachedFiles, mentions, lastMentions, pickedSkills, lastSkills, stripSkillTokens,
  hasKey, mode, permissionLevel: permLevel, worktreeEnabled, worktreeActive, worktreeBranch,
  pendingSpaceId, convCwd,
  // 消息条上「用哪个模型」显示：会话级选中型号优先（同一条档案下不同任务可以
  // 用不同型号），空则回落到档案自身的模型名。
  streamModelOf: () => convModel.value || aiProfiles.value.find((x) => x.id === aiActive.value)?.model || '',
  // 发给后端的是档案 id 而不是模型名：两个档案可以指向同一个 model 却配不同
  // 的网关 / Key / 系统提示，只传名字会丢掉「用的哪家」。
  profileIdOf: () => aiActive.value,
  planCards, statMap, setConvError, markConvRunning, markConvFinished,
  loadConversations, loadCheckpoints, refreshJobBadge,
  renderLiveBlocks, primeMessageBlocks, clearLiveCache,
  scrollToBottom, followBottom, scheduleMermaidScan,
  ensureStreamInfo, aiStreamPort, aiStreamToken,
  toast, t, openSettings: () => emit('open-settings', 'ai:model'), retryPending, pageActive, plusOpen,
})

// ---- 保活（KeepAlive）后的可见性 ----
// 本页被 App 的 KeepAlive 白名单留住：切到别的导航页时组件只是 deactivate，
// 正在进行的 fetch 流和已生成的文字都还在（以前是销毁 → onUnmounted 里 abort →
// 回答整段消失）。代价是用户在别的页看不到任何迹象，所以把状态外抛给侧栏：
// 生成中 = 转圈，已生成且用户还没回来 = 未读点。
// pageActive 的定义在文件前部：useAiRuns 的 deps 里要用它（见下方调用点）。
watch(streaming, (v) => { aiGenerating.value = v })

// 告诉后端「AI 页是不是在前台」。
//
// 为什么需要：完成通知的判定不能只看窗口焦点 —— 用户在 AI 页盯着回答生成时，
// 可能去点了一下别的应用（窗口失焦），按焦点判断就会往通知中心塞一条
// 「AI 回答已完成」，而他刚刚就看着这句话写完。后端逻辑见 services/ai/ai_stream.go。
//
// 失败无妨（后端是旧二进制时没有这个方法）：最坏退化成按窗口焦点判断的老行为。
function reportAIPageVisible(visible: boolean) {
  try {
    const p = SetAIPageVisible(visible)
    if (p && typeof p.catch === 'function') p.catch(() => undefined)
  } catch {
    // 绑定不存在（应用未重启）时忽略
  }
}

// 侧栏列表首次加载完成的标志：onActivated 在 KeepAlive 首次挂载时也会跑一次，
// 那一次还没数据、也由 onMounted 负责，不能重复拉。
let listsLoadedOnce = false

// 切去别的导航页前记住消息区滚动位置。KeepAlive 只保住组件实例：onActivated 会
// 重拉会话列表，conversations.value 整体替换会让列表 DOM 重建、scrollTop 归零，
// 长回答读到一半再回来就得重新往下翻。会话 id 一并记下：若在 AI 页内切过会话，
// 旧位置对新会话没有意义，就不恢复。
let savedMsgScrollTop = 0
let savedMsgConvId = ''
// 切回时静默补侧栏数据，但短时间内重复切页不重拉：两次 IPC + 整个列表重建是
// 「切过去顿一下」的主要来源，侧栏快照在 10s 内陈旧用户几乎无感。
let lastListRefreshAt = 0

onActivated(() => {
  pageActive.value = true
  // Esc 监听跟着「页面是否在前台」一起挂/摘：切走时若只翻转 pageActive 而把
  // 监听留在 document 上，用户在别的页面按 Esc 会把后台这轮生成停掉。
  // 同函数重复 add 会被浏览器去重（首次挂载时 onMounted 已加过一次）。
  document.addEventListener('keydown', onGlobalKeydown)
  aiFinishedUnread.value = false
  // 回来时正看着的那条就算「已经看过了」：它的点是在别的页面期间攒下来的
  if (activeId.value) delete convRunState.value[activeId.value]
  reportAIPageVisible(true)
  // 侧栏是「进页面那一刻」的快照。定时任务在后端无头执行、空间在后端被认领/改名，
  // 两条路都不经过本页——切回来若不重拉，用户看到的就是旧快照：空间还挂着老名字
  // （早期那版叫「定时任务」）、刚跑出来的任务也不在空间里。
  let convReload: Promise<void> | undefined
  const now = Date.now()
  if (listsLoadedOnce && now - lastListRefreshAt > 10_000) {
    lastListRefreshAt = now
    convReload = loadConversations()
    void loadSpaces()
    // 技能清单跟着一起补：去设置页改了技能、或往技能目录里拷了新目录再切回来，
    // 不重拉的话 / 弹层与 + 面板展示的都是切走前的旧快照。一次目录扫描，成本可忽略。
    void loadSkills()
  }

  if (streamingHere.value) {
    // 回来时停在原位会看不到后面生成的内容：流式期间一直是贴底的，直接拉到底
    nextTick(scrollToBottom)
  } else if (savedMsgConvId && savedMsgConvId === activeId.value && savedMsgScrollTop > 0) {
    // 必须等列表重拉完成再恢复：重拉会整体替换 conversations、重建列表 DOM，
    // 提前写 scrollTop 只是写在旧节点上，新节点挂上后照样归零。
    const restoreScroll = () => nextTick(() => {
      const el = msgListRef.value?.areaEl()
      if (el) el.scrollTop = savedMsgScrollTop
    })
    if (convReload) void convReload.then(restoreScroll)
    else restoreScroll()
  }
})
onDeactivated(() => {
  pageActive.value = false
  // 切页立刻摘掉全局 Esc：后台生成不能因为用户在别的页面按 Esc 被中止。
  // 注意别在这里关预览/收面板——回来时 onActivated 只重挂监听，不做状态还原。
  document.removeEventListener('keydown', onGlobalKeydown)
  // 例外：拦截规则弹框是 Teleport 到 body 的，KeepAlive 只挪组件自身的 DOM，
  // 落在 body 里的遮罩不会跟着走——不关掉就会飘到别的页面上。
  rulesOpen.value = false
  reportAIPageVisible(false)
  // 记住位置供 onActivated 还原；流式期间由 scrollToBottom 接管，不用记。
  savedMsgConvId = activeId.value
  savedMsgScrollTop = streamingHere.value ? 0 : (msgListRef.value?.areaEl()?.scrollTop ?? 0)
})

async function copy(text: string) {
  // 统一入口见 utils/clipboard：navigator.clipboard 在 WebView2 里要么被静默拒绝，
  // 要么（execCommand 兜底）返回 true 但其实没写进去——两种都会让用户看到「已复制」的假象。
  const ok = await copyToClipboard(text ?? '')
  if (ok) {
    toast.success(t('copied'))
  } else {
    toast.error(t('copyFailed'))
  }
}

// —— 代码块按钮（复制 / html 预览）——
// 按钮在 v-html 里（DOMPurify 放行 button），无法直接绑 Vue 事件，
// 故在消息区做事件委托。
function onMsgClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (!target) return

  // 流程图工具栏：看源码 / 折叠。状态挂在容器属性上（见 utils/mermaidMarkdown.ts），
  // 这里只做事件委托，真正的翻转逻辑与按钮文案都在 utils 里。
  if (handleMermaidToolbarClick(target, mermaidLabels())) return
  // 渲染失败的提示框：点一下重试。失败态记在容器属性上（同源码不重复尝试），
  // 而 AI 页在 KeepAlive 里 DOM 不会重建，不给这个入口就只能刷新整个应用。
  const mmErr = target.closest?.('.md-mermaid-err') as HTMLElement | null
  if (mmErr) {
    const wrap = mmErr.closest('.md-mermaid') as HTMLElement | null
    if (wrap) {
      delete wrap.dataset.mermaidFailed
      renderMermaidIn(wrap)
    }
    return
  }
  // 表格表头点击排序（v-html 真实 DOM，原生事件委托）
  const th = target.closest?.('.md-th-sortable') as HTMLElement | null
  if (th) { sortTableByColumn(th); return }

  // html 代码块的「预览」：取源码塞进沙箱 iframe（见模板里的 ai-html-preview）
  const runBtn = target.closest?.('[data-md-run]') as HTMLElement | null
  if (runBtn) {
    const code = runBtn.closest('.md-code')?.querySelector('code')?.textContent ?? ''
    if (code.trim()) {
      // 没有 <!doctype> / <html> 的片段也当成整页渲染：浏览器本来就会补全
      openHtmlPreview(code)
    }
    return
  }
  // 「内嵌渲染」：把 html / svg 组件直接画在消息里（可再点收起）。
  // 历史消息走 toggle；流式期间的块每帧都在重建，插进去的 iframe 下一帧就被
  // v-html 抹掉——那种情况直接给全屏预览，看到的总是同一个东西。
  const embedBtn = target.closest?.('[data-md-embed]') as HTMLElement | null
  if (embedBtn) {
    const src = embedBtn.closest('.md-code')?.querySelector('code')?.textContent ?? ''
    if (!src.trim()) return
    if (embedBtn.closest('.ai-msg')) toggleHtmlEmbed(embedBtn, src)
    else openHtmlPreview(src)
    return
  }

  const btn = target.closest?.('[data-md-copy]') as HTMLElement | null
  if (!btn) return
  const wrap = btn.closest?.('.md-code') as HTMLElement | null
  const code = wrap?.querySelector('code')?.textContent ?? ''
  if (!code) return
  copy(code)
  // 按钮短暂显示「已复制」反馈
  btn.classList.add('copied')
  btn.setAttribute('aria-label', t('copied'))
  window.setTimeout(() => {
    btn.classList.remove('copied')
    btn.setAttribute('aria-label', t('copyCode'))
  }, 1200)
}

// —— HTML 预览（沙箱 iframe，全屏遮罩）——
// sandbox 里绝对不能带 allow-same-origin：那样 iframe 与宿主同源，
// 里面的脚本就能拿到 QuickDock 的 window 与 Wails 运行时。允许 scripts /
// modals（示例页常用 alert）/ forms 就够了，opaque origin 下它连相对路径都取不到。
const htmlPreview = ref('')
// 模型给的原文：全屏预览的 srcdoc 要带主题（见 withEmbedTheme），切主题时得
// 从原文重拼，否则会把注入的 <style> 一层层叠上去。
let htmlPreviewRaw = ''

function openHtmlPreview(src: string) {
  // 没有 <!doctype> / <html> 的片段也当成整页渲染：浏览器本来就会补全
  htmlPreviewRaw = src
  htmlPreview.value = withEmbedTheme(src)
}

function closeHtmlPreview() {
  htmlPreview.value = ''
  htmlPreviewRaw = ''
}

// —— 内嵌页面的主题 ——
//
// iframe 是 opaque origin 的独立文档（sandbox 里故意不给 allow-same-origin），既读不到
// 宿主的 CSS 变量，也拿不到任何样式。而模型写的 html 里颜色是字面值——深色主题下
// 一张 `background:#fff` 的页面铺在消息区里就是一块刺眼的白板。
//
// 所以主题只能由宿主「注入」：拼 srcdoc 时把当前主题的关键色以 `--qd-*` 形式前置一段
// <style>，并让技能文档要求模型一律用这些变量写样式（见
// services/ai/builtin_skills/visualization/SKILL.md 的 html 段）。
// 切换主题时按原始源码重拼一次 srcdoc，内嵌页跟着变。
function embedThemeStyle(): string {
  // 只从宿主真实计算样式取 token 值：不再写死成对的深/浅色兜底（R4），
  // style.css 两套主题已保证每个变量都有定义。
  const v = (n: string) => getComputedStyle(document.documentElement).getPropertyValue(n).trim()
  const dark = document.documentElement.getAttribute('data-theme') !== 'light'
  return (
    '<style>:root{' +
    `color-scheme:${dark ? 'dark' : 'light'};` +
    `--qd-bg:${v('--color-bg-primary')};` +
    `--qd-card:${v('--color-bg-secondary')};` +
    `--qd-raised:${v('--color-bg-tertiary')};` +
    `--qd-text:${v('--color-text-primary')};` +
    `--qd-sub:${v('--color-text-secondary')};` +
    `--qd-muted:${v('--color-text-muted')};` +
    `--qd-line:${v('--color-border')};` +
    `--qd-accent:${v('--color-accent')};` +
    `--qd-success:${v('--color-success')};` +
    `--qd-warning:${v('--color-warning')};` +
    `--qd-danger:${v('--color-danger')};` +
    '}' +
    // 页面垫底：这段插在 </head> 之前，即排在模型自己的 <style> 之后，同特异性
    // （body = 0,0,1）时后者胜——模型昨天写的 `body{background:#fff}` 也会被扳回来。
    // 模型用 class / 内联 style 写死的分支救不了，那些只能靠技能文档要求用变量。
    'html,body{background:var(--qd-bg);color:var(--qd-text);}' +
    '</style>'
  )
}

/** 把主题样式塞进文档，且**不能破坏 DOCTYPE**（跑到 doctype 前面会触发怪异模式） */
function withEmbedTheme(src: string): string {
  const style = embedThemeStyle()
  const headEnd = src.search(/<\/head\s*>/i)
  if (headEnd >= 0) return src.slice(0, headEnd) + style + src.slice(headEnd)
  const doctype = /^\s*<!doctype[^>]*>/i.exec(src)
  if (doctype) return src.slice(0, doctype[0].length) + style + src.slice(doctype[0].length)
  return style + src
}

/** 主题切换后让已铺开的内嵌页与全屏预览重新取色（srcdoc 换了才重载） */
function refreshEmbedTheme() {
  for (const f of Array.from(document.querySelectorAll<HTMLIFrameElement>('.md-embed-frame'))) {
    const src = f.dataset.embedSrc
    if (src) f.setAttribute('srcdoc', withEmbedTheme(src))
  }
  if (htmlPreviewRaw) htmlPreview.value = withEmbedTheme(htmlPreviewRaw)
}

// 主题名是响应式的（useThemeName 自己挂 MutationObserver），这里只跟着重拼 iframe。
// 重载会丢内嵌页里的交互状态，但切主题是低频动作，换来的是不再有半白半黑的页面。
watch(useThemeName(), () => refreshEmbedTheme())

// —— 内嵌渲染（画中画 iframe）——
//
// 直接 DOM 插入而不是响应式状态：内嵌框挂在 v-html 块的后面，走响应式就得让
// 「哪个块展开了」进入渲染依赖，长会话每开一个内嵌框都会把 v-memo 打穿。
// 与 flashMsg 同一取舍——展开状态是临时的，重渲染（切语言、统计到账）丢了
// 就收起，按钮还在，再点一次就好。srcdoc 走 attribute 赋值，浏览器自己转义。
function toggleHtmlEmbed(btn: HTMLElement, src: string) {
  const code = btn.closest('.md-code') as HTMLElement | null
  if (!code) return
  const existing = code.nextElementSibling
  if (existing && existing.classList.contains('md-embed-frame')) {
    existing.remove()
    btn.classList.remove('is-open')
    delete code.dataset.embedShown
    // 用户主动收起的块不再自动铺开：自动渲染只能是「省一次点击」，
    // 不能变成「收不掉的弹窗」。
    code.dataset.embedClosed = '1'
    return
  }
  const frame = document.createElement('iframe')
  frame.className = 'md-embed-frame'
  // 与全屏预览同一套 sandbox：绝不能给 allow-same-origin
  frame.setAttribute('sandbox', 'allow-scripts allow-modals allow-forms')
  frame.setAttribute('srcdoc', withEmbedTheme(src))
  // 原文留在 dataset 上：切主题要用它重拼，不能拿带 <style> 的 srcdoc 再拼一次
  frame.dataset.embedSrc = src
  frame.setAttribute('title', t('aiEmbedRender'))
  code.after(frame)
  btn.classList.add('is-open')
  // 铺开以后源码默认收起（CSS 里按这个属性隐藏 <pre>）：一个整页 html 动辄
  // 两百行，图在上面、源码在下面刷屏，等于没有渲染。点按钮收起后源码原样回来。
  code.dataset.embedShown = '1'
}

// —— html / svg 代码块自动内嵌渲染 ——
//
// 模型的「可视化」交付物本身就是一张画好的图（整页 html 或一段 svg），
// 再让用户点一次按钮等于把成品藏在代码块里。所以回答一落定就自动铺开。
//
// 只认「像整页/整图」的块（见 looksLikeWidget）：三五行示例代码铺成 480px
// 的空框只是挡路。流式期间的块每帧被 v-html 重建，插进去的 iframe 下一帧就
// 没了，所以跳过——这一轮结束时会再扫一次。
function looksLikeWidget(src: string): boolean {
  if (src.length < 300) return false
  return /<(?:!doctype|html|body|svg|style)\b/i.test(src)
}

function autoEmbedWidgets(root: HTMLElement | null) {
  if (!root) return
  for (const code of Array.from(root.querySelectorAll<HTMLElement>('.md-code'))) {
    if (code.dataset.embedShown === '1' || code.dataset.embedClosed === '1') continue
    const btn = code.querySelector<HTMLElement>('[data-md-embed]')
    if (!btn) continue
    const msg = code.closest('.ai-msg')
    if (!msg || msg.classList.contains('streaming')) continue
    const src = code.querySelector('code')?.textContent ?? ''
    if (!looksLikeWidget(src)) continue
    toggleHtmlEmbed(btn, src)
  }
}

// —— 右键：把流程图 / 公式复制成图片 ——
// 原生右键菜单只能「复制」成文本（复制到的是 LaTeX 源码或 SVG 标签），
// 而这类内容的去向通常是文档或聊天框——那里需要一张图。
interface CtxTarget {
  el: HTMLElement
  kind: 'mermaid' | 'math' | 'code'
}
const ctxTarget = ref<CtxTarget | null>(null)
const ctxMenu = useFloatMenu({ placement: 'right-start', offset: 4 })

function onMsgContextMenu(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (!target) return
  // 只认已经画出来的图和公式：未渲染的 mermaid 只是一段源码，走原生菜单更合适
  const mmd = target.closest('.md-mermaid[data-mermaid-done="1"]') as HTMLElement | null
  const math = mmd ? null : (target.closest('.md-math') as HTMLElement | null)
  // 普通代码块（.md-code）：右键也能「复制为图片」，与图/公式体验统一
  const code = mmd || math ? null : (target.closest('.md-code') as HTMLElement | null)
  const el = mmd || math || code
  if (!el) return
  // 折叠状态的图尺寸是 0（内容 display:none），转图会得到空图 —— 先展开再弹菜单。
  // 右键本身就意味着「我要对这张图做点什么」，展开是符合预期的，也不留后遗症。
  if (mmd?.hasAttribute('data-mermaid-folded')) setMermaidFolded(mmd, false, mermaidLabels())
  // 源码视图下 SVG 也是 display:none，「复制为图片」会截到代码块而不是图。
  // 与折叠态同样处理：右键即代表要对图操作，自动切到图形视图。
  if (mmd?.hasAttribute('data-mermaid-src')) setMermaidSourceMode(mmd, false, mermaidLabels())
  e.preventDefault()
  ctxTarget.value = { el, kind: mmd ? 'mermaid' : math ? 'math' : 'code' }
  ctxMenu.showAt(e.clientX, e.clientY)
}

function closeCtxMenu() {
  ctxMenu.hide()
  ctxTarget.value = null
}

async function ctxCopyImage() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  try {
    const ok = await copyElementAsImage(t0.el)
    if (ok) toast.success(t('aiCopyImageOk'))
    else toast.error(t('aiCopyImageFail'))
  } catch {
    toast.error(t('aiCopyImageFail'))
  }
}

function ctxCopySource() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  let code = ''
  if (t0.kind === 'math') {
    // 公式源码存在渲染外层 span 的 data-tex（见 utils/mathMarkdown.ts renderMath）
    code = t0.el.dataset.tex || ''
  } else {
    // 渲染成功后 DOM 里只剩 SVG，源码在 data-mermaid-code 上（见 utils/mermaidMarkdown.ts）
    code = t0.el.dataset.mermaidCode || t0.el.querySelector('.md-mermaid-src code')?.textContent || ''
  }
  if (code) copy(code)
}

async function ctxDownloadSvg() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  const xml = serializeMermaidSvg(t0.el)
  if (!xml) { toast.error(t('aiDownloadFail')); return }
  downloadBlob(new Blob([xml], { type: 'image/svg+xml;charset=utf-8' }), 'diagram.svg')
  toast.success(t('aiDownloadOk', { name: 'diagram.svg' }))
}

async function ctxDownloadPng() {
  const t0 = ctxTarget.value
  closeCtxMenu()
  if (!t0) return
  const svg = t0.el.querySelector('.md-mermaid-svg svg') as SVGSVGElement | null
  if (!svg) { toast.error(t('aiDownloadFail')); return }
  const blob = await svgToPngBlob(svg, resolveBackground(t0.el))
  if (blob) {
    downloadBlob(blob, 'diagram.png')
    toast.success(t('aiDownloadOk', { name: 'diagram.png' }))
  } else {
    toast.error(t('aiDownloadFail'))
  }
}

// —— 划词（选择文本）复制 ——
const selPop = reactive({ text: '' })
// floating-ui：跟随选区矩形，选区上方显示，放不下自动翻到下方，靠边自动内收
const selCtx = useFloatMenu({ placement: 'top', offset: 8 })

function hideSelPop() {
  selCtx.hide()
  selPop.text = ''
}

function checkSelection() {
  const sel = window.getSelection()
  if (!sel || sel.isCollapsed || sel.rangeCount === 0) { hideSelPop(); return }
  const text = sel.toString().trim()
  if (!text) { hideSelPop(); return }
  const range = sel.getRangeAt(0)
  const container = msgListRef.value?.areaEl() || null
  if (!container || !container.contains(range.commonAncestorContainer)) { hideSelPop(); return }
  selPop.text = text
  selCtx.showRect(range.getBoundingClientRect())
}

function onMsgMouseUp() {
  // mouseup 时选区尚未定稿，推到下一轮任务再判。
  setTimeout(checkSelection, 0)
}

async function copySelection() {
  const text = selPop.text
  hideSelPop()
  const sel = window.getSelection()
  if (sel) sel.removeAllRanges()
  await copy(text)
}

// 笔记 ↔ AI：AI 回复转存为笔记树里的一篇文档（与剪贴板「存为笔记」一致）。
// 之前写的是「快捷笔记」（独立窗口那一份），主界面看不到，所以表现为「转存没生效」。
function noteTitleOf(text: string, max = 30): string {
  const line = (text || '').split('\n').map(s => s.trim()).find(Boolean) || ''
  return line.length > max ? line.slice(0, max) + '…' : (line || t('aiSaveToNote'))
}

// 委托共享沉淀层：标题仍用 noteTitleOf 提取，写入/toast/徽标刷新统一由 useSaveAs 负责。
// 消息列表里的「另存为」按钮已经直接调 sa.open（含 convId/messageId），这里是兼容入口。
/**
 * 产物条上的「在编辑器中打开」：交给内置编辑器窗口（独立标签 + 目录上下文）。
 * 与 openArtifactInPanel 并存而不是替换——看一眼用面板，要改一片用窗口。
 */
async function openArtifactInEditor(a: AIArtifact) {
  try {
    unwrap(await EditorOpenWindow([a.path]))
  } catch (e) {
    reportError(e, 'ai.openArtifactInEditor')
    toast.error(t('openInEditorFail'))
  }
}

/** AI 写文件后的逐块处理：把那次改动的 diff 交给编辑器窗口 */
async function openAiDiffInEditor(payload: { path: string; diff: string }) {
  try {
    unwrap(await EditorOpenAiDiff(payload.path, payload.diff))
  } catch (e) {
    reportError(e, 'ai.openAiDiffInEditor')
    toast.error(t('openInEditorFail'))
  }
}

function saveAsNote(content: string) {
  if (!content || !content.trim()) return
  void sa.saveToNote({ content: content.trim(), title: noteTitleOf(content) })
}

function onDocMouseDown(e: MouseEvent) {
  // 这个监听挂在 document 的捕获阶段（见 onMounted），会先于目标元素执行：
  // 菜单上的 @mousedown.stop 只挡冒泡，挡不住这里。所以必须自己判断命中区域，
  // 否则点菜单项时 closeCtxMenu() 先把菜单卸载，click 就派发不到了。
  const target = e.target as Node | null
  const menu = document.querySelector('.ai-ctx')
  const inMenu = !!(menu && target && menu.contains(target))
  const pop = document.querySelector('.ai-sel-copy')
  const inPop = !!(pop && target && pop.contains(target))
  if (ctxTarget.value && !inMenu) closeCtxMenu()
  if (!inPop) hideSelPop()
}

// 图片全屏查看器：缩略图点击放大。放组件级状态而非每条消息各自持有，
// 同一时刻最多预览一张图；点遮罩 / Esc 关闭，点图不关（防误触）。
const imgViewer = ref<AIMsgImage | null>(null)
// 全屏看原图：imgList 里只留 400px 缩略图，原图按需读盘、关闭即释放，
// 否则点开一张 10MB 的图就让它常驻到下次切会话。
const imgViewerFull = ref('')
let imgViewerGen = 0
function openImgViewer(img: AIMsgImage) {
  imgViewer.value = img
  imgViewerFull.value = ''
  touchImgCache(img)
  if (!img.path) return // 本次会话新发的图，imgList 里就是原图
  const gen = ++imgViewerGen
  const path = img.path
  void (async () => {
    try {
      const d = unwrap<string>(await AILoadImage(path))
      // 期间用户又点了别的图 / 关了查看器：丢弃这次结果
      if (gen === imgViewerGen && imgViewer.value === img) imgViewerFull.value = d || ''
    } catch { /* 读不到就退回缩略图 */ }
  })()
}
function closeImgViewer() {
  imgViewerGen++
  imgViewer.value = null
  imgViewerFull.value = ''
}
function onGlobalKeydown(e: KeyboardEvent) {
  // 兜底：监听已被 onDeactivated 摘掉，但只要处理函数被别处调用（或摘挂时序有缝），
  // 都不能在非前台状态下抢按键——那会把后台生成停掉。
  if (!pageActive.value) return
  // Ctrl+Shift(B)：开合右侧面板（与常见 AI 工作台同快捷键）
  if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'b') {
    e.preventDefault()
    toggleSidePanel()
    return
  }
  if (e.key !== 'Escape') return
  // 输入法正在组词时 Esc 是「取消候选」，不是「停止任务」。
  // 中文用户按 Esc 收候选框的瞬间把跑了几分钟的回答掐掉，代价远大于收益；
  // keyCode 229 是部分 IME（Chrome + 微软拼音）在 keydown 里给的值，
  // isComposing 在部分场景下是 false，两个都得判。
  const composing = e.isComposing || e.keyCode === 229
  // 顺序不能反：先关最上层的东西，都关完了才轮到停任务——
  // 否则「Esc 关预览」会顺手把正在生成的回答停掉。
  if (imgViewer.value) closeImgViewer()
  else if (htmlPreview.value) closeHtmlPreview()
  else if (ctxTarget.value) closeCtxMenu()
  // 后台任务 / 大纲是覆盖在消息区上的浮层，Esc 的第一语义是「收起浮层」。
  // 漏掉这两个时，生成中打开面板按 Esc 会直接把这一轮停掉——面板还开着，
  // 用户想收的只是面板，代价却是丢掉一段已经跑了很久的回答。
  else if (jobsOpen.value) { jobsOpen.value = false; jobsFocus.value = '' }
  else if (digestOpen.value) digestOpen.value = false
  else if (!composing && streamingHere.value) stop()
}

// ---- 通知中心深链定位 ----
// AI 通知的 refId 是会话 id（res.ConvID）：点通知要切到那一条会话，而不是停在
// 上次看的那条。会话列表在 onMounted 里异步拉，故先补一次再找。
async function focusConv(id: string) {
  let conv = conversations.value.find(c => c.id === id)
  if (!conv) { await loadConversations(); conv = conversations.value.find(c => c.id === id) }
  // 会话已被删除：静默忽略，不弹 toast、不落到空白会话
  if (!conv) return
  // 侧栏搜索会把目标过滤掉，切过去也看不见它，先清掉
  if (convQuery.value) convQuery.value = ''
  const spaceId = (conv.space_id || '').trim()
  // 空间可能是这次运行才建的：侧栏快照里还没有它，展开也无处可展。先补一次。
  if (spaceId && !spaces.value.some((s) => s.id === spaceId)) await loadSpaces()
  // 定时任务的会话挂在专属空间下：只切会话的话，侧栏空间折叠着，看上去像「进到任务、
  // 没进到空间」。先把它所属空间展开并亮一下，再切会话。
  revealSpace(spaceId, { flash: true })
  await selectConv(id)
}

// 定时任务页「打开任务空间」的落点：目标不是会话而是任务 id。
// 空间与任务是 1:1（按 ai_spaces.task_id 唯一），找到就展开 + 高亮。
// 这里不自动切会话——用户是来看这个空间里都跑了些什么，切走当前对话反而跳戏。
async function focusTaskSpace(taskId: string) {
  let sp = spaces.value.find((s) => (s.task_id || '') === taskId)
  if (!sp) {
    // 空间可能是刚建的（定时任务页那条列表比侧栏快照新）
    await loadSpaces()
    sp = spaces.value.find((s) => (s.task_id || '') === taskId)
  }
  if (!sp) {
    // 任务还在、空间却没有：早期版本建空间失败，或用户手动删了空间。
    // 不在这里补建——下次执行会自己建；补建要走 Go 侧一条 RPC，为一次跳转不值当。
    toast.error(t('aiSpaceNotFound'))
    return
  }
  if (convQuery.value) convQuery.value = ''
  revealSpace(sp.id, { flash: true })
}

// 挂载恢复的让路标志：深链 / 注入文本 / 新建任务这些「显式指令」一旦认领了页面
// （都有明确目的地），挂载时的「恢复上次会话」就不该再抢。三个 consume 函数在
// setup 阶段的 immediate watch 就可能执行，所以声明必须在它们之前。
let mountClaimed = false

function consumePendingTarget() {
  const p = pendingTarget.value
  if (!p || p.page !== 'ai' || !p.target) return
  const raw = p.target
  // 取走即清空：AI 页被 KeepAlive 保活，留着会在切走再回来时重复切到旧会话
  pendingTarget.value = null
  mountClaimed = true
  // `task:<id>` = 打开某个定时任务的空间（见 App.vue 的 ai:open-space）；
  // `new:...` = 命令面板「AI 新会话」，清出空白任务等用户发第一条消息时才建会话；
  // 其余都是会话 id。前缀由 App.vue / 命令面板拼，这里只负责拆。
  if (raw.startsWith('task:')) {
    void focusTaskSpace(raw.slice(5))
    return
  }
  if (raw.startsWith('new:')) {
    beginBlankTask()
    return
  }
  void focusConv(raw)
}
watch(pendingTarget, consumePendingTarget, { immediate: true })
// 双重兜底：immediate 那次若撞上会话列表未就绪，挂载后再补一次（已消费则是 no-op）
onMounted(consumePendingTarget)

// 外部页面（日志查看器、技能页等）送来的文本：开一条空白任务，把文本填进主输入框等用户发送。
// 不直接 send——文本只是起点，用户往往要先补一句上下文或确认内容。
//
// 文本里的 `@skill:名字` 要转成行内胶囊：技能页「创建技能」跳过来时带的是
// `@skill:skill-creator`，如果只写进纯文本，看到的就是一串字，跟用户自己从
// + 面板选出来的胶囊长得不一样（而且发送时也不会进 pickedSkills）。
function parseAskSkillTokens(text: string): { text: string; names: string[] } {
  const names: string[] = []
  const cleaned = text.replace(/(^|\s)@skill:([^\s@]+)/g, (_all, lead: string, raw: string) => {
    names.push(raw)
    return lead
  })
  return { text: cleaned.replace(/[ \t]{2,}/g, ' ').trim(), names }
}

// 文案里写的是别名 skill-creator，磁盘上的技能目录叫 skill_creator：
// 允许下划线/连字符互认，但胶囊必须用真名，否则后端按名字找不到技能。
function resolveSkillName(raw: string): string | null {
  const q = raw.toLowerCase()
  return skills.value.find((s) =>
    s.name.toLowerCase() === q || s.name.replace(/_/g, '-').toLowerCase() === q,
  )?.name || null
}

function consumePendingAskText() {
  const p = pendingAskText.value
  if (!p) return
  // 取走即清：AI 页被 KeepAlive 保活，留着会在切走再回来时重复注入。
  pendingAskText.value = null
  mountClaimed = true
  beginBlankTask()
  const autoSend = !!p.autoSend
  const { text, names } = parseAskSkillTokens(p.text)
  void (async () => {
    // 技能清单是首次打 / 时才懒加载的；注入带技能名的文本时先补拉，否则别名认不出来。
    if (names.length && !skills.value.length) await loadSkills()
    // 等落地页的 hero 输入框挂载好再写入并聚焦（与 openNewTask / fillHeroTip 同口径）。
    await nextTick()
    input.value = text
    await nextTick()
    heroRef.value?.focus()
    for (const raw of names) {
      const name = resolveSkillName(raw)
      if (name) heroRef.value?.insertSkill(name)
    }
    // 命令面板兜底：用户回车的意图就是「发出去」，填完直接发送，不再等一次确认。
    // send() 组装消息时会自己取走 input.value；保持焦点在会话区即可。
    if (autoSend) await send()
  })()
}
watch(pendingAskText, consumePendingAskText, { immediate: true })
// immediate 那次若发生在挂载前（heroRef 还没就位），挂载后再补一次消费；
// 已消费则是 no-op。保活时 watch 一直活着，这条只在首次挂载时兜底。
onMounted(consumePendingAskText)

// 总览「新建 AI 任务」：只开一条空白任务、聚焦输入框，不填任何内容。
// 不复用 pendingAskText 是因为那条带着「把文本填进输入框」的语义。
function consumeNewAiTask() {
  if (!pendingNewAiTask.value) return
  pendingNewAiTask.value = false
  mountClaimed = true
  beginBlankTask()
  void nextTick(() => heroRef.value?.focus())
}
watch(pendingNewAiTask, consumeNewAiTask, { immediate: true })
onMounted(consumeNewAiTask)

// —— 恢复上次打开的会话 ——
//
// AI 页重启后总是落在落地页（activeId 是内存状态，重启即空），用户得自己去侧栏
// 把刚才那条对话翻出来。这里把「最后在看的会话 id」存进 localStorage：
//   - 写侧：watch(activeId)，进入任何会话就更新。点「新建任务」清空 activeId
//     **不算**——那只是暂时离开，下次打开仍应回到最后在看的对话。
//   - 读侧：主 onMounted 里会话/空间列表就绪后恢复。深链（通知/定时任务页）、
//     面板兜底注入、总览「新建 AI 任务」这类显式指令已认领页面时让路；
//     会话已被删除时 focusConv 静默忽略，自然落到空态落地页。
const LAST_CONV_KEY = 'quickdock.ai.lastConv'
watch(activeId, (v) => {
  if (v) writeStored(LAST_CONV_KEY, v)
})
function restoreLastConv() {
  if (mountClaimed || activeId.value) return
  // 读侧按约定留在调用点：默认值与校验口径由这里决定（存的是会话 id 原文）
  let saved = ''
  try { saved = (localStorage.getItem(LAST_CONV_KEY) || '').trim() } catch { /* 存储被禁就当没有 */ }
  if (saved) void focusConv(saved)
}

onMounted(async () => {
  // KeepAlive 首次挂载也会走 onActivated，但那条路依赖 App.vue 的包裹结构；
  // 这里显式再置一次，保证「一进来就停在 AI 页」这个事实后端一定知道。
  reportAIPageVisible(true)
  // 预热编辑器 chunk：CM 核心 + 封装是动态 import 的，第一次开文件时才下载会明显
  // 卡一下「执行中」。空闲时先取回来，等真点开产物就只剩挂载耗时。
  window.setTimeout(() => { void import('../utils/aiCodeEditor').catch(() => { /* 预热失败无所谓，点开时会重试 */ }) }, 1200)
  await loadProfiles()
  await Promise.all([loadConversations(), loadSpaces()])
  listsLoadedOnce = true
  // 后台任务徽标：进页面先对一次（可能有上一次会话留下的任务还在跑），
  // 之后按「有没有任务在跑」自适应轮询（见 scheduleJobBadge）。
  // 面板打开时它自己按 2.5s 轮询明细，两者互不依赖。
  void refreshJobBadge()
  scheduleJobBadge()
  // 会话/空间目录此时已就绪：首次探测 git 分支（effectiveDir 的 watch 已在其定义处
  // 建立，见「新建空间」声明之后的注释）。这里只跑一次首探，后续变化由那条 watch 接管。
  loadGitBranch()
  // 恢复上次打开的会话（无显式指令认领页面时）：列表已就绪，focusConv 不会再补拉
  restoreLastConv()

  // 仅保留标题同步：这条事件只由「手动改名 / 重生成标题」触发（新会话的创建走 SSE 的
  // conv 事件）。以前这里还有一句 `activeId.value = data.id`，于是重命名侧栏里
  // 任意一条任务都会把当前任务切过去，而消息并没有跟着重载 —— 高亮换了一条、
  // 内容还是上一条，接着发消息就发进了另一条任务里。
  Events.On('ai:conv', (ev: any) => {
    const data = ev?.data
    if (!data) return
    if (data.title !== undefined) {
      const idx = conversations.value.findIndex((c) => c.id === data.id)
      if (idx >= 0) conversations.value[idx].title = data.title
      else loadConversations()
    }
    // 星标 / 摘要同样回写本地：后端是同一次调用改的，若不跟着刷，
    // 侧栏分组与摘要卡片会停在旧值，直到下次整表刷新。
    {
      const idx = conversations.value.findIndex((c) => c.id === data.id)
      if (idx >= 0) {
        if (data.starred !== undefined) conversations.value[idx].starred = !!data.starred
        if (data.summary !== undefined) conversations.value[idx].summary = String(data.summary)
        // 别的窗口把这条会话看过了，本窗口跟着消点（AIMarkConversationRead 发）。
        if (data.unread !== undefined) conversations.value[idx].unread = !!data.unread
      }
    }
  })
  // 设置在 SettingsModal 中保存配置后刷新下拉列表
  Events.On('ai:profiles-updated', loadProfiles)
  // 记忆整理的用量：后端已把这次调用的 token 并进那条回复的库行，这里同步加上
  // 本地那份——状态栏胶囊是按 messages 求和的（见 statusPills）。
  // 只认当前会话与那条消息：后台整理可能在任何时候跑完，切走的会话不该被改。
  offMemoryUsage = Events.On('ai:memory-usage', (ev: any) => {
    const d = (ev?.data ?? ev) as {
      convId?: string; messageId?: string
      prompt?: number; completion?: number; cached?: number
    }
    if (!d || String(d.convId || '') !== activeId.value || !d.messageId) return
    const m = messages.value.find((x) => x.id === d.messageId)
    if (!m) return
    m.prompt_tokens = (Number(m.prompt_tokens) || 0) + (Number(d.prompt) || 0)
    m.completion_tokens = (Number(m.completion_tokens) || 0) + (Number(d.completion) || 0)
    m.cached_tokens = (Number(m.cached_tokens) || 0) + (Number(d.cached) || 0)
  })
  // 后台任务结束：通知只负责叫人回来，这条事件把结果投回原会话的完成卡。
  offJobDone = Events.On('ai:job-done', onJobDoneEvent)
  // 定时任务在 Go 侧无头跑完：它不走 SSE，ai:conv 事件收不到（执行用的是 nullSink），
  // 所以新的空间/会话必须靠这条事件主动拉一次，否则侧栏一直停在进页面时的快照。
  offScheduleRunUpdated = Events.On('schedule:run-updated', (ev: any) => {
    void loadConversations()
    void loadSpaces()
    // 定时任务是「一个任务一条会话、每次执行往后追加一轮」：用户正看着这条时，
    // 事件来了必须把这轮新消息拉进来，否则界面一动不动，看上去像没执行成功。
    const p = (ev?.data ?? ev) as { convId?: string; taskId?: string }
    // 空间行上的运行按钮由这条事件宣告结束（后端四种收尾都会发）。
    const tid = String(p?.taskId || '').trim()
    if (tid) {
      clearSpaceRunning(tid)
      // 跑完了：顶部横条的「正在读取文件…」要收回去，并把「上次运行」换成新的时间
      if (tid === activeSchedTaskId.value) {
        schedStep.value = ''
        schedStepArgs.value = ''
        schedTaskLoadedFor.value = ''
        void loadSchedTask()
      }
    }
    const convId = String(p?.convId || '').trim()
    if (!convId || convId !== activeId.value) return
    const conv = conversations.value.find((c) => c.id === convId)
    if (conv?.unread) {
      conv.unread = false
      void AIMarkConversationRead(convId).catch((e) => logErr('ai:markRead', e))
    }
    // 正在流式时不重拉：本地这份比库里新，覆盖会闪一下再回来。
    // 拉完跟着走到底（followBottom 内部会尊重「用户已上滑」的状态，不抢滚动）。
    if (!aiGenerating.value) void loadMessages(convId).then(() => followBottom())
  })
  // 定时任务执行期的工具步骤：定时执行没有 SSE 连接，光有收尾事件的话，
  // 用户点完「运行」到出结果之间十来分钟什么都看不见——不知道它在读文件、
  // 在跑命令，还是已经卡住了。这条只更新顶部横条上的那行字。
  offScheduleRunProgress = Events.On('schedule:run-progress', (ev: any) => {
    const p = (ev?.data ?? ev) as { taskId?: string; tool?: string; args?: string }
    const tid = String(p?.taskId || '').trim()
    if (!tid || tid !== activeSchedTaskId.value) return
    schedStep.value = String(p?.tool || '')
    schedStepArgs.value = String(p?.args || '')
    // 「有步骤在推」本身就是真在跑的证据：空间行按钮先切过去，不必等 RPC 回包
    markSpaceRunning(tid)
  })
  // 点击浮层之外时收起右键菜单 / 划词复制浮层；命中区域判断在 onDocMouseDown 内
  document.addEventListener('mousedown', onDocMouseDown, true)
  // 图片查看器的 Esc 关闭（capture 不必要，普通冒泡即可；避免干扰输入框内 Esc 行为的判断）
  document.addEventListener('keydown', onGlobalKeydown)

})

onUnmounted(() => {
  // 遮罩几何的 ResizeObserver 跟着组件收，别对已卸载的元素继续量。
  convSkeletonRO?.disconnect()
  convSkeletonRO = null
  // 上膛的 3 秒定时器要跟着组件一起收：否则它会对着已卸载的 ref 赋值。
  disarmScratch()
  Events.Off('ai:conv')
  Events.Off('ai:profiles-updated')
  offScheduleRunUpdated?.(); offScheduleRunUpdated = null
  offScheduleRunProgress?.(); offScheduleRunProgress = null
  offMemoryUsage?.(); offMemoryUsage = null
  offJobDone?.(); offJobDone = null
  offAiCacheProbe()
  document.removeEventListener('mousedown', onDocMouseDown, true)
  document.removeEventListener('keydown', onGlobalKeydown)
  // 这里的 abort 现在只会在「应用退出」时跑到：切到别的导航页是 deactivate，
  // 组件还活着，流照常继续（见下方 onActivated / onDeactivated）。
  for (const r of runs.value) {
    r.ctrl?.abort()
    if (r.flushTimer) clearTimeout(r.flushTimer)
  }
  if (msgSearchTimer) { clearTimeout(msgSearchTimer); msgSearchTimer = undefined }
  if (jobsBadgeTimer) { clearTimeout(jobsBadgeTimer); jobsBadgeTimer = undefined }
  aiGenerating.value = false
  aiFinishedUnread.value = false
  reportAIPageVisible(false)
})
</script>

<template>
  <div class="ai-page">
    <!-- 左侧会话列表 -->
    <AiConversationSidebar
      v-model:conv-query="convQuery"
      v-model:starred-open="starredOpen"
      v-model:msg-hits-open="msgHitsOpen"
      v-model:tasks-open="tasksOpen"
      v-model:tasks-expanded="tasksExpanded"
      v-model:spaces-open="spacesOpen"
      v-model:spaces-expanded="spacesExpanded"
      v-model:rename-text="renameText"
      v-model:space-name-text="spaceNameText"
      :conversations="conversations"
      :spaces="spaces"
      :active-id="activeId"
      :run-state="convRunState"
      :starred-convs="starredConvs"
      :msg-hits="msgHits"
      :msg-hits-loading="msgHitsLoading"
      :task-conversations="taskConversations"
      :shown-task-conversations="shownTaskConversations"
      :shown-spaces="shownSpaces"
      :visible-spaces="visibleSpaces"
      :expanded-space-tasks="expandedSpaceTasks"
      :flash-space-id="flashSpaceId"
      :space-run-busy="spaceRunBusy"
      :run-space-task="runTaskFromSpace"
      :total-matched="totalMatched"
      :renaming-id="renamingId"
      :renaming-space-id="renamingSpaceId"
      :fold-tasks="FOLD_TASKS"
      :fold-spaces="FOLD_SPACES"
      :fold-space-tasks="FOLD_SPACE_TASKS"
      :open-new-task="openNewTask"
      :select-conv="selectConv"
      :conv-dir="convDir"
      :open-dir="openDir"
      :copy-path="copyPath"
      :mode-icon="modeIcon"
      :toggle-star="toggleStar"
      :del-conv="delConv"
      :del-space="delSpace"
      :new-task-in-space="newTaskInSpace"
      :start-rename="startRename"
      :cancel-rename="cancelRename"
      :commit-rename="commitRename"
      :start-rename-space="startRenameSpace"
      :cancel-rename-space="cancelRenameSpace"
      :commit-rename-space="commitRenameSpace"
      :is-space-expanded="isSpaceExpanded"
      :toggle-space="toggleSpace"
      :space-tasks-shown="spaceTasksShown"
      :toggle-space-tasks="toggleSpaceTasks"
      :on-enter-send="onEnterSend"
      :fmt-tokens="fmtTokens"
      :has-more="hasMoreConv"
      :loading-more="loadingMoreConv"
      :load-more="loadMoreConversations"
    />

    <!-- 右侧聊天区 -->
    <section ref="aiMainRef" class="ai-main">
      <!-- 工具栏只在「进入对话」后出现：落地页（点导航进来、还没发消息/选会话）
           顶部不该挂一条空工具栏，尤其那个点了也没有 run 可看的轨迹入口。
           isNewTask 在发首条消息、选中历史会话或开始流式时立刻转 false，工具栏随即出现。 -->
      <AiToolbar
        v-if="!isNewTask"
        v-model:digest-open="digestOpen"
        v-model:cp-open="cpTimelineOpen"
        :conv-cwd="convCwd"
        :cwd-label="cwdLabel"
        :active-id="activeId"
        :active-conv="activeConv"
        :star-busy="starBusy"
        :side-open="sideOpen"
        :jobs-open="jobsOpen"
        :running-jobs="runningJobs"
        :running-job-started-at="runningJobList[0]?.startedAt || ''"
        :trace-label="traceLabel"
        :trace-state="traceState"
        :child-task-count="childTaskCount"
        :can-clean-scratch="!!convCwd"
        :scratch-armed="scratchArmed"
        @open-cwd="openCwd"
        @regen-title="regenTitle"
        @toggle-star="toggleStar"
        @export-md="exportConvMarkdown"
        @toggle-side="toggleSidePanel"
        @toggle-jobs="toggleJobs"
        @open-trace="openTrace('trace')"
        @open-children="openTrace('children')"
        @clean-scratch="cleanScratch"
      />

      <!-- 后台任务面板：与大纲面板同一套浮层，挂在 .ai-main 上（相对定位）。 -->
      <AiJobsPanel
        v-if="jobsOpen"
        :open="jobsOpen"
        :conv-id="activeId"
        :focus="jobsFocus"
        @close="jobsOpen = false; jobsFocus = ''"
        @changed="refreshJobBadge"
      />

      <!-- 大纲 / 摘要：绝对定位挂在 .ai-main 上（它已是 position: relative）。
           不做成模态框——它只是「翻一下聊到哪了」，看完点目录里的一条就该跳过去。 -->
      <AiDigestPanel
        v-if="digestOpen && activeId"
        :summary="activeConv?.summary || ''"
        :busy="digestBusy"
        :streaming="streamingHere"
        :outline="outlineItems"
        @close="digestOpen = false"
        @run="runDigest"
        @jump="jumpToMsg"
      />

      <!-- 检查点时间线：本会话的编辑回滚点按步排列，点一条回滚到它之前。
           与大纲面板同一形态（.ai-main 上的绝对定位浮层），不是模态框。 -->
      <AiCheckpointTimeline
        v-if="cpTimelineOpen && activeId"
        :checkpoints="checkpoints"
        :has-cwd="!!convCwd"
        :diffs="cpDiffs"
        :diff-loading="cpDiffLoading"
        @close="cpTimelineOpen = false"
        @restore="restoreCheckpoint"
        @inspect="inspectCheckpoint"
      />

      <!-- 落地页错误横条：pageError 此前只传给「已进入会话」才渲染的 AiMessageList，
           落地页拉档案/会话失败时没有任何可见提示。这里补顶部横条 + 重试。 -->
      <div v-if="isNewTask && pageError" class="ai-landing-error" role="alert">
        <span class="ai-landing-error-text">{{ friendlyAiError(pageError, t) }}</span>
        <button class="ai-landing-error-retry" @click="retryPageLoad">{{ t('aiRetry') }}</button>
      </div>

      <!-- 空间列表拉取失败：不清空已有空间，就地给一条带重试的提示。 -->
      <div v-if="spacesFailed" class="ai-landing-error" role="alert">
        <span class="ai-landing-error-text">{{ t('loadFailed') }}</span>
        <button class="ai-landing-error-retry" @click="retrySpaces">{{ t('aiRetry') }}</button>
      </div>

      <!-- 空态落地页：新建任务不走弹窗，直接在这一页选空间/提问，提示词从输入框
           左侧的 + 面板取。空间随首条请求落库；标题下面直接是输入框，没有模式排。 -->
      <AiHero
        v-if="isNewTask"
        ref="heroRef"
        v-model:url-draft="urlDraft"
        v-model:input="input"
        v-model:new-task-space="newTaskSpace"
        v-model:ai-active="aiActive"
        :url-input-open="urlInputOpen"
        :attachments="attachments"
        :mentions="mentions"
        :attached-files="attachedFiles"
        :mention-open="mentionOpen"
        :mention-items="mentionItems"
        :mention-idx="mentionIdx"
        :has-key="hasKey"
        :spaces="spaces"
        :new-space="NEW_SPACE"
        :new-task-dir="newTaskDir"
        :ai-profiles="aiProfiles"
        :allow-file-image="allowFileImage"
        :allow-url-image="allowUrlImage"
        :git-repo="gitRepo"
        :git-branch="gitBranch"
        :out-hint="newTaskOutHint"
        :hero-tips="heroTips"
        :plus-open="plusOpen"
        :skills="skills"
        :connectors="connectors"
        :prompts="prompts"
        :picked-skills="pickedSkills"
        :files="convFiles"
        :cwd-files="cwdMentionFiles"
        :picked-files="pickedFilePaths"
        :slash-open="slashOpen && !plusOpen"
        :slash-items="slashItems"
        :slash-idx="slashIdx"
        :can-send="canSendText"
        :permission-level="permLevel"
        :worktree-active="worktreeActive"
        :worktree-path="worktreePath"
        :worktree-branch="worktreeBranch || gitBranch"
        :worktree-enabled="worktreeEnabled"
        :worktree-branches="worktreeBranches"
        :worktree-branch-open="worktreeBranchOpen"
        @update:worktree-enabled="onWorktreeToggle"
        @toggle-worktree-branch="toggleWorktreeBranch"
        @pick-worktree-branch="pickWorktreeBranch"
        @remove-worktree="removeWorktree"
        @model-change="onModelChange"
        @pick-model="onModelPick"
        @change-permission="onChangePermission"
        @key="onHeroKey"
        @send="heroSend"
        @paste="onPasteWithDocs"
        @drop="onDropWithDocs"
        @confirm-url="confirmUrlImage"
        @remove-attachment="removeAttachment"
        @remove-attached-file="removeAttachedFile"
        @remove-mention="removeMention"
        @pick-mention="pickMention"
        @pick-dir="pickNewTaskDir"
        @open-file-picker="openFilePicker"
        @toggle-url="toggleUrlInput"
        @fill-tip="fillHeroTip"
        @shuffle-tips="shuffleHeroTips"
        @open-settings="emit('open-settings', 'ai:model')"
        @toggle-plus="togglePlus"
        @pick-skill="onPickSkill"
        @pick-prompt="onPickPrompt"
        @pick-file="onPickFile"
        @pick-local-file="pickAttachedFiles"
        @manage-prompts="managePrompts"
        @update:skills="onSkillsChange"
        @toggle-connector="toggleConnector"
        @install-skill="installSkill"
        @manage-connectors="manageConnectors"
      />

      <template v-else>
      <!-- 定时任务空间：顶上一条运行条。任务名、上次运行、当前步骤、再跑一次，
           都收在一条细带里——消息流本身分不出「跑过几次」和「现在在不在跑」。 -->
      <AiSchedRunBar
        v-if="activeIsScheduled && activeSchedTaskId"
        :task-name="schedTask?.name || activeConv?.title || ''"
        :busy="spaceRunBusy.includes(activeSchedTaskId)"
        :step="schedStep"
        :step-args="schedStepArgs"
        :last-run="schedTask?.lastRun || ''"
        :last-status="schedTask?.lastStatus || ''"
        :task-gone="!schedTask && schedTaskLoadedFor === activeSchedTaskId"
        @run-now="runActiveSchedTask"
        @open-history="schedHistoryOpen = true"
      />
      <!-- 消息区 -->
      <!-- 本轮实时用时状态条：计时自己走（见 AiRoundBar），父组件不再持有
           每 200ms 变一次的值——否则一次跳动就要重渲染整页。 -->
      <AiRoundBar
        v-if="streamingHere && activeRun"
        :key="activeRun.rid"
        :started-at="activeRun.startedAt"
      />
      <AiMessageList
        ref="msgListRef"
        :has-key="hasKey"
        :messages="messages"
        :stat-map="statMap"
        :locale="locale"
        :mode="mode"
        :runs="runs"
        :active-id="activeId"
        :switching="msgSwitching"
        :draft-run-id="draftRunId"
        :error-msg="errorMsg"
        :can-retry="canRetry"
        :render-block="renderBlock"
        :render-message-blocks="renderMessageBlocks"
        :msg-stat="msgStat"
        :format-stat="formatStat"
        :cp-for-call="cpForCall"
        :cp-version="checkpoints.length"
        :img-version="imgVersion"
        :job-rows="jobRows"
        :job-seq="jobSeq"
        :sched-times="activeIsScheduled"
        :can-load-earlier="hasMoreEarlier"
        :loading-earlier="loadingEarlier"
        :dock-clarify-ids="dockClarifyIds"
        :load-earlier="loadEarlierMessages"
        @need-images="loadVisibleImages"
        @continue="continueGeneration"
        @open-settings="emit('open-settings', 'ai:model')"
        @open-artifact="openArtifactInPanel"
        @open-artifact-in-editor="openArtifactInEditor"
        @open-img="openImgViewer"
        @retry-img="retryImage"
        @img-url-failed="markUrlImageFailed"
        @focus-approval="focusApproval"
        @copy="copy"
        @save-note="saveAsNote"
        @restore-checkpoint="restoreCheckpoint"
        @open-jobs="openJobsAt"
        @open-in-editor="openAiDiffInEditor"
        @run-plan="runPlan"
        @plan-approve="(m) => planDecision(m, 'approve')"
        @plan-revise="(m, item) => planDecision(m, 'revise', item)"
        @plan-skip="(m, item) => planDecision(m, 'skip', item)"
        @clarify-answer="answerClarify"
        @clarify-skip="onClarifySkip"
        @open-usage="openMessageUsage"
        @fork="forkConv"
        @retry="retryFromError"
        @msg-click="onMsgClick"
        @msg-mouseup="onMsgMouseUp"
        @msg-contextmenu="onMsgContextMenu"
      ></AiMessageList>

      <!-- 会话切换遮罩：消息区淡出的同时盖一层骨架色块，形态照着聊天气泡
           （左右交错），让长会话加载期间不露空白、也不像卡死。z-index 低于
           划词浮层(50)/右键菜单(700)——那些是「当前会话」的交互，切换中不出现。
           opacity 过渡与消息区同步收尾。 -->
      <Transition name="fade">
        <div v-if="msgSwitching" class="ai-conv-loading" :style="convLoadingStyle" aria-hidden="true">
          <div class="ai-conv-skeleton">
            <div class="ai-conv-sk-row right"><span class="ai-conv-sk-bubble sm"></span></div>
            <div class="ai-conv-sk-row"><span class="ai-conv-sk-bubble lg"></span></div>
            <div class="ai-conv-sk-row"><span class="ai-conv-sk-bubble md"></span></div>
            <div class="ai-conv-sk-row right"><span class="ai-conv-sk-bubble md"></span></div>
            <div class="ai-conv-sk-row"><span class="ai-conv-sk-bubble lg"></span></div>
            <div class="ai-conv-sk-row"><span class="ai-conv-sk-bubble sm"></span></div>
          </div>
        </div>
      </Transition>

      <!-- 「回到底部」按钮由 AiMessageList 自己渲染：它跟着消息容器的滚动状态走，
           放在父组件里要靠事件回传，反而多一层状态。 -->

      <!-- 划词复制浮层（Teleport 到 body，floating-ui 负责定位与防溢出） -->
      <Teleport to="body">
        <button
          v-if="selCtx?.visible.value"
          class="ai-sel-copy"
          :ref="el => (selCtx.floatingRef.value = el as HTMLElement | null)"
          :style="selCtx.floatingStyles.value"
          @click="copySelection"
          @mousedown.stop
        >
          <Copy :size="12" /> {{ t('copySelection') }}
        </button>
      </Teleport>

      <!-- 流程图 / 公式的右键菜单：原生菜单只能复制成文本，这里要的是「一张图」 -->
      <Teleport to="body">
        <div
          v-if="ctxMenu?.visible.value"
          class="ai-ctx"
          :ref="el => (ctxMenu.floatingRef.value = el as HTMLElement | null)"
          :style="ctxMenu.floatingStyles.value"
          @mousedown.stop
          @contextmenu.prevent
        >
          <button class="ai-ctx-item" @click="ctxCopyImage">
            <ImageIcon :size="13" /> {{ t('aiCopyImage') }}
          </button>
          <button v-if="ctxTarget?.kind === 'mermaid' || ctxTarget?.kind === 'math'" class="ai-ctx-item" @click="ctxCopySource">
            <Copy :size="13" /> {{ t('aiCopySource') }}
          </button>
          <template v-if="ctxTarget?.kind === 'mermaid'">
            <button class="ai-ctx-item" @click="ctxDownloadPng">
              <Download :size="13" /> {{ t('aiDownloadPng') }}
            </button>
            <button class="ai-ctx-item" @click="ctxDownloadSvg">
              <Download :size="13" /> {{ t('aiDownloadSvg') }}
            </button>
          </template>
        </div>
      </Teleport>

      <!-- html 代码块预览：sandbox 无 allow-same-origin，脚本跑在自己的不透明源里 -->
      <Teleport to="body">
        <div v-if="htmlPreview" class="ai-html-preview" @click.self="closeHtmlPreview">
          <div class="ai-html-preview-box">
            <div class="ai-html-preview-bar">
              <span class="ai-html-preview-title">{{ t('aiPreviewTitle') }}</span>
              <button class="qd-btn qd-btn-sm" @click="copy(htmlPreviewRaw)">
                <Copy :size="12" /> {{ t('copyCode') }}
              </button>
              <button class="qd-icon-btn" :title="t('close')" @click="closeHtmlPreview">
                <X :size="12" />
              </button>
            </div>
            <iframe
              class="ai-html-preview-frame"
              :srcdoc="htmlPreview"
              sandbox="allow-scripts allow-modals allow-forms allow-popups"
              referrerpolicy="no-referrer"
              title="preview"
            ></iframe>
          </div>
        </div>
      </Teleport>

      <!-- 输入停靠区：审批卡以浮层盖在输入框上。
           不做成流内元素有两个原因：① 会话在这期间是停住的，按钮滚出视野就等于卡死；
           ② 待审时输入框本来就不可用，直接盖上去既省地方，也让「现在只能做这个选择」
           一目了然。z-index 高于 composer 内的 @ 补全 / + 面板，避免被它们压住。 -->
      <div class="ai-dock">
        <AiApprovalBar
          v-if="pendingApproval && streamingHere"
          ref="approvalBarRef"
          class="ai-dock-approve"
          :call="pendingApproval"
          :count="pendingApprovalCount"
          @allow="(p) => pendingApproval && approveTool(pendingApproval, 'allow', false, p.skipEdits, undefined, p.command)"
          @remember="(skip: number[]) => pendingApproval && approveTool(pendingApproval, 'allow', true, skip)"
          @remember-always="rememberGrantAndAllow(pendingApproval)"
          @deny="(note) => pendingApproval && approveTool(pendingApproval, 'deny', false, [], note)"
          @timeout="onApprovalTimeout"
          @revoke="revokeApprovalGrant"
          @jump-tool="jumpApprovalTool"
          @open-rules="rulesOpen = true"
        />

        <!-- 后台任务横条：贴在输入框正上方。
             为什么放这里：后台任务最常见的用法就是「让它在后台跑着，我继续问别的」，
             而它一旦跑起来，除了工具栏那个小终端图标就没别的地方能看见——用户会以为
             服务没起来。这条横条把它放到视线落点上：跑的是哪条命令、跑了多久、一共几个。
             点开就是后台任务面板（日志 / 终止都在那里）。
             计时由 AiJobsBar 自持，父页只传列表、不跟着每秒重渲染。 -->
        <AiJobsBar :jobs="runningJobList" :active="pageActive" @toggle="toggleJobs" />

        <!-- 后台任务完成卡：任务结束和对话轮次无关，靠 ai:job-done 事件投回原会话。
             放在输入框上方而不是消息列表里——它不是一条新发言，是一个待处理的结果。 -->
        <AiJobDoneCard
          v-for="card in currentJobDoneCards"
          :key="card.id"
          :job="card"
          @continue="continueFromJob(card)"
          @open-log="openJobsAt(card.id)"
          @dismiss="dismissJobDoneCard(card.id)"
        />

        <!-- 等待插入的消息：后端回执（inject_ack）之前这句话谁都还没看到，
             必须有这个落点——否则用户会以为没发出去，然后连按几次回车。 -->
        <div v-if="pendingInjectsHere.length" class="ai-inject-queue">
          <div v-for="p in pendingInjectsHere" :key="p.id" class="ai-inject-item">
            <span class="ai-inject-dot" />
            <span class="ai-inject-text" :title="p.text">{{ p.text }}</span>
            <span class="ai-inject-hint">{{ t('aiInjectWaiting') }}</span>
            <!-- 不等模型写完手上的这段：一句话打断，让它马上接这句话。 -->
            <button
              class="ai-inject-rush"
              :disabled="p.rushed"
              :title="t('aiInjectSendNowTip')"
              @click="rushInject(p)"
            >{{ p.rushed ? t('aiInjectRushing') : t('aiInjectSendNow') }}</button>
            <!-- 撤回：话退回输入框，可改完再发。已发送（在后端队列里）的也允许点，
                 由 cancelInject 去请后端摘除；摘不掉会提示「已被接走」。 -->
            <button
              class="ai-inject-cancel"
              :title="t('aiInjectCancelTip')"
              @click="cancelInject(p)"
            >{{ t('aiInjectCancel') }}</button>
          </div>
        </div>

        <!-- 待答澄清卡：浮在输入框正上方，等用户点选/补充。
             它悬在这里的理由现在更硬：这一轮真的停住了（工具在等回答），
             卡片就是「怎么继续」的唯一入口，不该跟着历史被滚走。
             审批待决时让位（那期间会话整体停住，两套按钮同时出现分不清先点哪个）。 -->
        <!-- 外面这层 div 不是多余：AiClarifyCard 的根是 v-for 的 fragment，
             父组件的 scoped 类挂不到它的各个根节点上，宽度/间距必须由这层兜住。 -->
        <div v-if="clarifyDockVisible" class="ai-dock-clarify">
          <AiClarifyCard
            :calls="dockClarifyCalls"
            :answered="false"
            @answer="answerClarify"
            @skip="onClarifySkip"
          />
        </div>

        <!-- 输入区 -->
        <!-- 这里不再有一排「解释/翻译/总结/审阅」的 chip：它们和提示词库里的内置条目
             是同一批东西，两处都摆着只会让人不知道点哪个。提示词统一从输入框左侧的
             + 面板取（见 AiPlusPanel），用户自己加的也走同一条路。 -->

        <AiComposer
        ref="composerRef"
        v-model:input="input"
        v-model:url-draft="urlDraft"
        v-model:ai-active="aiActive"
        :active-model="convModel"
        :ai-profiles="aiProfiles"
        :hooks="aiHooks"
        :ctx-percent="ctxPercent"
        :ctx-detail="ctxDetail"
        @open-ctx="ctxOpen = true"
        :attachments="attachments"
        :url-input-open="urlInputOpen"
        :mentions="mentions"
        :attached-files="attachedFiles"
        :mention-open="mentionOpen"
        :mention-items="mentionItems"
        :mention-idx="mentionIdx"
        :has-key="hasKey"
        :streaming="streamingHere"
        :allow-file-image="allowFileImage"
        :allow-url-image="allowUrlImage"
        :git-repo="gitRepo"
        :git-branch="gitBranch"
        :plus-open="plusOpen"
        :skills="skills"
        :connectors="connectors"
        :prompts="prompts"
        :picked-skills="pickedSkills"
        :files="convFiles"
        :cwd-files="cwdMentionFiles"
        :picked-files="pickedFilePaths"
        :slash-open="slashOpen && !plusOpen"
        :slash-items="slashItems"
        :slash-idx="slashIdx"
        :can-send="canSendText"
        :permission-level="permLevel"
        :worktree-active="worktreeActive"
        :worktree-path="worktreePath"
        :worktree-branch="worktreeBranch || gitBranch"
        :worktree-enabled="worktreeEnabled"
        :worktree-branches="worktreeBranches"
        :worktree-branch-open="worktreeBranchOpen"
        @update:worktree-enabled="onWorktreeToggle"
        @toggle-worktree-branch="toggleWorktreeBranch"
        @pick-worktree-branch="pickWorktreeBranch"
        @remove-worktree="removeWorktree"
        @change-permission="onChangePermission"
        @model-change="onModelChange"
        @pick-model="onModelPick"
        @approve-hooks="approveHooks"
        @edit-hooks="hooksEditorOpen = true"
        @remove-attachment="removeAttachment"
        @remove-attached-file="removeAttachedFile"
        @confirm-url="confirmUrlImage"
        @remove-mention="removeMention"
        @pick-mention="pickMention"
        @composer-key="onComposerKey($event, send)"
        @send="send"
        @stop="stop"
        @paste="onPasteWithDocs"
        @drop="onDropWithDocs"
        @open-file-picker="openFilePicker"
        @toggle-url="toggleUrlInput"
        @toggle-plus="togglePlus"
        @pick-skill="onPickSkill"
        @pick-prompt="onPickPrompt"
        @pick-file="onPickFile"
        @pick-local-file="pickAttachedFiles"
        @manage-prompts="managePrompts"
        @update:skills="onSkillsChange"
        @toggle-connector="toggleConnector"
        @install-skill="installSkill"
        @manage-connectors="manageConnectors"
        />

        <!-- 钩子编辑：由 Composer 的批准条 / 常驻小按钮触发；保存后重读 AIGetHooks -->
        <HooksEditorDialog
          v-if="hooksEditorOpen"
          :model-value="true"
          :cwd="convCwd"
          :hooks="aiHooks"
          @update:model-value="hooksEditorOpen = false"
          @saved="onHooksSaved"
        />

        <!-- 固定免责声明：贴在整个输入停靠区的最下方，不随消息滚动。
             放在 Composer 之后而非其圆角框内——框内是输入区，塞一行静态文字会
             挤占输入空间、看起来也像可编辑内容的一部分。与输入框同宽居中。 -->
        <!-- 新任务页：免责声明（没有对话内容，放状态栏没有意义）。
             对话页：输入框下方的会话状态栏，常驻显示。 -->
        <div v-if="!activeId" class="ai-disclaimer">{{ t('aiDisclaimer') }}</div>
        <div v-else-if="convStatus" class="ai-status-bar">
          <button class="ai-status-pill" :title="t('aiSStatOpenTip')" @click="openStats('session')">
            {{ statusPills.session }}
          </button>
          <button class="ai-status-pill" :title="t('aiSessionPillTip')" @click="openStats('tokens')">
            {{ statusPills.tokens }}
          </button>
          <button v-if="ctxPercent > 0" class="ai-status-pill" :title="t('aiCtxOpenTip')" @click="ctxOpen = true">
            {{ statusPills.ctx }}
          </button>
        </div>
      </div>
      </template>
    </section>

    <!-- conv-key 传当前会话 id（'' = 还没落库的空白任务）：面板靠它判断「换会话了」，
         把上一条对话打开的标签页整体作废，避免新建对话里还挂着别人的文件。 -->
    <AiSidePanel
      ref="sidePanelRef"
      :open="sideOpen"
      :conv-key="activeId"
      :artifacts="convArtifacts"
      @update:open="sideOpen = $event"
    />
    <!-- 运行记录：与定时任务页共用同一个弹窗（状态、耗时、失败筛选、导出、
         跳转会话都在里面）。会话所属任务已删除时 task 为 null，弹窗自己会空着，
         这种空间本来也不该再出现运行入口（见 AISpace.task_gone）。 -->
    <ScheduleRunHistoryDialog
      :visible="schedHistoryOpen"
      :task="schedTask"
      @cancel="schedHistoryOpen = false"
    />
    <input ref="fileInputEl" type="file" accept="image/*" multiple hidden @change="onPickFiles" />
    <Teleport to="body">
      <div v-if="imgViewer" class="ai-img-viewer" @click="closeImgViewer">
        <img v-key-click :src="imgViewerFull || imgViewer.dataUrl || imgViewer.url || ''" :alt="imgViewer.name" @click.stop />
      </div>
    </Teleport>

    <!-- 运行轨迹抽屉（自身 Teleport 到 body）。放在根节点末尾：它是浮层，
         不属于任何一块布局，混进 .ai-main 只会让那里的定位上下文更难读。 -->
    <AiTraceDrawer v-model:open="traceOpen" :view="traceView" :run-id="traceRunId" :conv-id="activeId || ''" />

    <!-- 拦截规则速查：从审批卡「查看拦截规则」就地弹出。原来这里直接跳设置页，
         而点它的人此刻只想确认「为什么拦我 / 怎么放行」——跳走等于把对话和审批卡
         都藏起来。底部仍留一个通往完整权限设置的出口。 -->
    <AiApprovalRulesDialog
      v-model:open="rulesOpen"
      :call="pendingApproval"
      @open-settings="emit('open-settings', 'ai:permission:approval')"
    />

    <!-- 上下文详情（WP2）。从弹框里可以直接跳到轨迹，两个「为什么」是一路的。 -->
    <AiContextDialog
      v-model:open="ctxOpen"
      :conv-id="activeId"
      @open-trace="openTrace('trace')"
    />

    <!-- 会话统计（整段对话）/ 本轮用量（单条回复）：从下方胶囊或消息末尾点开。 -->
    <AiSessionStatsDialog
      v-model:open="statsOpen"
      v-model:tab="statsTab"
      :conv-id="activeId || ''"
      :usage="statsUsage"
    />
  </div>
</template>

<style scoped>
/* 这里只剩「外壳」：整页布局、主区、以及三个 Teleport 到 body 的浮层与图片查看器。
   消息区 / 落地页 / 输入区 / 工具栏 / 大纲面板都已经拆成子组件，样式跟着模板走
   （scoped 只作用于本组件的元素，留在父组件里的规则对子组件的元素一律不生效）。 */
.ai-page {
  flex: 1;
  display: flex;
  min-width: 0;
  height: 100%;
  overflow: hidden;
}

/* 主区：position:relative 是两个浮层（大纲面板）与「回到底部」按钮的定位锚点，
   拆出去的子组件靠 display:contents 让内容继续参与这里的布局。 */
.ai-main { flex: 1; min-width: 0; display: flex; flex-direction: column; overflow: hidden; position: relative; }

/* 会话切换遮罩：只盖消息区（top/bottom 由 ResizeObserver 写进 style，点击时只读缓存），
   不压工具栏和输入区。pointer-events:none 不挡交互；z-index 低于划词浮层(50)/
   右键菜单(700)，那些是「当前会话」的东西。 */
.ai-conv-loading {
  position: absolute;
  inset: 0;
  z-index: 40;
  overflow: hidden;
  pointer-events: none;
}
.ai-conv-skeleton {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  width: min(var(--ai-column-max), calc(100% - var(--space-6) - var(--space-6)));
  margin: var(--space-8) auto 0;
}
.ai-conv-sk-row { display: flex; }
.ai-conv-sk-row.right { justify-content: flex-end; }
/* 材质与 PageLoading.pl-bar 保持一致：活动态实色 + 同步呼吸，不用扫光。
   会话切换骨架常只露一两百毫秒，扫光一轮都跑不完，只会看见几条色块在乱动。
   形态仍是聊天气泡（左右交错、三档宽度），只统一材质语言。 */
.ai-conv-sk-bubble {
  height: 62px;
  border-radius: var(--radius-md);
  background: var(--color-bg-active);
  animation: ai-conv-breathe 1.5s ease-in-out infinite;
}
.ai-conv-sk-bubble.lg { width: 82%; }
.ai-conv-sk-bubble.md { width: 64%; }
.ai-conv-sk-bubble.sm { width: 42%; height: 46px; }
@keyframes ai-conv-breathe {
  0%, 100% { opacity: .55; }
  50% { opacity: 1; }
}
@media (prefers-reduced-motion: reduce) {
  .ai-conv-sk-bubble { animation: none; opacity: .75; }
}

/* 输入停靠区：审批卡相对它定位，才能「盖在输入框上」而不是把输入框往下顶。
   flex-shrink:0 必须有——消息区是 flex:1，输入区一旦可收缩，长对话里它会被压扁。 */
/* display:flex 是为了含住输入框自己的 12px 下边距——普通块流里它会与父级塌陷，
   导致 .ai-dock 的实际底边比输入框底边高，审批卡就贴不准输入框下沿。
   左右 16px 内边距与 .ai-hero 对齐：落地页与对话页的输入框不仅同宽，
   左边缘也要在同一条竖线上，否则切页面时输入框整体平移，比宽度变化更扎眼。 */
.ai-dock {
  position: relative; flex-shrink: 0; display: flex; flex-direction: column;
  padding: 0 var(--space-6);
}

/* 待答澄清卡：与输入框同宽同轴（--ai-column-w + margin auto），
   否则会从窗口一边拉到另一边，看起来像另一个区域的东西。
   四问的卡在矮窗口上可能比消息区还高，留一条上限并允许内部滚动——
   卡片是「等你回答」的提示，不能把对话本身挤没。 */
.ai-dock-clarify {
  width: var(--ai-column-w);
  margin: 0 auto var(--space-3);
  max-height: 46vh;
  overflow: auto;
}

/* 输入区最下方的固定免责声明：与输入框同宽居中、次级文字色、比正文小一号。
   只占一行且 flex-shrink:0，不随消息滚动、不挤占输入区高度。 */
.ai-disclaimer {
  flex-shrink: 0;
  width: var(--ai-column-w);
  margin: 0 auto;
  padding: 0 var(--space-5) var(--space-3);
  text-align: center;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  user-select: none;
  -webkit-user-select: none;
}

/* 与输入框同宽同底边：输入框是 width: var(--ai-column-w) + margin auto。
   绝对定位元素的 100% 是父级的 padding box，比 content box 多左右各一份 padding，
   所以这里要减掉两次 --space-6（.ai-dock 的左右内边距）。
   原来写 left/right:10% 是专门配 80% 的算法，输入框一换口径就立刻错位。 */
/* 后台任务横条的样式随组件一起搬到 AiJobsBar.vue，这里只保留一份实现。 */

/* 等待插入的消息：贴在输入框正上方，宽度与输入框同口径（--ai-column-w + margin auto），
   否则它会从窗口左边一直拉到右边，比输入框宽一截，看起来像另一块区域。
   只靠一条浅底与左侧圆点分层，不加边框——它是一条临时状态，不是一张卡片。 */
.ai-inject-queue {
  display: flex;
  flex-direction: column;
  gap: 3px;
  width: var(--ai-column-w);
  margin: 0 auto var(--space-3);
}

.ai-inject-item {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
  padding: var(--space-2) 10px;
  border-radius: var(--radius-sm);
  background: var(--color-card-bg);
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
}

/* 呼吸点：说明「还挂着，等着被接走」——静态圆点看起来像已完成 */
.ai-inject-dot {
  flex: 0 0 auto;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--color-accent);
  animation: ai-inject-pulse 1.2s ease-in-out infinite;
}

@keyframes ai-inject-pulse {
  0%, 100% { opacity: 0.25; }
  50% { opacity: 1; }
}

.ai-inject-text {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-primary);
}

.ai-inject-hint { flex: 0 0 auto; color: var(--color-text-secondary); font-size: var(--text-xs); }

/* 「立即发送」：一条轻量文字按钮，不抢「等待插入」那句状态提示的注意力。
   它是可选动作（默认会自己接走），所以不做成 primary 按钮。 */
.ai-inject-rush {
  flex: 0 0 auto;
  margin-left: auto;
  padding: 1px 7px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-accent-ink);
  font-size: var(--text-xs);
  cursor: pointer;
}

.ai-inject-rush:hover:not(:disabled) { background: var(--color-bg-tertiary); }
.ai-inject-rush:disabled { color: var(--color-text-muted); cursor: default; }

/* 「撤回」：与「立即发送」同族的轻量文字按钮，但用次要色——它是破坏性更低的
   兜底动作（把话拿回来），不该和主推的「立即发送」抢同样的视觉权重。 */
.ai-inject-cancel {
  flex: 0 0 auto;
  padding: 1px 7px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
}

.ai-inject-cancel:hover { background: var(--color-bg-tertiary); color: var(--color-text-primary); }

.ai-dock-approve {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 12px;
  margin: 0 auto;
  width: min(var(--ai-column-max), calc(100% - var(--space-6) - var(--space-6)));
  z-index: 60;
}

/* 划词复制浮层（position/left/top 由 floating-ui 注入） */
.ai-sel-copy {
  z-index: 50;
  display: flex; align-items: center; gap: var(--space-2);
  padding: 5px 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
  color: var(--color-text-primary);
  font-size: var(--text-sm); cursor: pointer; font-family: inherit;
  box-shadow: 0 4px 16px var(--color-bg-overlay);
  transition: background-color var(--transition-fast), color var(--transition-fast);
}

.ai-sel-copy:hover { color: var(--color-accent-ink); border-color: var(--color-accent); }

/* 图 / 公式的右键菜单（position 由 floating-ui 注入） */
.ai-ctx {
  z-index: var(--z-context);
  display: flex; flex-direction: column;
  min-width: 132px; padding: var(--space-2);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
  box-shadow: var(--shadow-md);
}

.ai-ctx-item {
  display: flex; align-items: center; gap: 7px;
  height: 28px; padding: 0 9px;
  border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-primary);
  font-family: inherit; font-size: var(--text-sm); text-align: left; cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast);
}

.ai-ctx-item:hover { background: var(--color-bg-hover); color: var(--color-accent-ink); }

.ai-ctx-item svg { flex: 0 0 auto; }

/* html 代码块预览：铺满窗口的遮罩 + 白色画布（示例页大多假设白底，
   跟随应用深色主题会把没写背景的示例页变成黑底黑字）。 */
.ai-html-preview {
  position: fixed; inset: 0; z-index: var(--z-modal);
  display: flex; align-items: center; justify-content: center;
  padding: var(--space-8);
  background: var(--color-bg-overlay);
}

.ai-html-preview-box {
  display: flex; flex-direction: column;
  width: 100%; height: 100%;
  max-width: var(--reading-max);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-bg-primary);
  box-shadow: var(--shadow-md);
  overflow: hidden;
}

/* 关闭钮与旁边的 sm 文字按钮同高 24px、图标同档 12px */
.ai-html-preview-bar .qd-icon-btn { width: 24px; height: 24px; }
.ai-html-preview-bar {
  display: flex; align-items: center; gap: var(--space-4);
  padding: var(--space-3) var(--space-4) var(--space-3) 14px;
  border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}

.ai-html-preview-title {
  margin-right: auto;
  font-size: var(--text-caption); letter-spacing: 0.04em; 
  color: var(--color-text-caption);
}

.ai-html-preview-frame {
  flex: 1; width: 100%; min-height: 0;
  /* 文档底色由注入的 --qd-bg 决定（见 withEmbedTheme），这层只是加载前的垫底：
     用 token 才不会在深色主题下先闪一下白。 */
  border: none; background: var(--color-bg-primary);
}

/* 图片查看器（点消息里的缩略图） */
.ai-img-viewer {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal);
  background: var(--color-bg-overlay-deep);
  display: flex;
  align-items: center;
  justify-content: center;
  cursor: zoom-out;
  padding: var(--space-4);
}

.ai-img-viewer img {
  max-width: 90vw;
  max-height: 90vh;
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
  cursor: default;
}

/* 输入框下方的会话状态栏：与免责声明同一个位置，同样不随消息滚动。 */
.ai-status-bar {
  /* 输入框自带 12px 下边距（AiComposer .ai-input-area），再叠 4px 会显得
     三个胶囊离输入框很远。这里用负 margin 抵掉大部分，让状态栏贴着输入框。 */
  margin-top: -6px;
  /* 它是最底部元素：与窗口底边留一点空隙，别让胶囊贴死底边。 */
  margin-bottom: var(--space-3);
  display: flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  font-variant-numeric: tabular-nums;
}
.ai-status-pill {
  border: 1px solid var(--color-border-light);
  border-radius: var(--radius-full);
  background: transparent;
  padding: 2px var(--space-2);
  font-size: inherit;
  font-variant-numeric: inherit;
  color: var(--color-text-caption);
  cursor: pointer;
}
.ai-status-pill:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* 落地页顶部错误横条：拉档案/会话失败时唯一可见的反馈，重试按钮重跑对应加载。 */
.ai-landing-error {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
  margin: var(--space-3) var(--space-5) 0;
  padding: 8px var(--space-4);
  border: 1px solid var(--color-danger);
  border-radius: var(--radius-sm);
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
  font-size: var(--text-sm);
}
.ai-landing-error-text {
  flex: 1;
  min-width: 0;
  word-break: break-all;
  line-height: 1.5;
}
.ai-landing-error-retry {
  flex-shrink: 0;
  padding: 2px 10px;
  border: 1px solid var(--color-danger);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-danger-ink);
  font-size: var(--text-xs);
  cursor: pointer;
}
.ai-landing-error-retry:hover {
  background: var(--color-danger);
  color: var(--color-bg-primary);
}
</style>

