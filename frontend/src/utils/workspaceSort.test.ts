import { describe, expect, it } from 'vitest'
import { sortWorkspaceRows, type WsSortMode } from './workspaceSort'

const rows = [
  { name: 'a', favorite: 0, recentAt: '2026-12-28T10:00:00Z', usageCount: 2 },
  { name: 'b', favorite: 1, recentAt: '2026-12-30T10:00:00Z', usageCount: 1 },
  { name: 'c', favorite: 0, recentAt: '2026-12-29T10:00:00Z', usageCount: 5 },
]

describe('sortWorkspaceRows', () => {
  it('keeps original order for default', () => {
    expect(sortWorkspaceRows(rows, 'default').map(r => r.name)).toEqual(['a', 'b', 'c'])
  })
  it('puts favorites first preserving relative order', () => {
    expect(sortWorkspaceRows(rows, 'favorite').map(r => r.name)).toEqual(['b', 'a', 'c'])
  })
  it('sorts by recentAt descending', () => {
    expect(sortWorkspaceRows(rows, 'recent').map(r => r.name)).toEqual(['b', 'c', 'a'])
  })
  it('sorts by usageCount descending', () => {
    expect(sortWorkspaceRows(rows, 'mostUsed').map(r => r.name)).toEqual(['c', 'a', 'b'])
  })
  it('does not mutate input', () => {
    const copy = [...rows]
    sortWorkspaceRows(rows, 'recent' as WsSortMode)
    expect(rows).toEqual(copy)
  })
})
