import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { readPaneRatio, paneRatioFromPx, paneCssWidth, savePaneRatio } from './paneRatio'

let store: Map<string, string>
beforeEach(() => {
  store = new Map()
  vi.stubGlobal('localStorage', {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => store.set(k, v),
  })
})
afterEach(() => vi.unstubAllGlobals())

describe('readPaneRatio', () => {
  it('旧 px 值（>1）与非法值一律回默认 0', () => {
    localStorage.setItem('k', '240')
    expect(readPaneRatio('k')).toBe(0)
    localStorage.setItem('k', 'abc')
    expect(readPaneRatio('k')).toBe(0)
    localStorage.setItem('k', '')
    expect(readPaneRatio('k')).toBe(0)
  })

  it('只接受 0~1 的比例', () => {
    localStorage.setItem('k', '0.1834')
    expect(readPaneRatio('k')).toBe(0.1834)
    localStorage.setItem('k', '1')
    expect(readPaneRatio('k')).toBe(1)
  })
})

describe('paneRatioFromPx', () => {
  it('按 px 上下限裁剪后换算成 4 位小数比例', () => {
    expect(paneRatioFromPx(250, 1400, 140, 480)).toBe(0.1786)
    expect(paneRatioFromPx(50, 1400, 140, 480)).toBe(0.1)
    expect(paneRatioFromPx(900, 1400, 140, 480)).toBeCloseTo(0.3429)
  })

  it('容器宽未知时返回 0', () => {
    expect(paneRatioFromPx(200, 0, 140, 480)).toBe(0)
    expect(paneRatioFromPx(200, Number.NaN, 140, 480)).toBe(0)
  })
})

describe('paneCssWidth', () => {
  it('ratio=0 时回退默认百分比，否则用存的比例', () => {
    expect(paneCssWidth(0, 0.13, 140, 280)).toBe('clamp(140px, 13.00%, 280px)')
    expect(paneCssWidth(0.2, 0.13, 140, 280)).toBe('clamp(140px, 20.00%, 280px)')
  })
})

describe('savePaneRatio', () => {
  it('0 写空串以清掉自定义', () => {
    savePaneRatio('k', 0.25)
    expect(localStorage.getItem('k')).toBe('0.25')
    savePaneRatio('k', 0)
    expect(localStorage.getItem('k')).toBe('')
    expect(readPaneRatio('k')).toBe(0)
  })
})
