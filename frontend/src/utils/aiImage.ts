/**
 * AI 图片缩略图：canvas 缩到长边 400，webp 0.82。
 *
 * 从 AIPage 抽出来共享——历史消息气泡和工具卡里的截图回显都要用同一份，
 * 两处各写一份 canvas 缩放早晚会出现「一处清楚一处糊 / GIF 一处会丢帧」的分歧。
 *
 * 永不 reject：解码/编码失败一律退回原 dataUrl，让上层拿到能显示的东西，
 * 而不是让 Promise.all 整批挂掉。
 */
export const IMG_THUMB_MAX_EDGE = 400

export function makeThumb(full: string, maxEdge = IMG_THUMB_MAX_EDGE): Promise<string> {
  // GIF 画进 canvas 只剩第一帧，原样返回。
  if (full.startsWith('data:image/gif')) return Promise.resolve(full)
  return new Promise((resolve) => {
    const im = new Image()
    im.onload = () => {
      try {
        const w = im.naturalWidth || im.width
        const h = im.naturalHeight || im.height
        if (!w || !h) { resolve(full); return }
        const scale = Math.min(1, maxEdge / Math.max(w, h))
        if (scale >= 1) { resolve(full); return }
        const cw = Math.max(1, Math.round(w * scale))
        const ch = Math.max(1, Math.round(h * scale))
        const cv = document.createElement('canvas')
        cv.width = cw
        cv.height = ch
        const ctx = cv.getContext('2d')
        if (!ctx) { resolve(full); return }
        ctx.drawImage(im, 0, 0, cw, ch)
        // webp 体积约为 png 的 1/5；编码器不可用时 toDataURL 静默退回 png。
        const out = cv.toDataURL('image/webp', 0.82)
        // 透明图别转 jpeg（alpha 会变黑底），所以退回 png 而不是 jpeg。
        resolve(out.startsWith('data:image/') ? out : full)
      } catch { resolve(full) }
    }
    im.onerror = () => resolve(full)
    im.src = full
  })
}
