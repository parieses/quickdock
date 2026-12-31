/**
 * AI 对话的「流式状态机」：一条流从发起到落地，全在这里。
 *
 * 为什么从 AIPage 搬出来（P4）：这堆东西原先占着页面七百多行，而它和「页面」
 * 其实只有几个接口——会话 id 从哪来、消息往哪 push、画完要不要滚到底。混在
 * 四千行的组件里，改一处收尾逻辑要在模板与状态之间来回翻。
 *
 * 边界刻意划在「状态 vs 视图动作」上：
 *   · 这一层拥有 runs 的生命周期 / 注入队列 / 会话 id 补全 / 收尾固化；
 *   · 页面仍然拥有「用户看到的东西」——消息列表、会话列表、滚动、toast。
 *     所以 deps 里传的是 ref 与回调，不是把页面整套状态搬过来。
 *
 * 两条不能动的规矩（写在这里是怕下次重构顺手改掉）：
 *   1. **流式事件只写回发起它的那条 run**（run 自己带 convId / rid），
 *      绝不按 activeId 写——用户切走之后事件还在来，按 activeId 写就是
 *      把 A 的字拼到 B 上。
 *   2. **收尾的每个分支都要判 here**（用户是否还在看这条）：切走时只留状态点，
 *      绝不碰眼前这条会话的消息列表。
 */
import { computed, ref, watch } from 'vue'
import type { ComputedRef, Ref } from 'vue'
import { readAiSse } from '../utils/aiSse'
import { pickActiveRun } from '../utils/aiRuns'
import type { AIRun } from '../utils/aiRuns'
import { getErrorMessage } from '../utils/error'
import { aiEventText } from '../utils/aiNotice'
import { countToolRounds, serializeTools } from '../utils/aiTools'
import { aiFinishedUnread } from './bridge'
import type { MentionSnapshot } from './useAiMention'
import type { AttachedFile } from './useAiAttachedFiles'
import type { LiveBlock } from './useAiMarkdownBlocks'
import type { AIConversation, AIMentionItem, AIMessage, AIMsgImage, AIStreamStat } from '../types/ai'

// 流式期固化的消息：AIMessage 之外还可能临时挂 rules（不落库，仅本会话展示）。
type StreamAIMessage = AIMessage & { rules?: unknown[] }
import type { PendingImage, ToastAPI } from '../types'

/** 任务清单卡片（plan_update 工具，见 services/ai/tools/plan.go） */
export interface PlanCardState {
  items: { text: string; status: string; id?: string; stage?: number; dependsOn?: string[] }[]
  note: string
}

/** 一条还在排队、没被后端接走的插入消息 */
export interface PendingInject {
  id: string
  /** 发起它的那一轮：收尾时按它把没赶上的话退回输入框 */
  rid: string
  text: string
  /** 已经点过「立即发送」：按钮转成等待态，避免连点打断好几次 */
  rushed?: boolean
  /** 这句话已经 POST 给后端（点过立即发送）：收尾时不能当没发的再发一遍 */
  sent?: boolean
}

export interface AiRunsDeps {
  /** 当前打开的会话（决定「用户在看哪条」） */
  activeId: Ref<string>
  /** 会话列表：后台那条失败时要拿标题说清「是哪条」 */
  conversations: Ref<AIConversation[]>
  /** 消息列表：user 气泡与固化后的 assistant 气泡都往这里 push */
  messages: Ref<AIMessage[]>
  /** 所有在跑的流（页面自己也读它算 activeRun / 侧栏转圈） */
  runs: Ref<AIRun[]>
  /** 落地页那张草稿对应的 run id（会话建出来之前它就是「当前这条」） */
  draftRunId: Ref<string>

  // —— 输入区 ——
  input: Ref<string>
  attachments: Ref<PendingImage[]>
  /** 插入的本地文件（只送路径，后端按后缀解析成文本） */
  attachedFiles: Ref<AttachedFile[]>
  mentions: Ref<AIMentionItem[]>
  lastMentions: Ref<MentionSnapshot[]>
  pickedSkills: Ref<string[]>
  lastSkills: Ref<string[]>
  stripSkillTokens: (text: string) => string

  // —— 这一轮的执行口径（每次都显式带，不做「沿用上次」） ——
  hasKey: ComputedRef<boolean>
  mode: Ref<string>
  /**
   * 执行权限三档：'readonly' / ''（默认）/ 'full'。
   *
   * 合并前这里是 permissionFull + scene 两个开关；它们回答的是同一个问题
   * （AI 这次能动多少），只是拆成了「有没有这只手」×「动手前问不问」两维。
   */
  permissionLevel: Ref<string>
  worktreeEnabled: Ref<boolean>
  worktreeActive: ComputedRef<boolean>
  worktreeBranch: Ref<string>
  pendingSpaceId: Ref<string>
  convCwd: Ref<string>
  /** 发送那一刻的模型名（用户可能在流式期间切档案，事后读会拿到新值） */
  streamModelOf: () => string
  /** 同上，但取的是档案 id：随请求发给后端，决定这一轮真正用哪个模型 */
  profileIdOf: () => string

  // —— 会话状态标记 ——
  planCards: Map<string, PlanCardState>
  statMap: Map<string, AIStreamStat>
  setConvError: (convId: string, msg: string) => void
  markConvRunning: (convId: string) => void
  markConvFinished: (convId: string, failed?: boolean) => void
  loadConversations: () => void
  loadCheckpoints: (convId: string) => void
  refreshJobBadge: () => void

  // —— 渲染 / 滚动 ——
  renderLiveBlocks: (src: string, blocks?: LiveBlock[]) => void
  primeMessageBlocks: (id: string, content: string, html: string[]) => void
  clearLiveCache: () => void
  scrollToBottom: (smooth?: boolean) => void
  followBottom: () => void
  scheduleMermaidScan: () => void

  // —— 本地流式服务（端口 + 随机令牌） ——
  ensureStreamInfo: (refresh?: boolean) => Promise<void>
  aiStreamPort: Ref<number>
  aiStreamToken: Ref<string>

  // —— 杂项 ——
  toast: ToastAPI
  t: (key: string, named?: Record<string, unknown>) => string
  openSettings: () => void
  /** 重试标记：send 读后清，retryLast 置 true（跳过再插一个 user 气泡） */
  retryPending: Ref<boolean>
  /** 本页是否在前台（不在前台时跑完留未读点） */
  pageActive: Ref<boolean>
  /** 「+」面板开着时按回车发送要先收起来 */
  plusOpen: Ref<boolean>
}

