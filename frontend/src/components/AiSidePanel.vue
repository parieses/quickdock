<script setup lang="ts">
// 右侧面板：标签页 + 大预览区（仿常见 AI 工作台）。
//
// 与弹层预览互补——弹层适合看一眼就关，面板适合「边聊边对着产物改」。
// 首页（新标签页）列本任务的全部产物，点文件开成文件标签页；HTML 渲染成
// 页面，文本/代码走 CodeMirror 打开即编辑，图片/二进制只读提示。
//
// 为什么整簇（标签状态 + CodeMirror 生命周期 + 模板 + 样式）一起搬进组件：
// 它们是同一件事的内部实现，留在页面里会与「消息区产物条点击」这类外部入口
// 混在一起；对外只暴露 ensureTab / openArtifact 两个动作。
import { computed, inject, nextTick, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { FileDiff, FileText, FolderOpen, MessageCirclePlus, Pencil, Plus, Save, X } from '@lucide/vue'
import { Marked } from 'marked'
import AiSideWorkspace from './AiSideWorkspace.vue'
import AiSideChanges from './AiSideChanges.vue'
import AiTempChat from './AiTempChat.vue'
import DOMPurify from 'dompurify'
import { artifactSigOf, changedArtifactPaths } from '../utils/aiArtifactSig'
import { clampSideWidth, parseStoredWidth } from '../utils/aiSideWidth'
import { writeStorageDebounced } from '../utils/storageQueue'
import { unwrap } from '../utils/api'
import { formatBytes } from '../utils/bytes'
import { importWithRetry } from '../utils/lazyImport'
import { MARKED_OPTIONS } from '../utils/markdownConfig'
import { mathExtension } from '../utils/mathMarkdown'
import { AIReadPreviewFile, AISavePreviewFile } from '../../bindings/quickdock/services/ai/aiservice'
import { RevealInExplorer } from '../../bindings/quickdock/services/system/systemservice'
import { EditorOpenWindow } from '../../bindings/quickdock/services/editor/editorservice'
import type { AIArtifact } from '../types/ai'
import type { ToastAPI } from '../types'

import { reportError } from '../utils/reportError'
import { renderDocxInto, renderPdfInto, renderXlsxInto } from '../utils/aiOfficePreview'
const props = defineProps<{
  // 面板开合。状态留在父组件：工具栏按钮的 is-active 与 Ctrl+Shift+B 都要读它
  open: boolean
  // 当前会话 id（'' = 还没落库的空白任务）。标签页是「这条对话的产物窗口」，
  // 组件本身不随会话重建，必须靠这个 key 判断换对话了，否则新建对话时
  // 还挂着上一条对话打开的文件。
  convKey?: string
  // 本任务全部回复的产物合集（父组件按消息算好传入）
  artifacts: AIArtifact[]
  // 当前会话绑定的工作目录：「工作空间」文件树与「变更」diff 的根
  cwd?: string
}>()
const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'purge-temp-conv', convId: string): void
  (e: 'temp-conv-ready', convId: string): void
}>()

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!

// 一次预览读取的结果（后端 AIReadPreviewFile 的 JSON）。
// pdf / office：后端回传 base64 原始字节，渲染在前端（pdf.js / mammoth / SheetJS）。
interface AIFilePreview {
  path: string; name: string; size: number
  kind: 'text' | 'image' | 'html' | 'binary' | 'pdf' | 'office'
  content?: string; dataUrl?: string; truncated?: boolean; modTime?: string
  // office 时的具体格式（docx / xlsx），决定用哪个库渲染
  officeExt?: string
}

interface SideTab {
  id: number
  kind: 'home' | 'file' | 'workspace' | 'changes' | 'temp'
  // file 标签页的标题（文件名）；其余几种标题走 i18n，不落在这里（语言切换能跟上）
  title: string
  path?: string
  data?: AIFilePreview | null
  loading?: boolean
  // HTML / Markdown 文件当前视图：false = 渲染结果（默认），true = 源码
  source?: boolean
  // editing = 正在改；draft = 编辑框内容（确认保存前不污染 data.content）
  editing?: boolean
  saving?: boolean
  draft?: string
  // 磁盘上的版本已经变过（AI 又写了一次），但这里有未保存的改动：
  // 不抢走用户的编辑，只标一条提示让他自己决定。
  stale?: boolean
  // CodeMirror 重建计数：CM 只在挂载时读 value，外部改写后靠它重挂
  rev?: number
  // office/pdf 渲染失败（加密/损坏文件）：回落到「无法直接预览」的提示
  officeFailed?: boolean
}

// 面板每次启动都收起：开合是「这次会话要不要边看边聊」的临时决定，
// 不是布局偏好——上次开着不代表这次还想开。
const tabs = ref<SideTab[]>([])
const activeTabId = ref(0)
let tabSeq = 1
const activeTab = computed(() => tabs.value.find((x) => x.id === activeTabId.value) || null)

// md / markdown 走后端 kind=text，但它和纯代码产物不同：用户写它就是为了看排版，
// 所以和 HTML 一样给「渲染 / 源码」两档，默认渲染。
const MD_EXT_RE = /\.(md|markdown)$/i
function isMdTab(t: SideTab | null | undefined): boolean {
  return !!t && t.kind === 'file' && t.data?.kind === 'text' && MD_EXT_RE.test(t.data.name || '')
}
function canToggleSource(t: SideTab | null | undefined): boolean {
  return !!t && (t.data?.kind === 'html' || isMdTab(t))
}

// ── 宽度拖拽 ─────────────────────────────────────────────────
// 存**占父容器的比例**而不是 px：拖过之后窗口缩小，面板也跟着同比收窄，
// 不会用大窗时的固定宽度把小窗主区挤成一条缝。没拖过时宽度交给 CSS 的 42%（ratio = 0）。
const SIDE_RATIO_KEY = 'qd_ai_side_ratio'
const asideEl = ref<HTMLElement | null>(null)
const sideRatio = ref(0)
const resizing = ref(false)
const sideStyle = computed(() => (sideRatio.value > 0 ? { width: `${(sideRatio.value * 100).toFixed(2)}%` } : {}))
// 拖动起点：手柄在左边缘，所以位移取反（往左拖 = 变宽）
let drag: { startX: number; startW: number; containerW: number } | null = null

