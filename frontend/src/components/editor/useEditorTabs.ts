// 编辑器标签栏交互：右键菜单、关闭确认入口、最近关闭恢复、拖拽重排、滚轮横滚。
//
// 文件真正的读写、自动保存定时器、恢复副本清理仍留在页面（removeTab 由页面传入），
// 这里只负责「标签栏这一层 DOM 交互 + 关闭栈」，减少 EditorPage 的界面噪声。
import { nextTick, reactive, ref } from 'vue'
import type { Ref } from 'vue'
import { RevealInExplorer } from '../../../bindings/quickdock/services/system/systemservice'
import { copyToClipboard } from '../../utils/clipboard'
import { isMarkdownPath } from '../../utils/editorPreview'
import { samePath } from '../../utils/editorPath'
import { unwrap } from '../../utils/api'
import { reportError } from '../../utils/reportError'
import type { ToastAPI } from '../../types'
import type { EditorTab } from './editorTypes'

export interface EditorTabsDeps {
  tabs: Ref<EditorTab[]>
  active: Ref<number>
  current: Ref<EditorTab | undefined>
  requestClose: (list: EditorTab[]) => void
  removeTab: (tab: EditorTab) => void
  openAt: (path: string, line?: number) => void | Promise<void>
  load: (tab: EditorTab) => void | Promise<void>
  saveAs: () => void | Promise<void>
  revealOn: (tab: EditorTab, line: number) => void
  focusPane: (path: string) => void
  toast: ToastAPI
  t: (key: string, named?: Record<string, unknown>) => string
}

