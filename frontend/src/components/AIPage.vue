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
import type { Token } from 'marked'
import { unwrap } from '../utils/api'
import { escapeHtml } from '../utils/html'
import { registerAiCacheProbe } from '../utils/memoryDiag'
import AiSidePanel from './AiSidePanel.vue'
import AiConversationSidebar from './AiConversationSidebar.vue'
import AiToolbar from './AiToolbar.vue'
import AiTraceDrawer from './AiTraceDrawer.vue'
import AiContextDialog from './AiContextDialog.vue'
import AiSessionStatsDialog from './AiSessionStatsDialog.vue'
import AiDigestPanel from './AiDigestPanel.vue'
import AiMessageNav from './AiMessageNav.vue'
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
import AiApprovalBar from './AiApprovalBar.vue'
import AiApprovalRulesDialog from './AiApprovalRulesDialog.vue'
import AiClarifyCard from './AiClarifyCard.vue'
import { SetAIPageVisible, RunScheduledTaskNow, ListScheduledTasks } from '../../bindings/quickdock/services/appservice'
import type { ScheduledTask } from '../../bindings/quickdock/internal/db/models'
import { copyToClipboard } from '../utils/clipboard'
import { getErrorMessage } from '../utils/error'
import { friendlyAiError } from '../utils/aiError'
import { fmtCost, fmtTokens, formatAiDuration, tokenSegments } from '../utils/format'
import { downloadText, safeFileName } from '../utils/download'
import { useAiMarkdownBlocks } from '../composables/useAiMarkdownBlocks'
import { useAiAttachments } from '../composables/useAiAttachments'
import { useAiAttachedFiles, hasDocFiles, type AttachedFile } from '../composables/useAiAttachedFiles'
import { useAiMention } from '../composables/useAiMention'
import { useAiRuns } from '../composables/useAiRuns'
import type { PendingInject, PlanCardState } from '../composables/useAiRuns'
import { useAiSlashSkill } from '../composables/useAiSlashSkill'
import { useAiCheckpoints } from '../composables/useAiCheckpoints'
import { useAiWorktree } from '../composables/useAiWorktree'
import { useAiRichInteractions } from '../composables/useAiRichInteractions'
import { useAiImageCache } from '../composables/useAiImageCache'
import { useAiApproval } from '../composables/useAiApproval'
import { useAiConversationFilter } from '../composables/useAiConversationFilter'
import { useAiNewTaskAssets } from '../composables/useAiNewTaskAssets'
import { useAiConversationSession } from '../composables/useAiConversationSession'
import { WORKSPACE_ALL } from '../utils/aiWorkspace'
import { pickOutlineActiveId } from '../utils/aiMessageNav'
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
  AIArtifact, AICheckpointDiffView, AICheckpointView, AIConnector, AIConversation, AIJobRow, AIMessage, AIMsgImage,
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
  AIDeleteConversation,
  AIPurgeTempConversation,
  AIForkConversation,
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
  AISessionTimeline,
  AIRunningConversations,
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
// 会话分页与消息分页状态（convOffset / hasMoreConv / olderCursor 等）已随
// loadConversations / loadMessages / selectConv 一起抽到 useAiConversationSession。
const spaces = ref<AISpace[]>([])
/** 空间列表拉取失败：不清空已有空间，改用就地横条给出重试入口。 */
const spacesFailed = ref(false)
const activeId = ref('')
const messages = ref<AIMessage[]>([])
// 会话切换过渡：切走时先让消息区淡出，等新会话的数据 + 视口都就绪再淡入。
const msgSwitching = ref(false)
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
/** 手机端/定时任务等外部发起的运行中会话（不进本机 runs，由后端运行位轮询补全） */
const externalRunningIds = ref<string[]>([])
/** 有没有任意一条在跑：侧栏转圈、页面保活标记这类「全局有没有活儿」的地方用它 */
const streaming = computed(() => runs.value.length > 0 || externalRunningIds.value.length > 0)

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