// 读取降级：隐私模式 / 存储被禁时 localStorage 会抛，不能让它把整个面板带崩。
// 只接受 0<ratio<=1，旧版存的 px（如 780）直接丢弃回默认 42%。
function readStoredRatio(): number {
  try {
    const v = parseStoredWidth(localStorage.getItem(SIDE_RATIO_KEY))
    return v && v > 0 && v <= 1 ? v : 0
  } catch {
    return 0
  }
}
sideRatio.value = readStoredRatio()

function onResizeStart(e: PointerEvent) {
  // 只认左键：右键要留给原生菜单，中键是别的默认行为
  if (e.button !== 0) return
  const el = asideEl.value
  if (!el) return
  drag = {
    startX: e.clientX,
    // 用实测宽度而不是比例：没拖过时比例是 0，基准得从 CSS 算出来的 42% 取
    startW: el.getBoundingClientRect().width,
    // 父容器（.ai-page）的宽度在拖动期间不变，一次取够，省得每帧读布局
    containerW: el.parentElement?.clientWidth ?? 0,
  }
  resizing.value = true
  // 捕获指针：鼠标一旦离开这 6px 的手柄，move/up 仍然回到这里，
  // 否则快速拖动时手指还在动、手柄已经跟丢了。
 ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
  // 拖动期间禁选中 + 全局改光标：不然手一移到预览 iframe 上，
  // move 事件被 iframe 吃掉，光标也变回箭头，看着像拖断了。
  document.body.style.userSelect = 'none'
  document.body.style.cursor = 'col-resize'
  e.preventDefault()
}

function onResizeMove(e: PointerEvent) {
  if (!drag || drag.containerW <= 0) return
  const next = clampSideWidth(drag.startW + (drag.startX - e.clientX), drag.containerW)
  const ratio = Number((next / drag.containerW).toFixed(4))
  if (ratio === sideRatio.value) return
  sideRatio.value = ratio
  // 每次 move 都排一次写：合并队列只落最后一值，比 pointerup 时零散地写可靠
  // （拖到一半切走 / 失焦时不会丢掉这次宽度）
  writeStorageDebounced(SIDE_RATIO_KEY, String(ratio))
}

function onResizeEnd(e: PointerEvent) {
  if (!drag) return
  const el = e.currentTarget as HTMLElement
  if (el.hasPointerCapture?.(e.pointerId)) el.releasePointerCapture(e.pointerId)
  clearDragState()
}

// 清掉拖动期间的全局副作用。单独抽出来是因为有三个出口都要用到它：
// pointerup / pointercancel、窗口失焦、以及面板被卸载（拖到一半点了关闭）。
function clearDragState() {
  drag = null
  resizing.value = false
  document.body.style.userSelect = ''
  document.body.style.cursor = ''
}

// 拖动中切走窗口（Alt+Tab、点到别的应用）时 pointerup 收不到，body 上的
// col-resize 光标和「禁选中」就会一直挂着，回来看页面连文字都选不了。
function onWindowBlur() {
  if (drag) clearDragState()
}
window.addEventListener('blur', onWindowBlur)
onUnmounted(() => {
  window.removeEventListener('blur', onWindowBlur)
  clearDragState()
})

// 双击恢复默认：清掉存的值，让宽度交回 CSS 的 42%（随窗口自适应）。
// 走 writeStorageDebounced 写空串而不是 removeItem —— 队列里可能还压着上一次
// 拖动的值，直接删会被 150ms 后那次 flush 写回来。
function resetSideWidth() {
  sideRatio.value = 0
  writeStorageDebounced(SIDE_RATIO_KEY, '')
}

/**
 * 在独立的编辑器窗口里打开这份产物。
 *
 * 面板里那套「打开即编辑」适合当场改两行；要对照着改一整个函数、要点开同目录的
 * 别的文件，就得有标签栏和窗口——这也是内置编辑器存在的理由。
 * 授权由后端 EditorOpenWindow 顺手做（同条目打开方式那条链路），前端只管转交路径。
 */
async function openInEditor(path: string) {
  try {
    unwrap(await EditorOpenWindow([path]))
  } catch (e) {
    reportError(e, 'AiSidePanel.openInEditor')
    toast.error(t('openInEditorFail'))
  }
}

function revealArtifact(p: AIFilePreview) {
  void RevealInExplorer(p.path).catch(() => { /* 打不开多半是目录已不存在，静默即可 */ })
}

function newTab() {
  const tab: SideTab = { id: tabSeq++, kind: 'home', title: '' }
  tabs.value.push(tab)
  activeTabId.value = tab.id
}

function tabTitle(tab: SideTab): string {
  if (tab.kind === 'home') return t('aiSideNewTab')
  if (tab.kind === 'workspace') return t('aiSideWorkspace')
  if (tab.kind === 'changes') return t('aiSideChanges')
  if (tab.kind === 'temp') return t('aiSideNewTempConv')
  return tab.title
}

// 临时对话关联的会话 id（AiTempChat 就绪后回填），关闭标签时硬删内容、保留花费。
const tempConvId = ref('')
function onTempReady(id: string) {
  tempConvId.value = id
  emit('temp-conv-ready', id)
}

function openSpecialTab(kind: 'workspace' | 'changes' | 'temp') {
  const existing = tabs.value.find((x) => x.kind === kind)
  if (existing) { activeTabId.value = existing.id; return }
  const tab: SideTab = { id: tabSeq++, kind, title: '' }
  tabs.value.push(tab)
  activeTabId.value = tab.id
}

async function openFileByPath(path: string) {
  const name = path.replace(/\\/g, '/').split('/').pop() || path
  await openArtifact({ path, name, op: 'edit' })
}

