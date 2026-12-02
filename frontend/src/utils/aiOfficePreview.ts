// AI 产物预览的 office / pdf 渲染：AiSidePanel 拿到后端回传的 base64 字节后
// 调这里把内容铺进容器。三个格式三个库，都走动态 import——绝大多数预览是
// 文本/图片/HTML，没必要让这三坨（合计几百 KB）进首屏 bundle。
//
// 为什么前端渲染而不是后端转 HTML：docx→HTML（mammoth）、xlsx→HTML（SheetJS）
// 都是纯 JS 生态最成熟的路径，后端 Go 侧没有等价的轻量实现；PDF 的 pdf.js
// 更是唯一选项。渲染失败（加密文档、损坏文件）时抛错，调用方回落到
// 「二进制文件，无法直接预览」的提示，不会白屏。

import DOMPurify from 'dompurify'

/** dataUrl（application/octet-stream;base64）→ 字节。fetch 支持 data: URL。 */
async function dataUrlToBytes(dataUrl: string): Promise<Uint8Array> {
  const buf = await fetch(dataUrl).then((r) => r.arrayBuffer())
  return new Uint8Array(buf)
}

/** PDF：pdf.js 逐页渲染成 canvas，宽度贴合容器（上限 2x，避免大屏发虚）。 */
export async function renderPdfInto(el: HTMLElement, dataUrl: string): Promise<void> {
  const pdfjs = await import('pdfjs-dist')
  // worker 必须显式指定：不指定时 pdf.js 会尝试从 CDN 拉，离线环境直接挂。
  const workerUrl = (await import('pdfjs-dist/build/pdf.worker.min.mjs?url')).default
  pdfjs.GlobalWorkerOptions.workerSrc = workerUrl
  const doc = await pdfjs.getDocument({
    data: await dataUrlToBytes(dataUrl),
    // 这三份资源同样必须走本地：不配时 pdf.js 会去 CDN 找，离线桌面端表现为
    // CJK 字形缺失（cmaps/standard_fonts）或 JPEG2000/JBIG2 图像解码失败（wasm）。
    cMapUrl: '/pdfjs/cmaps/',
    cMapPacked: true,
    standardFontDataUrl: '/pdfjs/standard_fonts/',
    wasmUrl: '/pdfjs/wasm/',
  }).promise
  el.replaceChildren()
  for (let i = 1; i <= doc.numPages; i++) {
    const page = await doc.getPage(i)
    const base = page.getViewport({ scale: 1 })
    const width = el.clientWidth || 640
    const scale = Math.min(2, Math.max(1, width / base.width))
    const viewport = page.getViewport({ scale })
    const canvas = document.createElement('canvas')
    canvas.width = Math.floor(viewport.width)
    canvas.height = Math.floor(viewport.height)
    canvas.className = 'ai-office-page'
    await page.render({ canvas, canvasContext: canvas.getContext('2d')!, viewport }).promise
    el.appendChild(canvas)
    // 首页铺出来就先让用户看到，后面的页慢慢排——几十页的 PDF 一次性渲染
    // 会把面板卡好几秒，逐页让出主线程（render 本身按页 await，天然分帧）。
    await new Promise((r) => setTimeout(r, 0))
  }
}

/** docx：mammoth 转 HTML，DOMPurify 过一道再注入（文档内容毕竟来自磁盘）。 */
export async function renderDocxInto(el: HTMLElement, dataUrl: string): Promise<void> {
  const mod = await import('mammoth/mammoth.browser')
  const mammoth = ((mod as { default?: unknown }).default ?? mod) as {
    convertToHtml: (input: { arrayBuffer: ArrayBuffer }) => Promise<{ value: string }>
  }
  const buf = await fetch(dataUrl).then((r) => r.arrayBuffer())
  const res = await mammoth.convertToHtml({ arrayBuffer: buf })
  el.innerHTML = DOMPurify.sanitize(res.value, { FORBID_TAGS: ['style'] })
  el.className = 'ai-office-doc'
}

/** xlsx：SheetJS 每张表转 HTML，表格套一层横向滚动（宽表拖底滚，不挤破面板）。 */
export async function renderXlsxInto(el: HTMLElement, dataUrl: string): Promise<void> {
  const XLSX = await import('xlsx')
  const wb = XLSX.read(await dataUrlToBytes(dataUrl), { type: 'array' })
  el.replaceChildren()
  el.className = 'ai-office-doc'
  for (const name of wb.SheetNames) {
    const sheet = wb.Sheets[name]
    if (!sheet) continue
    const title = document.createElement('div')
    title.className = 'ai-office-sheet-name'
    title.textContent = name
    el.appendChild(title)
    const wrap = document.createElement('div')
    wrap.className = 'ai-office-sheet'
    // sheet_to_html 的输出是纯表格结构（table/tr/td），仍然过一道消毒再挂。
    const html = XLSX.utils.sheet_to_html(sheet, { header: '', footer: '' })
    wrap.innerHTML = DOMPurify.sanitize(html, { FORBID_TAGS: ['style'] })
    el.appendChild(wrap)
  }
}
