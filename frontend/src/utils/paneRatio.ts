// paneRatio.ts — 可拖拽侧栏的百分比持久化口径（与 AI 右侧面板一致）
//
// 新 key 存 0~1 的父容器占比，旧 px key 一律弃用（旧值无法反推当时容器宽）；
// 渲染用 clamp(minPx, pct%, maxPx)，既随窗口同比收缩，又守住每栏的可读 px 上下限。
import { writeStored } from './storage'
import { parseStoredWidth } from './aiSideWidth'

/** 读比例；空值、非法值或旧 px 值（>1）一律回 0，表示用样式表的默认百分比。 */
export function readPaneRatio(key: string): number {
  try {
    const v = parseStoredWidth(localStorage.getItem(key))
    return v && v <= 1 ? v : 0
  } catch {
    return 0
  }
}

/** 按 px 上下限裁剪后换算成比例（4 位小数）。 */
export function paneRatioFromPx(px: number, containerW: number, minPx: number, maxPx: number): number {
  if (!Number.isFinite(containerW) || containerW <= 0) return 0
  return Number((Math.min(maxPx, Math.max(minPx, px)) / containerW).toFixed(4))
}

/** CSS 宽度值：clamp(minPx, ratio%, maxPx)；ratio<=0 时回退默认百分比。 */
export function paneCssWidth(ratio: number, defaultRatio: number, minPx: number, maxPx: number): string {
  const r = ratio > 0 ? ratio : defaultRatio
  return `clamp(${minPx}px, ${(r * 100).toFixed(2)}%, ${maxPx}px)`
}

/** 落盘比例；清空时写空串，与 AI 面板双击重置同口径。 */
export function savePaneRatio(key: string, ratio: number): void {
  writeStored(key, ratio > 0 ? String(ratio) : '')
}
