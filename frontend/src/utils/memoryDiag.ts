// 诊断页「内存」面板的前端读数来源。
//
// 宿主侧读数（进程 / Go 堆 / OCR / 窗口）由后端 GetMemorySnapshot 提供；WebView 渲染
// 进程的 JS 堆与 AI 页面里的缓存属于前端，Go 读不到——各页面挂载时注册一个轻量探针
// （只返回条目数 / 字节数，不持有数据），诊断面板轮询时汇总。

/** 单个缓存项的读数。key 是 i18n 文案键（见 ops.ts 的 diagMem*）。 */
export interface AiCacheItem {
  key: string
  entries: number
  /** 可选的内存估算（字节） */
  bytes?: number
}

type CacheProbe = () => AiCacheItem[]
const cacheProbes = new Set<CacheProbe>()

/** 注册一个 AI 缓存探针，返回注销函数（组件卸载时调用）。 */
export function registerAiCacheProbe(fn: CacheProbe): () => void {
  cacheProbes.add(fn)
  return () => { cacheProbes.delete(fn) }
}

export interface AiCacheStats {
  entries: number
  bytes: number
  items: AiCacheItem[]
}

/** 汇总全部已注册探针的条目数；单个探针异常不影响其它探针。 */
export function collectAiCacheStats(): AiCacheStats {
  const items: AiCacheItem[] = []
  for (const probe of Array.from(cacheProbes)) {
    try {
      for (const it of probe()) {
        if (it && Number.isFinite(it.entries) && it.entries >= 0) items.push(it)
      }
    } catch {
      // 探针只是诊断读数：异常时跳过它，不能让整个面板失败。
    }
  }
  let entries = 0
  let bytes = 0
  for (const it of items) {
    entries += it.entries
    bytes += Math.max(0, Number(it.bytes) || 0)
  }
  return { entries, bytes, items }
}

export interface WebViewMemory {
  /** 浏览器是否提供 performance.memory（Chromium / WebView2 提供） */
  heapSupported: boolean
  usedJSHeapSize: number
  totalJSHeapSize: number
  jsHeapSizeLimit: number
  /** navigator.deviceMemory（GB，近似），不支持时 0 */
  deviceMemoryGB: number
}

/** 读取 WebView 侧能读到的内存读数；不支持的项返回 0。 */
export function readWebViewMemory(): WebViewMemory {
  const perf = typeof performance !== 'undefined' ? (performance as unknown as { memory?: Record<string, unknown> }).memory : undefined
  const nav = typeof navigator !== 'undefined' ? (navigator as unknown as { deviceMemory?: unknown }) : undefined
  return {
    heapSupported: !!perf,
    usedJSHeapSize: Number(perf?.usedJSHeapSize) || 0,
    totalJSHeapSize: Number(perf?.totalJSHeapSize) || 0,
    jsHeapSizeLimit: Number(perf?.jsHeapSizeLimit) || 0,
    deviceMemoryGB: Number(nav?.deviceMemory) || 0,
  }
}