function closeTab(id: number) {
  const i = tabs.value.findIndex((x) => x.id === id)
  if (i < 0) return
  if (tabs.value[i].kind === 'temp' && tempConvId.value) {
    emit('purge-temp-conv', tempConvId.value)
    tempConvId.value = ''
  }
  tabs.value.splice(i, 1)
  if (activeTabId.value === id) {
    const next = tabs.value[Math.min(i, tabs.value.length - 1)]
    activeTabId.value = next ? next.id : 0
  }
  // 关掉最后一个标签页 = 用户要收工，连同面板一起收起（不是自动补首页——
  // 那样关 × 永远关不掉，只能再点工具栏按钮，反直觉）
  if (!tabs.value.length) closePanel()
}

// 面板级关闭：给标签行最右那个 × 用。
// 开合状态只有父组件 sideOpen 一份，工具栏按钮和 Ctrl+Shift+B 读的都是它，
// 所以这里只发 update:open；标签页与未保存的草稿都留着（aside 是 v-if，组件没卸载），
// 下次打开仍停在原来那几个文件上，不丢编辑内容。
function closePanel() {
  emit('update:open', false)
}

// ensureTab 面板打开时保证有一个首页标签页，避免一块空白（父组件 externally 也能调）。
function ensureTab() {
  if (!tabs.value.length) newTab()
}

async function openArtifact(a: AIArtifact, cwd = props.cwd || '') {
  ensureTab()
  // reactive 而不是裸对象：push 进 ref 数组后，组件读的是数组里那个代理，
  // 而手上一旦握着裸对象，`tab.data = ...` 改得动数据却不触发视图更新——
  // 表现就是「首次点开一直转圈，切到别的标签页再切回来文件才出现」。
  const tab = reactive<SideTab>({ id: tabSeq++, kind: 'file', title: a.name, path: a.path, data: null, loading: true })
  tabs.value.push(tab)
  activeTabId.value = tab.id
  // 先把「正在读取文件…」画出来再发请求：AI 正在流式输出时主线程很忙，
  // 不留这一拍的话，从点击到画面变化之间是一段纯空白（看着像没反应）。
  await nextTick()
  try {
    tab.data = unwrap(await AIReadPreviewFile(a.path, cwd)) as AIFilePreview
    tab.loading = false
    // 文本/代码文件打开即编辑（CodeMirror），不再有只读视图：
    // 只读视图那套 hljs 首屏渲染正是「执行中」卡住的主因，而点开产物十次有九次
    // 都是想改。HTML 保持渲染页面优先（源码可切），图片/二进制照旧。
    if (tab.data?.kind === 'text') {
      tab.draft = tab.data.content ?? ''
      // md 产物和 HTML 一样先看渲染结果；源码视图仍可切进去改
      tab.editing = !isMdTab(tab)
    }
  } catch (e) {
    tab.loading = false
    reportError(e, 'AiSidePanel.openArtifact')
    closeTab(tab.id)
  }
}

// 面板从关到开时补一个首页标签页（父组件按需调用 ensureTab 之外的兜底）。
watch(() => props.open, (v) => { if (v) ensureTab() })

// —— 代码视图 ——
// 只剩 CodeMirror 一种形态：行号/高亮/undo/搜索都是 CM 自带，只读渲染层已移除
// （它用 hljs 同步高亮，几百 KB 的文件正好卡在 loading 消失前那帧）。
// 截断文件（只读到前 512KB）以只读模式打开：保存会丢掉没读到的后半截。
const codeDirty = computed(() => {
  const d = activeTab.value
  return !!d && d.editing && d.draft !== d.data?.content
})

// —— 磁盘版本跟随 ——
// 侧栏存在的理由就是「边聊边看」：AI 改完文件，这里必须跟着变。否则用户对着
// 上一版内容接着改，保存时刚好把 AI 的改动盖回去——这比「没刷新」更糟。
//
// 信号取「哪个文件、被哪一次调用写过」，不用 props.artifacts 本身：
//   · 只看路径集合不够，同一文件被改第二次集合一模一样；
//   · 而流式期间 props.artifacts 的引用每来一条实时输出就会变，
//     拿它当信号会把文件读成筛子。
// 签名规则在 utils/aiArtifactSig.ts（纯函数，有测试）。
const artifactSig = computed(() => artifactSigOf(props.artifacts))

// isDirty 任意标签页的未保存改动（codeDirty 只算当前那个）
function isDirty(t: SideTab): boolean {
  return !!t.editing && t.draft !== t.data?.content
}

async function reloadTab(tab: SideTab) {
  if (!tab.path) return
  try {
    const data = unwrap(await AIReadPreviewFile(tab.path, props.cwd || '')) as AIFilePreview
    // 内容没变就别换 data 对象：iframe 的 srcdoc 绑在它上面，无意义的对象
    // 替换会让 Vue 重写 attribute → iframe 白白重载一次（AI 写文件期间尤其明显）。
    if (tab.data && tab.data.kind === data.kind &&
        tab.data.content === data.content && tab.data.dataUrl === data.dataUrl) {
      tab.data.size = data.size
      tab.data.modTime = data.modTime
    } else {
      tab.data = data
    }
    tab.stale = false
    if (tab.editing) tab.draft = data.content ?? ''
    // CM 只在挂载时读 value：不重挂的话编辑框还停在旧文本上
    tab.rev = (tab.rev || 0) + 1
  } catch {
    // 文件可能被删或改名：保留旧内容，不弹错——刷新的本意是跟上，不是报警
  }
}

watch(artifactSig, (sig, prev) => {
  // 首次触发没有可比对象（面板刚挂载 / 刚切任务），标签页本来就是新的
  if (!prev) return
  const changed = new Set(changedArtifactPaths(prev, sig))
  if (!changed.size) return
  for (const tab of tabs.value) {
    if (tab.kind !== 'file' || !tab.path) continue
    // 只处理「这个文件被重新写过」：别的文件变化不该打断当前这一页
    if (!changed.has(tab.path)) continue
    if (tab.saving) continue
    // 有未保存改动就先不覆盖，标出来等用户点
    if (isDirty(tab)) {
      tab.stale = true
      continue
    }
    void reloadTab(tab)
  }
})

