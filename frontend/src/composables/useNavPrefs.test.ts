import { beforeEach, describe, expect, it, vi } from 'vitest'

function memStorage(init: Record<string, string> = {}): Storage {
  const map = new Map(Object.entries(init))
  return {
    get length() { return map.size },
    clear: () => map.clear(),
    getItem: (k: string) => (map.has(k) ? map.get(k)! : null),
    key: (i: number) => Array.from(map.keys())[i] ?? null,
    removeItem: (k: string) => { map.delete(k) },
    setItem: (k: string, v: string) => { map.set(k, String(v)) },
  } as Storage
}

async function loadPrefs(init: Record<string, string> = {}) {
  vi.resetModules()
  vi.stubGlobal('localStorage', memStorage(init))
  const mod = await import('./useNavPrefs')
  return mod.useNavPrefs()
}

describe('useNavPrefs 导航显隐', () => {
  beforeEach(() => {
    vi.unstubAllGlobals()
  })

  it('settingsOnly 的网络活动不进入任何导航列表', async () => {
    const prefs = await loadPrefs()
    const all = prefs.orderedNav.value.map((e) => e.id)
    expect(all).not.toContain('network')
    expect(prefs.visibleNav.value.some((e) => e.id === 'network')).toBe(false)
    expect(prefs.hiddenNav.value.some((e) => e.id === 'network')).toBe(false)
  })

  it('旧本地偏好里残留的 network 也不会漏出来', async () => {
    const prefs = await loadPrefs({
      qd_nav_order: JSON.stringify(['network', 'dashboard', 'workspace']),
      qd_nav_hidden: JSON.stringify([]),
    })
    expect(prefs.orderedNav.value.map((e) => e.id)).not.toContain('network')
    expect(prefs.visibleNav.value.map((e) => e.id)).not.toContain('network')
  })

  it('全功能预设也不会把网络活动放回侧栏', async () => {
    const prefs = await loadPrefs()
    expect(prefs.applyPreset('all')).toBe(true)
    expect(prefs.hiddenNav.value.some((e) => e.id === 'network')).toBe(false)
    expect(prefs.visibleNav.value.some((e) => e.id === 'network')).toBe(false)
  })

  it('普通项仍可隐藏和恢复', async () => {
    const prefs = await loadPrefs()
    const id = 'notes'
    expect(prefs.visibleNav.value.some((e) => e.id === id)).toBe(true)
    expect(prefs.hideNav(id)).toBe(true)
    expect(prefs.hiddenNav.value.some((e) => e.id === id)).toBe(true)
    prefs.showNav(id)
    expect(prefs.visibleNav.value.some((e) => e.id === id)).toBe(true)
  })
})
