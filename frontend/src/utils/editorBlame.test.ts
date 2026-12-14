import { describe, expect, it } from 'vitest'
import { blameLabel } from './editorBlame'

// 相对时间的边界不用测（和 Git 页同一套口径），这里只测「两个字段如何拼」：
// blame 行尾只有一行小字的空间，哪个字段缺了都不能显示成「· 」这种残行。

describe('blameLabel', () => {
  it('作者和时间都有时用中点拼接', () => {
    const label = blameLabel('alice', Math.floor(Date.now() / 1000) - 10)
    expect(label).toContain('alice')
    expect(label).toContain('·')
  })

  it('作者为空只显示时间，不出现孤立中点', () => {
    const label = blameLabel('', Math.floor(Date.now() / 1000))
    expect(label).not.toContain('·')
    expect(label.length).toBeGreaterThan(0)
  })

  it('时间为 0 只显示作者（边界提交 / 未提交区）', () => {
    expect(blameLabel('bob', 0)).toBe('bob')
  })

  it('两个都空返回空串（不画空小字）', () => {
    expect(blameLabel('', 0)).toBe('')
  })
})