// 编辑态挂载 CodeMirror（动态加载，见 utils/aiCodeEditor.ts）：
// watch「正在编辑的标签页 id」——进编辑态挂载，退出/切走/关标签页销毁。
// draft 是唯一数据源：CM 的 onChange 只更新 draft，保存/脏标记都读它——
// CM 实例销毁重建（切走再切回）时从 draft 恢复，内容不丢。
const cmHostEl = ref<HTMLElement | null>(null)
let cmHandle: { focus(): void; destroy(): void } | null = null
function destroyCm() {
  cmHandle?.destroy()
  cmHandle = null
}

// 组件卸载（或应用退出）时销毁 CodeMirror：CM 持有 DOM 与事件监听，
// 不显式 destroy 会留下指向已卸载节点的实例。
onUnmounted(destroyCm)

watch(
  () => {
    const d = activeTab.value
    // rev 进依赖：外部改写后内容换了，只有重挂 CM 才能把它读进去
    return d && d.kind === 'file' && d.editing ? `${d.id}:${d.rev || 0}` : 0
  },
  async (key) => {
    destroyCm()
    const tabId = Number(String(key).split(':')[0])
    if (!tabId) return
    const tab = tabs.value.find((x) => x.id === tabId)
    if (!tab || !tab.data) return
    await nextTick()
    // await 期间用户可能已经切走/取消，挂载前再验一遍
    if (!cmHostEl.value || activeTab.value?.id !== tabId || !tab.editing) return
    try {
      const { createCodeEditor } = await importWithRetry(() => import('../utils/aiCodeEditor'))
      if (!cmHostEl.value || activeTab.value?.id !== tabId || !tab.editing) return
      cmHandle = await createCodeEditor(cmHostEl.value, {
        value: tab.draft ?? tab.data.content ?? '',
        filename: tab.data.name,
        readOnly: !!tab.data.truncated,
        onChange: (v) => { tab.draft = v },
        onSave: () => { void saveEdit() },
      })
      if (!tab.data.truncated) cmHandle.focus()
    } catch (e) {
      reportError(e, 'AiSidePanel.destroyCm')
      tab.editing = false // 加载失败退回空白提示，别卡在空编辑态
    }
  },
)

// —— HTML 渲染 iframe 的 srcdoc ——
// 直接在模板里绑 data.content 时，iframe 创建与 srcdoc 赋值挤在同一帧：
// WebView2 会先导航 about:blank 再导航 srcdoc，大页面两次导航互相盖，表现就是
// 「点开白屏好久，切一次源码再切回来就好了」。这里把用户手动切回来的有效路径
// 固化下来——iframe 先以空文档挂上，下一拍再写内容。
const frameSrcDoc = ref('')
let frameTimer: ReturnType<typeof setTimeout> | null = null
let frameTabKey = 0

const frameKey = computed(() => {
  const d = activeTab.value
  return d && d.data?.kind === 'html' && !d.source ? d.id : 0
})
const frameContent = computed(() => {
  const d = activeTab.value
  return d && d.data?.kind === 'html' && !d.source ? (d.data.content ?? '') : ''
})

watch([frameKey, frameContent], ([key, content]) => {
  if (frameTimer !== null) { clearTimeout(frameTimer); frameTimer = null }
  if (!key) {
    frameTabKey = 0
    frameSrcDoc.value = ''
    return
  }
  if (key !== frameTabKey) {
    // 新开 / 从源码切回：先空后写，跟手动切换走同一条路径
    frameTabKey = key
    frameSrcDoc.value = ''
    frameTimer = setTimeout(() => {
      frameTimer = null
      frameSrcDoc.value = frameContent.value
    }, 0)
    return
  }
  // 同一页内容真被 AI 改了：直接换 srcdoc（字符串相同 Vue 会跳过，不会误重载）
  frameSrcDoc.value = content
}, { immediate: true })

onUnmounted(() => { if (frameTimer !== null) clearTimeout(frameTimer) })

// —— 换会话 = 标签页整体作废 ——
// 标签页里的文件、草稿、CodeMirror 实例都属于「刚才那条对话」，跟着对话走。
// 组件常驻（aside 只是 v-if 显隐），不主动清的话新建对话时还开着上一条对话
// 的文件标签，用户会以为那是本对话的产物。
// 收起面板会卸载 AiTempChat（aside 是 v-if），顺手清掉临时对话，避免留孤儿会话。
watch(() => props.open, (now, was) => {
  if (was && !now && tempConvId.value) {
    emit('purge-temp-conv', tempConvId.value)
    tempConvId.value = ''
  }
})

function resetTabs() {
  if (tabs.value.some((x) => x.kind === 'temp') && tempConvId.value) {
    emit('purge-temp-conv', tempConvId.value)
    tempConvId.value = ''
  }
  destroyCm()
  tabs.value = []
  activeTabId.value = 0
  // iframe 的 srcdoc 一起清：frameTabKey 还指着旧 id 时，下次开 HTML 产物
  // 会被当成「同一页内容变了」直接换内容，跳过了「先空后写」那一拍。
  if (frameTimer !== null) { clearTimeout(frameTimer); frameTimer = null }
  frameTabKey = 0
  frameSrcDoc.value = ''
}

watch(() => props.convKey ?? '', (next, prev) => {
  // '' → 具体 id 是「空白任务落库成正式会话」，仍是同一段对话，
  // 刚在落地页打开/产生的标签页要留着（清掉等于把用户正看的东西抽走）。
  if (prev === '' && next) return
  resetTabs()
  // 新建对话回到落地页：这里没有任何产物可看，面板一起收起，
  // 别留一条只有 + 号的空标签行（那看着像坏了）。
  if (!next) {
    emit('update:open', false)
    return
  }
  // 切到另一条已有对话且面板正开着：给一个首页，列这条对话自己的产物。
  if (props.open) ensureTab()
})

