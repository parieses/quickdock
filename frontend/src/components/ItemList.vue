<script setup lang="ts">
import { copyToClipboard } from '../utils/clipboard'
import { ref, inject, computed, watch, onMounted, onBeforeUnmount, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { useWorkspaceStore } from '../stores/workspace'
import { Plus, Pencil, Trash2, Play, Link, ArrowLeft, CheckSquare, ScanSearch, SlidersHorizontal } from '@lucide/vue'
import TypeIcon from './TypeIcon.vue'
import QdSearchBox from './QdSearchBox.vue'
import ItemEditor from './ItemEditor.vue'
import ItemOpenHistoryDialog from './ItemOpenHistoryDialog.vue'
import CreateDialog, { type CreateField } from './CreateDialog.vue'
import { useCollectionFields } from '../composables/useCollectionFields'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { unwrap } from '../utils/api'
import { ITEM_TYPE } from '../constants/itemTypes'
import { RevealInExplorer } from '../../bindings/quickdock/services/system/systemservice'
import { DeleteItem, GetPathQuickInfo } from '../../bindings/quickdock/services/item/itemservice'
import { ItemsBatchDelete, ItemsBatchMove } from '../../bindings/quickdock/services/collection/collectionservice'
import { CreateTodo } from '../../bindings/quickdock/services/todo/todoservice'
import { CreateNoteDoc } from '../../bindings/quickdock/services/note/noteservice'
import { RestoreRecycle } from '../../bindings/quickdock/services/recycle/recycleservice'
import { navigateTo } from '../composables/bridge'
import { matchesTextOrPinyin } from '../utils/pinyin'
import { ITEM_TYPES } from '../constants/itemTypes'
import type { CollectionItem, ToastAPI } from '../types'

import { reportError } from '../utils/reportError'
const store = useWorkspaceStore()
const { t, tm } = useI18n()
const toast = inject<ToastAPI>('toast')!

// ---- 局部过滤 ----
// 与 CollectionList 同构：全局搜索跨集合，这里只在当前集合内按 名称+值 过滤
// （支持拼音），大集合里定位单条不用翻屏。过滤态禁用拖拽排序。
const localQuery = ref('')
const toolsOpen = ref(false)
const filtering = computed(() => localQuery.value.trim().length > 0)

// 类型筛选 chips：只对当前集合实际出现的类型展示，单类型时不占一行
const typeFilter = ref('')
const itemTypesInList = computed(() => [...new Set(store.filteredItems.map(i => i.type).filter(Boolean))])
const typeLabel = (t: string) => (tm('itemTypes') as Record<string, string>)[t] || t

const visibleItems = computed(() => {
  const q = localQuery.value.trim().toLowerCase()
  let base = store.filteredItems
  if (typeFilter.value) base = base.filter(it => it.type === typeFilter.value)
  if (!q) return base
  return base.filter(it => matchesTextOrPinyin([it.name, it.value], q, 'i:' + it.id))
})

// 换集合时清空：上一个集合的关键词不该接着筛这一集合
watch(() => store.activeCollectionId, () => {
  localQuery.value = ''
  typeFilter.value = ''
  missingIds.value = new Set()
})

// ---- 虚拟滚动（仅超大集合窗口化，保留拖拽排序）----
// 普通集合（<=VIRTUAL_THRESHOLD）走原始 v-for，外观 / 拖拽完全不变；
// 超过阈值才窗口化：只渲染可视区 + 上下缓冲的行，避免数千条一次性建 DOM。
// 行高固定 ROW_H（与 .qd-row 实际高度对齐，强制 44px 消除「有无副标题」的高度差）；
// 拖拽落点用 store.filteredItems 全量下标，不依赖 DOM 上哪些行被渲染，故与重排兼容。
const VIRTUAL_THRESHOLD = 100
const ROW_H = 44
const BUFFER = 6
const scrollEl = ref<HTMLElement | null>(null)
const scrollTop = ref(0)
const viewportH = ref(0)
const useVirtual = computed(() => visibleItems.value.length > VIRTUAL_THRESHOLD)
const total = computed(() => visibleItems.value.length)
const startIndex = computed(() => Math.max(0, Math.floor(scrollTop.value / ROW_H) - BUFFER))
const endIndex = computed(() => Math.min(total.value, Math.ceil((scrollTop.value + viewportH.value) / ROW_H) + BUFFER))
const slice = computed(() => visibleItems.value.slice(startIndex.value, endIndex.value))
const offsetY = computed(() => startIndex.value * ROW_H)
const totalH = computed(() => total.value * ROW_H)
const bottomPad = computed(() => Math.max(0, totalH.value - offsetY.value - slice.value.length * ROW_H))

function onScroll(e: Event) {
  const el = e.target as HTMLElement
  scrollTop.value = el.scrollTop
  // 顺手刷新可视高：避免某些布局时机下 onMounted 测量为 0 导致首屏只渲染缓冲行
  viewportH.value = el.clientHeight
}
function measureViewport() {
  if (scrollEl.value) viewportH.value = scrollEl.value.clientHeight
}
onMounted(measureViewport)
window.addEventListener('resize', measureViewport)
onBeforeUnmount(() => window.removeEventListener('resize', measureViewport))

const showEditor = ref(false)
const editingItem = ref<CollectionItem | null>(null)

// ---- 快速链接的 {query} 占位符 ----
//
// 命令面板会就地替换 {query}（useCommandSearch 内联那几行），但从列表直接点
// 走的是 store.openItem → 后端 execOpen → expandItemVars，而它只认
// {date}/{time}/{username}/{clipboard}，{query} 会原样留在 URL 里 → 打开必然 404。
// 这里在点击时先问一句，把值编码后拼进去再交给后端；模板本身不改。
const quickItem = ref<CollectionItem | null>(null)
const showQueryDialog = ref(false)
const queryField = computed<CreateField[]>(() => [
  {
    key: 'query',
    label: t('quicklinkQueryLabel'),
    type: 'text',
    placeholder: t('quicklinkQueryPlaceholder'),
    hint: t('enterQueryHint'),
  },
])

function isQuicklink(item: CollectionItem) {
  return !!item.value && item.value.includes('{query}')
}

async function launch(item: CollectionItem, value?: string) {
  try {
    await store.openItem(value === undefined ? item : { ...item, value })
    // 后端 OpenItem 成功后才累加 usage_count；这里同步本地徽标，避免要切集合才看到 +1
    item.usageCount = (item.usageCount || 0) + 1
    toast.success(t('itemLaunched') + ': ' + item.name)
  } catch (e) {
    toast.error(t('itemLaunchFailed') + ': ' + item.name + ' — ' + getErrorMessage(e))
  }
}

async function handleItemClick(item: CollectionItem) {
  if (isQuicklink(item)) {
    quickItem.value = item
    showQueryDialog.value = true
    return
  }
  await launch(item)
}

function onQueryConfirm(values: Record<string, string>) {
  const item = quickItem.value
  showQueryDialog.value = false
  quickItem.value = null
  if (!item) return
  const q = (values.query || '').trim()
  if (!q) return
  // 编码后拼入：模板形如 https://x/search?q={query}，不编码遇到空格或 & 就会截断
  void launch(item, item.value.replace(/\{query\}/g, encodeURIComponent(q)))
}

async function handleOpenAll() {
  if (!store.activeCollectionId) return
  try {
    await store.openAllInCollection(store.activeCollectionId)
  } catch (e) {
    toast.error(t('openAllFailed') + ': ' + getErrorMessage(e))
  }
}

function handleAddItem() {
  // 没有选中集合时不允许新增（按钮此时为禁用态，这里再兜底一次）
  if (!store.activeCollectionId) return
  editingItem.value = null
  showEditor.value = true
}

// ---- 未选中集合时的空状态：就地新建集合 ----
// 右侧空状态原本只有一行「请先选择一个集合」——不给方向也不给出口，用户得自己
// 猜该点哪一栏、或者绕到集合栏头部的 + 号。这里直接把新建入口摆在空状态里，
// 建完立刻选中新集合（addCollection 只在「唯一集合」时自动选中，多集合场景不会）。
const showCollectionDialog = ref(false)
const collectionFields = useCollectionFields()

async function handleCreateCollection(values: Record<string, string>) {
  try {
    const col = await store.addCollection(values.name, values.type, values.openStrategy || 'single', values.groupName)
    showCollectionDialog.value = false
    await store.selectCollection(col.id)
  } catch (e) {
    toast.error(t('createFailed') + ': ' + getErrorMessage(e))
  }
}

function handleEditItem(item: CollectionItem) {
  editingItem.value = item
  showEditor.value = true
}

async function handleSaveItem(data: Partial<CollectionItem>) {
  try {
    if (editingItem.value) {
      await store.updateItemAction(editingItem.value.id, data)
    } else {
      await store.addItem(data.name || '', data.type || ITEM_TYPE.DIR, data.value || '')
    }
    showEditor.value = false
    editingItem.value = null
  } catch (e) {
    toast.error(t('saveFailed') + ': ' + getErrorMessage(e))
  }
}

async function handleDeleteItem(itemId: string) {
  if (!(await toast.confirm(t('confirmDeleteItem')))) return
  try { await store.removeItem(itemId) } catch (e) { toast.error(t('deleteFailed') + ': ' + getErrorMessage(e)) }
}

// ---- 多选批量删除 / 批量移动 ----
// 复用 ClipboardPanel 的多选模式：默认不显示勾选框，点页头「选择」才进入多选态；
// 存 id 数组而不是对象（列表会整体刷新，持对象会指向已失效的旧数据）。
// 选择只在当前集合内生效（切集合清空），移动目标也只在同一场景的其它集合里选——
// 跨场景移动会连带 workspace 变化，语义上不是「移动」而是「迁移」，不做。
const multiSelect = ref(false)
const checkedIds = ref<string[]>([])
function toggleMultiSelect() {
  multiSelect.value = !multiSelect.value
  if (!multiSelect.value) checkedIds.value = []
}
function toggleChecked(id: string) {
  const i = checkedIds.value.indexOf(id)
  if (i >= 0) checkedIds.value.splice(i, 1)
  else checkedIds.value.push(id)
}
function isSel(id: string): boolean { return checkedIds.value.includes(id) }
const allSel = computed(() =>
  visibleItems.value.length > 0 && visibleItems.value.every(i => isSel(i.id)),
)
function selectAllPage() { checkedIds.value = visibleItems.value.map(i => i.id) }
function clearSel() { checkedIds.value = []; multiSelect.value = false }
// 换集合清空选择：上一个集合的勾选不该带到下一个集合
watch(() => store.activeCollectionId, () => { checkedIds.value = []; multiSelect.value = false })

/** 除当前集合外的移动目标（同一场景内）。 */
const otherCollections = computed(() => store.collections.filter(c => c.id !== store.activeCollectionId))

const batchBusy = ref(false)

// ---- 失效路径体检（只读，不写库）----
const missingIds = ref(new Set<string>())
const checkingPaths = ref(false)
const pathItemCount = computed(() => store.filteredItems.filter(it =>
  (it.type === ITEM_TYPE.DIR || it.type === ITEM_TYPE.FILE) && (it.value || '').trim()).length)
async function checkPaths() {
  const paths = store.filteredItems.filter(it =>
    (it.type === ITEM_TYPE.DIR || it.type === ITEM_TYPE.FILE) && (it.value || '').trim())
  if (!paths.length || checkingPaths.value) return
  checkingPaths.value = true
  const missing = new Set<string>()
  try {
    for (let i = 0; i < paths.length; i += 10) {
      const results = await Promise.all(paths.slice(i, i + 10).map(async it => {
        const info = unwrap<{ exists?: boolean }>(await GetPathQuickInfo(it.value))
        return { id: it.id, exists: info?.exists !== false }
      }))
      for (const r of results) if (!r.exists) missing.add(r.id)
    }
    missingIds.value = missing
    toast.success(missing.size ? t('wsPathCheckDone', { n: missing.size }) : t('wsPathCheckOk'))
  } catch (e) {
    reportError(e, 'ItemList.checkPaths')
  } finally {
    checkingPaths.value = false
  }
}
async function cleanMissingPaths() {
  const ids = [...missingIds.value]
  if (!ids.length) return
  if (!(await toast.confirm(t('wsBatchDeleteConfirm', { n: ids.length })))) return
  try {
    const res = unwrap<{ deleted: number }>(await ItemsBatchDelete(ids))
    missingIds.value = new Set()
    if (store.activeCollectionId) await store.fetchItems(store.activeCollectionId)
    toast.success(t('wsBatchDeleted', { n: res?.deleted ?? ids.length }))
  } catch (e) {
    reportError(e, 'ItemList.cleanMissingPaths')
  }
}

// ---- 批量删除 5 秒撤销：逐条从回收站墓碑恢复 ----
const undoIds = ref<string[]>([])
let undoTimer = 0
function showUndo(ids: string[]) {
  undoIds.value = ids
  if (undoTimer) clearTimeout(undoTimer)
  undoTimer = window.setTimeout(() => { undoIds.value = [] }, 5000)
}
async function undoDelete() {
  const ids = [...undoIds.value]
  undoIds.value = []
  if (undoTimer) clearTimeout(undoTimer)
  if (!ids.length) return
  try {
    for (const id of ids) unwrap(await RestoreRecycle('items', id))
    if (store.activeCollectionId) await store.fetchItems(store.activeCollectionId)
    toast.success(t('wsUndoDone', { n: ids.length }))
  } catch (e) {
    reportError(e, 'ItemList.undoDelete')
  }
}

async function batchDelete() {
  const ids = [...checkedIds.value]
  if (!ids.length || batchBusy.value) return
  if (!(await toast.confirm(t('wsBatchDeleteConfirm', { n: ids.length })))) return
  batchBusy.value = true
  try {
    // 一次 IPC 完成整批；逐条进回收站，中途失败会停下并回报，已删的可从回收站还原。
    const res = unwrap<{ deleted: number }>(await ItemsBatchDelete(ids))
    clearSel()
    if (store.activeCollectionId) await store.fetchItems(store.activeCollectionId)
    toast.success(t('wsBatchDeleted', { n: res?.deleted ?? ids.length }))
    showUndo(ids)
  } catch (e) {
    logErr('ItemList.batchDelete', e)
    toast.error(t('wsBatchPartial', { n: ids.length }) + ' — ' + getErrorMessage(e))
  } finally {
    batchBusy.value = false
  }
}

const moveMenuOpen = ref(false)
async function batchMove(targetId: string) {
  const ids = [...checkedIds.value]
  moveMenuOpen.value = false
  if (!ids.length || batchBusy.value) return
  batchBusy.value = true
  try {
    const res = unwrap<{ moved: number; skipped: string[] }>(await ItemsBatchMove(ids, targetId))
    clearSel()
    if (store.activeCollectionId) await store.fetchItems(store.activeCollectionId)
    toast.success(t('wsBatchMoved', { n: res?.moved ?? ids.length }))
    // 同名条目不覆盖目标端已有内容，单独提示被跳过的是哪几条
    if (res?.skipped?.length) toast.error(t('wsBatchSkipped', { n: res.skipped.length }))
  } catch (e) {
    logErr('ItemList.batchMove', e)
    toast.error(t('wsBatchPartial', { n: ids.length }) + ' — ' + getErrorMessage(e))
  } finally {
    batchBusy.value = false
  }
}

// ---- 右键菜单 ----
// 打开历史：读 ListActivity 后在前端按 refID 过滤，后端没有按条目查流水的接口。
const historyItem = ref<{ id: string; name: string } | null>(null)
const showHistory = ref(false)
function openHistory(it: CollectionItem) {
  historyItem.value = { id: it.id, name: it.name }
  showHistory.value = true
}

// 三栏此前完全没有右键：想看"这条到底存的是什么路径"、想直接跳到资源管理器，
// 都得先打开编辑框。菜单项按类型给：只有值看起来像本地路径时才出现「在资源管理器显示」。
interface CtxAction {
  id: string
  label: string
  danger?: boolean
  run?: () => void
  children?: { id: string; label: string; run: () => void }[]
}

const ctx = ref<{ x: number; y: number; item: CollectionItem } | null>(null)

function openContextMenu(e: MouseEvent, item: CollectionItem) {
  sendOpen.value = false
  ctx.value = { x: e.clientX, y: e.clientY, item }
  // 贴右/贴底时往回收，否则菜单会被窗口裁掉一半
  nextTick(() => {
    const c = ctx.value
    if (!c) return
    c.x = Math.min(c.x, window.innerWidth - 184)
    c.y = Math.min(c.y, window.innerHeight - 340)
  })
}

function closeContextMenu() {
  ctx.value = null
  sendOpen.value = false
}

/** 本地路径判定：盘符开头或 UNC。网址/命令/应用名不该出现「在资源管理器显示」。 */
function isLocalPath(v: string): boolean {
  return /^[a-zA-Z]:[\\/]/.test(v) || v.startsWith('\\\\')
}

async function copyItemValue(item: CollectionItem) {
  if (await copyToClipboard(item.value || '')) {
    toast.success(t('copied'))
  } else {
    toast.error(t('copyFailed'))
  }
}

async function revealItemPath(item: CollectionItem) {
  try {
    unwrap(await RevealInExplorer(item.value))
  } catch (e) {
    reportError(e, 'ItemList.revealItemPath')
  }
}

// ---- 发送到：待办 / 便签 / 剪贴板 / 定时任务 ----
async function sendToTodo(it: CollectionItem) {
  try {
    unwrap(await CreateTodo(it.name, '', '', it.value || '', '', '', '', '', ''))
    toast.success(t('wsSentTodo'))
  } catch (e) {
    reportError(e, 'ItemList.sendToTodo')
  }
}
async function sendToNote(it: CollectionItem) {
  try {
    unwrap(await CreateNoteDoc('', it.name, it.value || '', 'markdown'))
    toast.success(t('wsSentNote'))
  } catch (e) {
    reportError(e, 'ItemList.sendToNote')
  }
}
function sendToSchedule(it: CollectionItem) {
  // 定时任务需要用户决定时间/频率：跳到定时任务页并预填目标，不替用户猜调度时间
  navigateTo('schedule', 'new-from-item:' + it.id)
}

// 菜单项用 computed 生成：模板里就不必在 v-if 内反复判 ctx.item 非空，
// 也顺手把「哪些项该出现」的判断集中在一处。
const ctxActions = computed<CtxAction[]>(() => {
  const it = ctx.value?.item
  if (!it) return []
  const acts: CtxAction[] = [
    { id: 'open', label: t('open'), run: () => void handleItemClick(it) },
    {
      id: 'sendto', label: t('wsSendTo'),
      children: [
        { id: 'todo', label: t('wsSendTodo'), run: () => void sendToTodo(it) },
        { id: 'note', label: t('wsSendNote'), run: () => void sendToNote(it) },
        { id: 'clipboard', label: t('wsSendClipboard'), run: () => void copyItemValue(it) },
        { id: 'schedule', label: t('wsSendSchedule'), run: () => sendToSchedule(it) },
      ],
    },
    { id: 'copy', label: t('copyValue'), run: () => void copyItemValue(it) },
  ]
  if (isLocalPath(it.value || '')) {
    acts.push({ id: 'reveal', label: t('actReveal'), run: () => void revealItemPath(it) })
  }
  acts.push({ id: 'history', label: t('itemOpenHistory'), run: () => openHistory(it) })
  acts.push({ id: 'edit', label: t('edit'), run: () => handleEditItem(it) })
  acts.push({ id: 'del', label: t('delete'), danger: true, run: () => void handleDeleteItem(it.id) })
  return acts
})
const sendOpen = ref(false)

// Esc 关闭：右键菜单和批量「移动」菜单都是最容易被"忘了关"的浮层
function onDocKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (ctx.value) {
    e.stopPropagation()
    closeContextMenu()
  } else if (moveMenuOpen.value) {
    e.stopPropagation()
    moveMenuOpen.value = false
  }
}
// 移动菜单点外部关闭：按钮与菜单都在 .batch-move-wrap 内，点它们不算外部。
// 用 pointerdown 而非 click，能在焦点转移前先收起，避免误触到下层行。
function onDocPointerDown(e: PointerEvent) {
  if (!moveMenuOpen.value) return
  const wrap = document.querySelector('.item-list .batch-move-wrap')
  if (wrap && !wrap.contains(e.target as Node)) moveMenuOpen.value = false
}
onMounted(() => {
  document.addEventListener('keydown', onDocKeydown)
  document.addEventListener('pointerdown', onDocPointerDown)
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onDocKeydown)
  document.removeEventListener('pointerdown', onDocPointerDown)
  if (undoTimer) clearTimeout(undoTimer)
})

