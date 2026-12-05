/**
 * 把 AI 一次性问答（AIAsk / ask-stream）抛出的底层错误译成用户看得懂的提示。
 *
 * 后端把模型网关的原文一路透传，失败时用户看到的是
 *   Post "http://127.0.0.1:3425/chat/completions": dial tcp 127.0.0.1:3425:
 *   connectex: No connection could be made because the target machine actively refused it.
 * 这种文本对排查有用，但对「现在该怎么办」毫无帮助。这里按错误类型给出原因
 * 与下一步动作；原始错误仍由调用点的 logErr 记进日志，不会丢失排查线索。
 *
 * 只处理 AI 链路：普通业务错误请继续用 utils/error.ts 的 getErrorMessage。
 */

type Translator = (key: string, params?: Record<string, unknown>) => string

/** 从网关原文里抠出服务地址，用来告诉用户具体是哪一个端点连不上。 */
function extractEndpoint(msg: string, t: Translator): string {
  const url = msg.match(/https?:\/\/([^\/"\s]+)/i)
  if (url) return url[1]
  const dial = msg.match(/dial tcp\s+([^\s:]+(?::\d+)?)/i)
  return dial ? dial[1] : t('aiErrUnknownAddress')
}

/** 去掉 Go HTTP 客户端的 `Post "url": ` 包装，避免兜底文案里再出现一长串 URL。 */
function shortReason(msg: string): string {
  const stripped = msg.replace(/^(?:Post|Get|Put|Delete)\s+"[^"]+"\s*:\s*/i, '')
  return stripped.length > 120 ? `${stripped.slice(0, 120)}…` : stripped
}

/**
 * @param raw 原始错误文本（通常来自 getErrorMessage(e)）
 * @returns 可直接展示的本地化文案；raw 为空时返回空串，让调用方的兜底文案生效
 */
export function friendlyAiError(raw: string, t: Translator): string {
  const msg = (raw || '').trim()
  if (!msg) return ''
  const lower = msg.toLowerCase()

  // 顺序按「用户能自己修」的优先级排：先配置类，再服务端类，最后网络类。
  // 网络规则放最后，因为一条 401/404 的响应体里也可能带着 URL 或 dial 字样。
  if (/no_profile|no_endpoint|not configured|未配置|没有配置/.test(lower)) return t('aiErrNotConfigured')
  if (/\b401\b|unauthorized|invalid api key|incorrect api key|authentication failed|invalid token/.test(lower)) {
    return t('aiErrAuth')
  }
  if (/\b403\b|forbidden|permission denied|access denied/.test(lower)) return t('aiErrForbidden')
  if (/\b429\b|rate limit|too many requests|quota exceeded|insufficient balance/.test(lower)) {
    return t('aiErrRateLimit')
  }
  if (/(context length|context window|maximum context|token limit|too many tokens|context overflow)/.test(lower)) {
    return t('aiErrContext')
  }
  if (/model .{0,40}not found|unknown model|invalid model|\b404\b/.test(lower)) return t('aiErrModelNotFound')

  const endpoint = extractEndpoint(msg, t)
  if (/(connectex|econnrefused|connection refused|actively refused|dial tcp|socket hang up)/.test(lower)) {
    return t('aiErrConnRefused', { endpoint })
  }
  if (/(no such host|enotfound|lookup .{0,80}no such|network is unreachable|timeout|timed out|deadline exceeded)/.test(lower)) {
    return t('aiErrTimeout', { endpoint })
  }

  const httpCode = msg.match(/\b(5\d\d)\b/)
  if (httpCode || /(internal server error|bad gateway|service unavailable|upstream error)/.test(lower)) {
    return t('aiErrServer', { code: httpCode?.[1] ?? '5xx' })
  }
  if (/(invalid json|unexpected end of json|failed to parse|cannot unmarshal|decode failed)/.test(lower)) {
    return t('aiErrBadResponse')
  }

  // 短文案多半已经是本地化提示（如「加载失败」），别再套一层「AI 调用失败」。
  if (msg.length <= 40 && !/https?:|dial tcp|\bhttp\b|error|failed/i.test(msg)) return msg

  return t('aiErrGeneric', { reason: shortReason(msg) })
}