// —— PDF / office（docx、xlsx）渲染 ——
// 后端只回传 base64 字节，转换在这里做（三个库都动态加载，见 utils/aiOfficePreview）。
// watch 的 key 带上 dataUrl：AI 重写文件后 reloadTab 换了 data，这里要跟着重渲染。
const officeHostEl = ref<HTMLElement | null>(null)
watch(
  () => {
    const d = activeTab.value
    const kind = d?.data?.kind
    return d && d.kind === 'file' && (kind === 'pdf' || kind === 'office')
      ? `${d.id}:${d.data?.dataUrl ?? ''}`
      : ''
  },
  async (key) => {
    if (!key) return
    const tab = tabs.value.find((x) => x.id === Number(key.split(':')[0]))
    if (!tab || !tab.data) return
    await nextTick()
    const el = officeHostEl.value
    // await 期间用户可能已切走：挂载前再验一遍，别把内容画到别的标签页上
    if (!el || activeTab.value?.id !== tab.id) return
    tab.officeFailed = false
    try {
      if (tab.data.kind === 'pdf') await renderPdfInto(el, tab.data.dataUrl!)
      else if (tab.data.officeExt === 'docx') await renderDocxInto(el, tab.data.dataUrl!)
      else await renderXlsxInto(el, tab.data.dataUrl!)
    } catch (e) {
      // 加密文档 / 损坏文件：回落到「无法直接预览」，整页不至于白屏
      tab.officeFailed = true
      reportError(e, 'AiSidePanel.renderOffice', { silent: true })
    }
  },
)

// —— Markdown 预览 ——
// 与笔记预览同一条渲染链（marked + KaTeX + DOMPurify），只是数据源换成产物文件。
// 不在 installMathOnce 上偷懒：那个全局 flag 只给第一个实例装扩展，
// 本组件可能比 FilePreviewPane 先挂载，自己 use 一次才不依赖加载顺序。
const mdRenderer = new Marked(MARKED_OPTIONS)
mdRenderer.use(mathExtension())
const mdPreviewHtml = computed(() => {
  const d = activeTab.value
  if (!isMdTab(d) || d!.source) return ''
  return DOMPurify.sanitize(mdRenderer.parse(d!.data!.content ?? '') as string)
})

// HTML / Markdown 标签页：渲染视图 ↔ 源码视图。切回渲染前先把未保存的改动存掉，
// 否则 iframe / 预览读的还是 data.content（旧内容），用户会以为改动丢了。
async function toggleSource() {
  const d = activeTab.value
  if (!d || !d.data || (!isMdTab(d) && d.data.kind !== 'html')) return
  if (d.source) {
    if (codeDirty.value) await saveEdit()
    d.source = false
    d.editing = false
    d.draft = undefined
  } else {
    d.draft = d.data.content ?? ''
    d.editing = true
    d.source = true
  }
}

async function saveEdit() {
  const d = activeTab.value
  if (!d || !d.path || d.saving || !d.editing || d.data?.truncated) return
  if (d.draft === d.data?.content) return // 没有改动，不做无意义的写盘
  d.saving = true
  try {
    const res = unwrap(await AISavePreviewFile(d.path, d.draft ?? '')) as { path: string; size?: number; modTime?: string }
    // 更新标签页里的缓存：内容、体积、时间都要跟上，否则大小显示是旧的
    if (d.data) {
      d.data.content = d.draft ?? ''
      if (typeof res?.size === 'number') d.data.size = res.size
      if (res?.modTime) d.data.modTime = res.modTime
    }
    d.saving = false
    toast.success(t('aiFileSaved'))
  } catch (e) {
    d.saving = false
    reportError(e, 'AiSidePanel.saveEdit')
  }
}

defineExpose({ ensureTab, openArtifact })
</script>