const dragItemId = ref<string | null>(null)

function onDragStartItem(e: DragEvent, itemId: string) {
  dragItemId.value = itemId
  e.dataTransfer?.setData('text/plain', itemId)
  e.dataTransfer?.setData('application/x-qd-drag', 'item:' + itemId)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
function onDragEndItem() {
  dragItemId.value = null
}
function onDragOverItem(e: DragEvent) {
  e.preventDefault()
}
function onDropItem(e: DragEvent, targetId: string) {
  e.preventDefault()
  if (store.hasSearch || filtering.value) {
    dragItemId.value = null
    return
  }
  const ids = store.filteredItems.map(it => it.id)
  const from = ids.indexOf(dragItemId.value!)
  const to = ids.indexOf(targetId)
  if (from < 0 || to < 0 || from === to) {
    dragItemId.value = null
    return
  }
  ids.splice(from, 1)
  ids.splice(to, 0, dragItemId.value!)
  store.reorderItems(ids)
  dragItemId.value = null
}

// 键盘重排：Alt+↑/↓，与拖拽同守卫（搜索/本地过滤时下标不是全量，不能写回）
const itemMoveMsg = ref('')
function onItemMoveKey(e: KeyboardEvent, item: { id: string; name: string }) {
  if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return
  if (store.hasSearch || filtering.value) return
  e.preventDefault()
  const ids = store.filteredItems.map(it => it.id)
  const from = ids.indexOf(item.id)
  const to = from + (e.key === 'ArrowUp' ? -1 : 1)
  if (from < 0 || to < 0 || to >= ids.length) return
  ids.splice(from, 1)
  ids.splice(to, 0, item.id)
  store.reorderItems(ids)
  itemMoveMsg.value = t(e.key === 'ArrowUp' ? 'sceneMovedUp' : 'sceneMovedDown', { name: item.name })
}

// ---- 深链定位（wiki [[...]] → 具体条目）----
// 供 WorkspacePage 调用：按 id 而非标题文本命中（同名条目不能再误命第一行），
// 且必须在虚拟滚动下先把目标行滚进可视区再找 DOM——大于 100 条时未渲染的行
// 根本不在 DOM 里，旧实现按 querySelectorAll('.qd-row') 找必然静默跳过。
async function flashItemById(id: string): Promise<boolean> {
  // 局部过滤会把目标挡在 visibleItems 之外：深链要先把过滤清掉再找
  if (!visibleItems.value.some(it => it.id === id) && localQuery.value) {
    localQuery.value = ''
    await nextTick()
  }
  const idx = visibleItems.value.findIndex(it => it.id === id)
  if (idx < 0) return false
  if (useVirtual.value && scrollEl.value) {
    const el = scrollEl.value
    // 目标行滚到视口中央：直接写 scrollTop，并同步内部 ref 让 slice 立即重算，
    // 不必等 scroll 事件的下一帧（否则紧随其后的 querySelector 还是查不到）。
    el.scrollTop = Math.max(0, idx * ROW_H + ROW_H / 2 - el.clientHeight / 2)
    scrollTop.value = el.scrollTop
    viewportH.value = el.clientHeight
    await nextTick()
  }
  const row = scrollEl.value?.querySelector<HTMLElement>(`[data-item-id="${id.replace(/"/g, '\\"')}"]`)
  if (!row) return false
  row.scrollIntoView({ block: 'center', behavior: 'smooth' })
  row.classList.add('qd-link-flash')
  window.setTimeout(() => row.classList.remove('qd-link-flash'), 1800)
  return true
}
defineExpose({ flashItemById, handleAddItem })
</script>

<template>
  <section class="item-list qd-panel">
    <!-- 键盘重排的状态播报：视觉隐藏，读屏会念出移动结果 -->
    <span class="qd-sr-only" aria-live="polite">{{ itemMoveMsg }}</span>
    <div class="qd-panel-header qd-panel-tools">
      <span class="qd-panel-title">{{ t('items') }}</span>
      <span v-if="store.activeCollection" class="qd-panel-chip">{{ store.activeCollection.name }}</span>
      <!-- 局部过滤常驻列头内（demo 口径）；多类型筛选与低频动作收进弹出 -->
      <QdSearchBox
        class="qd-panel-inline-search"
        v-model="localQuery"
        :placeholder="t('filterItemsPh')"
        :disabled="!store.activeCollectionId || store.hasSearch"
        esc-to-clear
        :clear-title="t('clear')"
      />
      <div class="qd-panel-actions">
        <button
          class="qd-icon-btn"
          :class="{ 'is-active': toolsOpen || multiSelect || filtering || !!typeFilter }"
          :title="t('wsColumnTools')"
          @click="toolsOpen = !toolsOpen"
        >
          <SlidersHorizontal :size="14" />
        </button>
      </div>
      <div v-if="toolsOpen" class="qd-panel-tools-pop">
        <div class="qd-panel-actions">
          <button
            class="qd-btn qd-btn-sm qd-select-toggle"
            :class="{ 'is-on': multiSelect }"
            :aria-pressed="multiSelect"
            :title="t('wsMultiSelect')"
            @click="toggleMultiSelect"
          >
            <CheckSquare :size="12" /><span>{{ t('wsMultiSelect') }}</span>
          </button>
          <button
            class="qd-icon-btn"
            :disabled="!pathItemCount || checkingPaths"
            @click="checkPaths"
            :title="checkingPaths ? t('wsPathChecking') : t('wsCheckPaths')"
          >
            <ScanSearch :size="14" />
          </button>
          <button
            class="qd-icon-btn"
            :disabled="!store.activeCollectionId || !visibleItems.length || store.hasSearch || filtering"
            @click="handleOpenAll"
            :title="t('openAll')"
          >
            <Play :size="14" />
          </button>
          <button
            class="qd-icon-btn"
            :disabled="!store.activeCollectionId || store.hasSearch"
            @click="handleAddItem"
            :title="store.activeCollectionId && !store.hasSearch ? t('addItem') : t('selectCollectionFirst')"
          >
            <Plus :size="14" />
          </button>
        </div>
        <div v-if="itemTypesInList.length > 1" class="item-type-chips" :title="t('wsTypeFilter')">
          <button
            type="button"
            class="type-chip"
            :class="{ active: !typeFilter }"
            @click="typeFilter = ''"
          >{{ t('tagAll') }}</button>
          <button
            v-for="ty in itemTypesInList"
            :key="ty"
            type="button"
            class="type-chip"
            :class="{ active: typeFilter === ty }"
            @click="typeFilter = typeFilter === ty ? '' : ty"
          >{{ typeLabel(ty) }}</button>
        </div>
      </div>
    </div>
    <div v-if="missingIds.size" class="item-notice">
      <span>{{ t('wsPathCheckDone', { n: missingIds.size }) }}</span>
      <button class="qd-btn qd-btn-sm" @click="cleanMissingPaths">{{ t('delete') }}</button>
      <button class="qd-btn qd-btn-sm" @click="missingIds = new Set()">{{ t('clear') }}</button>
    </div>
    <div v-if="undoIds.length" class="item-notice">
      <span>{{ t('wsUndoDelete', { n: undoIds.length }) }}</span>
      <button class="qd-btn qd-btn-sm" @click="undoDelete">{{ t('wsUndo') }}</button>
    </div>
    <!-- 批量操作条：勾选任意条目后出现。移动目标限同场景其它集合 -->
    <div v-if="checkedIds.length" class="item-batch">
      <span class="item-batch-count">{{ t('wsSelCount', { n: checkedIds.length }) }}</span>
      <span class="item-batch-fill" />
      <div class="batch-move-wrap">
        <button class="qd-btn qd-btn-sm" :disabled="batchBusy || !otherCollections.length"
                :title="otherCollections.length ? t('wsBatchMove') : t('wsMoveTargetEmpty')"
                @click="moveMenuOpen = !moveMenuOpen">
          {{ t('wsBatchMove') }}
        </button>
        <div v-if="moveMenuOpen && otherCollections.length" class="batch-move-menu">
          <button v-for="c in otherCollections" :key="c.id" class="batch-move-item" @click="batchMove(c.id)">
            {{ c.name }}
          </button>
        </div>
      </div>
      <button class="qd-btn qd-btn-sm qd-btn-danger" :disabled="batchBusy" @click="batchDelete">{{ t('delete') }}</button>
      <button class="qd-btn qd-btn-sm" :disabled="allSel" @click="selectAllPage">{{ t('wsSelAll') }}</button>
      <button class="qd-btn qd-btn-sm" @click="clearSel">{{ t('cancel') }}</button>
    </div>
    <div class="qd-panel-body" ref="scrollEl" @scroll.passive="onScroll">
      <div v-if="useVirtual" class="item-vlist">
        <div class="item-vspacer" :style="{ height: offsetY + 'px' }"></div>
        <div v-key-click
          v-for="item in slice"
          :key="item.id"
          :data-item-id="item.id"
          class="qd-row"
          :class="{ dragging: dragItemId === item.id, picked: isSel(item.id), multi: multiSelect, 'is-missing': missingIds.has(item.id) }"
          :title="missingIds.has(item.id) ? t('wsMissingPath') : undefined"
          :style="item.color ? { boxShadow: 'inset 3px 0 0 ' + item.color } : undefined"
          :draggable="!store.hasSearch && !filtering"
          @click="handleItemClick(item)"
          @contextmenu.prevent="openContextMenu($event, item)"
          @keydown="onItemMoveKey($event, item)"
          @dragstart="onDragStartItem($event, item.id)"
          @dragend="onDragEndItem"
          @dragover="onDragOverItem"
          @drop="onDropItem($event, item.id)"
        >
          <input v-if="multiSelect" type="checkbox" class="item-check" :checked="isSel(item.id)"
                 :title="t('wsSelHint')" @click.stop @change="toggleChecked(item.id)" />
          <span class="qd-row-icon">
            <img v-if="item.icon" :src="item.icon" class="item-app-icon-img" alt="" />
            <TypeIcon v-else :type="item.type" :size="17" />
          </span>
          <span class="qd-row-main">
            <span class="qd-row-title">{{ item.name }}</span>
            <span class="qd-row-sub">{{ item.value }}</span>
          </span>
          <span v-if="item.value && item.value.includes('{query}')" class="item-quicklink-badge" :title="t('quicklink')">
            <Link :size="11" />
            <span>{{ t('quicklinkBadge') }}</span>
          </span>
          <span v-if="item.usageCount" class="item-usage" :title="t('openCount') + item.usageCount + t('times')">
            {{ item.usageCount }}
          </span>
          <span v-key-click class="qd-row-actions" @click.stop>
            <button class="qd-row-btn" @click="handleItemClick(item)" :title="t('open')">
              <Play :size="13" />
            </button>
            <button class="qd-row-btn" @click="handleEditItem(item)" :title="t('edit')">
              <Pencil :size="13" />
            </button>
            <button class="qd-row-btn danger" @click="handleDeleteItem(item.id)" :title="t('delete')">
              <Trash2 :size="13" />
            </button>
          </span>
        </div>
        <div class="item-vspacer" :style="{ height: bottomPad + 'px' }"></div>
      </div>
      <ul v-else-if="visibleItems.length">
        <li v-key-click
          v-for="item in visibleItems"
          :key="item.id"
          :data-item-id="item.id"
          class="qd-row"
          :class="{ dragging: dragItemId === item.id, picked: isSel(item.id), multi: multiSelect, 'is-missing': missingIds.has(item.id) }"
          :title="missingIds.has(item.id) ? t('wsMissingPath') : undefined"
          :style="item.color ? { boxShadow: 'inset 3px 0 0 ' + item.color } : undefined"
          :draggable="!store.hasSearch && !filtering"
          @click="handleItemClick(item)"
          @contextmenu.prevent="openContextMenu($event, item)"
          @keydown="onItemMoveKey($event, item)"
          @dragstart="onDragStartItem($event, item.id)"
          @dragend="onDragEndItem"
          @dragover="onDragOverItem"
          @drop="onDropItem($event, item.id)"
        >
          <input v-if="multiSelect" type="checkbox" class="item-check" :checked="isSel(item.id)"
                 :title="t('wsSelHint')" @click.stop @change="toggleChecked(item.id)" />
          <span class="qd-row-icon">
            <img v-if="item.icon" :src="item.icon" class="item-app-icon-img" alt="" />
            <TypeIcon v-else :type="item.type" :size="17" />
          </span>
          <span class="qd-row-main">
            <span class="qd-row-title">{{ item.name }}</span>
            <span class="qd-row-sub">{{ item.value }}</span>
          </span>
          <span v-if="item.value && item.value.includes('{query}')" class="item-quicklink-badge" :title="t('quicklink')">
            <Link :size="11" />
            <span>{{ t('quicklinkBadge') }}</span>
          </span>
          <span v-if="item.usageCount" class="item-usage" :title="t('openCount') + item.usageCount + t('times')">
            {{ item.usageCount }}
          </span>
          <span v-key-click class="qd-row-actions" @click.stop>
            <button class="qd-row-btn" @click="handleItemClick(item)" :title="t('open')">
              <Play :size="13" />
            </button>
            <button class="qd-row-btn" @click="handleEditItem(item)" :title="t('edit')">
              <Pencil :size="13" />
            </button>
            <button class="qd-row-btn danger" @click="handleDeleteItem(item.id)" :title="t('delete')">
              <Trash2 :size="13" />
            </button>
          </span>
        </li>
      </ul>
      <div v-else class="qd-empty">
        <template v-if="filtering || store.hasSearch">
          <p class="qd-empty-title">{{ t('noMatchItems') }}</p>
          <p class="qd-empty-hint">{{ t('tryOtherKeywords') }}</p>
        </template>
        <template v-else-if="store.activeCollectionId">
          <p class="qd-empty-title">{{ t('noItems') }}</p>
          <p class="qd-empty-hint">{{ t('createFirstItem') }}</p>
          <button class="qd-empty-cta" @click="handleAddItem">
            <Plus :size="13" />
            <span>{{ t('addItem') }}</span>
          </button>
        </template>
        <template v-else-if="!store.collectionsLoading">
          <!-- 未选中集合：图标箭头指回集合栏 + 明确下一步，避免只有一行冷冰冰的提示 -->
          <span class="qd-empty-icon qd-empty-icon-dir"><ArrowLeft :size="18" /></span>
          <p class="qd-empty-title">{{ t('selectCollectionFirst') }}</p>
          <p class="qd-empty-hint">{{ t('selectCollectionHint') }}</p>
          <button v-if="store.activeSceneId" class="qd-empty-cta" @click="showCollectionDialog = true">
            <Plus :size="13" />
            <span>{{ t('addCollection') }}</span>
          </button>
        </template>
      </div>
    </div>

    <!-- 右键菜单：遮罩点哪都关，菜单自身 stop 掉 -->
    <div v-if="ctx" class="ctx-backdrop" @click="closeContextMenu" @contextmenu.prevent="closeContextMenu">
      <div v-menu class="ctx-menu" :style="{ left: ctx.x + 'px', top: ctx.y + 'px' }" @click.stop>
        <template v-for="a in ctxActions" :key="a.id">
          <button v-if="a.children" class="ctx-item" @click.stop="sendOpen = !sendOpen">
            {{ a.label }} {{ sendOpen ? '▾' : '▸' }}
          </button>
          <template v-if="a.children && sendOpen">
            <button
              v-for="c in a.children"
              :key="c.id"
              class="ctx-item ctx-sub"
              @click="c.run(); closeContextMenu()"
            >{{ c.label }}</button>
          </template>
          <button
            v-else-if="!a.children"
            :class="['ctx-item', { danger: a.danger }]"
            @click="a.run?.(); closeContextMenu()"
          >{{ a.label }}</button>
        </template>
      </div>
    </div>

    <ItemOpenHistoryDialog
      :visible="showHistory"
      :item="historyItem"
      @cancel="showHistory = false; historyItem = null"
    />

    <ItemEditor
      :visible="showEditor"
      :item="editingItem"
      @save="handleSaveItem"
      @cancel="showEditor = false; editingItem = null"
    />

    <CreateDialog
      :visible="showQueryDialog"
      :title="t('quicklinkQueryTitle')"
      :fields="queryField"
      @confirm="onQueryConfirm"
      @cancel="showQueryDialog = false; quickItem = null"
    />

    <!-- 空状态里的「快速新建集合」：与集合栏头部 + 号共用同一套字段定义 -->
    <CreateDialog
      :visible="showCollectionDialog"
      :title="t('addCollection')"
      :fields="collectionFields"
      @confirm="handleCreateCollection"
      @cancel="showCollectionDialog = false"
    />
  </section>
</template>

<style scoped>
/* 面板头 / 搜索行 / 行 / 空状态的公共外观在 styles/panels.css（qd- 前缀），
   这里只留项目栏特有的部分 */
.item-list {
  flex: 1;
  min-width: 0;
  background: transparent;
}
.qd-panel-chip { margin-right: 0; }
.qd-panel-inline-search { margin-left: auto; }

/* 应用图标是位图，不能跟着文字色走，尺寸也固定 */
.item-app-icon-img {
  width: 20px;
  height: 20px;
  object-fit: contain;
  border-radius: var(--radius-xs);
}

/* 未选中集合的空状态：箭头轻微左右摆动，把注意力引向左侧集合栏。
   只在 ≥901px 有意义（窄屏集合栏是抽屉，方向感不存在），因此窄屏停掉动画。 */
.qd-empty-icon-dir {
  color: var(--color-accent-ink);
  border-color: var(--color-accent-border);
  background: var(--color-accent-bg);
}
.qd-empty-icon-dir svg {
  animation: qd-dir-hint 1.8s ease-in-out infinite;
}
@keyframes qd-dir-hint {
  0%, 100% { transform: translateX(0); }
  50% { transform: translateX(-4px); }
}
@media (max-width: 900px), (prefers-reduced-motion: reduce) {
  .qd-empty-icon-dir svg { animation: none; }
}

/* 打开次数徽标 */
/* 右键菜单：fixed 定位 + 透明遮罩，与项目内其它浮层同一套语言 */
.ctx-backdrop {
  position: fixed; inset: 0; z-index: var(--z-ctx-backdrop);
}
.ctx-menu {
  position: fixed; min-width: 168px; padding: var(--space-2);
  background: var(--color-popover-bg); border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md); box-shadow: var(--shadow-lg);
  display: flex; flex-direction: column; gap: 1px;
}
.ctx-item {
  display: flex; align-items: center; height: 28px; padding: 0 10px;
  border: none; border-radius: var(--radius-sm); background: none;
  color: var(--color-text-secondary); font-size: var(--text-sm); font-family: inherit;
  text-align: left; cursor: pointer;
}
.ctx-item:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ctx-sub { padding-left: var(--space-7); color: var(--color-text-muted); }
.ctx-item.danger { color: var(--color-danger-ink); }
.ctx-item.danger:hover { background: var(--color-danger-bg); color: var(--color-danger-ink); }