export function useAiRuns(deps: AiRunsDeps) {
  // 把 deps 摊平成本地名：下面这些函数是从页面整段搬过来的，保持原样才好对照。
  // 只用一层解构而不是到处写 deps.xxx——搬移期间最容易出错的是漏改某处引用，
  // 摊平后仍然只有一个名字可写错，而它会在类型检查里立刻暴露。
  const {
    activeId, conversations, messages, runs, draftRunId,
    input, attachments, attachedFiles, mentions, lastMentions, pickedSkills, lastSkills, stripSkillTokens,
    hasKey, mode, permissionLevel, worktreeEnabled, worktreeActive, worktreeBranch,
    pendingSpaceId, convCwd, streamModelOf, profileIdOf,
    planCards, statMap, setConvError, markConvRunning, markConvFinished,
    loadConversations, loadCheckpoints, refreshJobBadge,
    renderLiveBlocks, primeMessageBlocks, clearLiveCache,
    scrollToBottom, followBottom, scheduleMermaidScan,
    ensureStreamInfo, aiStreamPort, aiStreamToken,
    toast, t, openSettings, retryPending, pageActive, plusOpen,
  } = deps

  let runSeq = 0
  // 上下文水位环的刷新信号：每轮工具结果/压缩落库后 +1，由页面节流重算
  // （流式期间只在轮末刷新，不逐 token 打后端）。
  const ctxRefreshTick = ref(0)
  // 上一次发出的插入文件：重试时输入框已清空，从这里沿用（同 lastMentions）。
  // 重试沿用：只需 path/name（发给后端的就是这两个字段），不带前端展示用的 id。
  let lastAttachedFiles: { path: string; name: string; content?: string }[] = []

  /** 本地流式服务未就绪（AIPage.ensureStreamInfo 抛出的标记错误） */
  function isStreamUnavailable(e: unknown): boolean {
    return e instanceof Error && e.name === 'AiStreamUnavailable'
  }

  /**
   * 调本地流式端点：自动确保已取到端口+令牌；遇到 403（服务重启导致旧令牌失效）
   * 时刷新一次连接信息再重试。令牌校验失败是唯一可自动恢复的失败，其余状态码
   * 原样交回调用方按 HTTP 状态报错。
   */
  async function postStream(path: string, payload: unknown, signal?: AbortSignal): Promise<Response> {
    const body = JSON.stringify(payload)
    const send = () => fetch(`http://127.0.0.1:${aiStreamPort.value}${path}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Stream-Token': aiStreamToken.value },
      body,
      signal,
    })
    await ensureStreamInfo()
    let resp = await send()
    if (resp.status === 403) {
      // 未消费的 403 正文很小，但显式取消以免占着连接池。
      void resp.body?.cancel()
      await ensureStreamInfo(true)
      resp = await send()
    }
    return resp
  }

  function runOf(convId: string): AIRun | undefined {
    if (!convId) return undefined
    return runs.value.find((r) => r.convId === convId)
  }

  /**
   * 内部用的「当前这条」：flushStream 靠它判断「这一帧该不该画」。
   *
   * 页面自己也有一份同规则的 computed（它还要喂模板与输入框的 streaming 判断）。
   * 规则实现只有 utils/aiRuns 里那一份，两边不会各算各的。
   */
  // 会话 → 最近一次轨迹 runId（done 事件带回）。
  //
  // 为什么不能只挂在 run 对象上：这一轮结束时 run 会被从 runs 里摘掉，
  // 而 Vue 的 watch 是异步的——等它跑起来，run 已经没了，runId 也一起没了。
  // 用户看到的就是「刚跑完，轨迹入口又变回空的」。
  const runIds = ref<Record<string, string>>({})

  const activeRun = computed<AIRun | null>(
    () => pickActiveRun(runs.value, activeId.value, draftRunId.value) || null,
  )

  // —— 流式文本缓冲 ——
  // 关键性能点：token 到达时不直接写响应式状态。改为先追加到普通字符串缓冲，
  // 再按 ~16ms 的节奏批量提交。原因是每个 token 都触发一次响应式更新 → 整个
  // AIPage 组件（含全部历史消息的 v-html diff）重渲染，上游吐字越快掉帧越明显。
  // 批量提交把渲染次数从「每 token 一次」压到「每帧一次」。
  //
  // 缓冲挂在 run 对象上（见 AIRun.buf / flushTimer）：多条任务同时跑时各攒各的。
  const STREAM_FLUSH_MS = 16

  // 提交这条流的缓冲区。done/停止时必须立即 flush，否则尾部文字会丢。
  //
  // 只画「用户正看着的那条」：分块渲染 / 图扫描 / 贴底都是给眼前这一页用的。
  // 后台那条只攒文本（内容由后端落库，切回去从库里读），对着它渲染只会白烧 CPU，
  // 还会把当前这页滚到底——用户正翻历史时最烦这个。
  function flushStream(run: AIRun) {
    if (run.flushTimer) { clearTimeout(run.flushTimer); run.flushTimer = null }
    if (run.buf) {
      run.text += run.buf
      run.buf = ''
    }
    if (run.reasonBuf) {
      run.reasoning += run.reasonBuf
      run.reasonBuf = ''
    }
    if (activeRun.value !== run) return
    renderLiveBlocks(run.text, run.blocks)
    scheduleMermaidScan()
    followBottom()
  }

  // 刷帧间隔随回答长度放宽。单帧成本 ≈ splitMarkdownBlocks(全文) + renderBlock(最后一块)，
  // 固定 16ms 节奏下长回答会把主线程吃到接近饱和——这时点开产物要等好几秒才出来，
  // 因为交互的回调排在成堆的渲染任务后面。放宽到 60/120ms 肉眼仍是连续输出，
  // 主线程却留出了响应点击的余量。
  function streamFlushDelay(run: AIRun): number {
    const n = run.text.length + run.buf.length
    if (n > 24 * 1024) return 120
    if (n > 8 * 1024) return 60
    return STREAM_FLUSH_MS
  }

  function scheduleStreamFlush(run: AIRun) {
    if (run.flushTimer) return
    run.flushTimer = setTimeout(() => {
      run.flushTimer = null
      flushStream(run)
    }, streamFlushDelay(run))
  }

  // 本轮实时用时：从「发送」到「本轮结束」（done / 中断 / 失败）之间，
  // 消息区顶部会跳动显示计时，让用户直观看到这一轮花了多久——
  // 而不是只在回合结束后的消息脚注里看到一行静态「耗时」。
  //
  // 这里只记起点；走表由 AiRoundBar 自己做（见该组件）：计时数字每 200ms 变一次，
  // 让它在本页面上做 computed 的话，每次跳动都会把整个 AI 页面重渲染一遍，
  // 而工具调用期间正文根本不动，那几秒全是在为这一个数字干活。
  function startRoundTimer(run: AIRun) {
    run.startedAt = performance.now()
    run.elapsedMs = 0
  }

  function stopRoundTimer(run: AIRun) {
    // 结束时刻的快照：消息脚注用它，不需要精确到毫秒以下。
    if (run.startedAt > 0) run.elapsedMs = performance.now() - run.startedAt
  }

  // ---- 运行中插入（steering，后端见 services/ai/ai_inject.go） ----
  //
  // 一条会话同一时刻只跑一轮（对一条会话只有一串历史，两轮同时写就是互相踩）。
  // 所以「跑着的时候又打了一句」现在不再是拦下来让用户等，而是把这句插进正在跑的
  // 那一轮：后端在下一个节点（调模型之前）把它接进上下文，模型接着就看见了。
  //
  // 前端为什么还要自己记一份 pending：默认只是「排队」，**不发给后端**——
  // 后端队列只服务「立即发送」这种打断场景，一旦入队就会在下一个模型调用边界
  // 被接走，表现为回答还没结束用户的话就插了进去。排队的话等这轮结束再当新消息
  // 接着发（见 releaseQueue / flushReleaseQueue）。
  const pendingInjects = ref<PendingInject[]>([])
  /** 已经落成正式气泡的回执 id。
   *
   *  后端已按 id 去重（services/ai/ai_inject.go 的 push），这里是第二道闸：
   *  同一句万一被回执两次，界面上不该出现两条一模一样的话。
   *  只留最近一小段，别让它无限涨。 */
  const ackedInjectIds = new Set<string>()
  /** 当前这一轮还没被接走的那些（只画属于眼前这条任务的） */
  const pendingInjectsHere = computed(() => {
    const r = activeRun.value
    if (!r) return [] as PendingInject[]
    return pendingInjects.value.filter((p) => p.rid === r.rid)
  })

  function dropPendingInject(id: string) {
    pendingInjects.value = pendingInjects.value.filter((p) => p.id !== id)
  }

  /** 回答结束后要接着发出的排队话（按原顺序，一条一条发） */
  const releaseQueue: { text: string; convId: string }[] = []
  /** 同一条会话同时只允许一轮（后端只有一串历史）；不同会话可以并行 */
  const releasingConvIds = new Set<string>()

  /** 切会话时再扫一遍：可能有上一轮没收尾完、或发送失败退回队列的话 */
  watch(activeId, () => { void flushReleaseQueue() })

  async function flushReleaseQueue() {
    if (!hasKey.value) return // 没 Key 时留在队列里，等用户配好后再发（别递归空转）
    // 只看「这条会话已经不在跑」的排队项——和用户在看哪条无关。当前那轮一结束
    // 就发；用户切到别的会话也不拦，话本来就是排在原来那条会话里的。
    const idx = releaseQueue.findIndex((x) => x.convId && !runOf(x.convId) && !releasingConvIds.has(x.convId))
    if (idx < 0) return
    const item = releaseQueue.splice(idx, 1)[0]
    releasingConvIds.add(item.convId)
    let started = false
    try {
      // 直接把会话 id 和正文交给 send：不借当前输入框，否则切走后会把 A 的话
      // 发到 B 的输入框状态上，连用户正在打的草稿和附件都会被一起带走。
      const sending = send({ convId: item.convId, text: item.text })
      started = !!runOf(item.convId) // send 在第一个 await 之前就 push 了 run
      await sending
    } finally {
      releasingConvIds.delete(item.convId)
      // 没真正发出去（比如刚好没 Key）就放回队首，别把用户的话吞了
      if (!started) releaseQueue.unshift(item)
    }
    // 没发出去的不要立刻重扫同一条，否则会陷入「取出来 → 退回 → 再取」的死循环
    if (started) void flushReleaseQueue()
  }

  // 没赶上这一轮：把字退回输入框，而不是让它凭空消失。
  // 追加而不是覆盖——用户可能已经在写下一句了，覆盖等于把刚打的字也吃了。
  function restoreInjectText(text: string) {
    input.value = input.value ? `${text}\n${input.value}` : text
  }

  /** 把一句话排到「等待插入」：只记账，不发给后端。
   *
   *  后端队列只在「立即发送」时才入（rushInject 带 immediate=true），否则它会在
   *  下一个模型调用边界就把话接走——用户看到的就是回答还没写完，自己的话已经被
   *  插进去、模型开始答下一句了。默认排队的话等当前这轮结束，再按原顺序接着发。 */
  async function injectMessage(_run: AIRun) {
    if (!hasKey.value) {
      toast.error(t('aiNeedKey'))
      openSettings()
      return
    }
    // 与正常发送同一套解析口径：技能胶囊只是输入框里的标记，不算正文。
    const raw = stripSkillTokens(input.value)
    const text = /^[\s/／]*$/.test(raw) ? '' : raw
    if (!text) return
    // 图片、插入文件、@ 引用与技能要跟着「一条新消息」做上下文组装
    // （过闸门、落盘、展开文档、拼技能提示），塞不进已经跑起来的那一轮。
    // 漏检 attachedFiles 会让文档静默留在输入框被带到下一条；漏检 mentions
    // 更糟——清空了 chip 却没把引用送进这一轮上下文。
    // 按钮在流式期已禁用，这里兜底键盘路径。
    if (
      attachments.value.length ||
      attachedFiles.value.length ||
      mentions.value.length ||
      pickedSkills.value.length
    ) {
      toast.error(t('aiInjectTextOnly'))
      return
    }

    const id = `inj-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
    pendingInjects.value.push({ id, rid: _run.rid, text })
    // 立刻清空输入框：字已经交出去了，留在框里会让下一次回车重复发送。
    input.value = ''
    attachments.value = []
    attachedFiles.value = []
    mentions.value = []
  }

  /**
   * 把一段程序生成的文本排进指定会话正在跑的那一轮的「等待插入」队列。
   *
   * 供计划批准这类「不是用户在输入框里敲的话」使用：不碰输入框/附件/技能，
   * 默认等当前回答结束后由 send 收尾自动作为下一条用户消息发出；用户也可以在
   * 横条上点「立即发送」提前接入。返回 none 表示这条会话当前没有在跑的轮次
   * （调用方应走正常发送），exists 表示相同文本已经排着（避免连点重复批准）。
   */
  function queueInjectText(convId: string, text: string): 'queued' | 'exists' | 'none' {
    const body = text.trim()
    if (!body) return 'none'
    const run = convId ? runOf(convId) : runs.value.find((r) => r.rid === draftRunId.value)
    if (!run) return 'none'
    for (const p of pendingInjects.value) {
      if (p.rid === run.rid && p.text === body) return 'exists'
    }
    pendingInjects.value.push({
      id: `inj-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
      rid: run.rid,
      text: body,
    })
    return 'queued'
  }

  /** 在「等待插入」那条上点「立即发送」：打断正在生成的回答，让它马上接这句话。
   *
   * 不打断的默认行为是「等模型把手上这段写完再接入」。长回答要吐十几秒，
   * 这期间横条一直挂着不动，用户会以为消息没送出去——所以给一个能催它的按钮。
   *
   * 打断是后端做的（immediate 字段）。这边只负责：按钮转等待态、失败时把字退回输入框。
   * 成功不需要做什么——后端接走时会发 inject_ack，那条横条自己就消失了。
   */
  async function rushInject(p: PendingInject) {
    if (p.rushed) return
    // 会话 id 从发起它的那一轮取：排队项只记 rid，用户此刻可能已经切到别的任务了。
    const run = runs.value.find((r) => r.rid === p.rid)
    const convId = run?.convId
    if (!convId) return
    p.rushed = true
    // 只有「确实打断了」才保持「正在打断…」：那时这句话马上会被接走，
    // 回执（inject_ack）会把它从横条上移除，按钮不用再变。
    let keeping = false
    try {
      const resp = await postStream('/ai/inject', { convId, id: p.id, message: p.text, immediate: true })
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
      p.sent = true // 后端已收到（哪怕这一刻没打断成功，它仍在后端队列里）
      const body = await resp.json().catch(() => null)
      if (body && body.interrupted === true) {
        keeping = true
      } else if (body && body.interrupted === false) {
        // 没打断成功 = 这一刻正在跑工具（模型没在生成），这句话还在队里，
        // 那一步做完就会接走。按钮退回可点状态并说清原因，别一直挂着「正在打断…」。
        toast.success(t('aiInjectRushBusy'))
      }
    } catch (e) {
      // 409 = 这一轮刚好结束了：这句话没进上下文，退回输入框（与 injectMessage 同一口径）。
      dropPendingInject(p.id)
      restoreInjectText(p.text)
      if (isStreamUnavailable(e)) {
        toast.error(t('aiStreamUnavailableHint'), { label: t('aiGoSettings'), run: openSettings })
      } else {
        toast.error(t('aiInjectMissed'))
      }
    } finally {
      // 除「确实打断了」以外一律复位。放在 finally 是因为：接口回空体、204、
      // 非 JSON 时原来没有任何分支复位，按钮会永久卡在「正在打断…」且无法再发
      // ——那是这条排队消息唯一的失败出口。
      if (!keeping) p.rushed = false
    }
  }

  /** 「等待插入」横条上的就地修改：改完继续排着，或再点「立即发送」。
   *
   *  没点过「立即发送」的：话只在本地账上，直接改 p.text 即可。
   *  点过的：话已进后端队列，用同一个 id 再 POST 一次（不带 immediate）——
   *  services/ai/ai_inject.go 的 push 对同 id 只更新文本、不重复入队，
   *  所以不必先撤回再重发。已被接走时后端返回 Queued=false，如实提示改不了。 */
  async function updateInjectText(p: PendingInject, text: string): Promise<boolean> {
    const body = text.trim()
    if (!body) {
      toast.error(t('aiInjectEditEmpty'))
      return false
    }
    if (body === p.text) return true
    if (p.sent) {
      const run = runs.value.find((r) => r.rid === p.rid)
      const convId = run?.convId
      if (!convId) return false
      try {
        const resp = await postStream('/ai/inject', { convId, id: p.id, message: body })
        if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
        const data = await resp.json().catch(() => null)
        if (data && data.queued === false) {
          toast.error(t('aiInjectEditGone'))
          return false
        }
      } catch {
        toast.error(t('aiInjectEditGone'))
        return false
      }
    }
    p.text = body
    return true
  }

  /** 「等待插入」横条上的撤回：把话退回输入框（可编辑后重发）。
   *
   *  没点过「立即发送」的：话只在本地账上，摘掉就行，纯前端。
   *  点过的：话已经在后端队列里，要先请后端摘除——摘不掉说明已被接走
   *  （成了对话的一部分），如实告诉用户撤不回。 */
  async function cancelInject(p: PendingInject) {
    if (p.sent) {
      const run = runs.value.find((r) => r.rid === p.rid)
      const convId = run?.convId
      if (convId) {
        try {
          const resp = await postStream('/ai/inject', { convId, id: p.id, cancel: true })
          const body = await resp.json().catch(() => null)
          if (!resp.ok || !body?.removed) {
            toast.error(t('aiInjectCancelGone'))
            return // 已被接走：横条留着（回执马上会把它换成正式气泡）
          }
        } catch {
          // 请求失败 = 队列可能已经随这一轮注销（409 同类）。本地摘掉不算错：
          // 这一轮收尾时它会因为不在后端队列里而不被当成已发送重发。
          p.sent = false
        }
      }
    }
    dropPendingInject(p.id)
    restoreInjectText(p.text)
  }

  // 把「流式跑到一半的这一段」定格成一条正式消息。//
  // 插入会在这里把一轮切成两段：用户这句话之后模型说的是对它的回答，和前面那段
  // 不是同一条回复。不切的话，用户会看到自己的话排在「已经写了一半的回答」上面，
  // 而实际上他看到的是自己插话前后各有一截回答。
  // 后端在同一个位置做同一件事（agent_run.go 的 saveSegment），两边的段落边界
  // 必须对齐，否则刷新前后同一条对话会读成不同的顺序。
  /**
   * 把流式期累积的分轮思考序列化成与后端同构的 JSON。
   *
   * 为什么前端也要会序列化：done / 段落冻结 / 中断这三条路径都是「本地固化一条
   * 消息」，不回库重拉（重拉会闪一下）。不带上分轮信息，冻出来的气泡就只有一整段
   * 或干脆没有思考——用户看到的就是「刚跑完思考就没了」，刷新才回来。
   * done 事件里带了后端权威的那份（reasoningRounds），优先用它。
   */
  /**
   * 忘掉某个会话的 runId 映射。
   *
   * runIds 只写不删会一直涨：每个被删掉的会话都留一条短字符串，
   * 且因为会话 id 不复用，它还永远不会被后续写入覆盖掉。
   */
  function forgetRun(convId: string) {
    const id = String(convId || '').trim()
    if (!id || !(id in runIds.value)) return
    const next = { ...runIds.value }
    delete next[id]
    runIds.value = next
  }
  function serializeReasonRounds(run: AIRun, tail: string, serverJSON = ''): string {
    const s = String(serverJSON || '').trim()
    if (s) return s
    const list = run.reasonRounds.map((r) => ({ round: r.round, text: r.text }))
    const t = String(tail || '').trim()
    if (t) {
      const last = list.length ? list[list.length - 1].round : 0
      list.push({ round: last + 1, text: t })
    }
    return list.length ? JSON.stringify(list) : ''
  }

  function freezeSegment(run: AIRun) {
    flushStream(run)
    const content = run.text
    if (!content && !run.reasoning && !run.tools.length) return
    const id = `ast-${Date.now()}-s${++segmentSeq}`
    const msg: StreamAIMessage = {
      id, conv_id: run.convId, role: 'assistant', content,
      created_at: new Date().toISOString(),
    }
    if (run.model) msg.model = run.model
    // 拼接版（导出、复制、旧渲染读它）+ 分轮版（新渲染读它）
    const roundsJSON = serializeReasonRounds(run, run.reasoning)
    const allReasoning = [...run.reasonRounds.map((r) => r.text), run.reasoning]
      .filter((s) => s && s.trim())
      .join('\n\n')
    if (allReasoning) msg.reasoning_content = allReasoning
    if (roundsJSON) msg.reasoning_rounds = roundsJSON
    if (run.tools.length) {
      msg.tool_calls = serializeTools(run.tools)
      msg.tool_rounds = countToolRounds(run.tools)
    }
    messages.value.push(msg)
    // 复用流式期已经渲染好的块，避免定格那一刻整段重新解析
    primeMessageBlocks(id, content, run.blocks.map((b) => b.html))
    // 缓冲清空：后面的内容属于下一段，落在新的气泡里
    run.text = ''
    run.buf = ''
    run.reasoning = ''
    run.reasonBuf = ''
    run.tools = []
    run.blocks = []
    clearLiveCache()
  }

  let segmentSeq = 0

  /**
   * 后台会话失败/断流的即时提示。toast 是全局渲染的（App.vue 统一挂载），
   * 用户停在别的页面也能看见；带上会话名才知道是哪一条出了问题。
   * 只有非当前会话才走这里——当前会话自己有报错横幅，再弹一条只会吵。
   */
  function notifyRunFailedAway(convId: string, reason: string) {
    const name = conversations.value.find((c) => c.id === convId)?.title || t('aiNewChat')
    toast.error(t('aiRunFailedNotify', { name, reason }))
  }

  /**
   * 发一条新消息。opts 是「排队代发」专用：指定原来那条会话和正文，
   * 完全不碰当前输入框——用户可能已经切到别的任务，那里有他的草稿和附件。
   */
  async function send(opts?: { convId?: string; text?: string }) {
    const delegated = !!opts
    // 先读后清：任何提前 return（没配 Key / 空消息 / 这条还在跑）都不能把标志
    // 留给下一次手动发送，否则那条用户发言将不再出现在气泡里。
    // 代发不属于眼前输入框的重试，别把 retryPending 吃掉。
    const reuseUserBubble = delegated ? false : retryPending.value
    if (!delegated) retryPending.value = false
    const convId = opts?.convId ?? activeId.value
    const here = convId === activeId.value
    // 只挡「这条任务自己」：别的任务在跑不该拦这里——并行就是为了能同时干两件事。
    // 拦在同一条会话上是因为后端对一条会话只有一串历史，两轮同时往里写就是互相踩。
    //
    // 新任务多判一个「这条草稿是不是已经在创建中」：会话 id 要等 conv 事件回来才有，
    // 这中间几百毫秒里连按两次回车，会多出一条并行的同题任务。
    const busy = convId ? runOf(convId) : runs.value.find((r) => r.rid === draftRunId.value)
    if (busy) {
      // 手动发送：这一句插进正在跑的那一轮（见 injectMessage / ai_inject.go）。
      // 代发的排队话绝不插话——它本来就是等这轮结束后才发的新消息，
      // 放回队列由 flushReleaseQueue 下一次扫描处理。
      if (!delegated) await injectMessage(busy)
      return
    }
    // 面板开着时按回车也能发（焦点还在 textarea 上），发出去就该收起来。
    // 代发用的是别的会话，关掉眼前这条的面板毫无道理。
    if (!delegated) plusOpen.value = false
    // 新一轮开始：上一轮的清单属于上一次提问，留着会让人以为这次也要做那些事。
    const planKey = convId || draftRunId.value
    if (planKey) planCards.delete(planKey)
    // 技能是「这一条消息」的指令，不在正文里：直接把胶囊里的名字传给后端。
    // 先取快照再清空——下面 input 一清，胶囊也跟着清，那时再读就没了。
    // 重试要沿用上一次的技能：失败重发时胶囊已经空了，拼个空数组等于
    // 把用户特意选的技能默默丢掉。
    const skillNames = delegated ? [] : pickedSkills.value.slice()
    if (skillNames.length) lastSkills.value = skillNames
    const skillPayload = delegated ? [] : (skillNames.length ? skillNames : (reuseUserBubble ? lastSkills.value : []))
    // 代发的正文是 injectMessage 里已经过 stripSkillTokens 的原话，别再借输入框
    const raw = delegated ? (opts.text || '') : stripSkillTokens(input.value)
    // 单独一个 `/` 只是要调技能菜单（没配技能时弹层为空，回车就会落到这里）：
    // 当成空正文挡住，别建出一条标题叫「/」、正文为空的任务。
    const text = /^[\s/／]*$/.test(raw) ? '' : raw
    // 只插了文件、正文一个字没写：后端对「空消息 + 无图片」直接拒（errEmptyMessage），
    // 附件无法单独成为一轮对话的起点。这里补一句最小正文让它能发出去；附件原文
    // 仍走 attachedFiles 通道独立展开，不会被这句话顶掉。
    // 图片不需要补：后端对「空消息 + 有图片」是放行的（纯图片提问）。
    const finalText = !delegated && !text && attachments.value.length === 0 && attachedFiles.value.length > 0
      ? t('aiAttachedOnlyText')
      : text
    // 与输入框发送键的启用条件保持一致：正文为空时，只要还挂着附件（图片或插入文件）
    // 就照发——附件内容本来就走 images / attachedFiles 两条独立通道带给模型。
    // 少判 attachedFiles 的那段日子里，只插文件不写字时按钮是亮的、点下去却在
    // 这里静默 return，看起来像「发送键坏了」。
    if (!finalText && (delegated || (attachments.value.length === 0 && attachedFiles.value.length === 0))) return
    if (!hasKey.value) {
      toast.error(t('aiNeedKey'))
      openSettings()
      return
    }
    // 发送时的模型名：流式结束前用户可能切档案（onModelChange 会回滚），
    // 事后读 activeProfile 拿到的是新值，所以此刻先定下来。
    const streamModel = streamModelOf()
    // 档案 id 同理要在这一刻定下来：流式期间用户可能给输入框换了模型，
    // 而这一轮已经按旧档案在跑，事后读会记错。
    const profileId = profileIdOf()
    // 这一轮自己的那份流式状态。放在 runs 里而不是几个全局 ref：
    // 用户切走之后事件还在来，必须写回**发起它的那条**；两条任务同时跑时更不能共用。
    runs.value.push({
      rid: `run-${++runSeq}`,
      convId,
      text: '',
      buf: '',
      reasoning: '',
      reasonBuf: '',
      tools: [],
      rules: [],
      compacts: [],
      attachReading: '',
      blocks: [],
      error: '',
      startedAt: performance.now(),
      elapsedMs: 0,
      flushTimer: null,
      tickTimer: null,
      ctrl: null,
      done: false,
      runId: '',
      reasonRounds: [],
      model: streamModel,
    })
    // 必须取回响应式代理再改：push 进去的是原始对象，直接改原始对象不会触发界面更新。
    const run = runs.value[runs.value.length - 1] as AIRun
    // 落地页发起的那条：在 conv 事件拿到会话 id 之前，它就是这个页面上的「当前这条」。
    if (!convId) draftRunId.value = run.rid
    markConvRunning(convId)
    // 把待发送附件组包为发送给模型的图片数组（file 带 dataUrl，url 带链接），
    // 同时生成渲染用的 imgList（file 直用 dataUrl，无需二次加载）。
    const imgs: PendingImage[] = delegated ? [] : attachments.value
    const imgList: AIMsgImage[] = imgs.map((a) => a.kind === 'url'
      ? { kind: 'url', url: a.url, name: a.name }
      : { kind: 'file', dataUrl: a.dataUrl, name: a.name })
    const imagesPayload = imgs.map((a) => a.kind === 'url'
      ? { kind: 'url', url: a.url, name: a.name }
      : { kind: 'file', dataUrl: a.dataUrl, name: a.name })
    // @ 引用只送「引用了谁」：内容由后端读（过 fsguard）并展开进上下文。
    // 先取快照再清空——下面几行会把 mentions 置空，那时再读就没了。
    // 重试要沿用上一次的引用：失败重发时输入框已经空了，重新拼一个空数组
    // 等于把用户 @ 过的文件默默丢掉（而他是为了这份材料才重试的）。
    const mentionSnapshot = delegated ? [] : mentions.value.map((m) => ({
      kind: m.kind, path: m.path || '', convId: m.convId || '', name: m.name,
    }))
    if (mentionSnapshot.length) lastMentions.value = mentionSnapshot
    const mentionPayload = mentionSnapshot.length ? mentionSnapshot : (reuseUserBubble ? lastMentions.value : [])
    // 插入文件送路径 + 名字（对话框选中）或名字 + content（粘贴/拖入只有字节），
    // 后端按后缀解析原文展开进上下文。快照先取再清空，重试时沿用上一次的。
    const attachedSnapshot = delegated ? [] : attachedFiles.value.map((f) => ({
      path: f.path, name: f.name, ...(f.content ? { content: f.content } : {}),
    }))
    if (attachedSnapshot.length) lastAttachedFiles = attachedSnapshot
    const attachedPayload = attachedSnapshot.length ? attachedSnapshot : (reuseUserBubble ? lastAttachedFiles : [])
    // 立即把用户消息显示出来，随后在消息区内等待 AI 流式回复
    const msg: AIMessage = {
      id: 'usr-' + Date.now() + '-' + Math.random().toString(36).slice(2, 7), conv_id: convId, role: 'user', content: finalText,
      created_at: new Date().toISOString(), imgList,
      // 本地气泡立刻标出技能，别等刷新才出现——「我选的技能到底生效了没有」
      // 正是用户在发出这一句时最想知道的事。
      skills: skillPayload.length ? JSON.stringify(skillPayload) : '',
      // 插入的文件也跟着用户气泡显示：只写 name/path，粘贴来源的 base64 原文
      // 不进消息（也就不进 DB），刷新后 chip 还在但不会把库撑大。
      attached_files: attachedPayload.length
        ? JSON.stringify(attachedPayload.map((f) => ({ name: f.name, path: f.path || undefined })))
        : '',
    }
    // 重试：那条 user 消息本来就在列表里，别再插一个重复气泡。
    // （后端 saveUserTurn 对「同内容 + 同图片」幂等，DB 里也不会多出一行）
    // 代发到别的会话时 messages 装的是眼前这条的历史，塞进去就是数据错位；
    // 后端会落库，用户切回去时 loadMessages 拿得到。
    if (here && !reuseUserBubble) messages.value.push(msg)
    if (here) scrollToBottom()
    if (!delegated) {
      input.value = ''
      attachments.value = []
      attachedFiles.value = []
      mentions.value = []
      // 技能胶囊随这一条消息一起用掉：输入框清空时里面的胶囊已经被富输入框一并清掉了
      // （它会 emit update:skills []），这里同步一份，避免面板在你还没看到新内容时还标「已选」。
      pickedSkills.value = []
    }
    // 上一次失败留下的报错：发了新的就该让它消失（只清这条会话的）。
    setConvError(convId, '')
    // 新的一轮 = 新的一批块：块缓存留着只会白占内存（原文一样时复用是安全的，
    // 但这里清掉不影响正确性，也顺手把上一条长回答的条目丢掉）。
    // 清的是「当前视图」的块缓存：代发到后台会话时别把用户正在看的 B 的渲染缓存冲掉
    if (here) clearLiveCache()
    startRoundTimer(run)
    // 这一轮是否以失败收尾：只用来决定「切走的那条会话该留绿点还是红点」。
    let runFailed = false
    try {
      const ctrl = new AbortController()
      run.ctrl = ctrl
      const resp = await postStream('/ai/stream', {
          convId,
          // 代发的是「原来那条会话」的排队消息（如计划批准在当前轮结束后补发）：
          // 模式 / 权限 / 档案都用那条会话自己的（后端对空字段按会话回落），
          // 不能拿此刻界面正打开的别的会话的属性去发。
          mode: delegated ? undefined : mode.value,
          // 快捷提示词（解释/翻译/总结/审阅）已改成直接填进正文的指令前缀，
          // 不再走 promptAction 一次性动作：正文即指令，所见即所得。
          // 归属只在新建时生效：后端忽略已有会话传来的 spaceId，
          // 免得「随便发一句话」就把任务搬了家。
          spaceId: convId ? undefined : (pendingSpaceId.value || undefined),
          message: finalText,
          // 新会话还没有 id，工作目录只能随这一次请求带过去（后端建会话时写库）。
          cwd: convCwd.value || undefined,
          images: imagesPayload,
          mentions: mentionPayload,
          // 插入的本地文件：只送路径 + 名字，后端按后缀解析成文本展开进上下文。
          attachedFiles: attachedPayload,
          // 技能：本次输入框里选的那些（可能为空数组 = 这条不用技能）。
          // 总是显式带上，后端就不必再猜「沿用上次」还是「这次没选」。
          skills: skillPayload,
          // 权限：每次都显式带。「缺省 = 沿用上次」在这里不成立——权限是每一条消息
          // 的执行口径，少带一次就可能按上一轮的完全访问静默执行。
          //
          // 默认档送 'default' 这个显式值（后端归一成空串）：送空串等于「没表态」，
          // 后端会回落到会话上存的档位，用户从「完全访问」切回「默认」就切不动了。
          // 代发不送：让后端沿用那条会话自己存的权限档。
          permission: delegated
            ? undefined
            : permissionLevel.value === 'full' ? 'full' : permissionLevel.value === 'readonly' ? 'readonly' : 'default',
          // 模型档案：每次都带输入框里选中的那个。用户在发送前刚切过模型时，
          // 库里还是上一轮的值，后端必须以这次请求为准。代发同理交给会话回落。
          profileId: delegated ? undefined : profileId,
          // 隔离工作区：已开工作区的会话传什么都无所谓（后端按会话记录续用），
          // 没开的才看这两个字段。分支空 = 用当前分支。
          worktree: worktreeEnabled.value || worktreeActive.value,
          worktreeBranch: worktreeBranch.value || undefined,
      }, ctrl.signal)
      if (!resp.ok) {
        // 服务端在进入流式之前就会拒掉一批请求（413 请求体过大 / 403 令牌失效 / 400 JSON 坏了）。
        // 这些响应是纯文本、没有 SSE 帧：不在这里拦，下面按 SSE 解析只会读出「什么都没发生」，
        // 用户看到的是转了一圈然后静默回到原样。把状态码和正文原样抛出来。
        let detail = ''
        try { detail = (await resp.text()).trim() } catch { detail = '' }
        throw new Error(`HTTP ${resp.status}${detail ? '：' + detail : ''}`)
      }
      if (!resp.body) throw new Error(t('aiNoResponseStream'))
      // 分帧细节（\n\n 分隔、跨 chunk 的半个汉字、多行 data）在 utils/aiSse.ts，
      // 这里只写「收到某个事件该做什么」。
      await readAiSse(resp.body, ({ event, data }) => {
        switch (event) {
          case 'plan': {
            // AI 更新了任务清单（plan_update 工具）：整份覆盖，不按序号增量合并。
            // 它可能重排过顺序、加过条目，按序号改就会把完成状态标到别的行上，
            // 而错位的勾选没人看得出来。
            const raw = Array.isArray(data.items) ? data.items : []
            const items = raw
              .map((it: { text?: unknown; status?: unknown; id?: unknown; stage?: unknown; dependsOn?: unknown }) => ({
                text: String(it?.text || ''),
                status: String(it?.status || 'todo'),
                // 这三项此前被丢掉，导致「改一项 / 跳过这项」拿不到目标 id，
                // 阶段/依赖也只是画着好看。按 id 定位才能做单项决策。
                id: it?.id ? String(it.id) : undefined,
                stage: Number(it?.stage) || 0,
                dependsOn: Array.isArray(it?.dependsOn) ? it.dependsOn.map((x: unknown) => String(x)) : undefined,
              }))
              .filter((it: { text: string }) => it.text)
            if (!items.length) break
            const key = run.convId || run.rid
            const card = { items, note: String(data.note || '') }
            planCards.set(key, card)
            // 同时记到这一轮：固化消息时挂到「生成它的那条回复」上，
            // 清单才跟着对话走，而不是浮在消息流末尾的下一轮下面。
            run.plan = card
            break
          }
          case 'token':
            // 写入这条流自己的普通缓冲，按帧批量提交到响应式状态
            if (data.text) { run.buf += data.text; scheduleStreamFlush(run) }
            break
          case 'reasoning':
            if (data.text) { run.reasonBuf += data.text; scheduleStreamFlush(run) }
            break
          case 'reasoning_round': {
            // 一轮思考结束：归档到 reasonRounds，当前缓冲清空。
            // 不归档的话十几轮的思考会实时糊成一段，而落库后是按轮贴的——
            // 「生成时看到的」与「刷新后看到的」必须是同一件事。
            const text = typeof data.text === 'string' ? data.text : ''
            if (!text) break
            run.reasonRounds.push({ round: Number(data.round) || 0, text })
            run.reasoning = ''
            run.reasonBuf = ''
            break
          }
          case 'tool':
            // 清单更新不画工具卡片：它已经有自己那张清单卡片了，
            // 再挂一条「调用 plan_update」只会让人以为 AI 在刷工具。
            if (String(data.name || '') === 'plan_update') break
            // 工具开始执行：先把卡片挂上去（「调用中」），不等结果。
            // 一个工具可能跑几秒（扫端口、读大文件），这几秒界面必须看起来是活的，
            // 否则用户会以为卡死并去点停止——那反而中断了本来正常的调用。
            run.tools.push({
              id: String(data.id || ''),
              name: String(data.name || ''),
              args: String(data.args || ''),
              round: Number(data.round) || 0,
              running: true,
              // 模型在参数 _activeForm 里自带的进行时短句（见后端 activeFormHint），
              // 活动行与卡片标题优先显示它；空串则回退工具动词。
              form: String(data.form || ''),
            })
            break
          case 'tool_output': {
            // 命令执行期间的实时输出（pip install / npm install / go build）。
            // 以前这些命令跑几十秒，卡片上只会从「正在执行」直接跳到一大段结果，
            // 中间看不出它是在下载依赖还是卡死了——用户往往因此去点停止。
            //
            // add 只能往后追加；tail 是「当前正在刷新的那一行」，每帧整体替换：
            // pip 的进度条用 \r 重写同一行，当成追加会刷出几十行一样的百分比。
            const tp = run.tools.find((x) => x.id === String(data.id || ''))
            if (tp) {
              const add = String(data.add || '')
              if (add) tp.live = (tp.live || '') + add
              tp.liveTail = String(data.tail || '')
            }
            break
          }
          case 'clarify_ask': {
            // 澄清卡已经挂起等回答（见 ai_clarify.go）：键由宿主生成，
            // 回传时用它而不是 tc.id——模型的 fn_call_id 会重复（同 approvalKey）。
            //
            // 事件不带 callId（工具层拿不到），按「还没有键的那张 clarify 卡」匹配：
            // 澄清通道是串行的，同一时刻最多一张卡在等。
            const ct = run.tools.find(
              (x) => x.name === 'clarify' && !x.clarifyKey && !x.clarifyAnswered && !x.clarifySkipped,
            )
            if (ct) {
              ct.clarifyKey = String(data.clarifyKey || '')
              ct.clarifyConvId = String(data.convId || '')
            }
            break
          }
          case 'approval': {
            // 写类 / 高危工具在宿主侧停下来等确认（见 ai_approval.go）。
            // 后端保证「先发 tool 再发 approval」，所以这里一定能找到卡片。
            const at = run.tools.find((x) => x.id === String(data.callId || ''))
            if (at) {
              at.approval = 'pending'
              at.riskNote = String(data.riskNote || '')
              at.rememberable = !!data.rememberable
              at.grantScope = String(data.grantScope || '')
              at.argsFull = String(data.argsFull || '')
              at.argsTruncated = !!data.argsTruncated
              at.timeout = Number(data.timeout) || 0
              at.approvalAt = Date.now()
              // 待批表的键用后端给的 approvalKey，不是这张卡自己的 id：
              // 模型的 fn_call_id 可能重复，两张卡会串台（见 ai_approval.go）。
              at.approvalKey = String(data.approvalKey || '')
              // 逐 hunk 摘要（file_patch，≥2 处编辑才有）：审批卡按它渲染勾选区
              const hunks = Array.isArray(data.hunks) ? data.hunks : []
              if (hunks.length) {
                at.hunks = hunks.map((h: { index?: unknown; path?: unknown; brief?: unknown }) => ({
                  index: Number(h?.index) || 0,
                  path: String(h?.path || ''),
                  brief: String(h?.brief || ''),
                }))
              }
              // 任务级计划清单（plan_submit）：审批卡按它们渲染整份计划
              at.planFiles = Array.isArray(data.planFiles)
                ? data.planFiles.map((f: unknown) => String(f || '')).filter(Boolean)
                : []
              at.planCommands = Array.isArray(data.planCommands)
                ? data.planCommands.map((c: unknown) => String(c || '')).filter(Boolean)
                : []
              // 会话由后端下发：用户可能在这张卡等着的时候切走再切回，
              // 那时 activeId 已经不是发起审批的那个会话了。
              at.approvalConvId = String(data.convId || '')
              // 后台那条会话在等确认：审批条只画在当前会话上（见模板），切走的人
              // 就完全看不到它在等——而它会一直等下去。这里必须喊一声。
              const aConv = String(data.convId || '')
              if (aConv && aConv !== activeId.value) {
                const name = conversations.value.find((c) => c.id === aConv)?.title || t('aiNewChat')
                toast.success(t('aiApprovalOtherConv', { name }))
              }
            }
            break
          }
          case 'tool_result': {
            // 结果回填到同一张卡片。按 id 找而不是按「最后一条」：
            // 一轮里可能并发调多个工具，回来的顺序不一定与发出顺序一致。
            const tc = run.tools.find((x) => x.id === String(data.id || ''))
            if (tc) {
              tc.running = false
              tc.ms = Number(data.ms) || 0
              tc.error = String(data.error || '')
              tc.result = String(data.result || '')
              // 人看的输出（命令的 stdout/stderr）：卡片正文用它，result 只是兜底。
              tc.output = String(data.output || '')
              // 实时缓冲留在那儿也没用：output 是完整版本，live 只是它跑到一半时的样子。
              tc.live = ''
              tc.liveTail = ''
              // dedup：与本次提问里之前某次调用完全相同，宿主没真执行。
              // 不标出来的话，两张一模一样的卡片看起来就是「工具跑了两遍」。
              tc.dedup = !!data.dedup
              // 澄清卡收敛：挂起式的答案进了工具结果，不再靠「后面有没有 user 消息」。
              // answered=true 表示用户答了，status=timeout/skipped 表示没答。
              // 出错（用户点了停止 / 工具超时）同样要把键清掉：后端已经不等了，
              // 留着一张可点的卡只会让用户对着死卡反复点。
              if (tc.name === 'clarify') {
                tc.clarifyKey = ''
                if (tc.error) {
                  tc.clarifySkipped = true
                } else {
                  try {
                    const cl = JSON.parse(tc.result) as { answered?: boolean; status?: string }
                    if (cl?.answered === true) tc.clarifyAnswered = true
                    else if (cl?.status === 'timeout') tc.clarifyTimedOut = true
                    else tc.clarifySkipped = true
                  } catch {
                    // 结果不是 JSON（旧会话 / 无通道分支）：按未答处理，卡片不再悬着
                    tc.clarifySkipped = true
                  }
                }
              }
              // 审批终态要在结果回填时收敛：此前只有卡片凭空消失，历史刷新后
              // 又被当成「等待确认」——用户以为那次操作还在等他点。
              if (data.denied === true) {
                tc.denied = true
                tc.approval = tc.timedOut ? 'expired' : 'denied'
              } else if (tc.approval === 'pending' && !data.error) {
                tc.approval = 'allowed'
              }
              tc.added = Number(data.added) || 0
              tc.removed = Number(data.removed) || 0
              tc.diff = String(data.diff || '')
              // 产物路径：本条回复的「产物」条在流式期就能挂出来，
              // 不必等 done 固化成历史消息。
              tc.path = String(data.path || '')
              // 编排类工具带回 run/node：流式期就能挂出 run 树，不用等整轮回填。
              tc.run_id = String(data.runId || '')
              tc.node_id = String(data.nodeId || '')
              // 写类工具刚产生了一个回滚点：立刻拉一次，让这张卡片上出现
              // 「回滚到此处」。等到 done 再拉的话，「改错了想马上退回去」
              // 这个最需要它的时刻恰好没有按钮。
              if ((tc.name === 'file_edit' || tc.name === 'file_write' || tc.name === 'doc_write' || tc.name === 'zip_pack') && !data.error) {
                void loadCheckpoints(run.convId)
              }
            }
            // 一轮工具结果已落库：让水位环在流式期间也能往上走，
            // 不必等到整轮结束（页面侧做节流）。
            ctxRefreshTick.value++
            break
          }
          case 'spawn_progress': {
            // 主 agent 正在等派活的结论（后端每 8 秒推一条，见 spawnHeartbeat）。
            // 这段时间它一个字都不出，这条汇总是界面上「它还活着」的唯一证据。
            const total = Number(data.total) || 0
            if (!total) break
            const done = Number(data.done) || 0
            const elapsed = Number(data.elapsedMs) || 0
            for (const tc of run.tools) {
              if (tc.name !== 'spawn_agent' || !tc.running) continue
              tc.groupDone = done
              tc.groupTotal = total
              tc.groupElapsedMs = elapsed
              // 组里已经全部回来：后端的 wg.Wait 马上结束，这张卡很快会收到
              // tool_result。不必在这里改 running——结果帧才是权威。
            }
            break
          }
          case 'child': {
            // 单个子 agent 的进度（见后端 childRelaySink）：按 callId 贴到那张派活卡上。
            // 不按 nodeId 维护映射：callId 每帧都带，省一层需要清理的状态。
            const tc = run.tools.find((x) => x.id === String(data.callId || ''))
            if (!tc) break
            const phase = String(data.phase || '') as NonNullable<typeof tc.child>['phase']
            const prev = tc.child
            if (phase === 'start') {
              tc.child = { phase }
            } else if (phase === 'tool') {
              tc.child = {
                phase,
                round: Number(data.round) || prev?.round || 0,
                tool: String(data.tool || ''),
                toolCallId: String(data.toolCallId || ''),
              }
            } else if (phase === 'tool_done') {
              tc.child = {
                ...(prev || { phase: 'tool_done' }),
                phase,
                ok: !!data.ok,
                ms: Number(data.ms) || 0,
              }
            } else if (phase === 'round' || phase === 'done') {
              tc.child = { ...(prev || { phase }), phase, round: Number(data.round) || prev?.round }
            }
            break
          }
          case 'conv':
            if (data.id) {
              // 发出第一条消息后立刻点开别的任务的人，不能被这条流拽回来：
              // 只有「还停在落地页等它」或「已经在这条会话上」才切过去。
              const adopt = draftRunId.value === run.rid || activeId.value === data.id
              run.convId = data.id
              markConvRunning(data.id)
              if (adopt) {
                if (draftRunId.value === run.rid) draftRunId.value = ''
                activeId.value = data.id
              }
            }
            // 会话是首次发送时才建的：它这时才拿到 space_id，侧栏要重取
            // 才知道该把它排到哪个空间下（否则要等下次刷新才出现）。
            if (data.spaceId) loadConversations()
            // 归属已随这次请求落库，待定值作废（下一条消息走的是 convId，不带 spaceId）。
            pendingSpaceId.value = ''
            // 首次发送时才建的会话，侧栏那条是本地占位：把库和后端实际采用的
            // 档案 id 补回去。少了 profile_id，切走再切回来就会回落到全局
            // 「最后选择」——如果用户之后在别处换过模型，这条任务的显示就错了。
            if (data.title !== undefined || data.profileId) {
              const i = conversations.value.findIndex((c) => c.id === data.id)
              if (i >= 0) {
                if (data.title !== undefined) conversations.value[i].title = data.title
                if (data.profileId) conversations.value[i].profile_id = String(data.profileId)
              } else loadConversations()
            }
            break
          case 'rules':
            // 本轮生效的项目规则文件（AGENTS.md / .quickdock/rules*）。
            // 只存内存、不落库：规则是「这次提问读了哪些文件」的执行时事实，不是对话内容。
            run.rules = Array.isArray(data.files)
              ? (data.files as Array<{ name?: string; bytes?: number; truncated?: boolean }>).map((f) => ({ name: String(f?.name || ''), bytes: Number(f?.bytes) || 0, truncated: !!f?.truncated }))
              : []
            break
          case 'compact': {
            // 上下文压缩的开始 / 结束（后端 ai_chat.go 的 buildAIMessagesWithin
            // 与请求前守卫都会发）。两条一组：start 先挂一行「正在压缩」，
            // done 到了就地把同一行改成「已压缩 48k → 12k」。
            //
            // 为什么不在 done 时才加：摘要本身是一次几秒的模型调用，
            // 这段时间界面上原本什么都没有——用户以为卡死了就会去点停止，
            // 而点完恰好吃掉一条正要写库的摘要。
            const num = (v: unknown) => (Number(v) || 0)
            const patch = {
              // 缺 kind 时按 history 处理：老版本事件里没有这个字段，
              // 而那时唯一会发 compact 的就是历史摘要。
              kind: data.kind === 'loop' ? ('loop' as const) : ('history' as const),
              attempted: data.attempted !== false,
              before: num(data.before),
              after: num(data.after),
              dropped: num(data.dropped),
              kept: num(data.kept),
              window: num(data.window),
              ceiling: num(data.ceiling),
              limit: num(data.limit),
              floor: num(data.floor),
              summary: !!data.summary,
            }
            const last = run.compacts[run.compacts.length - 1]
            if (data.phase === 'start' || !last || last.phase === 'done') {
              run.compacts.push({ id: ++runSeq, phase: 'start', ...patch })
            } else {
              // 已有待完成的 start：原地补齐。保留 id，否则那一行的 DOM
              // 会被重建，进度动画从头闪一下。
              Object.assign(last, patch, { phase: 'done' })
            }
            if (data.phase === 'done') ctxRefreshTick.value++
            break
          }
          case 'notice': {
            // 后端主动告知的过程事件（上下文超窗已压缩、引用读取失败等）。
            // 必须让用户看见：多条问题一起消失时，不说一声就像「AI 忽然忘事」。
            // level 决定颜色：引用失败是「没做成」，不该以绿条出现。
            //
            // 现在可能有好几条任务同时跑，后台那条的提示只有一句话会让人一头雾水
            // ——前面挂上它的任务名，才知道是谁在说。
            //
            // 文案一律按 code 取 i18n（见 utils/aiNotice）：后端只给结构化参数，
            // 不再把中文写死在事件里。
            const message = aiEventText(data, t)
            if (message) {
              // 附件解析是发请求前的预处理，可能耗时几十秒：画在对话区的过程行，
              // 不弹 toast（一闪而过会让人以为卡死），也不伪装成工具卡。
              if (data.code === 'attachReading') {
                run.attachReading = message
              } else {
                const away = run.convId && run.convId !== activeId.value
                const who = away ? (conversations.value.find((c) => c.id === run.convId)?.title || '').trim() : ''
                const text = who ? `${who} · ${message}` : message
                if (data.level === 'error') toast.error(text)
                else toast.success(text)
              }
            }
            break
          }
          case 'cwd':
            // 后端本轮才定下工作目录（普通任务的专属目录是首次发送时才建的，
            // 空间任务的目录也可能这时才回退到空间的）。不回传的话工具栏那条
            // 指示要等切走再切回才出现，而用户此刻正想知道文件会写到哪。
            if (data.cwd) {
              // 写回这一轮**发起时**的那条会话，不是当前打开的那条：
              // 用户可能已经切到别的任务看历史，把 A 的目录写到 B 上就是数据错位。
              const ci = conversations.value.findIndex((c) => c.id === run.convId)
              if (ci >= 0) conversations.value[ci].cwd = String(data.cwd)
              // 工具栏只在这一轮就是用户正在看的那条时才跟着变：切走之后把 A 的
              // 目录显示在 B 的工具栏上，比不显示更糟。
              if (run.convId === activeId.value || draftRunId.value === run.rid) {
                convCwd.value = String(data.cwd)
              }
            }
            break
          case 'inject_ack': {
            // 后端把这句话接进这一轮了（可能在几十秒之后，等模型手上那一步做完）。
            // 到这里它才成为「真的发出去过的一句话」——之前只是排队。
            const iid = String(data.id || '')
            const itext = String(data.text || '')
            dropPendingInject(iid)
            if (!itext) break
            // 同一句只认第一次回执（见 ackedInjectIds）。
            if (iid) {
              if (ackedInjectIds.has(iid)) break
              ackedInjectIds.add(iid)
              if (ackedInjectIds.size > 64) {
                const oldest = ackedInjectIds.values().next().value
                if (oldest) ackedInjectIds.delete(oldest)
              }
            }
            // 用户可能已经把会话切走了：这一轮的内容后端已经落库，回来时 loadMessages
            // 会拿到；这里只把排队项清掉，绝不能往眼前这条会话的消息列表里塞。
            const here = !run.convId || run.convId === activeId.value || draftRunId.value === run.rid
            if (!here) break
            // 先把已经吐出来的半段定格（见 freezeSegment），再接上这句话：
            // 顺序反过来的话，用户的话会排在自己已经看到的回答上面。
            freezeSegment(run)
            messages.value.push({
              id: 'usr-' + Date.now() + '-' + Math.random().toString(36).slice(2, 7),
              conv_id: run.convId, role: 'user', content: itext,
              created_at: new Date().toISOString(),
            } as AIMessage)
            scrollToBottom()
            break
          }
          case 'done':
            if (data.convId) {
              run.done = true
              // 轨迹 runId（WP1 修复）：普通对话没有 spawn_agent，工具结果里
              // 永远不带 run_id，只能由 done 事件把它带回来。
              if (typeof data.runId === 'string' && data.runId) {
                run.runId = data.runId
                // 同时记进会话映射：run 马上就要被摘掉，这张表才是持久的那个。
                runIds.value = { ...runIds.value, [data.convId]: data.runId }
              }
              // 这一轮里可能刚起了后台任务（模型往往「起完就收尾」）。徽标是 20s 轮询的，
              // 不等下一次：否则用户刚看完「已在后台启动」，抬头却看不到那个数字。
              void refreshJobBadge()
              // 用户已经切到别的会话：这一轮的内容后端已经落库，回来时 loadMessages
              // 会拿到。**绝不能**往 messages 里塞 —— 那是另一条会话的列表。
              // 但「结束」这件事本身还是要处理：给那条会话留个绿点。
              const here = data.convId === activeId.value
              if (here) {
                // 立即 flush，把缓冲里的尾部文字全部落到响应式状态
                flushStream(run)
                const content = run.text
                const reasoning = run.reasoning
                // 有工具记录也必须固化消息：模型可能「调了 3 个工具但没写答案」，
                // 这时 content 是空的，但用户需要看到它做了什么、钱花在哪。
                if (content || reasoning || run.tools.length) {
                  const msg: StreamAIMessage = { id: `ast-${Date.now()}`, conv_id: data.convId, role: 'assistant', content: content || '', created_at: new Date().toISOString() }
                  // 模型名由后端回传（它就是落库的那份），拿不到才退回发送时的档案
                  const usedModel = String(data.model || run.model || '').trim()
                  if (usedModel) msg.model = usedModel
                  // 分轮思考：优先用后端在 done 里给的权威 JSON（与库里逐字节一致），
                  // 拿不到再按本地累积重建——否则冻结出来的气泡与刷新后长得不一样。
                  const doneRounds = serializeReasonRounds(run, reasoning, String(data.reasoningRounds || ''))
                  const doneAll = [...run.reasonRounds.map((r) => r.text), reasoning]
                    .filter((s) => s && s.trim())
                    .join('\n\n')
                  if (doneAll) msg.reasoning_content = doneAll
                  if (doneRounds) msg.reasoning_rounds = doneRounds
                  // 工具记录落到消息上，刷新前就不用重新拉一次会话。
                  // 序列化时丢掉 running：库里存的是「发生过什么」，不是「界面此刻什么样」。
                  if (run.tools.length) {
                    msg.tool_calls = serializeTools(run.tools)
                    msg.tool_rounds = Number(data.toolRounds) || countToolRounds(run.tools)
                  }
                  // 规则文件跟着这条回复走，而不是挂在页面顶上：用户事后想问的是
                  // 「这条回答当时读了什么约定」，刷新后消失也无所谓（下次提问会重读）。
                  if (run.rules.length) msg.rules = run.rules.slice()
                  // 清单跟着「生成它的这条回复」走。plan 事件与正文同属这一轮，
                  // 挂在这条消息上，下一轮回答就不会平白顶着上一轮的清单。
                  if (run.plan) msg.plan = run.plan
                  messages.value.push(msg)
                  // 复用流式期已渲染好的块 HTML，避免落地瞬间整条重新解析
                  primeMessageBlocks(msg.id, content, run.blocks.map((b) => b.html))
                  // 记录本条回复的耗时/token，用于在消息下方展示
                  const stat: AIStreamStat = {
                    elapsedMs: Math.round(performance.now() - run.startedAt),
                    firstTokenMs: Number(data.firstTokenMs) || 0,
                    promptTokens: Number(data.promptTokens) || 0,
                    completionTokens: Number(data.completionTokens) || 0,
                    cachedTokens: Number(data.cachedTokens) || 0,
                    // 后端算好带回来；三态由下面两个标记区分，不能把「没金额」
                    // 一律当成 0 —— 未计价和费用未知是两回事。
                    cost: Number(data.cost) || 0,
                    pricingMissed: !!data.pricingMissed,
                    costUnknown: !!data.costUnknown,
                    // 工具轮次：token 里已经含了这些轮次的消耗，
                    // 但「同一个价钱、是模型自己想多了还是真查了五轮」是两回事。
                    toolRounds: Number(data.toolRounds) || 0,
                    profileMs: Number(data.profileMs) || 0,
                    contextMs: Number(data.contextMs) || 0,
                    buildMs: Number(data.buildMs) || 0,
                    compactMs: Number(data.compactMs) || 0,
                    traceIncomplete: !!data.traceIncomplete,
                  }
                  statMap.set(msg.id as string, stat)
                  // 同步到消息对象：刷新后由 DB 里的同名字段接管，展示逻辑不用分两套
                  Object.assign(msg, {
                    prompt_tokens: stat.promptTokens,
                    completion_tokens: stat.completionTokens,
                    cached_tokens: stat.cachedTokens,
                  })
                  scrollToBottom()
                }
              }
              // 无论用户是否还看着这条会话，这一轮都结束了。半截气泡 / 工具卡片
              // 由 finally 里把 run 摘掉收走；后台那条的内容已经在库里，
              // 留在内存里只会白占地方。
              markConvFinished(data.convId)
              loadConversations()
            }
            break
          case 'error': {
            // 报错只画给「用户正在看的那条会话」：切走之后把 A 的报错横幅挂到 B 上，
            // 用户会以为是自己刚打开的那条出了问题。后台那条改成红点（见 finally），
            // 报错本身留在它自己的会话上，切回去能看见。
            // 后端给的 code 优先（本地化），没有 code 才用它的中文兜底；
            // 两者都空才用通用文案——别把一句英文都没配的空白横幅丢给用户。
            const errText = aiEventText(data, t) || t('aiUnknownError')
            run.error = String(errText)
            if (run.convId && run.convId !== activeId.value) {
              runFailed = true
              // 后台那条失败了也要让用户立刻知道，不能只留一个红点等他切回来。
              notifyRunFailedAway(run.convId, run.error)
              break
            }
            flushStream(run)
            break
          }
        }
      })
    } catch (e) {
      // 中断（AbortError）不算失败：那是用户自己点的停止。
      if (e && typeof e === 'object' && 'name' in e && e.name !== 'AbortError') {
        const unavailable = isStreamUnavailable(e)
        const msg = unavailable ? t('aiStreamUnavailableHint') : getErrorMessage(e)
        run.error = msg
        const hereNow = !run.convId || run.convId === activeId.value || draftRunId.value === run.rid
        if (unavailable && hereNow) {
          toast.error(msg, { label: t('aiGoSettings'), run: openSettings })
        }
        // 报错横幅同理只给当前会话；后台那条留红点 + 全局提示。
        if (run.convId && run.convId !== activeId.value) {
          runFailed = true
          notifyRunFailedAway(run.convId, msg)
        }
      }
    } finally {
      // 这一轮属于谁、用户还在不在看它。整个收尾都按这两个值判断：
      // 切走之后事件还在来，收尾绝不能碰用户正在看的另一条会话。
      const runID = run.convId
      const here = !runID || runID === activeId.value || draftRunId.value === run.rid
      // 读完了却既没收到 done、也没有 error、也不是用户点的停止 —— 这是断流
      // （后端崩了、SSE 被中间层截断、网络断）。不判这一条的话它会走「用户点了停止」
      // 的分支：用户只看到一条半截回答，没有任何提示，也无从知道该不该重发。
      const broken = !run.done && !run.error && !run.stoppedByUser
      if (broken) {
        run.error = t('aiStreamInterrupted')
        if (here) toast.error(run.error)
        // 切走的那条断流了同样要通知：否则用户只看到侧栏红点，
        // 不知道那半截回答是「断了」还是「正常结束」。
        else notifyRunFailedAway(runID, run.error)
      }
      // 中断（用户点停止）时：把已生成的内容固化成一条正式消息，避免内容凭空消失。
      // 之前 stop() 只是 abort，已收到的文字既没进 messages 也没清空，
      // 结果是「AI 一直在回复」但内容卡在半截、也无法复制。
      // 必须先 flush：否则还留在缓冲里（run.buf）的尾部文字会随 clear 一起丢掉。
      //
      // done 已经固化过就不再补（run.done）：否则一条正常结束的回复会变成
      // 「正式回答 + 半截回答」两条。
      if (here) flushStream(run)
      else if (run.flushTimer) { clearTimeout(run.flushTimer); run.flushTimer = null }
      // 中断时也可能已经有工具卡片：模型调了工具、结果还没回来用户就点了停止。
      // 这些记录同样要固化——「调过但没结果」本身就是这次中断发生过的事实。
      const hadTools = run.tools.length > 0
      if (!run.done && (run.text || run.reasoning || hadTools)) {
        // 只往「用户还停留着的那个会话」里补气泡。切走之后后端仍会把半截内容落库
        // （带 stopped 标记），但绝不能塞进另一个会话的消息列表。
        if (here && runID) {
          const aid = `ast-${Date.now()}-stop`
          const msg: StreamAIMessage = { id: aid, conv_id: runID, role: 'assistant', content: run.text || '', created_at: new Date().toISOString(), stopped: true }
          // 断流也留半截内容，但标记要分开：卡片上写「已中断」还是「连接中断」，
          // 决定用户回来时是「哦我当时停了」还是「哦当时断了，得重发」。
          if (broken) msg.interrupted = true
          // 中断时后端还没发 done，模型名用发送时记下的那份
          if (run.model) msg.model = run.model
          const stopRounds = serializeReasonRounds(run, run.reasoning)
          const stopAll = [...run.reasonRounds.map((r) => r.text), run.reasoning]
            .filter((s) => s && s.trim())
            .join('\n\n')
          if (stopAll) msg.reasoning_content = stopAll
          if (stopRounds) msg.reasoning_rounds = stopRounds
          if (hadTools) {
            msg.tool_calls = serializeTools(run.tools)
            msg.tool_rounds = countToolRounds(run.tools)
          }
          // 与正常完成同口径：清单挂到这条中断的回复上。
          if (run.plan) msg.plan = run.plan
          messages.value.push(msg)
          // 同样复用流式期已渲染的块
          primeMessageBlocks(aid, run.text || '', run.blocks.map((b) => b.html))
          const stat: AIStreamStat = {
            elapsedMs: Math.round(performance.now() - run.startedAt),
            firstTokenMs: 0,
            promptTokens: 0,
            completionTokens: 0,
            cachedTokens: 0,
            toolRounds: hadTools ? countToolRounds(run.tools) : 0,
          }
          statMap.set(aid, stat)
        }
      }
      // 没点「立即发送」的排队消息：默认不打断这一轮。这轮已经结束，把它们按
      // 原顺序作为新消息接着发（releaseQueue 一条一条发，见 flushReleaseQueue）。
      // 发到的是原来那条会话，跟用户此刻在看哪条无关——切走了也照发。
      const stranded = pendingInjects.value.filter((p) => p.rid === run.rid)
      if (stranded.length) {
        pendingInjects.value = pendingInjects.value.filter((p) => p.rid !== run.rid)
        for (const p of stranded) {
          // 点过「立即发送」的那句已经在后端队列里了，别在这里再发一遍
          if (!p.sent) releaseQueue.push({ text: p.text, convId: runID || '' })
        }
      }
      // 报错留在它自己的会话上：侧栏红点之外，切回来还能读到原因。
      if (run.error) setConvError(runID, run.error)
      // 这条流到此为止：从 runs 里摘掉。界面上的半截气泡、工具卡片、计时条
      // 都跟着 activeRun 一起消失（内容已经固化进 messages，或已由后端落库）。
      runs.value = runs.value.filter((r) => r.rid !== run.rid)
      if (draftRunId.value === run.rid) draftRunId.value = ''
      stopRoundTimer(run)
      // 这一轮结束：正看着这条会话的不需要任何标记，切走了的留一个绿点（失败是红点）
      // 等他回来 —— 否则用户永远不知道「刚才那条跑完了没有」。
      //
      // run.error 也要算进失败：错误发生在当前会话时只画横幅、不置 runFailed，
      // 若用户在那之后、收尾之前切走，就会留下一个绿点，而点进去是报错。
      markConvFinished(runID, runFailed || !!run.error)
      // 清单收口：模型只在主动调 plan_update 时才改状态，最后一步常常直接给答案、
      // 忘了把正在做的那条打勾。不收口的话那张卡会一直转圈——表现就是「任务明明
      // 跑完了，清单还卡在第 2 步」，直到下一条消息触发下一次 plan_update 才动。
      settlePlanCard(runID)
      // 流式结束后尾块不再是「进行中」：补一次扫描，把最后一张图（可能就在结尾）画出来
      if (here) scheduleMermaidScan()
      // 在别的页面期间回答跑完了：给侧栏一个未读点，否则用户不知道已经能看
      if (!pageActive.value) aiFinishedUnread.value = true
      // 这一轮的 fetch 已经结束：清掉控制器引用，避免已结束的流还挂着可取消句柄
      run.ctrl = null
      // run 已从列表摘掉，现在满足 flushReleaseQueue 的「这条会话没在跑」条件
      void flushReleaseQueue()
    }
  }

  /**
   * settlePlanCard 一轮结束后，把清单里还挂着「正在做」的条目收口成「未完成」。
   *
   * 为什么必须做：status 只有模型主动调 plan_update 才会变，而它最后一步常常
   * 直接给答案就结束，那条 doing 于是永远停在那里转圈。用户看到的是「任务跑完了、
   * 清单还在动」，而且在下一条消息触发下一次 plan_update 之前都不会变。
   *
   * 收成 stopped 而不是 done：那一步确实没被确认完成，标成已完成是在骗人。
   *
   * 两处都要改，缺一不可：planCards 是内存索引（下一轮 / hydrate 用它），
   * messages 里那条 assistant 的 m.plan 才是界面实际渲染的对象。二者在 plan
   * 事件里指向同一个 card，收口若只 set Map（换了个新对象），m.plan 仍是旧的
   * doing 引用，v-memo 盯 m.plan 没变就不重渲染——表现就是「回答完了清单还在转」。
   */
  function settlePlanCard(convId: string) {
    if (!convId) return
    const card = planCards.get(convId)
    if (!card) return
    let changed = false
    const items = card.items.map((it) => {
      if (it.status !== 'doing') return it
      changed = true
      return { ...it, status: 'stopped' }
    })
    if (!changed) return
    const settled = { items, note: card.note }
    planCards.set(convId, settled)
    // 固化到消息上的那份也要换成新对象：v-memo 按 m.plan 的引用决定是否重绘，
    // 原地改 items 不会触发。只收口当前会话的消息，别的会话不该被顺带改。
    for (let i = messages.value.length - 1; i >= 0; i--) {
      const m = messages.value[i]
      if (m.role === 'assistant' && m.plan === card) m.plan = settled
    }
  }

  /**
   * 告诉后端「这一轮是用户主动停的」。
   *
   * 为什么不能只 abort：点停止最直接的做法是 abort 掉 fetch，而从服务端看，
   * abort 与刷新页面、关闭窗口、网络断完全一样——都是连接没了。后端因此只能
   * 把两者都记成「用户中断」，于是刷一下页面，通知中心就多一条「AI 回答已停止」。
   *
   * 失败不重试也不提示：这是一条尽力而为的旁路信号，最坏情况是通知措辞不准，
   * 不该让它影响停止本身。
   */
  async function tellStop(convId: string) {
    if (!convId) return
    await postStream('/ai/stop', { convId })
  }

  /**
   * 停止某条流。默认停「当前打开的那条」；删会话/删空间时要停指定的那条。
   *
   * abort 之后 finally 会照常收尾（把已生成的半截内容固化下来），所以这里只负责掐流。
   */
  function stop(target?: AIRun | string) {
    const run = typeof target === 'string' ? runOf(target) : (target || activeRun.value)
    if (!run) return
    // 先打标再 abort：finally 要据此区分「用户停的」和「流断了」（见 stoppedByUser）。
    run.stoppedByUser = true
    // 顺序不能反：连接一断后端就开始收尾，那时再发信号已经没人收了。
    // 但有上限——本地 HTTP 正常几毫秒，出问题也不能让停止按钮卡在那里。
    void Promise.race([
      tellStop(run.convId).catch(() => { /* 旁路信号，失败就算了 */ }),
      new Promise((resolve) => setTimeout(resolve, 200)),
    ]).finally(() => run.ctrl?.abort())
  }

  return {
    runIds,
    forgetRun,
    send,
    stop,
    tellStop,
    /** 把一句话插进正在跑的那一轮（发第二句时用） */
    injectMessage,
    /** 程序生成的文本（计划批准等）排队等当前轮结束后发；返回 none 表示没在跑 */
    queueInjectText,
    /** 「等待插入」横条上的立即发送 */
    rushInject,
    /** 「等待插入」横条上的就地修改 */
    updateInjectText,
    /** 「等待插入」横条上的撤回：退回输入框，可编辑后重发 */
    cancelInject,
    pendingInjects,
    pendingInjectsHere,
    ctxRefreshTick,
  }
}