<template>
  <!-- 右侧面板：标签页 + 大预览区。放在 ai-main 外面而不是里面：
       与对话侧栏并列、占满整页高度，聊天区不被压缩出横向滚动 -->
  <aside v-if="open" ref="asideEl" :class="['ai-side', { resizing }]" :style="sideStyle">
    <!-- 拖拽手柄：绝对定位压在最左 6px，覆盖在内容上而不是占据布局宽度——
         用 flex 里的一条反而会跟「媒体内容铺满面板」打架。双击复位。 -->
    <div
      class="ai-side-resizer"
      :title="t('aiSideResizeHint')"
      @pointerdown="onResizeStart"
      @pointermove="onResizeMove"
      @pointerup="onResizeEnd"
      @pointercancel="onResizeEnd"
      @dblclick="resetSideWidth"
    ></div>
    <div class="ai-side-tabs">
      <!-- 标签行只有这一层横向滚动：关闭按钮留在外层固定位。整行都可滚时，
           开得多几个标签 × 就被卷出可视区，等于又回到「找不到关闭」的老问题。 -->
      <div class="ai-side-tabs-scroll">
        <div v-key-click
          v-for="tab in tabs"
          :key="tab.id"
          :class="['ai-side-tab', { active: tab.id === activeTabId }]"
          @click="activeTabId = tab.id"
        >
          <FileText v-if="tab.kind === 'file'" :size="11" />
          <FolderOpen v-else-if="tab.kind === 'workspace'" :size="11" />
          <FileDiff v-else-if="tab.kind === 'changes'" :size="11" />
          <MessageCirclePlus v-else-if="tab.kind === 'temp'" :size="11" />
          <span class="ai-side-tab-title">{{ tabTitle(tab) }}</span>
          <button class="ai-side-tab-close" :title="t('aiSideCloseTab')" @click.stop="closeTab(tab.id)">
            <X :size="11" />
          </button>
        </div>
        <button class="ai-side-new" :title="t('aiSideNewTab')" @click="newTab">
          <Plus :size="13" />
        </button>
      </div>
      <!-- 面板级关闭：常驻右上角，不用再横跨半个窗口回聊天区工具栏点开关。
           与大纲/后台任务面板的头部 × 同一位置同一语义。 -->
      <button class="ai-side-close" :title="t('aiSideClose')" @click="closePanel">
        <X :size="14" />
      </button>
    </div>
    <div v-if="activeTab" class="ai-side-body">
      <!-- 首页：动作入口 + 本任务的产物列表 -->
      <div v-if="activeTab.kind === 'home'" class="ai-side-home">
        <div class="ai-side-actions">
          <button class="ai-side-action" @click="openSpecialTab('workspace')">
            <FolderOpen :size="14" /> {{ t('aiSideViewFolder') }}
          </button>
          <button class="ai-side-action" @click="openSpecialTab('changes')">
            <FileDiff :size="14" /> {{ t('aiSideViewChanges') }}
          </button>
          <button class="ai-side-action" @click="openSpecialTab('temp')">
            <MessageCirclePlus :size="14" /> {{ t('aiSideNewTempConv') }}
          </button>
        </div>
        <div v-if="!artifacts.length" class="ai-side-home-empty qd-empty">{{ t('aiSideHomeEmpty') }}</div>
        <template v-else>
          <div class="ai-side-home-title">{{ t('aiArtifactsCount', { n: artifacts.length }) }}</div>
          <div class="ai-artifacts-list">
            <div v-for="a in artifacts" :key="a.path" class="ai-artifact-row">
              <button class="ai-artifact" :title="a.path" @click="openArtifact(a, cwd)">
                <FileText :size="13" />
                <span class="ai-artifact-name">{{ a.name }}</span>
                <span class="ai-artifact-op">{{ t(a.op === 'edit' ? 'aiArtifactEdited' : 'aiArtifactWritten') }}</span>
              </button>
              <button class="ai-artifact-edit" :title="t('openInEditor')" :aria-label="t('openInEditor')" @click.stop="openInEditor(a.path)">
                <Pencil :size="12" />
              </button>
            </div>
          </div>
        </template>
      </div>
      <!-- 工作空间：当前会话工作目录的文件树，点文件开成文件标签页 -->
      <AiSideWorkspace
        v-else-if="activeTab.kind === 'workspace'"
        :root="props.cwd || ''"
        @open-file="openFileByPath"
      />
      <!-- 变更：当前工作目录的 git 工作区 diff -->
      <AiSideChanges v-else-if="activeTab.kind === 'changes'" :root="props.cwd || ''" />
      <!-- 文件标签页：与弹层预览同一套读取结果，只是渲染面更大 -->
      <template v-else-if="activeTab.kind === 'file'">
        <div v-if="activeTab.loading" class="ai-side-home-empty qd-empty">{{ t('aiPreviewLoading') }}</div>
        <template v-else-if="activeTab.data">
          <div class="ai-side-filebar">
            <span class="ai-side-filebar-name" :title="activeTab.data.path">
              {{ activeTab.data.name }} · {{ formatBytes(activeTab.data.size) }}
              <template v-if="codeDirty"> · {{ t('aiFileUnsaved') }}</template>
              <template v-if="activeTab.data.truncated"> · {{ t('aiPreviewTruncated') }}</template>
            </span>
            <!-- 保存只在有改动时出现：打开即编辑，没有「编辑」按钮可点 -->
            <button
              v-if="activeTab.editing && codeDirty && !activeTab.data.truncated"
              class="ai-file-act" :disabled="activeTab.saving" @click="saveEdit"
            >
              <Save :size="12" /> {{ t('aiFileSave') }}
            </button>
            <button v-if="canToggleSource(activeTab)" class="ai-file-act" @click="toggleSource">
              {{ t(activeTab.source ? 'aiPreviewRendered' : 'aiPreviewSource') }}
            </button>
            <button
              v-if="activeTab.data.kind === 'text' || activeTab.data.kind === 'html'"
              class="ai-file-act" :title="t('openInEditor')" @click="openInEditor(activeTab.data.path)"
            >
              <Pencil :size="12" /> {{ t('openInEditor') }}
            </button>
            <button class="ai-file-act" @click="revealArtifact(activeTab.data)">
              <FolderOpen :size="12" /> {{ t('aiPreviewReveal') }}
            </button>
          </div>
          <!-- 磁盘版本变了但这页有未保存改动：让人自己决定，别悄悄覆盖 -->
          <div v-if="activeTab.stale" class="ai-side-stale">
            <span>{{ t('aiSideFileStale') }}</span>
            <button class="ai-file-act" @click="reloadTab(activeTab)">{{ t('aiSideFileReload') }}</button>
          </div>
          <iframe
            v-if="activeTab.data.kind === 'html' && !activeTab.source"
            class="ai-side-frame"
            sandbox="allow-scripts"
            :srcdoc="frameSrcDoc"
            referrerpolicy="no-referrer"
          ></iframe>
          <!-- md 产物：默认看渲染排版，切到源码才落进下面的 CodeMirror -->
          <div v-else-if="isMdTab(activeTab) && !activeTab.source" class="ai-md-preview">
            <div class="ai-md-body" v-html="mdPreviewHtml"></div>
          </div>
          <div v-else-if="activeTab.data.kind === 'image'" class="ai-side-imgwrap">
            <img class="ai-side-img" :src="activeTab.data.dataUrl" :alt="activeTab.data.name" />
          </div>
          <!-- PDF / docx / xlsx：容器在 watch 里由对应库渲染；失败回落二进制提示 -->
          <div
            v-else-if="activeTab.data.kind === 'pdf' || activeTab.data.kind === 'office'"
            class="ai-office-wrap"
          >
            <div v-if="activeTab.officeFailed" class="ai-file-binary">{{ t('aiPreviewBinary') }}</div>
            <div v-else ref="officeHostEl" class="ai-office-host"></div>
          </div>
          <div v-else-if="activeTab.data.kind === 'binary'" class="ai-file-binary">{{ t('aiPreviewBinary') }}</div>
          <!-- 其余（文本 / HTML 源码）一律 CodeMirror，打开即编辑：
               行号/高亮/undo/搜索都由 CM 提供，见 utils/aiCodeEditor.ts -->
          <div v-else class="ai-code-wrap">
            <div ref="cmHostEl" class="ai-code-cm"></div>
          </div>
        </template>
      </template>
      <!-- 临时对话：v-show 保持挂载，切到别的标签再切回来不会重复 fork 新会话 -->
      <div v-show="activeTab?.kind === 'temp'" class="ai-side-temp">
        <AiTempChat
          :parent-conv-id="convKey || ''"
          :active="activeTab?.kind === 'temp'"
          @ready="onTempReady"
        />
      </div>
    </div>
  </aside>
</template>