.item-type-chips {
  display: flex; align-items: center; gap: var(--space-2);
  padding: 0;
  flex-wrap: wrap;
}
.type-chip {
  padding: 3px 8px; border: 1px solid var(--color-hairline); border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-muted);
  font-size: var(--text-caption); font-family: inherit; cursor: pointer;
}
.type-chip:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.type-chip.active {
  color: var(--color-text-primary);
  background: var(--color-select-bg);
  box-shadow: inset 0 0 0 1px var(--color-hairline);
}
.item-notice {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-2) var(--space-4); border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-secondary); font-size: var(--text-sm); color: var(--color-text-secondary);
}
.item-notice .qd-btn { margin-left: auto; }
.item-notice .qd-btn + .qd-btn { margin-left: 0; }
.qd-row.is-missing { opacity: var(--opacity-disabled); }
.qd-row.is-missing .qd-row-title { text-decoration: line-through; color: var(--color-danger-ink); }

.item-usage {
  flex-shrink: 0;
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary);
  color: var(--color-text-caption);
  font-size: var(--text-caption);
}

/* 快捷链接徽标（value 里含 {query} 的条目） */
.item-quicklink-badge {
  display: flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
  padding: var(--space-1) var(--space-3);
  border-radius: var(--radius-xs);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  font-size: var(--text-2xs);
}

