/**
 * AI 用量口径的统一格式化。
 *
 * 这三处曾逐字重复在 AIPage / AiMessageList / SettingsAI 里：设置页总量、每日柱、
 * 模型表、聊天气泡的单条统计必须显示成「同一种钱 / 同一种 token 数」，否则用户
 * 在同一屏里会对不上账。口径有变动只改这里。
 *
 * 注意：AgentRunTree / AiTraceDrawer 里的同名函数是有意的不同口径（空串表示
 * 「不显示」、列宽更窄时精度不同），不要误并进来。
 */

/** token 数折算成 k/M：真实对话的 input 常是几万到几十万，原样打印会撑爆列宽。 */
export function fmtTokens(n: number): string {
  if (!n) return '0'
  if (n >= 1e6) return (n / 1e6).toFixed(n >= 1e7 ? 1 : 2) + 'M'
  if (n >= 1e3) return (n / 1e3).toFixed(n >= 1e4 ? 0 : 1) + 'k'
  return String(n)
}

/**
 * token 三段口径：未缓存输入 + 缓存命中 + 输出 = 总量。
 *
 * cached 已经包含在 prompt 里（见后端 ai_usage.go），再相加会把省钱的调用
 * 当成花得更多。命中率的分母统一用 prompt——用 prompt+completion 会让同一笔
 * 用量在状态栏与统计弹窗里差一个百分点。
 * 尾部统计行 / 状态栏胶囊 / 会话统计弹窗三处都从这里取数，只各自决定文案。
 */
export interface TokenSegments {
  input: number
  cached: number
  output: number
  total: number
  hitPct: number
}
export function tokenSegments(prompt: number, completion: number, cached: number): TokenSegments {
  const p = Math.max(0, prompt || 0)
  const c = Math.max(0, Math.min(cached || 0, p))
  const out = Math.max(0, completion || 0)
  return {
    input: p - c,
    cached: c,
    output: out,
    total: p + out,
    hitPct: p > 0 ? Math.round((c * 1000) / p) / 10 : 0,
  }
}

/** 费用格式化：小额多给两位小数，否则 ¥0.00 会把「几乎不要钱」和「免费」混为一谈。 */
export function fmtCost(n: number): string {
  if (!n) return '¥0'
  if (n >= 1) return '¥' + n.toFixed(2)
  if (n >= 0.01) return '¥' + n.toFixed(3)
  return '¥' + n.toFixed(4)
}

/**
 * AI 任务耗时格式化：毫秒 → 人类可读。
 *   <1s   → 「540ms」（短任务保留精度）
 *   <1min → 「54s」
 *   <1h   → 「5m12s」（分:秒，秒补零）
 *   否则  → 「1h20m」
 *
 * 此前逐字重复在 AIPage / AiJobsBar / AiRoundBar / AiJobDoneCard 四处，
 * 同一任务在横条、计时条、统计行、完成卡片上必须显示同一个时长。
 * 注意与 utils/ssh 的 formatDuration 语义不同：那个是终端会话存活时长
 * （按秒取整、带「天」档），这里要给毫秒级任务保留精度，不要合并。
 */
export function formatAiDuration(ms: number): string {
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
