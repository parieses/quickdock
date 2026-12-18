import { describe, expect, it, vi } from 'vitest'
import { pickOutlineActiveId } from './aiMessageNav'

describe('pickOutlineActiveId', () => {
  it('空列表返回空串', () => {
    expect(pickOutlineActiveId([], () => 0, false)).toBe('')
  })

  it('取最后一条越过顶部阈值的消息', () => {
    const ids = ['a', 'b', 'c', 'd']
    const tops = [-300, -80, 40, 220]
    expect(pickOutlineActiveId(ids, (i) => tops[i], false, 64)).toBe('c')
  })

  it('都还没滚过顶部阈值时落在第一条', () => {
    const ids = ['a', 'b', 'c']
    expect(pickOutlineActiveId(ids, () => 180, false, 64)).toBe('a')
  })

  it('滚到底部固定高亮最后一条', () => {
    const ids = ['a', 'b', 'c']
    expect(pickOutlineActiveId(ids, () => -999, true, 64)).toBe('c')
  })

  it('用二分查找，只读 O(log n) 次位置', () => {
    const n = 1024
    const ids = Array.from({ length: n }, (_, i) => `m${i}`)
    const topAt = vi.fn((i: number) => i * 100)
    // 落在第 500 条之前
    expect(pickOutlineActiveId(ids, topAt, false, 50050)).toBe('m500')
    expect(topAt.mock.calls.length).toBeLessThanOrEqual(12)
  })
})