/* 虚拟滚动：窗口化容器与撑高占位块。.qd-row 在虚拟列表里强制固定 44px，
   与 ROW_H 对齐（消除「有无副标题」造成的高度差，否则累计偏移会漂移）。 */
.item-vlist { position: relative; }
.item-vspacer { width: 100%; flex-shrink: 0; }
.item-vlist .qd-row {
  height: 44px;
  margin-bottom: 0;
  box-sizing: border-box;
}

/* ---- 多选批量 ---- */
/* 勾选框只在多选态出现（与 ClipboardPanel 同口径），此时常显不必靠 hover 找 */
.item-check { flex-shrink: 0; width: 14px; height: 14px; opacity: 0; cursor: pointer; }
.qd-row.multi .item-check, .item-check:checked { opacity: 1; }
.qd-select-toggle { gap: var(--space-2); }
.qd-select-toggle.is-on { color: var(--color-accent-ink); border-color: var(--color-accent-border); background: var(--color-accent-bg); }
/* 勾选行的高亮（WebView2 不支持 :has()，勾选态用行上的 picked 类表达）。
   必须和 hover 分开：勾选是持久状态，用 select-bg + 左缘竖条（同 .qd-row.active），
   hover 只是临时指向，用更淡的 bg-hover。共用底色时看不出哪些行已勾选。 */