<style scoped>
/* 右侧面板：标签页 + 大预览区 */
.ai-side {
  /* width 是「没拖过时」的默认宽度（42%）。拖过之后组件给内联 width(比例%)，
     随父容器同比缩放；min/max 两边都守着，内联值也逃不掉，窗口小到放不下时
     由 min-width / max-width 收敛，主区始终保底 320px。 */
  width: 42%;
  /* 下限与 utils/aiSideWidth.ts 的 sideWidthFloor 同一个式子：正常 340，容器
     窄到「340 + 主区保底 320」都放不下时，面板先退。不能只写 340 ——
     min-width 会压过下面那条 max-width，窗口一小主区就被挤成一条缝。 */
  min-width: min(340px, calc(100% - 320px));
  /* 上限两条件取小：不超过 70%，且给主区留够 320px（聊天输入框最宽 1200，
     主区太窄时它会先撞上限再撞 padding，看着像被压扁）。 */
  max-width: min(70%, calc(100% - 320px));
  flex-shrink: 0;
  /* 左侧那条竖线交给拖拽手柄画（它的 ::after 正好在 x=0..1）。这里不再写
     border-left —— 两者会并排成两根线，而 :hover 又选不到自己的 border
     （父级 :has 在 WebView2 上不可用），高亮时就会「旧线不动、新线贴旁边」。 */
  position: relative;
  display: flex; flex-direction: column; overflow: hidden;
  background: var(--color-bg-secondary);
}

/* 可抓区比视觉线宽得多：1px 的线拿鼠标去点太考手感，6px 是能舒服抓住又不
   明显盖住内容的最小值。视觉上仍只有 1px（::after），静止时就是一条普通分隔线。 */
.ai-side-resizer {
  position: absolute; top: 0; bottom: 0; left: 0; width: 6px;
  z-index: 6; cursor: col-resize;
  /* 触屏上必须关掉浏览器默认手势，否则拖动会被当成页面滚动 */
  touch-action: none;
}
.ai-side-resizer::after {
  content: ''; position: absolute; top: 0; bottom: 0; left: 0; width: 1px;
  background: var(--color-border); transition: background 0.12s;
}
/* 悬停/拖动高亮与其余分隔条（.mail-resizer / .ws-resizer / .vsplit 等）同口径，
   用半透明 accent-border-strong 而非实色 accent，避免灰底上一条突兀的亮蓝线 */
.ai-side-resizer:hover::after,
.ai-side.resizing .ai-side-resizer::after { background: var(--color-accent-border-strong); }
/* 拖动时预览 iframe 不再接管指针：鼠标划进 iframe，指针捕获虽然还在手柄上，
   但 iframe 内部的 hover 会跟着变、看起来像拖断了 */
