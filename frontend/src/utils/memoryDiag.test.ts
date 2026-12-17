import { describe, it, expect } from 'vitest'
import { registerAiCacheProbe, collectAiCacheStats, readWebViewMemory } from './memoryDiag'

describe('memoryDiag', () => {
  it('汇总已注册探针的条目与字节，并在注销后移除', () => {
    const off = registerAiCacheProbe(() => [
      { key: 'diagMemTestA', entries: 2, bytes: 100 },
      { key: 'diagMemTestB', entries: 3 },
    ])
    try {
      const stat = collectAiCacheStats()
      const mine = stat.items.filter((it) => it.key.startsWith('diagMemTest'))
      expect(mine).toHaveLength(2)
      expect(mine.reduce((n, it) => n + it.entries, 0)).toBe(5)
      expect(mine.reduce((n, it) => n + (it.bytes ?? 0), 0)).toBe(100)
      expect(stat.entries).toBeGreaterThanOrEqual(5)
      expect(stat.bytes).toBeGreaterThanOrEqual(100)
    } finally {
      off()
    }
    const after = collectAiCacheStats()
    expect(after.items.some((it) => it.key.startsWith('diagMemTest'))).toBe(false)
  })

  it('单个探针抛错不影响其它探针', () => {
    const offBad = registerAiCacheProbe(() => { throw new Error('boom') })
    const offGood = registerAiCacheProbe(() => [{ key: 'diagMemTestGood', entries: 1 }])
    try {
      const stat = collectAiCacheStats()
      expect(stat.items.some((it) => it.key === 'diagMemTestGood')).toBe(true)
    } finally {
      offBad()
      offGood()
    }
  })

  it('readWebViewMemory 始终返回数值字段', () => {
    const mem = readWebViewMemory()
    expect(typeof mem.heapSupported).toBe('boolean')
    for (const v of [mem.usedJSHeapSize, mem.totalJSHeapSize, mem.jsHeapSizeLimit, mem.deviceMemoryGB]) {
      expect(Number.isFinite(v)).toBe(true)
      expect(v).toBeGreaterThanOrEqual(0)
    }
  })
})
