/**
 * 面板类「问 AI」的本地流式通道（SSH / 剪贴板 / 笔记）。
 *
 * 为什么不继续用 Wails 事件（ai:ask-delta）：事件在绑定方法执行期间会被攒到
 * 方法返回后才投递，面板上看到的是「等半天、整段蹦出来」。AI 对话页早就为此
 * 改走 127.0.0.1 上的 SSE（见 services/ai/ai_stream.go），这里把同一套办法
 * 复用到面板上——后端端点见 services/ai/ai_ask_stream.go。
 *
 * 业务参数与结果都不在这里定义：body 由调用方按各自场景组装，结果原样
 * 反序列化成调用方给的类型（与原来绑定方法的返回值同构）。
 */
import { AIStreamInfo } from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from './api'
import { i18n } from '../i18n'

// utils 层没有组件里的 useI18n，统一走全局实例（与 utils/reportError、aiDiagnose 同法）。
const tt = (key: string, named?: Record<string, unknown>): string =>
  (i18n.global.t as (k: string, p?: Record<string, unknown>) => string)(key, named)

export interface AiAskHandlers {
  /** 正文增量 */
  onDelta?: (text: string) => void
  /** 思考增量（模型开了 thinking 才有）。不传就等于不显示思考。 */
  onReason?: (text: string) => void
}

interface StreamInfo {
  port: number
  token: string
}

// 端口与令牌是进程级的，取一次就够。缓存起来也避免每个面板各打一次绑定调用。
let cached: StreamInfo | null = null

async function streamInfo(force = false): Promise<StreamInfo> {
  if (cached && !force) return cached
  try {
    const info = unwrap<StreamInfo>(await AIStreamInfo())
    if (!info || !info.port || !info.token) throw new Error(tt('aiStreamServiceUnavailable'))
    cached = info
    return info
  } catch (e) {
    cached = null
    throw e
  }
}

/** 解析一帧（`event: x` + `data: {...}`）。格式不认识就返回 null 跳过。 */
function parseFrame(frame: string): { event: string; data: Record<string, unknown> } | null {
  let event = ''
  const dataLines: string[] = []
  for (const line of frame.split('\n')) {
    if (line.startsWith('event:')) event = line.slice(6).trim()
    else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim())
  }
  if (!event || !dataLines.length) return null
  try {
    return { event, data: JSON.parse(dataLines.join('\n')) }
  } catch {
    return null
  }
}

/**
 * 发起一次面板问答，边收边回调，结束时返回结构化结果。
 *
 * 失败一律抛错：调用方原本就在 catch 里做 toast 与 errMsg，这样两条通道
 * （绑定方法 / SSE）的失败处理才能是同一段代码。
 */
export async function askOverStream<T>(kind: string, body: unknown, handlers: AiAskHandlers = {}): Promise<T> {
  const payload = JSON.stringify({ kind, body })
  const post = (info: StreamInfo) => fetch(`http://127.0.0.1:${info.port}/ai/ask-stream`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Stream-Token': info.token },
    body: payload,
  })
  let info = await streamInfo()
  let resp = await post(info)
  if (resp.status === 403) {
    // 本地流式服务重启过：端口与令牌都会变，刷新一次缓存再试。
    void resp.body?.cancel()
    info = await streamInfo(true)
    resp = await post(info)
  }
  if (!resp.ok) {
    // 404 = 后端没注册这个场景（多见于只更新了前端、主程序还是旧版）。
    throw new Error(resp.status === 404 ? tt('aiAskScenarioMissing', { kind }) : `HTTP ${resp.status}`)
  }
  if (!resp.body) throw new Error(tt('aiAskStreamUnreadable'))

  const reader = resp.body.getReader()
  const decoder = new TextDecoder()
  let buf = ''
  let result: T | null = null
  let failure = ''

  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buf += decoder.decode(value, { stream: true })
    let cut = buf.indexOf('\n\n')
    while (cut >= 0) {
      const frame = parseFrame(buf.slice(0, cut))
      buf = buf.slice(cut + 2)
      cut = buf.indexOf('\n\n')
      if (!frame) continue
      switch (frame.event) {
        case 'delta':
          handlers.onDelta?.(String(frame.data.text ?? ''))
          break
        case 'reason':
          handlers.onReason?.(String(frame.data.text ?? ''))
          break
        case 'done':
          result = (frame.data.result ?? null) as T
          break
        case 'error':
          failure = String(frame.data.message ?? tt('aiAskFailed'))
          break
      }
    }
  }

  if (failure) throw new Error(failure)
  if (result === null) throw new Error(tt('aiAskNoResult'))
  return result
}