.ai-side.resizing .ai-side-frame,
.ai-side.resizing .ai-side-img { pointer-events: none; }
.ai-side-tabs {
  display: flex; align-items: center; gap: var(--space-2); padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--color-border); flex-shrink: 0;
}
/* 横向滚动只发生在标签区，右侧关闭按钮始终占着固定位 */
.ai-side-tabs-scroll {
  display: flex; align-items: center; gap: var(--space-2);
  flex: 1; min-width: 0; overflow-x: auto; scrollbar-width: thin;
}
.ai-side-close {
  display: flex; align-items: center; justify-content: center;
  width: 24px; height: 24px; flex-shrink: 0;
  border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-secondary); cursor: pointer;
}
.ai-side-close:hover { color: var(--color-text-primary); background: var(--color-bg-tertiary); }
.ai-side-tab {
  display: inline-flex; align-items: center; gap: var(--space-3); flex-shrink: 0;
  max-width: 170px; padding: var(--space-2) var(--space-4); border-radius: var(--radius-sm);
  border: none; background: transparent; color: var(--color-text-secondary);
  font-size: var(--text-sm); font-family: inherit; cursor: pointer; user-select: none;
}
.ai-side-tab:hover { color: var(--color-text-primary); }
.ai-side-tab.active { background: var(--color-bg-tertiary); color: var(--color-text-primary); }
.ai-side-tab-title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ai-side-tab-close {
  display: flex; padding: 1px; border: none; border-radius: var(--radius-xs);
  background: transparent; color: var(--color-text-secondary); cursor: pointer; flex-shrink: 0;
}
.ai-side-tab-close:hover { color: var(--color-text-primary); background: var(--color-bg-primary); }
.ai-side-new {
  display: flex; padding: var(--space-2); flex-shrink: 0; border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-secondary); cursor: pointer;
}
.ai-side-new:hover { color: var(--color-text-primary); background: var(--color-bg-tertiary); }
.ai-side-body { flex: 1; min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.ai-side-temp { flex: 1; min-height: 0; display: flex; }
.ai-side-home { flex: 1; overflow: auto; padding: 14px; }
.ai-side-actions {
  display: flex; flex-direction: column; width: 220px; max-width: 100%;
  margin: calc(var(--space-11) + var(--space-6)) auto var(--space-6); border-top: 1px solid var(--color-border);
}
.ai-side-action {
  display: flex; align-items: center; gap: var(--space-3);
  height: 42px; padding: 0 var(--space-4);
  border: 0; border-bottom: 1px solid var(--color-border);
  background: none; color: var(--color-text-secondary);
  font-family: inherit; font-size: var(--text-sm); text-align: left; cursor: pointer;
}
.ai-side-action:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.ai-side-home-title { font-size: var(--text-sm); color: var(--color-text-secondary); margin-bottom: var(--space-4); }
.ai-side-home-empty { flex: 1; display: flex; align-items: center; justify-content: center; padding: var(--space-8); color: var(--color-text-secondary); font-size: var(--text-sm); text-align: center; }
.ai-side-filebar {
  display: flex; align-items: center; gap: var(--space-4); padding: var(--space-3) 10px;
  border-bottom: 1px solid var(--color-border); flex-shrink: 0;
}
/* 磁盘版本已更新、但这一页有未保存改动：一条窄提示，不抢编辑区高度 */
.ai-side-stale {
  display: flex; align-items: center; gap: var(--space-4); padding: var(--space-3) 10px;
  border-bottom: 1px solid var(--color-border); flex-shrink: 0;
  background: var(--color-bg-tertiary); color: var(--color-text-secondary); font-size: var(--text-xs);
}
.ai-side-stale > span { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ai-side-filebar-name { flex: 1; font-size: var(--text-xs); color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
/* HTML 渲染视图：iframe 铺满面板；白底兜底，页面没写 background 时与浏览器一致 */
.ai-side-frame { flex: 1; width: 100%; border: none; background: var(--color-content-bg); }
.ai-side-imgwrap { flex: 1; display: flex; align-items: center; justify-content: center; padding: var(--space-5); overflow: auto; }
.ai-side-img { max-width: 100%; max-height: 100%; border-radius: var(--radius-md); }
/* Markdown 预览：整块滚动，正文限宽——面板拉到 70% 时一行横跨 1200px 读不动 */
.ai-md-preview { flex: 1; min-height: 0; overflow-y: auto; background: var(--color-bg-secondary); }
.ai-md-body {
  max-width: 820px; margin: 0 auto; padding: var(--space-5) var(--space-6);
  font-size: var(--text-base); line-height: 1.7; color: var(--color-text-primary);
  word-break: break-word;
}
.ai-md-body :deep(h1), .ai-md-body :deep(h2), .ai-md-body :deep(h3),
.ai-md-body :deep(h4) { margin: var(--space-5) 0 var(--space-3); color: var(--color-text-primary); font-weight: 600; line-height: 1.4; }
.ai-md-body :deep(h1) { font-size: var(--text-xl); }
.ai-md-body :deep(h2) { font-size: var(--text-lg); }
.ai-md-body :deep(h3), .ai-md-body :deep(h4) { font-size: var(--text-md); }
.ai-md-body :deep(p), .ai-md-body :deep(ul), .ai-md-body :deep(ol) { margin: var(--space-3) 0; }
.ai-md-body :deep(ul), .ai-md-body :deep(ol) { padding-left: var(--space-6); }
.ai-md-body :deep(li) { margin: var(--space-1) 0; }
.ai-md-body :deep(a) { color: var(--color-accent-ink); }
.ai-md-body :deep(blockq) {
  margin: var(--space-3) 0; padding: var(--space-2) var(--space-4);
  border-left: 3px solid var(--color-border); color: var(--color-text-secondary);
}
.ai-md-body :deep(code) { font-family: var(--font-mono); font-size: var(--text-sm); background: var(--color-bg-tertiary); border-radius: var(--radius-xs); padding: 1px 4px; }
.ai-md-body :deep(pre) { margin: var(--space-3) 0; padding: var(--space-4); overflow-x: auto; background: var(--color-bg-tertiary); border-radius: var(--radius-sm); }
.ai-md-body :deep(pre code) { padding: 0; background: transparent; }
.ai-md-body :deep(table) { border-collapse: collapse; margin: var(--space-3) 0; }
.ai-md-body :deep(th), .ai-md-body :deep(td) { border: 1px solid var(--color-border); padding: var(--space-2) var(--space-3); }
.ai-md-body :deep(th) { background: var(--color-bg-tertiary); }
.ai-md-body :deep(hr) { margin: var(--space-5) 0; border: 0; border-top: 1px solid var(--color-border); }
.ai-md-body :deep(img) { max-width: 100%; border-radius: var(--radius-sm); }
/* 代码视图宿主：只剩 CodeMirror（行号/高亮/滚动都在编辑器内部） */
.ai-code-wrap { flex: 1; min-height: 0; display: flex; overflow: hidden; background: var(--color-bg-secondary); }
.ai-code-cm { flex: 1; min-width: 0; overflow: hidden; display: flex; }
.ai-code-cm .cm-editor { flex: 1; }
/* 产物预览统一在本面板，弹层已删；这里只剩面板文件栏也在用的公共小件 */
.ai-file-binary { flex: 1; display: flex; align-items: center; justify-content: center; padding: var(--space-8); color: var(--color-text-secondary); font-size: var(--text-md); }

/* PDF / office 渲染区：整块滚动。文档内容（docx 转出的 HTML、PDF 的白底页面）
   用白底渲染——文档本身是白纸黑字的印刷品，跟随深色主题反而看不清。
   这里的 #fff / #1f2328 / #d0d7de / #f6f8fa 是「纸张」色，与宿主 UI 主题解耦，
   刻意不走 style.css 的 --color-* token（R4/R5 的有意例外）：深色主题下也必须保持白纸。 */
.ai-office-wrap { flex: 1; min-height: 0; overflow-y: auto; background: var(--color-bg-secondary); }
.ai-office-host { min-height: 100%; padding: var(--space-3); }
.ai-office-host :deep(canvas.ai-office-page) {
  display: block; margin: 0 auto var(--space-2);
  background: #fff; border-radius: var(--radius-sm);
}
/* docx / xlsx 转出的 HTML：文档排版（白底 + 深字），与宿主主题解耦 */
.ai-office-host.ai-office-doc {
  background: #fff; color: #1f2328; font-size: var(--text-md); line-height: 1.7;
  max-width: 860px; margin: 0 auto;
}
.ai-office-host :deep(h1), .ai-office-host :deep(h2), .ai-office-host :deep(h3) { color: #1f2328; margin: 0.8em 0 0.4em; }
.ai-office-host :deep(table) { border-collapse: collapse; margin: 0.6em 0; }
.ai-office-host :deep(td), .ai-office-host :deep(th) { border: 1px solid #d0d7de; padding: 4px 10px; }
.ai-office-host :deep(th) { background: #f6f8fa; }
.ai-office-sheet-name { color: var(--color-text-secondary); font-size: var(--text-sm); margin: var(--space-3) 0 var(--space-1); }
.ai-office-sheet { overflow-x: auto; background: #fff; color: #1f2328; }
.ai-file-act {
  display: inline-flex; align-items: center; gap: var(--space-2); padding: var(--space-2) 10px;
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-primary); font-size: var(--text-xs); cursor: pointer; font-family: inherit;
}
.ai-file-act:hover { border-color: var(--color-accent); }
</style>
