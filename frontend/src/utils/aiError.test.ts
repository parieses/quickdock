import { describe, it, expect } from 'vitest'
import { friendlyAiError } from './aiError'

// 用假的 t 直接断言映射到的文案 key 与插值参数；真实文案由双语字典负责。
const t = (key: string, params?: Record<string, unknown>) => `${key}${params ? `:${JSON.stringify(params)}` : ''}`

describe('friendlyAiError', () => {
  it('空错误返回空串，让调用方的兜底文案生效', () => {
    expect(friendlyAiError('', t)).toBe('')
  })

  it('连接被拒（截图里的网关原文）给出端点与检查建议', () => {
    const raw = 'Post "http://127.0.0.1:3425/chat/completions": dial tcp 127.0.0.1:3425: connectex: No connection could be made because the target machine actively refused it.'
    expect(friendlyAiError(raw, t)).toBe('aiErrConnRefused:{"endpoint":"127.0.0.1:3425"}')
  })

  it('鉴权 / 模型不存在 / 限流优先于网络规则', () => {
    expect(friendlyAiError('Post "http://localhost:11434/v1/chat/completions": 401 Unauthorized', t)).toBe('aiErrAuth')
    expect(friendlyAiError('404 model not found: llama3', t)).toBe('aiErrModelNotFound')
    expect(friendlyAiError('HTTP 429: too many requests', t)).toBe('aiErrRateLimit')
  })

  it('超时与 5xx 映射到各自提示', () => {
    expect(friendlyAiError('Post "http://localhost:11434/v1/chat/completions": context deadline exceeded', t))
      .toBe('aiErrTimeout:{"endpoint":"localhost:11434"}')
    expect(friendlyAiError('upstream error: 503 Service Unavailable', t))
      .toBe('aiErrServer:{"code":"503"}')
  })

  it('本地化短提示原样返回，不再套前缀', () => {
    expect(friendlyAiError('加载失败', t)).toBe('加载失败')
  })

  it('未知长错误保留简要原因，但去掉 HTTP 客户端包装', () => {
    expect(friendlyAiError('Post "http://example.com/v1/chat": something odd happened', t))
      .toBe('aiErrGeneric:{"reason":"something odd happened"}')
  })
})