// 外部发起的轮次（手机页等）不经过本机 runs，桌面端侧栏与全局活动点都会漏掉。
// 每 2.5s 轮询后端运行位（acquireConvRun），只补/撤自己负责的那部分状态，不碰本地 runs。
let externalRunTimer: number | null = null
async function pollExternalRuns() {
  if (!pageActive.value) return
  try {
    const ids = await AIRunningConversations()
    const local = new Set(runs.value.map((r) => r.convId))
    const remote = (ids || []).filter((id) => id && !local.has(id))
    const prev = new Set(externalRunningIds.value)
    const now = new Set(remote)
    for (const id of remote) convRunState.value[id] = 'running'
    for (const id of prev) {
      if (!now.has(id) && !local.has(id) && convRunState.value[id] === 'running') markConvFinished(id)
    }
    externalRunningIds.value = remote
  } catch { /* 轮询失败下轮再试，不打断当前对话 */ }
}
function stopExternalRun(id: string) {
  void tellStop(id).catch(() => { /* 旁路信号，失败不阻塞界面 */ })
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
function openArtifactInPanel(a: AIArtifact, cwd = convCwd.value) {
  if (!sideOpen.value) {
    sideOpen.value = true
    sidePanelRef.value?.ensureTab()
  }
  void sidePanelRef.value?.openArtifact(a, cwd)
}

// 回复里的本地图片路径：交给右侧面板开图片标签预览。
function openImagePath(path: string) {
  const p = path.trim()
  if (!p) return
  openArtifactInPanel({
    name: p.split(/[\\/]/).pop() || p,
    path: p,
    op: 'write',
  })
}

// ---- 工具卡片的展示 ----
//
// 直接把 toolName + 原始参数 JSON 铺在卡片上是最省事的写法，也是最难看的：
// 一行 `file_edit` 后面跟一坨 {"path":..., "old_string":...}，用户得在 JSON 里
// 找自己关心的那一个值。所以卡片读的是「动作 + 目标」两件事：
// 图标与动词说清做了什么，后面那一句说清对谁做的。

// 编辑回滚点（检查点）：列表 / 按需 diff / 恢复确认与重拉消息已抽到 useAiCheckpoints。
const {
  checkpoints, cpTimelineOpen, cpDiffs, cpDiffLoading,
  loadCheckpoints, inspectCheckpoint, cpForCall, restoreCheckpoint,
} = useAiCheckpoints({
  activeId, toast, t,
  reloadMessages: (id) => loadMessages(id),
})

// jobIdOf 从 run_command 的结果里挑出后台任务 id（没有则空串）。
//
// 结果串是后端 JSON 化后的文本，这里只认带引号的 "jobId"：
// 同步执行的结果里没有这个键，返回空串就等于「不是后台任务」，
// 卡片上因此不会多出一行跟它无关的提示。

// 审批动作面（允许/拒绝、超时、规则速查、沉淀规则）：已抽到 useAiApproval。
const {
  approveTool, jumpApprovalTool, focusApproval, onApprovalTimeout,
  rulesOpen, revokeApprovalGrant, rememberGrantAndAllow,
} = useAiApproval({
  activeId, convCwd, pendingApproval, toast, t,
  jumpToTool: (id) => msgListRef.value?.jumpToTool(id),
  focusApprovalBar: () => approvalBarRef.value?.focus(),
})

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

// 清单卡「接着做」：发一句纯续跑指令，后端 resumeHintFor 会把未完成清单喂回模型
// （保留条目文字与顺序，不重建清单）。不切 mode——续跑该沿用当前工具面。
// 与 planDecision 一样，正在生成时排进等待插入队列，不抢当前这一轮。
async function resumeFromPlan() {
  const text = t('aiPlanResumeMsg')
  const placed = queueInjectText(activeId.value, text)
  if (placed !== 'none') {
    toast.success(t('aiPlanDecisionQueued'))
    return
  }
  const draft = input.value
  input.value = text
  const sending = send()
  input.value = draft
  await sending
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

// 运行中只收纯文字：文档/图片/选文件通道都过不了「插进已开始那一轮」的闸门。
// 两个附件 composable 本身不知道 streaming，统一在页面这一层拦住，
// 否则用户粘贴的文档会静默留在输入框被带到下一条消息。
function rejectFileWhileStreaming(): boolean {
  if (!streamingHere.value) return false
  toast.error(t('aiInjectTextOnly'))
  return true
}
function onPickAttachedFiles() {
  if (rejectFileWhileStreaming()) return
  void pickAttachedFiles()
}
function onOpenFilePicker() {
  if (rejectFileWhileStreaming()) return
  openFilePicker()
}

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
  if (files.length) {
    if (streamingHere.value) {
      e.preventDefault()
      rejectFileWhileStreaming()
      return
    }
    if (hasDocFiles(files)) {
      e.preventDefault()
      // 文档进插入文件通道；addDroppedFiles 内部已处理读取失败与提示。
      void addDroppedFiles(files)
    }
  }
  // 同一批里夹带的图片交回图片附件通道，别被文档通道一起吞掉。
  // onInputPaste 只看 image/*，纯图片/纯文本路径与原来完全一致。
  onInputPaste(e)
}
function onDropWithDocs(e: DragEvent) {
  const files = Array.from(e.dataTransfer?.files ?? [])
  if (files.length) {
    if (streamingHere.value) {
      e.preventDefault()
      rejectFileWhileStreaming()
      return
    }
    if (hasDocFiles(files)) {
      e.preventDefault()
      void addDroppedFiles(files)
    }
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

// 历史消息图片缓存、懒加载队列与全屏查看器：已抽到 useAiImageCache。
const {
  imgVersion, imgViewer, imgViewerFull,
  loadVisibleImages, resolveMessageImages, resetImagesFor, retryImage,
  markUrlImageFailed, openImgViewer, closeImgViewer, imageCacheStats,
} = useAiImageCache({ t })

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

// AI 回复里常以 `poster/xxx.png` 这种内联代码或本地图片链接给出生成的图片。
// 匹配成可点击按钮，点击后由右侧面板打开图片标签预览（相对路径按会话 cwd 解析）。
const MD_LOCAL_IMG_RE = /\.(?:png|jpe?g|gif|webp|bmp|ico|svg)$/i
function isLocalImagePath(p: string): boolean {
  if (!p || p.length > 600 || p.includes('<') || p.includes('"')) return false
  if (/^[a-z][a-z0-9+.-]*:/i.test(p) && !/^[a-z]:[\\/]/i.test(p)) return false
  return MD_LOCAL_IMG_RE.test(p)
}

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
    // 本地图片路径：inline code 里的 `poster/xxx.png`、markdown 图片里的相对路径
    // 都变成可点击按钮，点开走右侧面板预览；外链/远程图片保持原样。
    codespan(token: { text: string }) {
      const p = token.text.trim()
      if (isLocalImagePath(p)) {
        return `<button type="button" class="md-img-path" data-img-path="${escapeHtml(p)}" title="${escapeHtml(p)}">${escapeHtml(token.text)}</button>`
      }
      return `<code>${escapeHtml(token.text)}</code>`
    },
    image(token: { href?: string; text?: string; title?: string | null }) {
      const href = (token.href || '').trim()
      const label = token.text || href
      if (isLocalImagePath(href)) {
        return `<button type="button" class="md-img-path" data-img-path="${escapeHtml(href)}" title="${escapeHtml(href)}">${escapeHtml(label)}</button>`
      }
      return `<img src="${escapeHtml(href)}" alt="${escapeHtml(token.text || '')}"${token.title ? ` title="${escapeHtml(token.title)}"` : ''} />`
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
    listitem(token: { tokens?: Token[]; task?: boolean; checked?: boolean }) {
      const body = this.parser.parse(token.tokens ?? [])
      if (token.task) {
        return `<li class="ai-task-item${token.checked ? ' is-done' : ''}">${body}</li>`
      }
      return `<li>${body}</li>`
    },
  },
})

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

// ---- 会话搜索 / 分组过滤 / 正文搜索：已抽到 useAiConversationFilter ----
const {
  convQuery, FOLD_TASKS, FOLD_SPACES, FOLD_SPACE_TASKS,
  tasksOpen, spacesOpen, tasksExpanded, spacesExpanded, expandedSpaceTasks,
  matchConv, workspaceFilter, convInWorkspace,
  taskConversations, shownSpaces, visibleSpaces, spaceTasksShown, toggleSpaceTasks, totalMatched,
  msgHits, msgHitsOpen, msgHitsLoading, runMsgSearch, clearMsgSearchTimer,
} = useAiConversationFilter({ conversations, spaces, convDir, pageError, pageErrorRetry })

// 定时任务 / 执行步骤 / 记忆用量事件（On 返回的 off 单独注销）
let offScheduleRunUpdated: (() => void) | null = null
let offScheduleRunProgress: (() => void) | null = null
let offMemoryUsage: (() => void) | null = null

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

const heroRef = ref<InstanceType<typeof AiHero> | null>(null)
const composerRef = ref<InstanceType<typeof AiComposer> | null>(null)

// —— 新建任务目录/分支 + 技能/提示词/连接器/引用/示例：已抽到 useAiNewTaskAssets ——
const {
  NEW_SPACE, newTaskSpace, newTaskDir, gitRepo, gitBranch, effectiveDir, loadGitBranch,
  plusOpen, skills, skillsDir, connectors, lastSkills, applySkills, loadSkills,
  cwdMentionFiles, convFiles, pickedFilePaths, loadMentionFiles, onPickFile,
  prompts, loadPrompts, expandPromptVars, onPickPrompt, managePrompts,
  mapConnectors, loadConnectors, togglePlus, toggleConnector, installSkill, manageConnectors,
  onPickSkill, heroTips, reshuffleHeroTips, shuffleHeroTips,
} = useAiNewTaskAssets({
  convCwd, spaces, mentions, lastMentions, convArtifacts,
  addMention, removeMention,
  inputTarget: () => (activeId.value ? composerRef.value : heroRef.value),
  openSettings: (page) => emit('open-settings', page),
  toast, t,
})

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

// ---- 隔离工作区（git worktree）：状态与动作已抽到 useAiWorktree ----
const {
  worktreeEnabled, worktreeBranch, worktreeBranches, worktreeBranchOpen,
  worktreeActive, worktreePath,
  onWorktreeToggle, toggleWorktreeBranch, pickWorktreeBranch, removeWorktree,
} = useAiWorktree({
  activeId, effectiveDir, gitBranch,
  getActiveConv: () => activeConv.value,
  convCwd, toast, t,
  loadConversations: () => loadConversations(),
})

// —— 会话列表分页 / 消息窗口 / 切换会话：已抽到 useAiConversationSession ——
const {
  CONV_PAGE_SIZE, MSG_PAGE_SIZE,
  convOffset, hasMoreConv, loadingMoreConv, olderCursor, hasMoreEarlier, loadingEarlier,
  loadConversations, loadMoreConversations, loadMessages, loadEarlierMessages, selectConv,
} = useAiConversationSession({
  conversations, activeId, messages, msgSwitching, convCwd, mode, permLevel, aiActive, aiProfiles,
  convModel, worktreeEnabled, worktreeBranch, worktreeBranchOpen, pendingSpaceId,
  mentions, mentionItems, pageError, pageErrorRetry, checkpoints, convRunState, msgListRef,
  getLastActiveProfile: () => lastActiveProfile,
  runOf, hydratePlanOf, parsePlanCard, restorePermLevel, restoreConvModel,
  stashComposerDraft, restoreComposerDraft, resolveMessageImages, resetImagesFor,
  pruneMessageBlocks, pruneStatMap, scrollToBottom, scheduleMermaidScan, renderLiveBlocks,
  followBottom, loadCheckpoints,
})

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

// 第一次打 / 时技能清单可能还没加载过（用户没开过 + 面板）：补拉一次；之后每次
// 弹层从关到开也重拉，避免设置页/资源管理器里改完技能回来看到旧清单。
watch(slashQuery, (q, old) => {
  if (q !== null && (old === null || old === undefined || !skills.value.length)) void loadSkills()
})

// 输入框里的胶囊变了（插入 / 点 × / 退格整颗删 / 清空）：同步一份给面板标「已选」。
// 真源始终是 DOM 里的胶囊，这里只是投影，不要反过来去改它。
function onSkillsChange(names: string[]) {
  pickedSkills.value = names
}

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
    rounds += Number(m.tool_rounds) || 0
    const raw = m.tool_calls
    if (typeof raw === 'string' && raw) {
      try {
        const list = JSON.parse(raw)
        if (Array.isArray(list)) steps += list.length
      } catch {
        // 坏数据：不计步数，别让一行统计把整块界面弄崩
      }
    }
    const p = Number(m.prompt_tokens) || 0
    const o = Number(m.completion_tokens) || 0
    promptTokens += p
    completionTokens += o
    tokens += p + o
    cached += Number(m.cached_tokens) || 0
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
    rounds += Number(m.tool_rounds) || 0
    const raw = m.tool_calls
    if (typeof raw === 'string' && raw) {
      try {
        const list = JSON.parse(raw)
        if (Array.isArray(list)) steps += list.length
      } catch { /* 坏数据不计步数 */ }
    }
    const p = Number(m.prompt_tokens) || 0
    const o = Number(m.completion_tokens) || 0
    promptTokens += p
    completionTokens += o
    tokens += p + o
    cached += Number(m.cached_tokens) || 0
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

// 临时对话：右侧面板的独立标签页，继承主对话历史上文，内容随关闭标签消失，
// 只留 ai_usage 花费。用 sessionStorage 而非 localStorage：刷新页面仍认得临时会话，
// 关掉应用窗口即失效，不会把临时态带到下次启动。
const TEMP_CONV_KEY = 'quickdock.ai.tempConvs'
function loadTempConvIds(): Set<string> {
  try {
    const raw = sessionStorage.getItem(TEMP_CONV_KEY)
    const arr = raw ? JSON.parse(raw) : []
    return new Set(Array.isArray(arr) ? arr.filter((x): x is string => typeof x === 'string') : [])
  } catch {
    return new Set()
  }
}
const tempConvIds = ref<Set<string>>(loadTempConvIds())
function saveTempConvIds() {
  try {
    sessionStorage.setItem(TEMP_CONV_KEY, JSON.stringify([...tempConvIds.value]))
  } catch { /* 隐私模式下 sessionStorage 不可用：仅失去刷新保留能力 */ }
}
// 侧栏隐藏临时会话：库里还留着它们，只是不出现在任务/空间列表里，关闭标签后硬删。
const visibleConversations = computed(() => conversations.value.filter((c) => !tempConvIds.value.has(c.id)))
const visibleTaskConversations = computed(() => taskConversations.value.filter((c) => !tempConvIds.value.has(c.id)))
const visibleShownSpaces = computed(() =>
  shownSpaces.value.map((s) => ({ ...s, tasks: s.tasks.filter((c) => !tempConvIds.value.has(c.id)) })))

function markTempConv(id: string) {
  tempConvIds.value.add(id)
  saveTempConvIds()
}

async function purgeTempConv(id: string) {
  if (!tempConvIds.value.has(id)) return
  try {
    unwrap(await AIPurgeTempConversation(id))
    tempConvIds.value.delete(id)
    conversations.value = conversations.value.filter((c) => c.id !== id)
    saveTempConvIds()
  } catch (e) {
    reportError(e, 'AIPage.purgeTempConv')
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
  } catch (e) {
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
  return conversations.value.filter((c) => c.starred && convInWorkspace(c) && (!q || matchConv(c, q)))
})

// 正文命中是在后端搜完拿回来的，切工作区后同样按会话目录过滤一次；
// 还没加载进 `conversations` 的命中（分页外）在筛了工作区时无法归属，直接隐藏。
const filteredMsgHits = computed(() => {
  if (workspaceFilter.value === WORKSPACE_ALL) return msgHits.value
  return msgHits.value.filter((h) => {
    const c = conversations.value.find((x) => x.id === h.conv_id)
    return !!c && convInWorkspace(c)
  })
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

// ---- 后台任务结束事件 ----
// 只负责刷新徽标与横条；任务结果与「让 AI 接着分析」统一收进后台任务面板，
// 不再在输入框上方另起一张完成卡。刷新后历史结果仍在面板里。
let offJobDone: (() => void) | null = null
function onJobDoneEvent() {
  void refreshJobBadge()
}

/**
 * 后台任务面板里的「让 AI 接着分析」：把结果交回原会话，让 AI 接着做。
 * 与 continueGeneration 同款「借输入框」写法，send() 组装完会自己清空 input；
 * 用户正在打的草稿先收起来，send 取走触发词后立刻还回去。
 */
async function continueFromJob(job: { id: string; status: string; exitCode: number; command: string }) {
  const draft = input.value
  try {
    await nextTick()
    if (runOf(activeId.value)) {
      toast.error(t('aiSameConvRunning'))
      return
    }
    const status = job.status === 'failed'
      ? t('aiJobFailed')
      : job.status === 'killed'
        ? t('aiJobKilled')
        : t('aiJobDone')
    input.value = t('aiJobDonePrompt', { id: job.id, status, exit: job.exitCode, command: job.command })
    const sending = send()
    input.value = draft
    await sending
    jobsOpen.value = false
    jobsFocus.value = ''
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

// ---- 右侧消息快捷列表 ----
// 与「大纲与摘要」浮层不同：列表常驻右侧，点一条只跳转定位、不关闭。
// 高亮当前视口所在的那条用户提问：滚到底部时固定亮最后一条（最新回复通常
// 在最后一条用户消息下面，不这样会一直亮在上一条上）。
const outlineActiveId = ref('')
let outlineScrollEl: HTMLElement | null = null
let outlineRaf = 0

function syncOutlineActive() {
  const box = msgListRef.value?.areaEl()
  const items = outlineItems.value
  if (!box || !items.length) return
  const ids = new Set(items.map((it) => it.id))
  const boxTop = box.getBoundingClientRect().top
  const els: HTMLElement[] = []
  const elIds: string[] = []
  for (const el of Array.from(box.querySelectorAll<HTMLElement>('.ai-msg.user[data-msg-id]'))) {
    const id = el.dataset.msgId || ''
    if (!ids.has(id)) continue
    els.push(el)
    elIds.push(id)
  }
  const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 32
  const picked = pickOutlineActiveId(
    elIds,
    (i) => els[i].getBoundingClientRect().top - boxTop,
    atBottom,
    64,
  )
  outlineActiveId.value = picked || (atBottom ? items[items.length - 1].id : items[0].id)
}

function onOutlineScroll() {
  if (outlineRaf) return
  outlineRaf = requestAnimationFrame(() => {
    outlineRaf = 0
    syncOutlineActive()
  })
}

function bindOutlineScroll() {
  const el = msgListRef.value?.areaEl() ?? null
  if (el === outlineScrollEl) return
  outlineScrollEl?.removeEventListener('scroll', onOutlineScroll)
  outlineScrollEl = el
  outlineScrollEl?.addEventListener('scroll', onOutlineScroll, { passive: true })
  syncOutlineActive()
}

watch(
  [msgListRef, activeId, outlineItems],
  async () => {
    await nextTick()
    bindOutlineScroll()
    const items = outlineItems.value
    if (!items.length) {
      outlineActiveId.value = ''
      return
    }
    if (!items.some((it) => it.id === outlineActiveId.value)) {
      outlineActiveId.value = items[items.length - 1].id
    }
  },
  { immediate: true, flush: 'post' },
)

// 大纲 / 快捷列表里点一条：跳转本身归 AiMessageList（滚动容器在它手里）。
// 走 ensureRendered 而不是 jumpToMsg：更早的消息可能还没挂进当前渲染窗口。
// 跳成功才收起大纲——找不到那条消息（比如已被截断）时面板留在原地才有意义。
async function jumpToMsg(id: string) {
  outlineActiveId.value = id
  const ok = await msgListRef.value?.ensureRendered(id)
  if (ok) digestOpen.value = false
  else syncOutlineActive()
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
  { key: 'diagMemAiThumbs', entries: imageCacheStats().entries, bytes: imageCacheStats().bytes },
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
  if (stat.elapsedMs > 0) parts.push(t('aiStatElapsed', { ms: formatAiDuration(stat.elapsedMs) }))
  if (stat.firstTokenMs > 0) {
    parts.push(t('aiStatFirstToken', { ms: formatAiDuration(stat.firstTokenMs) }))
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
      p: formatAiDuration(stat.profileMs || 0),
      b: formatAiDuration(stat.buildMs || 0),
      c: formatAiDuration(stat.compactMs || 0),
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

// —— 流式状态机 ——
//
// send / 停止 / 运行中插入 / 收尾固化都在 useAiRuns 里（P4 从本文件搬出去，
// 原先占着下面七百多行）。runs 与 activeRun / streaming 留在这一页：模板与
// 输入框的 streaming 判断在 setup 阶段就要读它们，绕出去再传回来反而更绕。

const {
  send,
  stop,
  tellStop,
  queueInjectText,
  pendingInjectsHere,
  rushInject,
  updateInjectText,
  cancelInject,
  runIds,
  forgetRun,
  ctxRefreshTick,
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

// 「等待插入」横条上的就地编辑：改完继续排着，不必撤回再重打一遍。
const editingInjectId = ref('')
const editingInjectText = ref('')
const injectEditRef = ref<HTMLTextAreaElement | HTMLTextAreaElement[] | null>(null)
function startEditInject(p: PendingInject) {
  editingInjectId.value = p.id
  editingInjectText.value = p.text
  nextTick(() => {
    const el = Array.isArray(injectEditRef.value) ? injectEditRef.value[0] : injectEditRef.value
    el?.focus()
    el?.select()
  })
}
function stopEditInject() {
  editingInjectId.value = ''
  editingInjectText.value = ''
}
async function saveEditInject(p: PendingInject) {
  if (await updateInjectText(p, editingInjectText.value)) stopEditInject()
}
function onEditInjectKey(e: KeyboardEvent, p: PendingInject) {
  if (e.key === 'Escape') {
    e.preventDefault()
    stopEditInject()
  } else if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    void saveEditInject(p)
  }
}

// ---- 保活（KeepAlive）后的可见性 ----
// 本页被 App 的 KeepAlive 白名单留住：切到别的导航页时组件只是 deactivate，
// 正在进行的 fetch 流和已生成的文字都还在（以前是销毁 → onUnmounted 里 abort →
// 回答整段消失）。代价是用户在别的页看不到任何迹象，所以把状态外抛给侧栏：
// 生成中 = 转圈，已生成且用户还没回来 = 未读点。
// pageActive 的定义在文件前部：useAiRuns 的 deps 里要用它（见下方调用点）。
watch(streaming, (v) => { aiGenerating.value = v })

// 流式期上下文水位环：每轮工具结果/压缩落库后收一次刷新信号，节流到最多 2 秒一次，
// 避免一轮里几十个工具结果把 AIContextStats 打爆；轮末仍由 runs.length 的 watch 兜底。
let ctxThrottleTimer: ReturnType<typeof setTimeout> | null = null
let ctxLastRefresh = 0
watch(ctxRefreshTick, () => {
  if (!activeId.value || !streamingHere.value) return
  const wait = 2000 - (Date.now() - ctxLastRefresh)
  if (wait <= 0) {
    ctxLastRefresh = Date.now()
    void refreshCtxPercent(activeId.value)
    return
  }
  if (ctxThrottleTimer) return
  ctxThrottleTimer = setTimeout(() => {
    ctxThrottleTimer = null
    const cid = activeId.value
    if (!cid || !streamingHere.value) return
    ctxLastRefresh = Date.now()
    void refreshCtxPercent(cid)
  }, wait)
})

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
  void pollExternalRuns()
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

// 代码块按钮 / HTML 预览与内嵌 / 右键复制为图片 / 划词复制：已抽到 useAiRichInteractions。
const {
  htmlPreview, htmlPreviewRaw, ctxTarget, ctxMenu, selPop, selCtx,
  closeHtmlPreview, closeCtxMenu,
  onMsgClick, onMsgContextMenu, onMsgMouseUp, onDocMouseDown,
  copySelection, ctxCopyImage, ctxCopySource, ctxDownloadSvg, ctxDownloadPng,
  autoEmbedWidgets,
} = useAiRichInteractions({
  t, toast, copy, mermaidLabels,
  getMsgArea: () => msgListRef.value?.areaEl() || null,
  openImagePath,
})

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
  // 外部端（手机）发起的运行不进本机 runs：轮询后端运行位补齐侧栏点与全局活动点。
  void pollExternalRuns()
  externalRunTimer = window.setInterval(() => { void pollExternalRuns() }, 2500)
  // 会话/空间目录此时已就绪：首次探测 git 分支（effectiveDir 的 watch 已在其定义处
  // 建立，见「新建空间」声明之后的注释）。这里只跑一次首探，后续变化由那条 watch 接管。
  loadGitBranch()
  // 恢复上次打开的会话（无显式指令认领页面时）：列表已就绪，focusConv 不会再补拉
  restoreLastConv()

  // 仅保留标题同步：这条事件只由「手动改名 / 重生成标题」触发（新会话的创建走 SSE 的
  // conv 事件）。以前这里还有一句 `activeId.value = data.id`，于是重命名侧栏里
  // 任意一条任务都会把当前任务切过去，而消息并没有跟着重载 —— 高亮换了一条、
  // 内容还是上一条，接着发消息就发进了另一条任务里。
  Events.On('ai:conv', (ev) => {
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
  offMemoryUsage = Events.On('ai:memory-usage', (ev) => {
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
  // 后台任务结束：即时刷新徽标与横条，具体结果到后台任务面板看。
  offJobDone = Events.On('ai:job-done', onJobDoneEvent)
  // 定时任务在 Go 侧无头跑完：它不走 SSE，ai:conv 事件收不到（执行用的是 nullSink），
  // 所以新的空间/会话必须靠这条事件主动拉一次，否则侧栏一直停在进页面时的快照。
  offScheduleRunUpdated = Events.On('schedule:run-updated', (ev) => {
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
  offScheduleRunProgress = Events.On('schedule:run-progress', (ev) => {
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
  if (externalRunTimer !== null) { clearInterval(externalRunTimer); externalRunTimer = null }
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
  if (outlineScrollEl) {
    outlineScrollEl.removeEventListener('scroll', onOutlineScroll)
    outlineScrollEl = null
  }
  if (outlineRaf) {
    cancelAnimationFrame(outlineRaf)
    outlineRaf = 0
  }
  // 这里的 abort 现在只会在「应用退出」时跑到：切到别的导航页是 deactivate，
  // 组件还活着，流照常继续（见下方 onActivated / onDeactivated）。
  for (const r of runs.value) {
    r.ctrl?.abort()
    if (r.flushTimer) clearTimeout(r.flushTimer)
  }
  clearMsgSearchTimer()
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
      v-model:workspace-filter="workspaceFilter"
      v-model:starred-open="starredOpen"
      v-model:msg-hits-open="msgHitsOpen"
      v-model:tasks-open="tasksOpen"
      v-model:tasks-expanded="tasksExpanded"
      v-model:spaces-open="spacesOpen"
      v-model:spaces-expanded="spacesExpanded"
      v-model:rename-text="renameText"
      v-model:space-name-text="spaceNameText"
      :conversations="visibleConversations"
      :spaces="spaces"
      :active-id="activeId"
      :run-state="convRunState"
      :starred-convs="starredConvs"
      :msg-hits="filteredMsgHits"
      :msg-hits-loading="msgHitsLoading"
      :task-conversations="visibleTaskConversations"
      :shown-spaces="visibleShownSpaces"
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
        @continue="continueFromJob"
      />

      <!-- 摘要：绝对定位挂在 .ai-main 上（它已是 position: relative）。
           对话目录已由右侧常驻的 AiMessageNav 承担，这里只负责摘要本身。 -->
      <AiDigestPanel
        v-if="digestOpen && activeId"
        :summary="activeConv?.summary || ''"
        :busy="digestBusy"
        :streaming="streamingHere"
        @close="digestOpen = false"
        @run="runDigest"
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
        @open-file-picker="onOpenFilePicker"
        @toggle-url="toggleUrlInput"
        @fill-tip="fillHeroTip"
        @shuffle-tips="shuffleHeroTips"
        @open-settings="emit('open-settings', 'ai:model')"
        @toggle-plus="togglePlus"
        @pick-skill="onPickSkill"
        @pick-prompt="onPickPrompt"
        @pick-file="onPickFile"
        @pick-local-file="onPickAttachedFiles"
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
      <!-- 手机端等其他端发起的运行：本机 runs 为空，但这条会话确实在跑 -->
      <div v-if="externalRunningIds.includes(activeId)" class="ai-external-run">
        <span class="dot"></span>
        <span>{{ t('aiExternalRunning') }}</span>
        <button class="btn btn-secondary" @click="stopExternalRun(activeId)">{{ t('aiStop') }}</button>
      </div>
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
        @plan-resume="resumeFromPlan"
        @clarify-answer="answerClarify"
        @clarify-skip="onClarifySkip"
        @open-usage="openMessageUsage"
        @fork="forkConv"
        @retry="retryFromError"
        @msg-click="onMsgClick"
        @msg-mouseup="onMsgMouseUp"
        @msg-contextmenu="onMsgContextMenu"
      ></AiMessageList>

      <!-- 右侧消息快捷列表：常驻在消息区右侧，点击跳转定位到对应用户提问。
           与大纲 / 任务 / 检查点浮层互斥：那些面板打开时让位，避免两个右栏叠在一起。 -->
      <AiMessageNav
        v-if="outlineItems.length && !digestOpen && !jobsOpen && !cpTimelineOpen && !msgSwitching"
        :items="outlineItems"
        :active-id="outlineActiveId"
        @jump="jumpToMsg"
      />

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
          <button v-if="ctxTarget?.kind === 'mermaid' || ctxTarget?.kind === 'math' || ctxTarget?.kind === 'svg'" class="ai-ctx-item" @click="ctxCopySource">
            <Copy :size="13" /> {{ t('aiCopySource') }}
          </button>
          <template v-if="ctxTarget?.kind === 'mermaid' || ctxTarget?.kind === 'svg'">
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

        <!-- 等待插入的消息：后端回执（inject_ack）之前这句话谁都还没看到，
             必须有这个落点——否则用户会以为没发出去，然后连按几次回车。 -->
        <div v-if="pendingInjectsHere.length" class="ai-inject-queue">
          <div v-for="p in pendingInjectsHere" :key="p.id" class="ai-inject-item">
            <!-- 就地修改：改完继续排着，保留「立即发送 / 撤回」不用重打一遍 -->
            <template v-if="editingInjectId === p.id">
              <span class="ai-inject-dot" />
              <textarea
                ref="injectEditRef"
                v-model="editingInjectText"
                class="ai-inject-edit"
                rows="1"
                :placeholder="t('aiInjectEditPlaceholder')"
                @keydown="onEditInjectKey($event, p)"
              />
              <button
                class="ai-inject-rush"
                :title="t('aiInjectSaveTip')"
                @click="saveEditInject(p)"
              >{{ t('aiInjectSave') }}</button>
              <button
                class="ai-inject-cancel"
                :title="t('aiInjectCancelEditTip')"
                @click="stopEditInject()"
              >{{ t('aiInjectCancelEdit') }}</button>
            </template>
            <template v-else>
              <span class="ai-inject-dot" />
              <span class="ai-inject-text" :title="p.text">{{ p.text }}</span>
              <span class="ai-inject-hint">{{ t('aiInjectWaiting') }}</span>
              <button
                class="ai-inject-modify"
                :disabled="p.rushed"
                :title="t('aiInjectEditTip')"
                @click="startEditInject(p)"
              >{{ t('aiInjectEdit') }}</button>
              <!-- 不等模型写完手上的这段：一句话打断，让它马上接这句话。 -->
              <button
                class="ai-inject-rush"
                :disabled="p.rushed"
                :title="t('aiInjectSendNowTip')"
                @click="rushInject(p)"
              >{{ p.rushed ? t('aiInjectRushing') : t('aiInjectSendNow') }}</button>
              <!-- 撤回：话退回输入框。已发送（在后端队列里）的也允许点，
                   由 cancelInject 去请后端摘除；摘不掉会提示「已被接走」。 -->
              <button
                class="ai-inject-cancel"
                :title="t('aiInjectCancelTip')"
                @click="cancelInject(p)"
              >{{ t('aiInjectCancel') }}</button>
            </template>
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
        @open-file-picker="onOpenFilePicker"
        @toggle-url="toggleUrlInput"
        @toggle-plus="togglePlus"
        @pick-skill="onPickSkill"
        @pick-prompt="onPickPrompt"
        @pick-file="onPickFile"
        @pick-local-file="onPickAttachedFiles"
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
      :cwd="convCwd"
      @update:open="sideOpen = $event"
      @temp-conv-ready="markTempConv"
      @purge-temp-conv="purgeTempConv"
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

/* 外部端（手机）发起的运行提示条：桌面端 runs 为空，用户仍需要知道在跑并能停。 */
.ai-external-run {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-2) var(--space-6);
  background: var(--color-accent-bg);
  border-bottom: 1px solid var(--color-accent-border);
  font-size: var(--text-caption); color: var(--color-accent-ink);
}
.ai-external-run .dot { width: 6px; height: 6px; border-radius: 50%; background: var(--color-accent); animation: ai-conv-breathe 1.1s ease-in-out infinite; }
.ai-external-run .btn { margin-left: auto; padding: 2px 10px; font-size: var(--text-caption); }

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

/* 就地编辑：与正文同宽的迷你输入框，Enter 保存 / Shift+Enter 换行 / Esc 取消 */
.ai-inject-edit {
  flex: 1 1 auto;
  min-width: 0;
  min-height: 24px;
  max-height: 120px;
  padding: 2px 6px;
  border: 1px solid var(--color-border-light);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font: inherit;
  line-height: 1.4;
  resize: vertical;
}

.ai-inject-edit:focus { outline: none; border-color: var(--color-border-focus); }

/* 「修改」：和「撤回」同族的次要动作，靠右与「立即发送」成组 */
.ai-inject-modify {
  flex: 0 0 auto;
  margin-left: auto;
  padding: 1px 7px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
}

.ai-inject-modify:hover:not(:disabled) { background: var(--color-bg-tertiary); color: var(--color-text-primary); }
.ai-inject-modify:disabled { color: var(--color-text-muted); cursor: default; }

/* 「立即发送」：一条轻量文字按钮，不抢「等待插入」那句状态提示的注意力。
   它是可选动作（默认会自己接走），所以不做成 primary 按钮。 */
.ai-inject-rush {
  flex: 0 0 auto;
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

