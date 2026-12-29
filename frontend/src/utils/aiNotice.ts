// 后端 AI 事件（notice / error）的文案渲染。
//
// 后端只给 code + params，不写中文：界面语言由前端决定，同一句话在
// zh-CN / en-US 两份字典里各有一份。message 是兜底——老后端没带 code、
// 或这里漏配了键时直接显示它（那也是用户此前看到的那句话，不会变成空白）。
//
// 这个文件刻意不 import vue：它是纯函数，便于单测，也让 useAiRuns 与
// 设置页的「测试连接」共用同一个口径。
const AI_EVENT_I18N: Record<string, string> = {
  // 过程提示
  wireTrimmed: 'aiNoticeWireTrimmed',
  skillNarrowed: 'aiNoticeSkillNarrowed',
  contextPressure: 'aiNoticeContextPressure',
  upstreamRetry: 'aiNoticeUpstreamRetry',
  modelFallback: 'aiNoticeModelFallback',
  budgetWrapUp: 'aiNoticeBudgetWrapUp',
  budgetWrapUpSub: 'aiNoticeBudgetWrapUpSub',
  deadlineWrapUp: 'aiNoticeDeadlineWrapUp',
  deadlineWrapUpSub: 'aiNoticeDeadlineWrapUpSub',
  overflowCompacted: 'aiNoticeOverflowCompacted',
  reasoningOnly: 'aiNoticeReasoningOnly',
  noProgress: 'aiNoticeNoProgress',
  toolErrors: 'aiNoticeToolErrors',
  roundLimit: 'aiNoticeRoundLimit',
  attachRejected: 'aiNoticeAttachRejected',
  attachReading: 'aiNoticeAttachReading',
  mentionsRejected: 'aiNoticeMentionsRejected',
  // 致命错误（event: error）
  keyMissing: 'aiNoticeKeyMissing',
  emptyMessage: 'aiNoticeEmptyMessage',
  dbNotReady: 'aiNoticeDBNotReady',
  convGone: 'aiNoticeConvGone',
  convBusy: 'aiNoticeConvBusy',
  // 设置页「测试连接」的成功回执（bound 方法返回，不是事件）
  testOK: 'aiTestOK',
}

/** 事件负载里与文案有关的字段 */
export interface AiEventPayload {
  code?: unknown
  params?: unknown
  message?: unknown
  error?: unknown
  /** wireTrimmed 的老字段（改造前只下发它） */
  count?: unknown
}

type Translate = (key: string, named?: Record<string, unknown>) => string

/**
 * 把一条事件负载渲染成当前语言的文案。
 *
 * 返回空串表示「这条事件没什么可说的」，调用方自行决定兜底。
 */
export function aiEventText(data: AiEventPayload | null | undefined, t: Translate): string {
  if (!data) return ''
  const code = typeof data.code === 'string' ? data.code : ''
  const key = code ? AI_EVENT_I18N[code] : ''
  if (!key) {
    if (data.message) return String(data.message)
    return data.error ? String(data.error) : ''
  }
  const params: Record<string, unknown> = {}
  const raw = data.params && typeof data.params === 'object'
    ? (data.params as Record<string, unknown>)
    : {}
  for (const [k, v] of Object.entries(raw)) {
    // 数组参数（被拒的文件名）按当前语言的分隔符拼接：后端不该猜界面语言，
    // 直接 join 成字符串又会把「、」带进英文界面。
    params[k] = Array.isArray(v) ? v.map((x) => String(x)).join(t('aiNoticeListSep')) : v
  }
  // 上游重试的 reason 有两种来源：带 status 就是 HTTP 码（不翻译），
  // 不带就是网络层失败，用本地化文案。
  if (code === 'upstreamRetry') {
    params.reason = params.status === undefined
      ? t('aiNoticeReasonNetwork')
      : `HTTP ${Number(params.status) || 0}`
  }
  // 兼容只下发 count 的老事件（wireTrimmed）。
  if (code === 'wireTrimmed' && params.n === undefined) params.n = Number(data.count) || 0
  // 超时收尾同时服务于主对话与子 agent，params.sub 区分两种话术。
  const resolvedKey = code === 'deadlineWrapUp' && params.sub
    ? AI_EVENT_I18N.deadlineWrapUpSub
    : key
  const text = t(resolvedKey, params)
  // 收尾时清单还有未完成项：补一句「怎么接着做」，让用户不必自己想起要打「继续」。
  // 后端只在主对话的收尾事件里带 pending，子 agent 不会带。
  const pending = Number(params.pending) || 0
  return pending > 0 ? `${text} ${t('aiNoticePendingPlan', { pending })}` : text
}
