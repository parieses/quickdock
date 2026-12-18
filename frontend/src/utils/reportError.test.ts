import { afterEach, describe, expect, it, vi } from 'vitest'

// useToast 是模块级单例，这里用 vi.hoisted 建 spy：mock 工厂会在 import 之前
// 被提升执行，普通 const 在那个时机会踩 TDZ / 闭包拿到未初始化值。
const { errorSpy } = vi.hoisted(() => ({ errorSpy: vi.fn() }))
vi.mock('../composables/useToast', () => ({
  useToast: () => ({ error: errorSpy }),
}))

describe('reportError', () => {
  afterEach(() => errorSpy.mockClear())

  // 错误 toast 默认带「一键诊断」动作按钮：第一个参数是文案，第二个是动作。
  const action = expect.objectContaining({ label: expect.any(String), run: expect.any(Function) })

  it('默认等价于 toast.error(getErrorMessage(e)) + logErr', async () => {
    const { reportError } = await import('./reportError')
    expect(reportError(new Error('boom'), 'tag')).toBe(true)
    expect(errorSpy).toHaveBeenCalledWith('boom', action)
  })

  it('silent 不弹 toast', async () => {
    const { reportError } = await import('./reportError')
    expect(reportError(new Error('boom'), 'tag', { silent: true })).toBe(false)
    expect(errorSpy).not.toHaveBeenCalled()
  })

  it('suppressCancel 吞掉用户取消', async () => {
    const { reportError } = await import('./reportError')
    const e = new Error('Dialog.OpenFile failed: cancelled by user')
    expect(reportError(e, 'tag', { suppressCancel: true })).toBe(false)
    expect(errorSpy).not.toHaveBeenCalled()
  })

  it('fallback 在消息为空时生效，message 可完整覆盖', async () => {
    const { reportError } = await import('./reportError')
    reportError('', 'tag', { fallback: '兜底' })
    expect(errorSpy).toHaveBeenCalledWith('兜底', action)
    errorSpy.mockClear()
    reportError(new Error('x'), 'tag', { message: '自定义' })
    expect(errorSpy).toHaveBeenCalledWith('自定义', action)
  })
})
