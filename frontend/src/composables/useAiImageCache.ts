// 历史消息图片缓存与全屏查看器：缩略图 LRU、可见性懒加载队列、按需读原图。
//
// 从 AIPage.vue 抽出（原先 ~260 行）：页面只负责把 need-images 事件接进来、
// 把版本号与查看器状态交给模板，读盘/淘汰/代次守卫都在这里。
import { ref } from 'vue'
import { AILoadImage } from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { makeThumb } from '../utils/aiImage'
import { reportError } from '../utils/reportError'
import type { AIMessage, AIMsgImage } from '../types/ai'

export interface AiImageCacheDeps {
  t: (key: string, named?: Record<string, unknown>) => string
}

export function useAiImageCache(deps: AiImageCacheDeps) {
  const { t } = deps

// 历史消息图片懒加载：把后端存盘（file 类）的路径读回缩略图 dataUrl，回填到消息的
// imgList。url 类直发链接，无需加载。
//
// 内存口径：
//   · 列表里只放「长边 400 的缩略图」，原图点开时再按 path 读一次（见 openImgViewer），
//     关闭查看器即释放 imgViewerFull；
//   · 缩略图按总字节做 LRU，上限从 128MB 收到 24MB——原图 dataUrl 动辄几 MB 一张，
//     多会话常驻时 128MB 只是给贴过图的会话留着；
//   · 切会话时 retainImgCache 只留当前会话的 AIMsgImage（见 loadMessages / 清空任务）。
//
// 加载时机：不再在 resolveMessageImages 里把整页图片一次性并发读盘——消息列表的
// IntersectionObserver 只在消息进入视口（含 240px 预取边距）时发 need-images，
// 这里用并发上限 2 的队列逐张读盘 + 生成缩略图，滚得远的历史不会提前占内存。
const IMG_CACHE_BUDGET = 24 * 1024 * 1024
const IMG_LOAD_CONCURRENCY = 2
// 按最近使用从旧到新排列。只记「哪些 img 对象挂着缩略图」，不复制 dataUrl 字符串。
const imgCache: { img: AIMsgImage; bytes: number }[] = []
let imgCacheBytes = 0
// 缩略图回填是异步的，而 AiMessageList 的 v-memo 只按 imgList.length 判断重绘，
// 不跟踪 dataUrl。没有这个版本号，LRU 淘汰 / 重试回填后气泡不会刷新（图看着还是坏的）。
const imgVersion = ref(0)

// dataUrl 是 base64，实际字节数约为字符数的 3/4；用 ceiling 保守估算。
function dataUrlBytes(s: string) {
  return Math.ceil((s.length * 3) / 4)
}

// 记入 LRU 并回填。超预算时清空最旧那一张的 dataUrl——气泡会显示「图片不可用」，
// 该消息滚回视口时会重新读盘，不会永久丢图。
function cacheThumb(img: AIMsgImage, dataUrl: string) {
  const i = imgCache.findIndex((e) => e.img === img)
  if (i >= 0) {
    imgCacheBytes -= imgCache[i].bytes
    imgCache.splice(i, 1)
  }
  img.dataUrl = dataUrl
  const bytes = dataUrlBytes(dataUrl)
  imgCache.push({ img, bytes })
  imgCacheBytes += bytes
  while (imgCacheBytes > IMG_CACHE_BUDGET && imgCache.length) {
    const old = imgCache[0]
    // 当前这张自己就超预算时不能把自己清掉，否则等于白读
    if (old.img === img) break
    imgCache.shift()
    imgCacheBytes -= old.bytes
    old.img.dataUrl = ''
  }
  // dataUrl 变了（回填或淘汰清空），通知消息列表重绘。不加这行 v-memo 会命中旧缓存。
  imgVersion.value++
}

// 刚看过的图移到最后，避免 LRU 把大图优先踢掉。
function touchImgCache(img: AIMsgImage) {
  const i = imgCache.findIndex((e) => e.img === img)
  if (i < 0) return
  const [e] = imgCache.splice(i, 1)
  imgCache.push(e)
}

// retainImgCache 只保留 msgs 里引用的 img 对象对应的缩略图，其余清空 dataUrl 释放。
// 切会话时消息列表整体替换（resolveMessageImages 会重新解析出新的 AIMsgImage），
// 不裁剪的话旧会话缩略图会一直躺在 LRU 里直到被挤掉。
function retainImgCache(msgs: AIMessage[]) {
  const keep = new Set<AIMsgImage>()
  for (const m of msgs) for (const img of m.imgList ?? []) keep.add(img)
  let removed = false
  for (let i = imgCache.length - 1; i >= 0; i--) {
    const e = imgCache[i]
    if (keep.has(e.img)) continue
    imgCacheBytes -= e.bytes
    e.img.dataUrl = ''
    imgCache.splice(i, 1)
    removed = true
  }
  if (removed) imgVersion.value++
}

// —— 图片加载队列（并发 2 + 代次守卫） ——
// 切换会话 / 清空任务时 imgLoadGen++：旧会话还在飞的读盘结果会被丢弃，不写进
// 新会话的缓存，也不弹错；还没开始的旧任务直接丢掉，早点腾出并发槽。
let imgLoadGen = 0
const failedImgPaths = new Set<string>()
const imgQueuedPaths = new Map<string, number>()
let imgActive = 0
interface ImgBatch { pending: number; failed: number; lastErr: unknown }
interface ImgJob { path: string; imgs: AIMsgImage[]; gen: number; batch: ImgBatch }
const imgQueue: ImgJob[] = []

function pumpImageJobs() {
  while (imgActive < IMG_LOAD_CONCURRENCY && imgQueue.length) {
    const job = imgQueue.shift()!
    imgActive++
    void runImageJob(job)
  }
}

async function runImageJob(job: ImgJob) {
  let failed = false
  let err: unknown
  try {
    if (job.gen === imgLoadGen) {
      const full = unwrap<string>(await AILoadImage(job.path))
      if (!full) throw new Error('empty image payload')
      // 切会话后不再花 CPU 生成缩略图：结果反正会被代次守卫丢弃。
      if (job.gen !== imgLoadGen) return
      const thumb = await makeThumb(full)
      if (job.gen === imgLoadGen) {
        for (const img of job.imgs) cacheThumb(img, thumb)
      }
    }
  } catch (e) {
    failed = true
    err = e
    if (job.gen === imgLoadGen) {
      // 失败路径也记下来：滚动反复经过同一条消息时不再自动重试（用户可点「重试」）。
      failedImgPaths.add(job.path)
      reportError(e, 'AIPage.loadVisibleImages', { silent: true })
    }
  } finally {
    if (imgQueuedPaths.get(job.path) === job.gen) imgQueuedPaths.delete(job.path)
    imgActive--
    if (job.gen === imgLoadGen) {
      job.batch.pending--
      if (failed) {
        job.batch.failed++
        job.batch.lastErr = err
      }
      // 同一批可见请求里多张失败只弹一条（逐条已在日志里），避免一屏失效图刷屏。
      if (job.batch.pending <= 0 && job.batch.failed > 0) {
        reportError(job.batch.lastErr, 'AIPage.loadVisibleImages', {
          message: `${t('aiImageLoadFailed')} (${job.batch.failed})`,
        })
      }
    }
    pumpImageJobs()
  }
}

// loadVisibleImages 由 AiMessageList 在消息进入视口时触发；只排队还没加载过的 file 图。
function loadVisibleImages(imgs: AIMsgImage[]) {
  if (!imgs.length) return
  const batch: ImgBatch = { pending: 0, failed: 0, lastErr: null }
  const byPath = new Map<string, AIMsgImage[]>()
  for (const img of imgs) {
    if (img.kind !== 'file' || !img.path || img.dataUrl) continue
    if (failedImgPaths.has(img.path)) continue
    if (imgQueuedPaths.get(img.path) === imgLoadGen) continue
    const list = byPath.get(img.path)
    if (list) list.push(img)
    else byPath.set(img.path, [img])
  }
  for (const [path, list] of byPath) {
    imgQueuedPaths.set(path, imgLoadGen)
    imgQueue.push({ path, imgs: list, gen: imgLoadGen, batch })
    batch.pending++
  }
  if (batch.pending) pumpImageJobs()
}

// resetImagesFor 切会话 / 清空任务时调用：丢弃旧会话的排队任务与失败记录，
// 并裁掉不属于新消息列表的缩略图。
function resetImagesFor(msgs: AIMessage[]) {
  imgLoadGen++
  failedImgPaths.clear()
  if (imgQueue.length) {
    for (const job of imgQueue) {
      if (imgQueuedPaths.get(job.path) === job.gen) imgQueuedPaths.delete(job.path)
    }
    imgQueue.length = 0
  }
  retainImgCache(msgs)
}

// resolveMessageImages 只解析消息里的图片 / 插入文件引用（挂到 imgList / attachedList）。
// 读盘不在这里：由消息可见性触发 loadVisibleImages（见上方说明）。
function resolveMessageImages(msgs: AIMessage[]) {
  for (const m of msgs) {
    if (!m.images) { m.imgList = []; } else {
      let arr: AIMsgImage[] = []
      try {
        const raw = JSON.parse(m.images)
        if (Array.isArray(raw)) {
          arr = raw.map((x: any) => ({ kind: x.kind, url: x.url, path: x.path, name: x.name }))
        }
      } catch { arr = [] }
      m.imgList = arr
    }
    // 插入文件：库里只存 name/path 的 JSON，解析出来给气泡渲染 chip。
    // 失败就当没有——历史记录不该因为一条坏 JSON 整个加载不出来。
    m.attachedList = []
    if (m.attached_files) {
      try {
        const rawFiles = JSON.parse(m.attached_files)
        if (Array.isArray(rawFiles)) {
          m.attachedList = rawFiles
            .filter((x: any) => x && typeof x.name === 'string' && x.name)
            .map((x: any) => ({ name: x.name, path: typeof x.path === 'string' ? x.path : '' }))
        }
      } catch { m.attachedList = [] }
    }
  }
}

// 远程图片 404 时先把原 URL 暂存：清空 img.url 才能让模板走「图片不可用 · 重试」
// 分支，不清就一直是浏览器破图。用 WeakMap 而不是给 img 加字段，避免污染落库结构。
const failedUrlImgs = new WeakMap<AIMsgImage, string>()
function markUrlImageFailed(img: AIMsgImage) {
  if (!img.url) return
  failedUrlImgs.set(img, img.url)
  img.url = ''
  // v-memo 不跟踪 img.url 内部变化，必须靠版本号触发重绘。
  imgVersion.value++
}

/** 气泡上「图片不可用」的重试入口：文件可能还在（LRU 淘汰 / 瞬时读失败）。 */
async function retryImage(img: AIMsgImage) {
  // 远程链接的重试就是把 URL 放回去；再次失败会再次进 markUrlImageFailed，
  // 直到用户放弃——不弹 toast，避免网络抖动时刷屏。
  const origin = failedUrlImgs.get(img)
  if (origin) {
    failedUrlImgs.delete(img)
    img.url = origin
    imgVersion.value++
    return
  }
  if (!img.path) return
  const gen = imgLoadGen
  try {
    const full = unwrap<string>(await AILoadImage(img.path))
    if (!full || gen !== imgLoadGen) return
    const thumb = await makeThumb(full)
    if (gen !== imgLoadGen) return
    failedImgPaths.delete(img.path)
    cacheThumb(img, thumb)
  } catch (e) {
    // 这次是用户主动点的，直接弹提示，让他知道重试失败而不是又静默回到坏图。
    reportError(e, 'AIPage.retryImage', { fallback: t('aiImageBroken') })
  }
}


// 图片全屏查看器：缩略图点击放大。放组件级状态而非每条消息各自持有，
// 同一时刻最多预览一张图；点遮罩 / Esc 关闭，点图不关（防误触）。
const imgViewer = ref<AIMsgImage | null>(null)
// 全屏看原图：imgList 里只留 400px 缩略图，原图按需读盘、关闭即释放，
// 否则点开一张 10MB 的图就让它常驻到下次切会话。
const imgViewerFull = ref('')
let imgViewerGen = 0
function openImgViewer(img: AIMsgImage) {
  imgViewer.value = img
  imgViewerFull.value = ''
  touchImgCache(img)
  if (!img.path) return // 本次会话新发的图，imgList 里就是原图
  const gen = ++imgViewerGen
  const path = img.path
  void (async () => {
    try {
      const d = unwrap<string>(await AILoadImage(path))
      // 期间用户又点了别的图 / 关了查看器：丢弃这次结果
      if (gen === imgViewerGen && imgViewer.value === img) imgViewerFull.value = d || ''
    } catch { /* 读不到就退回缩略图 */ }
  })()
}
function closeImgViewer() {
  imgViewerGen++
  imgViewer.value = null
  imgViewerFull.value = ''
}

  return {
    imgVersion, imgViewer, imgViewerFull,
    loadVisibleImages, resolveMessageImages, resetImagesFor, retryImage,
    markUrlImageFailed, openImgViewer, closeImgViewer,
    imageCacheStats: () => ({ entries: imgCache.length, bytes: imgCacheBytes }),
  }
}