.qd-row.picked { background: var(--color-select-bg); }
.qd-row.picked::before {
  content: '';
  position: absolute;
  left: 0;
  top: 50%;
  transform: translateY(-50%);
  width: 3px;
  height: 16px;
  border-radius: var(--radius-full);
  background: var(--color-accent);
}

.item-batch {
  display: flex; align-items: center; gap: var(--space-2);
  padding: var(--space-3) var(--space-5); border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}
.item-selall { display: inline-flex; align-items: center; }
.item-batch-count { font-size: var(--text-sm); color: var(--color-text-secondary); }
.item-batch-fill { flex: 1; }
.batch-move-wrap { position: relative; }
.batch-move-menu {
  position: absolute; right: 0; top: calc(100% + 4px); z-index: 30;
  min-width: 140px; max-height: 220px; overflow-y: auto;
  padding: var(--space-2); border-radius: var(--radius-md);
  background: var(--color-bg-primary); border: 1px solid var(--color-border);
  box-shadow: var(--shadow-lg);
  display: flex; flex-direction: column; gap: 1px;
}
.batch-move-item {
  text-align: left; padding: var(--space-3) 10px; border: none; background: transparent;
  border-radius: var(--radius-sm); cursor: pointer;
  color: var(--color-text-primary); font-size: var(--text-md); white-space: nowrap;
}
.batch-move-item:hover { background: var(--color-bg-hover); }
</style>