export function useEditorTabs(deps: EditorTabsDeps) {
  const { tabs, active, current, requestClose, removeTab, openAt, load, saveAs, revealOn, focusPane, toast, t } = deps

  /** 「最近关闭」栈，Ctrl+Shift+T 从这里取（存完整快照，最多 10 个） */
  const closedStack = ref<EditorTab[]>([])
  /** 标签右键菜单：位置是屏幕坐标，idx 是右键时那一条 */
  const tabCtx = ref<{ idx: number; x: number; y: number } | null>(null)
  /** 拖拽重排：dragging 是源下标，dropAt 是插入位（0..len，len 表示落到最后） */
  const dragging = ref(-1)
  const dropAt = ref(-1)
  /** 标签栏容器：滚轮横滚与「活动标签滚进视野」都要它 */
  const tabsEl = ref<HTMLElement | null>(null)

  function closeTab(tab: EditorTab) {
    requestClose([tab])
  }

  function pushClosed(tab: EditorTab) {
    if (tab.diff || tab.aiDiff) return
    closedStack.value = [{ ...tab, caret: { ...tab.caret } }, ...closedStack.value].slice(0, 10)
  }

  function closeNow(list: EditorTab[]) {
    // 先记快照再删标签：removeTab 会把恢复副本一起清掉，顺序反了 Ctrl+Shift+T 就只剩名字
    for (const t of list) pushClosed(t)
    for (const t of list) removeTab(t)
  }

  /** 恢复最近关闭的标签（Ctrl+Shift+T）。只取一个：连按才继续往前翻 */
  async function reopenClosed() {
    const snap = closedStack.value[0]
    if (!snap) return
    closedStack.value = closedStack.value.slice(1)
    if (snap.untitled) {
      // 不能走 openAt：那条路会拿伪路径去读盘，把「恢复未命名标签」变成一张红标签。
      const tab = reactive<EditorTab>({ ...snap, caret: { ...snap.caret } }) as EditorTab
      tabs.value.push(tab)
      active.value = tabs.value.length - 1
      void nextTick(() => focusPane(tab.path))
      toast.success(t('editorReopened'))
      return
    }
    await openAt(snap.path)
    const tab = tabs.value.find((x) => samePath(x.path, snap.path))
    if (!tab) return
    active.value = tabs.value.indexOf(tab)
    if (tab.error) return
    if (snap.content !== snap.saved) {
      tab.content = snap.content
      tab.conv = snap.conv
    }
    // 光标也放回去：恢复一个文件却跳回第 1 行，等于让用户自己再找一遍
    if (snap.caret?.line) revealOn(tab, snap.caret.line)
    toast.success(t('editorReopened'))
  }

  // ---- 标签右键菜单 ----
  function onTabCtx(i: number, ev: MouseEvent) {
    ev.preventDefault()
    active.value = i
    // 先按屏幕边缘 clamp：菜单高度约 286px（Markdown 标签会多出一条「预览/源码」）
    const w = 200
    const h = 286
    tabCtx.value = {
      idx: i,
      x: Math.min(ev.clientX, window.innerWidth - w - 8),
      y: Math.min(ev.clientY, window.innerHeight - h - 8),
    }
  }

  function closeCtx() {
    tabCtx.value = null
  }

  function ctxClose() {
    const i = tabCtx.value?.idx ?? -1
    closeCtx()
    const tab = tabs.value[i]
    if (tab) requestClose([tab])
  }

  function ctxCloseOthers() {
    const i = tabCtx.value?.idx ?? -1
    closeCtx()
    const keep = tabs.value[i]
    if (!keep) return
    requestClose(tabs.value.filter((t) => t !== keep))
  }

  function ctxCloseRight() {
    const i = tabCtx.value?.idx ?? -1
    closeCtx()
    if (i < 0) return
    requestClose(tabs.value.slice(i + 1))
  }

  function ctxCloseAll() {
    closeCtx()
    requestClose([...tabs.value])
  }

  async function ctxCopyPath() {
    const i = tabCtx.value?.idx ?? -1
    const tab = tabs.value[i]
    closeCtx()
    if (!tab) return
    try {
      await copyToClipboard(tab.path)
      toast.success(t('copied'))
    } catch (e) {
      reportError(e, 'EditorPage.ctxCopyPath')
    }
  }

  async function ctxReveal() {
    const i = tabCtx.value?.idx ?? -1
    const tab = tabs.value[i]
    closeCtx()
    if (!tab) return
    try {
      unwrap(await RevealInExplorer(tab.path))
    } catch (e) {
      reportError(e, 'EditorPage.ctxReveal')
    }
  }

  async function ctxSaveAs() {
    closeCtx()
    if (current.value) await saveAs()
  }

  /**
   * Markdown 标签在「预览 / 源码」之间切换。有未保存改动时不许切到预览——
   * load 的预览分支会把 content/saved 一起清空，那等于静默丢掉刚敲的内容。
   */
  function ctxTogglePreview() {
    const i = tabCtx.value?.idx ?? -1
    closeCtx()
    const tab = tabs.value[i]
    if (!tab || !isMarkdownPath(tab.path)) return
    if (tab.content !== tab.saved) {
      toast.error(t('editorPreviewNeedsSave'))
      return
    }
    tab.preview = !tab.preview
    void load(tab)
  }

  // ---- 拖拽重排 ----
  // 只写自定义 MIME，不写 text/plain：左侧树靠 text/plain 传源路径来移动文件。
  function onTabDragStart(i: number, ev: DragEvent) {
    dragging.value = i
    dropAt.value = -1
    ev.dataTransfer?.setData('application/x-qd-tab', String(i))
    if (ev.dataTransfer) ev.dataTransfer.effectAllowed = 'move'
  }

  function onTabDragOver(i: number, ev: DragEvent) {
    if (dragging.value < 0) return
    ev.preventDefault()
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'move'
    const el = ev.currentTarget as HTMLElement
    const r = el.getBoundingClientRect()
    dropAt.value = ev.clientX < r.left + r.width / 2 ? i : i + 1
  }

  function onTabDrop() {
    const from = dragging.value
    const rawTo = dropAt.value
    resetTabDrag()
    if (from < 0 || rawTo < 0) return
    const arr = tabs.value.slice()
    const [moved] = arr.splice(from, 1)
    if (!moved) return
    const to = from < rawTo ? rawTo - 1 : rawTo
    if (to === from) return
    arr.splice(to, 0, moved)
    tabs.value = arr
    active.value = to
  }

  function resetTabDrag() {
    dragging.value = -1
    dropAt.value = -1
  }

  /** 竖直滚轮横滚标签栏 */
  function onTabsWheel(ev: WheelEvent) {
    const el = tabsEl.value
    if (!el || el.scrollWidth <= el.clientWidth) return
    if (Math.abs(ev.deltaY) <= Math.abs(ev.deltaX)) return
    ev.preventDefault()
    el.scrollLeft += ev.deltaY
  }

  /** 落在标签栏空白处（最后一个标签右边）时的兜底 */
  function onTabsDragOver(ev: DragEvent) {
    if (dragging.value < 0) return
    ev.preventDefault()
    const el = tabsEl.value
    if (!el) return
    const last = el.children[el.children.length - 1] as HTMLElement | undefined
    if (last && ev.clientX > last.getBoundingClientRect().right) dropAt.value = tabs.value.length
  }

  /** 把第 i 个标签滚进可见区。block:'nearest' 保证不会连纵向一起跳 */
  function revealTab(i: number) {
    const el = tabsEl.value
    if (!el) return
    const node = el.children[i] as HTMLElement | undefined
    node?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }

  return {
    closedStack, tabCtx, dragging, dropAt, tabsEl,
    closeTab, closeNow, reopenClosed,
    onTabCtx, closeCtx, ctxClose, ctxCloseOthers, ctxCloseRight, ctxCloseAll,
    ctxCopyPath, ctxReveal, ctxSaveAs, ctxTogglePreview,
    onTabDragStart, onTabDragOver, onTabDrop, resetTabDrag,
    onTabsWheel, onTabsDragOver, revealTab,
  }
}
