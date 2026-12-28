import { beforeEach, describe, expect, it, vi } from 'vitest'

const state = vi.hoisted(() => ({
  kv: new Map<string, string>(),
  writes: [] as string[],
}))

vi.mock('../../bindings/quickdock/services/appservice', () => ({
  GetValue: vi.fn(async (key: string) => ({ code: 0, data: state.kv.get(key) ?? '' })),
  SetValue: vi.fn(async (key: string, value: string) => {
    state.writes.push(value)
    state.kv.set(key, value)
    return { code: 0 }
  }),
}))
vi.mock('../utils/api', () => ({ unwrap: (r: any) => r?.data }))
vi.mock('../utils/logger', () => ({ logErr: vi.fn() }))

async function loadPrefs(raw = '') {
  vi.resetModules()
  state.kv.clear()
  state.writes.length = 0
  if (raw) state.kv.set('dashboard_cards', raw)
  const mod = await import('./useDashPrefs')
  await mod.loadDashCards()
  return mod
}

describe('useDashPrefs 总览卡片偏好', () => {
  beforeEach(() => {
    state.kv.clear()
    state.writes.length = 0
  })

  it('默认只摊 5 张卡（今日 / 概览 / 接下来 / 端口 / 邮件），其余默认隐藏但仍排进完整顺序', async () => {
    const m = await loadPrefs()
    expect(m.DASH_CARDS.length).toBeGreaterThanOrEqual(32)
    expect(m.dashPrefs.orderedCards.value.length).toBe(m.DASH_CARDS.length)
    expect(m.dashPrefs.visibleCards.value).toEqual(['daybar', 'overview', 'next', 'ports', 'mail'])
    expect(m.dashPrefs.hiddenCards.value).toContain('weather')
    expect(m.dashPrefs.hiddenCards.value).toContain('hot')
  })

  it('旧 9 列尺寸与 spans 折算后不在合法档位时回落默认', async () => {
    const m = await loadPrefs(JSON.stringify({
      order: [], hidden: [],
      sizes: { todo: [6, 3], weather: [9, 9] },
      spans: { monitor: 6 },
    }))
    // 9 宽档已全部移除，旧折算值均不在合法档内 → 回落各卡默认
    expect(m.dashPrefs.widgetSize('todo')).toEqual([4, 3])
    expect(m.dashPrefs.widgetSize('weather')).toEqual([4, 3])
    expect(m.dashPrefs.widgetSize('monitor')).toEqual([4, 2])
  })

  it('v2 偏好直读：4 列紧凑档生效，旧列数被过滤', async () => {
    const m = await loadPrefs(JSON.stringify({
      v: 2, order: [], hidden: [],
      sizes: { holiday: [4, 3], todo: [3, 3], weather: [6, 2] },
    }))
    expect(m.dashPrefs.widgetSize('holiday')).toEqual([4, 3])
    expect(m.dashPrefs.widgetSize('todo')).toEqual([4, 3])
    expect(m.dashPrefs.widgetSize('weather')).toEqual([6, 2])
  })

  it('v2 → v3：显隐重置为新默认；未拖过卡换用新默认顺序，拖过的自定义顺序保留', async () => {
    const v2Order = [
      'daybar', 'overview', 'countdown', 'monitor', 'quote', 'weather', 'holiday', 'conv', 'launchpad',
      'recent', 'todo', 'calendar', 'eats', 'next', 'shelf', 'scripts', 'mail', 'ports', 'resident',
      'git', 'ai', 'review', 'notes', 'anniv', 'habit', 'muyu', 'poem', 'hot',
    ]
    const a = await loadPrefs(JSON.stringify({ v: 2, order: v2Order, hidden: ['hot'], sizes: { todo: [9, 3] } }))
    expect(a.dashPrefs.visibleCards.value).toEqual(['daybar', 'overview', 'next', 'ports', 'mail'])
    expect(a.dashPrefs.orderedCards.value).toEqual([...a.DASH_CARDS])
    expect(a.dashPrefs.widgetSize('todo')).toEqual([4, 3])

    const custom = [v2Order[0], v2Order[1], ...v2Order.slice(2).reverse()]
    const b = await loadPrefs(JSON.stringify({ v: 2, order: custom, hidden: [] }))
    // 自定义顺序保留：反转后 ports/mail 排在 next 前面
    expect(b.dashPrefs.visibleCards.value).toEqual(['daybar', 'overview', 'ports', 'mail', 'next'])
    expect(b.dashPrefs.orderedCards.value[b.DASH_CARDS.length - 1]).toBe('countdown')
  })

  it('reorderCards 拒绝重复 id，合法重排生效', async () => {
    const m = await loadPrefs()
    const ids = m.dashPrefs.orderedCards.value
    expect(m.dashPrefs.reorderCards([ids[0], ids[0], ...ids.slice(2)])).toBe(false)
    expect(m.dashPrefs.orderedCards.value).toEqual(ids)
    const swapped = [ids[1], ids[0], ...ids.slice(2)]
    expect(m.dashPrefs.reorderCards(swapped)).toBe(true)
    expect(m.dashPrefs.orderedCards.value).toEqual(swapped)
  })

  it('连续写入按调用顺序串行，最后一次落盘含全部变更', async () => {
    const m = await loadPrefs()
    expect(m.dashPrefs.hideCard('ports')).toBe(true)
    expect(m.dashPrefs.hideCard('mail')).toBe(true)
    await vi.waitFor(() => expect(state.writes.length).toBe(2))
    const last = JSON.parse(state.writes[1])
    expect(last.hidden).toContain('ports')
    expect(last.hidden).toContain('mail')
  })

  it('clearCards 清空全部可见卡（含自定义快捷方式）且可 resetCards 恢复', async () => {
    const m = await loadPrefs()
    const sid = m.dashPrefs.addShortcut({ kind: 'web', label: 'A', url: 'https://a.com', path: '', bookmarkId: '' })
    expect(sid).toBeTruthy()
    expect(m.dashPrefs.visibleCards.value).toContain('shortcut:' + sid)
    expect(m.dashPrefs.clearCards()).toBe(true)
    expect(m.dashPrefs.visibleCards.value).toEqual([])
    expect(m.dashPrefs.hiddenCards.value.length).toBe(m.dashPrefs.orderedCards.value.length)
    expect(m.dashPrefs.shortcutConfig('shortcut:' + sid)).toBeTruthy()
    expect(m.dashPrefs.clearCards()).toBe(false)
    expect(m.dashPrefs.resetCards()).toBe(true)
    expect(m.dashPrefs.visibleCards.value).toEqual(['daybar', 'overview', 'next', 'ports', 'mail'])
  })

  it('场景预设：保存 / 应用 / 覆盖 / 重命名 / 删除与模板场景', async () => {
    const m = await loadPrefs()
    const scn = m.dashPrefs.saveScene('专注')
    expect(scn).not.toBeNull()
    expect(m.dashPrefs.scenes.value.length).toBe(1)
    m.dashPrefs.showCard('weather')
    expect(m.dashPrefs.visibleCards.value).toContain('weather')
    expect(m.dashPrefs.applyScene(scn!.id)).toBe(true)
    expect(m.dashPrefs.visibleCards.value).not.toContain('weather')
    expect(m.dashPrefs.overwriteScene(scn!.id)).toBe(true)
    expect(m.dashPrefs.renameScene(scn!.id, '深度工作')).toBe(true)
    expect(m.dashPrefs.scenes.value[0].name).toBe('深度工作')
    expect(m.dashPrefs.deleteScene(scn!.id)).toBe(true)
    expect(m.dashPrefs.scenes.value.length).toBe(0)
    const tpl = m.dashPrefs.createTemplateScene('leisure')
    expect(tpl?.name).toBe('摸鱼')
    expect(m.dashPrefs.visibleCards.value).toContain('muyu')
    expect(m.dashPrefs.visibleCards.value).not.toContain('ports')
  })
})
