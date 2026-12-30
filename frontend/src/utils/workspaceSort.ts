export type WsSortMode = 'default' | 'favorite' | 'recent' | 'mostUsed'

/** 场景/集合的附加排序；Array.sort 稳定，同档保持用户的拖拽顺序。 */
export function sortWorkspaceRows<T extends { favorite?: number; recentAt?: string; usageCount?: number }>(
  rows: T[], mode: WsSortMode,
): T[] {
  if (mode === 'default') return rows
  const out = [...rows]
  if (mode === 'favorite') {
    out.sort((a, b) => (b.favorite || 0) - (a.favorite || 0))
  } else if (mode === 'recent') {
    out.sort((a, b) => (b.recentAt || '').localeCompare(a.recentAt || ''))
  } else {
    out.sort((a, b) => (b.usageCount || 0) - (a.usageCount || 0) ||
      (b.recentAt || '').localeCompare(a.recentAt || ''))
  }
  return out
}
