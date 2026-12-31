<script setup lang="ts">
import { eventData } from '../utils/eventData'
import PageHeader from './PageHeader.vue'
defineOptions({ name: KEEP_ALIVE.notes })
// name 的唯一来源：pages/keepAlive.ts（与 KeepAlive 白名单共用同一常量）
import { KEEP_ALIVE } from '../pages/keepAlive'
import { logErr } from '../utils/logger'
import { ref, computed, onMounted, onBeforeUnmount, onActivated, inject, watch, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { useSaveAs } from '../composables/useSaveAs'
import { useNoteHistory } from '../composables/useNoteHistory'
import { pendingOpenNoteId, pendingOpenTodoId, pendingCreateNote, navigate, navigateTo } from '../composables/bridge'
import { unwrap } from '../utils/api'
import { writeStored } from '../utils/storage'
import { readPaneRatio, paneRatioFromPx, paneCssWidth, savePaneRatio } from '../utils/paneRatio'
import { pinyinMatch, matchesTextOrPinyin } from '../utils/pinyin'
import { debounce } from '../utils/debounce'
import ConfirmDialog from './ConfirmDialog.vue'
import NoteTreeNode from './NoteTreeNode.vue'
import NoteAiPanel from './NoteAiPanel.vue'
import EntityLinkPicker from './EntityLinkPicker.vue'
import QdSearchBox from './QdSearchBox.vue'
import NoteGraphPanel from './NoteGraphPanel.vue'
import NoteOutlinePanel from './NoteOutlinePanel.vue'
import AiDiffView from './AiDiffView.vue'
import EmptyStateSide from './EmptyStateSide.vue'
import { noteUnifiedDiff } from '../utils/noteDiff'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import { installMathOnce } from '../utils/mathMarkdown'
import { installWikiOnce } from '../utils/wikiMarkdown'
import { installCodeCopyOnce } from '../utils/codeCopyMarkdown'
import { createCodeEditor, type CodeEditorHandle } from '../utils/aiCodeEditor'
import { downloadText, downloadBlob, safeFileName } from '../utils/download'
import { invalidateLinkTargets } from '../constants/linkEvents'
import {
  ListNotesTree,
  GetNoteDoc,
  RecentNotes,
  SearchNotesTree,
  CreateNoteFolder,
  CreateNoteDoc,
  RenameNoteNode,
  UpdateNoteDoc,
  UpdateNoteDocTags,
  MoveNoteNode,
  DeleteNoteNode,
  SetNoteDocFormat,
  SetNoteSort,
  ListNoteTags,
  ExportNotes,
  ImportNotes,
  SaveNoteImage,
  GetNoteImage,
} from '../../bindings/quickdock/services/note/noteservice'
import { RestoreRecycle } from '../../bindings/quickdock/services/recycle/recycleservice'
import { CopyText } from '../../bindings/quickdock/services/clipboard/clipboardservice'
import { ResolveWikiTarget, ListLinkTargets, SearchLinkTargets } from '../../bindings/quickdock/services/appservice'
import {
  Trash2, Search, X, FolderPlus, FileText, Folder, Pencil, Plus,
  Copy as CopyIcon, PanelLeft, PanelLeftClose, ChevronDown, Sparkles, FileDown, List,
  FileSearch, Square, CheckSquare, Code2, Columns2, Eye, Link2, Network, PanelRight,
  Download, Upload, History, FilePlus2, Loader2, Check, AlertTriangle, RefreshCw, CircleHelp,
  MoreHorizontal, ListTodo, Save, Heading2, Bold, Table, Code, Mic, Printer,
} from '@lucide/vue'
import { useVoiceInput } from '../composables/useVoiceInput'
import type { ToastAPI, Note, WikiTarget, LinkTargetGroups, EntityType } from '../types'

import { reportError } from '../utils/reportError'
marked.setOptions({ breaks: true, gfm: true })

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!
const sa = useSaveAs()

// ---- 数据 ----
const nodes = ref<Note[]>([])
const loading = ref(true)
// 树读取失败要 distinct 于「真的空库」：否则 catch 只 toast 一闪而过，
// 左栏回落到「还没有笔记」空态，用户会以为库空了而新建，掩盖后端故障。
const loadFailed = ref(false)
const EXPANDED_KEY = 'quickdock.notes.expanded'
function loadExpanded(): Set<string> {
  try {
    const arr = JSON.parse(localStorage.getItem(EXPANDED_KEY) || '[]')
    return new Set(Array.isArray(arr) ? arr.filter((x): x is string => typeof x === 'string') : [])
  } catch { return new Set() }
}
const expanded = ref<Set<string>>(loadExpanded())
watch(expanded, (s) => { writeStored(EXPANDED_KEY, JSON.stringify([...s])) })
const searchQuery = ref('')
const activeTag = ref('')
// 单选只认「当前打开的文档」一个 id。旧实现另设 selectedFolderId = 父文件夹 id，
// 树行再用 OR 判定，结果父行和文档行同时高亮、换文档时高亮在文件夹之间跳，
// 看起来就是选中态自己漂走了。祖先路径由 expanded 展开即可，不需要第二个选中态。
const selectedDocId = ref('')
const editingId = ref('')
const editName = ref('')

// ---- 多选 / 批量操作 ----
// 进入多选模式后，树节点改为「点击切换选中」而非「打开」，行尾操作按钮隐藏，
// 拖拽禁用；底部出现批量栏（打标签 / 移动到 / 删除）。退出多选清空选择。
const selectMode = ref(false)
const selectedIds = ref<Set<string>>(new Set())
const selectedCount = computed(() => selectedIds.value.size)
function toggleSelect(id: string) {
  const s = new Set(selectedIds.value)
  if (s.has(id)) s.delete(id); else s.add(id)
  selectedIds.value = s
}
function clearSelection() { selectedIds.value = new Set() }
function toggleSelectMode() {
  selectMode.value = !selectMode.value
  if (!selectMode.value) clearSelection()
}
// 当前可见文档（非搜索时取整棵树、搜索/标签时取扁平结果）
const visibleDocs = computed(() => {
  const pool = (searchQuery.value || activeTag.value) ? flatResults.value : flatten(tree.value)
  return pool.filter(n => !n.isFolder)
})
const allSelected = computed(() =>
  visibleDocs.value.length > 0 && visibleDocs.value.every(n => selectedIds.value.has(n.id)),
)
function toggleSelectAll() {
  if (allSelected.value) clearSelection()
  else selectedIds.value = new Set(visibleDocs.value.map(n => n.id))
}
// 批量移动目标：所有文件夹
const folderOptions = computed(() =>
  flatten(tree.value).filter(n => n.isFolder).map(n => ({ id: n.id, name: n.name || n.keyword || t('notesFolder') })),
)

// ---- 相对时间 ----
// 「最近」列表要读起来像 recently，而不是又一个文件列表，所以显示「3 分钟前」这类相对量。
function relTime(ts: number): string {
  if (!ts) return ''
  const d = Date.now() - ts
  const m = 60000, h = 3600000, day = 86400000, w = 7 * day
  if (d < m) return t('notesRecentJust')
  if (d < h) return Math.floor(d / m) + t('notesRecentMin')
  if (d < day) return Math.floor(d / h) + t('notesRecentHour')
  if (d < w) return Math.floor(d / day) + t('notesRecentDay')
  return Math.floor(d / w) + t('notesRecentWeek')
}

// ---- 最近编辑（后端 RecentNotes：按 updatedAt 倒序取前 N 篇文档）----
// 曾经还有一份「最近打开」（localStorage 记的本机点击历史），两栏叠在树上方互相稀释：
// 同一篇文档经常两边都出现，用户还得先分辨两栏差别。只保留「最近编辑」——它是后端
// updatedAt 的真实最后编辑时间，重启、换机都成立，且正是「我要接着写哪篇」要找的。
// 最近编辑 = 5 条：它只是「接着写哪篇」的导航捷径，不是第二棵树。
// 8 条时这一栏几乎占满左栏可视高度，把真正的目录树挤到下方，反而要滚动。
const RECENT_LIMIT = 5
const recentEdited = ref<Note[]>([])
async function loadRecentEdited() {
  try {
    recentEdited.value = unwrap<Note[]>(await RecentNotes(RECENT_LIMIT)) || []
  } catch (e) {
    // 最近编辑只是导航捷径，拉不到就沿用旧值，不弹 toast；但必须留日志，
    // 否则「最近编辑一栏空了」在日志里完全查不到原因。
    logErr('NoteManager:recentEdited', e)
  }
}
const recentEditedDisplay = computed(() => {
  if (searchQuery.value || activeTag.value) return []
  const map = new Map(nodes.value.map(n => [n.id, n]))
  return recentEdited.value.map(n => {
    const par = n.parentId ? map.get(n.parentId) : null
    return {
      ...n,
      parentName: (par?.name || par?.keyword || '') as string,
      rel: relTime(Date.parse(n.updatedAt) || 0),
    }
  })
})

// ---- 左侧树折叠 / 拖拽调宽（存父容器占比，clamp 保留 160~480px）----
const TREE_RATIO_KEY = 'quickdock.notes.treeRatio'
const TREE_C_KEY = 'quickdock.notes.treeCollapsed'
const TREE_RANGE = [160, 480] as const
const TREE_DEFAULT = 0.18
const treeRatio = ref(0)
const treeCollapsed = ref(false)
const treeWidthStyle = computed(() => treeRatio.value > 0
  ? { width: paneCssWidth(treeRatio.value, TREE_DEFAULT, ...TREE_RANGE) }
  : {})
// localStorage catch 是刻意静默：隐私模式 / 配额满时写盘会抛错，
// 拿不到偏好就用默认值，弹提示反而每次进页面都刷一条。
function loadTreePrefs() {
  treeRatio.value = readPaneRatio(TREE_RATIO_KEY)
  try { treeCollapsed.value = localStorage.getItem(TREE_C_KEY) === '1' } catch { /* ignore */ }
}
function persistTreeWidth() { savePaneRatio(TREE_RATIO_KEY, treeRatio.value) }
function persistTreeCollapsed() { writeStored(TREE_C_KEY, treeCollapsed.value ? '1' : '0') }
// 900px 以下自动收起树，但不写 localStorage：离开窄窗要恢复用户原来的偏好。
const narrow = ref(false)
const treeAutoCollapsed = ref(false)
const treeVisible = computed(() => !treeCollapsed.value && !treeAutoCollapsed.value)
function toggleTreeCollapsed() {
  // 窄窗下先抵掉自动折叠，让「展开树」这个动作真的能看见树。
  if (treeAutoCollapsed.value) { treeAutoCollapsed.value = false; return }
  treeCollapsed.value = !treeCollapsed.value
  persistTreeCollapsed()
}
// 900px 窄窗断点：树（250px）+ 大纲（240px）+ 分屏会把编辑/预览挤到两百多像素。
// 进入窄窗自动收树并关大纲，样式侧再把分屏改成上下单栏（见样式末尾 @media）。
let narrowMq: MediaQueryList | null = null
function applyNarrow(matches: boolean) {
  narrow.value = matches
  if (matches) {
    treeAutoCollapsed.value = true
    outlineOpen.value = false
  } else {
    treeAutoCollapsed.value = false
  }
}
function onNarrowMq(e: MediaQueryListEvent) { applyNarrow(e.matches) }

// 分割线拖拽：按下后跟随鼠标改宽度，按 .notes-body 左缘与宽度换算成占比。
let resizing = false
let bodyLeft = 0
let bodyW = 0
function startResize(e: MouseEvent) {
  resizing = true
  const body = (e.currentTarget as HTMLElement).parentElement
  bodyLeft = body?.getBoundingClientRect().left ?? 0
  bodyW = body?.clientWidth ?? 0
  document.body.style.cursor = 'col-resize'
  document.body.style.userSelect = 'none'
  window.addEventListener('mousemove', onResizeMove)
  window.addEventListener('mouseup', stopResize)
  e.preventDefault()
}
function onResizeMove(e: MouseEvent) {
  if (!resizing) return
  const r = paneRatioFromPx(e.clientX - bodyLeft, bodyW, ...TREE_RANGE)
  if (r) treeRatio.value = r
}
function stopResize() {
  if (!resizing) return
  resizing = false
  document.body.style.cursor = ''
  document.body.style.userSelect = ''
  window.removeEventListener('mousemove', onResizeMove)
  window.removeEventListener('mouseup', stopResize)
  persistTreeWidth()
}
function resetTreeWidth() {
  treeRatio.value = 0
  savePaneRatio(TREE_RATIO_KEY, 0)
}

// ---- 批量操作 ----
const batchTagText = ref('')
const removeTagText = ref('')
const moveTarget = ref('')
const showBatchDel = ref(false)
function askBatchDelete() { if (selectedCount.value) showBatchDel.value = true }
// 批量删除 5 秒撤销：墓碑里含子树与 note_revisions，逐条 RestoreRecycle 原样写回。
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
  let done = 0
  for (const id of ids) {
    try { unwrap(await RestoreRecycle('notes', id)); done++ }
    catch (e) { reportError(e, 'NoteManagerPage.undoDelete', { silent: true }) }
  }
  await load()
  if (done) toast.success(t('notesUndoDone', { n: done }))
}
// 批量操作逐条请求，单条失败不能中断整批：记下失败 id，结束后统一汇报
// 「完成 n 条，失败 m 条」，并把选择收窄到失败项，让用户能原地重试。
function reportBatchResult(done: number, failed: Set<string>) {
  if (failed.size) {
    selectedIds.value = failed
    toast.error(t('notesBatchPartial', { done, failed: failed.size }))
  } else {
    clearSelection()
  }
}
async function confirmBatchDelete() {
  const ids = [...selectedIds.value]
  if (!ids.length) return
  let done = 0
  const failed = new Set<string>()
  const deletedIds: string[] = []
  for (const id of ids) {
    try { unwrap(await DeleteNoteNode(id)); done++; deletedIds.push(id) }
    catch (e) { failed.add(id); reportError(e, 'NoteManagerPage.confirmBatchDelete', { silent: true }) }
  }
  // 当前打开的文档若已删掉才清空编辑器；删除失败则保持原样，方便重试。
  if (ids.includes(selectedDocId.value) && !failed.has(selectedDocId.value)) {
    selectedDocId.value = ''; docContent.value = ''; docTagsText.value = ''
  }
  showBatchDel.value = false
  reportBatchResult(done, failed)
  if (!failed.size) toast.success(t('deleted'))
  if (deletedIds.length) showUndo(deletedIds)
  await load()
}
async function batchMove() {
  const target = moveTarget.value
  if (!target) return
  const ids = [...selectedIds.value]
  let done = 0
  const failed = new Set<string>()
  for (const id of ids) {
    try { unwrap(await MoveNoteNode(id, target)); done++ }
    catch (e) { failed.add(id); reportError(e, 'NoteManagerPage.batchMove', { silent: true }) }
  }
  reportBatchResult(done, failed)
  if (!failed.size) {
    moveTarget.value = ''
    toast.success(t('notesBatchMoved', { count: done }))
  }
  await load()
}
async function batchTag() {
  const tag = batchTagText.value.trim()
  if (!tag) return
  await flushPendingSave() // 先把当前文档落盘（正文与标签以编辑器为准）
  const ids = [...selectedIds.value]
  let done = 0
  const failed = new Set<string>()
  for (const id of ids) {
    const node = nodes.value.find(n => n.id === id)
    if (!node || node.isFolder) continue
    // 只改标签，不要把 node.content 回写：本地树是 load 时的快照，
    // 万一比库里旧（外部 MCP / AI 改过，或保存还没同步），这一写就把正文覆盖了。
    // UpdateNoteDocTags 走 db 层只 UPDATE tags，正文原封不动。
    const cur = parseTagsS(node.tags)
    if (!cur.includes(tag)) cur.push(tag)
    const tagsJSON = JSON.stringify(cur)
    try {
      unwrap(await UpdateNoteDocTags(id, tagsJSON))
      applyLocalTags(id, tagsJSON)
      done++
    } catch (e) {
      failed.add(id)
      reportError(e, 'NoteManagerPage.batchTag', { silent: true })
    }
  }
  reportBatchResult(done, failed)
  if (!failed.size) {
    batchTagText.value = ''
    toast.success(t('notesBatchTagDone', { count: done }))
  }
  await load()
}

// 全局标签变更（批量移除 / 重命名 / 删除）：逐篇走 UpdateNoteDocTags，只动 tags 列，
// 不回写正文；返回 null 表示这篇不含目标标签，跳过请求。
async function mutateTags(transform: (tags: string[]) => string[] | null) {
  await flushPendingSave()
  let done = 0
  const failed = new Set<string>()
  for (const n of allNodes.value) {
    if (n.isFolder) continue
    const cur = parseTagsS(n.tags)
    const next = transform(cur)
    if (!next || (next.length === cur.length && next.every((x, i) => x === cur[i]))) continue
    const json = JSON.stringify(next)
    try {
      unwrap(await UpdateNoteDocTags(n.id, json))
      applyLocalTags(n.id, json)
      if (n.id === selectedDocId.value) docTagsText.value = next.join(', ')
      done++
    } catch (e) {
      failed.add(n.id)
      reportError(e, 'NoteManager:mutateTags', { silent: true })
    }
  }
  if (done) toast.success(t('notesTagDone', { count: done }))
  if (failed.size) toast.error(t('notesBatchPartial', { done, failed: failed.size }))
  void loadTags()
}
async function batchRemoveTag() {
  const tag = removeTagText.value.trim()
  if (!tag) return
  await mutateTags(cur => cur.includes(tag) ? cur.filter(x => x !== tag) : null)
  removeTagText.value = ''
}

const docContent = ref('')
const docTagsText = ref('')

/** 快捷笔记（浮窗用）在 notes 表里的固定 keyword，见 internal/db/note_tree.go。 */
const QUICK_NOTE_KEYWORD = '__quicknote__'
let saveTimer: ReturnType<typeof setTimeout> | null = null
// 保存态：防抖窗口内显示「保存中」，落盘成功「已保存」，失败「保存失败」。
// 挤在编辑器头部现有那一行里，idle 时整个 span 不渲染，不新增一行高度。
const saveStatus = ref<'idle' | 'saving' | 'saved' | 'failed'>('idle')
let savedResetTimer: ReturnType<typeof setTimeout> | null = null

interface TreeNode extends Note { children: TreeNode[] }

function buildTree(list: Note[]): TreeNode[] {
  const map = new Map<string, TreeNode>()
  const roots: TreeNode[] = []
  for (const s of list) map.set(s.id, { ...s, children: [] })
  for (const n of map.values()) {
    if (n.parentId && map.has(n.parentId)) map.get(n.parentId)!.children.push(n)
    else roots.push(n)
  }
  const sortRec = (arr: TreeNode[]) => {
    arr.sort((a, b) => (a.isFolder === b.isFolder ? (a.sort || 0) - (b.sort || 0) : a.isFolder ? -1 : 1))
    arr.forEach(c => sortRec(c.children))
  }
  sortRec(roots)
  return roots
}

const tree = computed<TreeNode[]>(() => buildTree(nodes.value))

// 扁平化（供搜索/标签结果铺平展示）
function flatten(arr: TreeNode[]): TreeNode[] {
  const out: TreeNode[] = []
  for (const n of arr) { out.push(n); out.push(...flatten(n.children)) }
  return out
}
// 标签筛选结果：真正按 tags 过滤。
// 之前 activeTag 只把左栏从"树"切成"扁平列表"，flatResults 却是 flatten 全量 ——
// 点某个标签后看到的是所有节点铺平，等于这个筛选器完全没生效。
const flatResults = computed<TreeNode[]>(() => {
  const all = flatten(tree.value)
  const tag = activeTag.value
  return tag ? all.filter(n => parseTagsS(n.tags).includes(tag)) : all
})

// 全量笔记树（load 时刷新）。搜索时后端只回子串命中的子集，拼音匹配需要完整树做前端扫描。
const allNodes = ref<Note[]>([])

function parseTagsS(json: string): string[] {
  try { const a = JSON.parse(json || '[]'); return Array.isArray(a) ? a.filter((x: unknown) => typeof x === 'string') : [] } catch { return [] }
}

async function load(silent = false) {
  if (!silent) { loading.value = true; loadFailed.value = false }
  try {
    const r = unwrap<Note[]>(await ListNotesTree())
    // 快捷笔记与树节点共用一张表：它的 keyword 固定，name 会回退成 keyword，
    // 于是会以一个叫 __quicknote__ 的节点挂在树里。它不是树的一部分，必须排除。
    const list = (r || []).filter(n => n.keyword !== QUICK_NOTE_KEYWORD)
    // 新建 / 重命名 / 批量操作都会重拉整棵树。若此刻当前文档的防抖保存还没
    // 落盘，拉回来的旧 content 会顶掉编辑器里的内容；这里以编辑器为准。
    if (selectedDocId.value) {
      const cur = list.find(n => n.id === selectedDocId.value)
      if (cur) {
        cur.content = docContent.value
        cur.tags = buildTagsJSON(docTagsText.value)
      }
    }
    nodes.value = list
    allNodes.value = list
    loadFailed.value = false
    void loadTags()
    void loadRecentEdited()
    if (selectedDocId.value && !nodes.value.find(n => n.id === selectedDocId.value)) {
      selectedDocId.value = ''; docContent.value = ''; docTagsText.value = ''
    }
    // 命令面板深链：打开指定笔记（pendingOpenNoteId 由命令面板写入）
    if (pendingOpenNoteId.value) {
      const n = nodes.value.find(x => x.id === pendingOpenNoteId.value)
      if (n) onDoc(n)
      pendingOpenNoteId.value = ''
    }
  } catch (e) {
    // 静默重拉（切回保活页 / 收到 note:changed）失败只记日志：保留旧树，
    // 不弹 toast，也不把整栏切成错误态，避免切页时闪一下。
    if (silent) {
      logErr('NoteManager:load', e)
    } else {
      loadFailed.value = true
      reportError(e, 'NoteManager:load')
    }
  } finally { if (!silent) loading.value = false }
}

// 树搜索的请求序号：防抖只减少请求数，不保证顺序，旧响应后到会把新结果（或整棵树）盖掉。
let treeSearchSeq = 0

async function doSearch() {
  const q = searchQuery.value.trim()
  if (!q) { treeSearchSeq++; await load(); return }
  const seq = ++treeSearchSeq
  try {
    // 后端按 name/content/tags 子串匹配；再叠加前端拼音匹配 name/keyword，
    // 二者取并集（按 id 去重）。拼音逻辑统一走 utils/pinyin，与命令面板/工作空间一致。
    const sub = unwrap<Note[]>(await SearchNotesTree(q)) || []
    const py = allNodes.value.filter(n => pinyinMatch(n.name || n.keyword || '', q))
    const byId = new Map<string, Note>()
    for (const n of sub) byId.set(n.id, n)
    for (const n of py) if (!byId.has(n.id)) byId.set(n.id, n)
    if (seq !== treeSearchSeq || searchQuery.value.trim() !== q) return
    nodes.value = [...byId.values()]
  } catch (e) { if (seq === treeSearchSeq) { reportError(e, 'NoteManager:search') } }
}
// 输入防抖：每敲一个字符都会打一次后端 LIKE + 一遍全量拼音扫描，
// 中文输入法逐字上屏时这个代价非常明显。
const runSearch = debounce(() => { void doSearch() }, 250)
watch(searchQuery, () => runSearch())
// 只清状态，重载交给上面的 watch：原先这里再加一次 load()，
// 清空搜索会同时触发 doSearch(空) 与 load()，白白多拉一遍全表。
function clearSearch() { searchQuery.value = '' }

// ---- 标签 ----
// 候选与顶部筛选 chip 都改用后端聚合结果（ListNoteTags），不再前端解析整棵树。
const backendTags = ref<string[]>([])
async function loadTags() {
  try {
    const r = unwrap<string[]>(await ListNoteTags())
    backendTags.value = Array.isArray(r) ? r.filter((x): x is string => typeof x === 'string') : []
  } catch (e) {
    reportError(e, 'NoteManager:listTags')
  }
}

// 标签 chip 右键菜单：重命名 / 删除，复用 mutateTags 走全库逐篇改 tags。
const tagMenu = ref<{ x: number; y: number; tag: string; renaming: boolean; newName: string } | null>(null)
function openTagMenu(e: MouseEvent, tag: string) {
  tagMenu.value = { x: e.clientX, y: Math.min(e.clientY, window.innerHeight - 140), tag, renaming: false, newName: tag }
}
function onTagDocDown(e: MouseEvent) {
  if (!tagMenu.value) return
  const el = e.target as HTMLElement | null
  if (el?.closest?.('.nt-tag-menu') || el?.closest?.('.nt-chip')) return
  tagMenu.value = null
}
async function renameTag() {
  const m = tagMenu.value
  if (!m) return
  const to = m.newName.trim()
  if (!to || to === m.tag) { tagMenu.value = null; return }
  tagMenu.value = null
  await mutateTags(cur => cur.includes(m.tag) ? Array.from(new Set(cur.map(x => x === m.tag ? to : x))) : null)
}
async function deleteTag() {
  const m = tagMenu.value
  if (!m) return
  tagMenu.value = null
  await mutateTags(cur => cur.includes(m.tag) ? cur.filter(x => x !== m.tag) : null)
}

// ---- 左侧树 ----
function toggleFolder(id: string) {
  const s = new Set(expanded.value); s.has(id) ? s.delete(id) : s.add(id); expanded.value = s
}
// 搜索/标签结果是扁平列表，不读 expanded —— 在那里点文件夹调 toggleFolder 毫无反应。
// 正确行为：退出筛选回到树、展开该文件夹及其祖先、滚动定位到它，让用户看见里面的笔记。
async function revealSearchFolder(n: TreeNode) {
  // allNodes 是 load 时的全量快照，搜索只覆盖 nodes 不动它 —— 用它回溯父链，
  // 不依赖清筛选后正在 debounce 异步回填的 nodes（那时还是搜索子集，父节点找不到）。
  const next = new Set(expanded.value)
  let cur: Note | undefined = n
  const guard = new Set<string>()
  while (cur?.parentId && !guard.has(cur.parentId)) {
    guard.add(cur.parentId)
    next.add(cur.parentId)
    cur = allNodes.value.find(x => x.id === cur!.parentId)
  }
  next.add(n.id)
  expanded.value = next
  // 退出筛选：watch → debounce → doSearch('') → load() 会重建树。等那行渲染出来再滚。
  searchQuery.value = ''
  activeTag.value = ''
  const id = n.id.replace(/"/g, '\\"')
  for (let i = 0; i < 60; i++) {
    await nextTick()
    const el = document.querySelector<HTMLElement>(`[data-note-id="${id}"]`)
    if (el) { el.scrollIntoView({ block: 'center' }); break }
    await new Promise(r => setTimeout(r, 20))
  }
}
// 展开所有含子项的文件夹。之前是个空函数（也没有按钮），工具栏只剩"全部折叠"，
// 大目录里想快速扫一遍只能一层层点。
function expandAllOpen() {
  const next = new Set<string>()
  const walk = (arr: TreeNode[]) => {
    for (const n of arr) {
      if (n.isFolder) { next.add(n.id); walk(n.children) }
    }
  }
  walk(tree.value)
  expanded.value = next
}
function collapseAll() { expanded.value = new Set() }

// 新建（直接在目标文件夹下创建，无弹菜单）
async function newFolderAt(folderId: string) {
  try {
    const r = unwrap<Note>(await CreateNoteFolder(folderId, t('noteNewFolder')))
    const next = new Set(expanded.value)
    if (folderId) next.add(folderId)
    if (r) next.add(r.id)
    expanded.value = next
    await load()
    // 创建后进入重命名，方便直接命名（load 完成后再 startRename，确保节点已在树中，自动聚焦可用）
    if (r) startRename(r)
  } catch (e) { reportError(e, 'NoteManager:newFolder') }
}
async function newDocAt(folderId: string) {
  try {
    const r = unwrap<Note>(await CreateNoteDoc(folderId, t('noteUntitledDoc'), '', 'markdown'))
    if (folderId) expanded.value = new Set([...expanded.value, folderId])
    invalidateLinkTargets() // 新笔记立刻可当互链目标，不等候选缓存 TTL
    await load()
    if (r) { const found = nodes.value.find(x => x.id === r.id); if (found) onDoc(found) }
  } catch (e) { reportError(e, 'NoteManager:newDoc') }
}

// ---- 模板 / 日志笔记 ----
// 标题与 Markdown 骨架都走 i18n，按当前语言拼；工作日志标题带当天日期。
function pad2(n: number): string { return n < 10 ? '0' + n : String(n) }
const tplOpen = ref(false)
interface NoteTemplate { key: string; label: string; body: string; custom?: boolean }
const CUSTOM_TPL_KEY = 'quickdock.notes.customTemplates'
function loadCustomTemplates(): NoteTemplate[] {
  try {
    const arr = JSON.parse(localStorage.getItem(CUSTOM_TPL_KEY) || '[]')
    return Array.isArray(arr)
      ? arr.filter((x): x is NoteTemplate => !!x && typeof x.key === 'string' && typeof x.label === 'string' && typeof x.body === 'string')
      : []
  } catch { return [] }
}
const customTemplates = ref<NoteTemplate[]>(loadCustomTemplates())
function persistCustomTemplates() { writeStored(CUSTOM_TPL_KEY, JSON.stringify(customTemplates.value)) }
const templateMenu = computed<NoteTemplate[]>(() => [
  { key: 'worklog', label: t('notesTplWorklog'), body: t('notesTplWorklogBody') },
  { key: 'bug', label: t('notesTplBug'), body: t('notesTplBugBody') },
  { key: 'meeting', label: t('notesTplMeeting'), body: t('notesTplMeetingBody') },
  { key: 'research', label: t('notesTplResearch'), body: t('notesTplResearchBody') },
  ...customTemplates.value,
])
function saveCurrentAsTemplate() {
  if (!docContent.value.trim()) { toast.error(t('notesTplEmptyDoc')); return }
  const label = (selectedDoc.value?.name || '').trim() || t('noteUntitledDoc')
  const key = 'custom-' + (globalThis.crypto?.randomUUID?.() || Date.now() + '-' + Math.random().toString(36).slice(2))
  customTemplates.value = [...customTemplates.value, { key, label, body: docContent.value, custom: true }]
  persistCustomTemplates()
  toast.success(t('notesTplSaved'))
}
function removeCustomTemplate(key: string) {
  customTemplates.value = customTemplates.value.filter(x => x.key !== key)
  persistCustomTemplates()
}
async function createFromTemplate(tpl: NoteTemplate) {
  tplOpen.value = false
  const d = new Date()
  const date = `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`
  const title = tpl.key === 'worklog' ? `${tpl.label} ${date}` : tpl.label
  try {
    const r = unwrap<Note>(await CreateNoteDoc('', title, tpl.body, 'markdown'))
    invalidateLinkTargets() // 新笔记立刻可当互链目标，不等候选缓存 TTL
    await load()
    if (r) {
      const found = nodes.value.find(x => x.id === r.id)
      if (found) await onDoc(found)
    }
  } catch (e) {
    reportError(e, 'NoteManager:createTemplate')
  }
}

// 切换笔记渲染格式（markdown | text）
async function setFormat(fmt: string) {
  if (!selectedDocId.value || !selectedDoc.value || selectedDoc.value.format === fmt) return
  try {
    unwrap(await SetNoteDocFormat(selectedDocId.value, fmt))
    selectedDoc.value.format = fmt
  } catch (e) { reportError(e, 'NoteManager:setFormat') }
}

function startRename(n: Note) { editingId.value = n.id; editName.value = n.name || n.keyword || '' }
function onRenameInput(v: string) { editName.value = v }
function cancelRename() { editingId.value = ''; editName.value = '' }
async function commitRename(id: string) {
  // 防重复提交（Enter 与 blur 会先后触发）；只处理当前正在编辑的节点
  if (editingId.value === '' || editingId.value !== id) return
  const name = editName.value.trim()
  editingId.value = ''
  editName.value = ''
  if (!name) return
  try { unwrap(await RenameNoteNode(id, name)); await load() } catch (e) { reportError(e, 'NoteManager:rename') }
}

const deletingNode = ref<Note | null>(null)
const showDel = ref(false)
function askDelete(n: Note) { deletingNode.value = n; showDel.value = true }
async function confirmDeleteNode() {
  if (!deletingNode.value) return
  try {
    unwrap(await DeleteNoteNode(deletingNode.value.id))
    if (selectedDocId.value === deletingNode.value.id) { selectedDocId.value = ''; docContent.value = ''; docTagsText.value = '' }
    toast.success(t('deleted')); showDel.value = false; await load()
  } catch (e) { reportError(e, 'NoteManager:delete') }
}

async function handleDrop(dragId: string, targetId: string) {
  if (!dragId) return
  try { unwrap(await MoveNoteNode(dragId, targetId || '')); await load() } catch (e) { reportError(e, 'NoteManager:move') }
}

/** 某个父目录下的同级节点，按**与树完全相同的规则**排序。
 *
 * 口径必须和 buildTree 的 sortRec 一致（文件夹在前 → sort → 名字），
 * 否则「插到它前面」算出来的落点和用户在屏幕上看到的顺序对不上，
 * 拖完会发现位置偏了一格。 */
function siblingsOf(parentId: string): Note[] {
  return nodes.value
    .filter(n => (n.parentId || '') === parentId)
    .sort((a, b) =>
      a.isFolder === b.isFolder
        ? (a.sort || 0) - (b.sort || 0) || (a.name || a.keyword || '').localeCompare(b.name || b.keyword || '')
        : a.isFolder ? -1 : 1,
    )
}

/**
 * 同级拖拽排序。
 *
 * 跨级落点不在这里处理（语义是「移动」，走 handleDrop）；这里只处理同父节点
 * 之间的上下插入，因此不需要 MoveNoteNode，也不会改 parent_id。
 *
 * 排序值统一重排成 10、20、30…：相邻两个节点原本可能只差 1，反复在两格之间
 * 拖几次就会出现「中间插不进去」（需要浮点 sort）的情况。整批重排最省事，
 * 且只对真正变了的项发请求，一次拖拽通常只涉及两三行。
 */
async function reorderNode(dragId: string, targetId: string, before: boolean) {
  if (!dragId || dragId === targetId) return
  const drag = nodes.value.find(n => n.id === dragId)
  const target = nodes.value.find(n => n.id === targetId)
  if (!drag || !target) return
  if ((drag.parentId || '') !== (target.parentId || '')) return
  const siblings = siblingsOf(drag.parentId || '')
  const from = siblings.findIndex(n => n.id === dragId)
  const to = siblings.findIndex(n => n.id === targetId)
  if (from < 0 || to < 0) return
  const next = [...siblings]
  const [moved] = next.splice(from, 1)
  // 先移除再插入，目标索引要按移除位置修正，否则「往上拖一格」会变成原地不动。
  let at = to + (before ? 0 : 1)
  if (from < at) at--
  next.splice(at, 0, moved)
  try {
    for (let i = 0; i < next.length; i++) {
      const want = (i + 1) * 10
      if ((next[i].sort || 0) === want) continue
      unwrap(await SetNoteSort(next[i].id, want))
      next[i].sort = want
    }
  } catch (e) {
    reportError(e, 'NoteManagerPage.reorderNode')
    // 本地状态可能已经部分更新，重拉一次回到库里的真实顺序。
    await load()
  }
}

// ---- 右侧文档编辑/预览 ----
const selectedDoc = computed<Note | null>(() => (selectedDocId.value ? nodes.value.find(n => n.id === selectedDocId.value) || null : null))
/** updatedAt 是 Go 侧新增的 JSON 字段，格式化成本地可读时间；解析失败就显示原串。 */
function formatTime(s: string): string {
  if (!s) return ''
  const d = new Date(s)
  return isNaN(d.getTime()) ? s : d.toLocaleString()
}
const formattedUpdated = computed(() => formatTime(selectedDoc.value?.updatedAt || ''))
// 笔记预览也认 LaTeX：AI 回答里「存为笔记」保存的就是带 `\(...\)` / `\[...\]` 的原文，
// 不接这一步，笔记里就会重现「公式当正文」的样子。
// 用 installMathOnce / installWikiOnce 而不是直接 marked.use —— 本文件每次进入页面
// 都会重跑一遍 setup，两个包装各自用模块级标志保证全局单例只装一次。
// 顺序无所谓：两者都是往同一个 marked 实例的 extensions 里合并，互不覆盖。
installMathOnce(marked)
installWikiOnce(marked)
installCodeCopyOnce(marked, () => ({ copy: t('copyCode') }))

// ---- Markdown 视图模式：源码 / 分屏 / 预览 ----
// 仅对 markdown 生效（纯文本没有预览，永远只有源码一栏）。
// 默认「分屏」= 源码与预览都有，符合「md 默认两者都显示」的预期；
// 偏好存 localStorage，切文档 / 重启都不丢。
const NOTE_VIEW_KEY = 'quickdock.notes.viewMode'
type NoteView = 'split' | 'source' | 'preview'
const noteView = ref<NoteView>('split')
function loadNoteView() {
  try {
    const v = localStorage.getItem(NOTE_VIEW_KEY)
    if (v === 'split' || v === 'source' || v === 'preview') noteView.value = v
  } catch { /* 隐私模式/配额忽略 */ }
}
function setNoteView(v: NoteView) {
  noteView.value = v
  writeStored(NOTE_VIEW_KEY, v)
}

// 粘贴图片落盘后正文只存 `notes/images/<sha256>.<ext>`，预览时按缓存还原成 dataURL。
// 缓存上限 30 张并在切文档时清空，避免长会话里 Base64 常驻内存。
const NOTE_IMG_FILE_RE = /notes\/images\/([0-9a-f]{64}\.(?:jpg|png|webp|gif))/g
const noteImageUrls = ref<Record<string, string>>({})
const noteImagePending = new Set<string>()
function resolveNoteImages(html: string): string {
  return html.replace(/src="notes\/images\/([0-9a-f]{64}\.(?:jpg|png|webp|gif))"/g,
    (_, name: string) => noteImageUrls.value[name] ? `src="${noteImageUrls.value[name]}"` : `src="notes/images/${name}"`)
}
async function loadMissingNoteImages() {
  const html = previewHtml.value
  for (const m of html.matchAll(NOTE_IMG_FILE_RE)) {
    const name = m[1]
    if (noteImageUrls.value[name] || noteImagePending.has(name)) continue
    noteImagePending.add(name)
    try {
      const url = unwrap<string>(await GetNoteImage(name))
      if (url) {
        const next = { ...noteImageUrls.value, [name]: url }
        const keys = Object.keys(next)
        if (keys.length > 30) delete next[keys[0]]
        noteImageUrls.value = next
      }
    } catch (e) { reportError(e, 'NoteManager:getNoteImage') }
    finally { noteImagePending.delete(name) }
  }
}
// 长文输入时 markdown 解析、全文统计、标题扫描都是 O(n)，逐次击键全量重算会拖慢手感；
// 三者统一读 200ms 防抖快照，编辑器本身仍直接跟 docContent 走。
const renderContent = ref(docContent.value)
const syncRenderContent = debounce((v: string) => { renderContent.value = v }, 200)
watch(docContent, v => syncRenderContent(v))
watch(selectedDocId, () => { noteImageUrls.value = {} })
// marked 的任务列表复选框默认带 disabled，禁用态不派发 click；去掉 disabled 才能点选回写。
function enableTaskCheckboxes(html: string): string {
  return html.replace(/<input\b[^>]*>/g, tag =>
    tag.includes('type="checkbox"') ? tag.replace(/\s+disabled(?:="")?(?=\s|>)/, '') : tag)
}
const previewHtml = computed(() => (renderContent.value
  ? resolveNoteImages(enableTaskCheckboxes(DOMPurify.sanitize(marked.parse(renderContent.value, { async: false }) as string)))
  : ''))
watch(previewHtml, () => { void loadMissingNoteImages() })

/** 三类目标统一的深链映射；复用 bridge 已有载荷，不另造导航机制。 */
function jumpToEntity(type: string, id: string): boolean {
  if (!id) return false
  if (type === 'note') { pendingOpenNoteId.value = id; navigate('notes'); return true }
  if (type === 'todo') { pendingOpenTodoId.value = id; navigate('todo'); return true }
  if (type === 'item') { navigateTo('workspace', 'item:' + id); return true }
  return false
}

/**
 * 预览里的 wiki 链接点击。v-html 生成的 DOM 绑不了 Vue 事件，只能在容器上
 * 做事件委托（与 AIPage.vue 代码块按钮同一套路）。data-wiki 存的是 [[ ]] 内的
 * 完整原文（含 note:/todo:/item: 前缀），正好是 ResolveWikiTarget 的入参。
 */
async function onPreviewClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  // 预览里的待办复选框：按第 N 个复选框对齐源码里第 N 条 `- [ ]`，
  // 直接改对应行并落盘（编辑器由 watch(docContent) 同步）。
  const cb = target?.closest?.('input[type="checkbox"]') as HTMLInputElement | null
  if (cb && previewRef.value?.contains(cb)) {
    const idx = Array.from(previewRef.value.querySelectorAll('input[type="checkbox"]')).indexOf(cb)
    const lines = docContent.value.split('\n')
    let seen = 0
    for (let i = 0; i < lines.length; i++) {
      const m = /^(\s*(?:[-*+]|\d+\.)\s+\[)([ xX])(\])/.exec(lines[i])
      if (!m) continue
      if (seen++ !== idx) continue
      lines[i] = m[1] + (m[2] === ' ' ? 'x' : ' ') + m[3] + lines[i].slice(m[0].length)
      docContent.value = lines.join('\n')
      void saveDoc()
      return
    }
    return
  }
  // 代码块右上角的「复制」：v-html 生成的节点绑不了 Vue 事件，同样走容器委托
  const copyBtn = target?.closest?.('[data-code-copy]') as HTMLElement | null
  if (copyBtn) {
    const code = copyBtn.closest('.md-code')?.querySelector('code')?.textContent ?? ''
    if (!code) return
    try {
      unwrap(await CopyText(code))
      toast.success(t('copied'))
    } catch (err) {
      reportError(err, 'NoteManagerPage.copyCode')
    }
    return
  }
  const a = target?.closest?.('a.qd-wiki') as HTMLElement | null
  if (!a) return
  const label = a.dataset.wiki || ''
  if (!label) return
  try {
    const target = unwrap<WikiTarget | null>(await ResolveWikiTarget(label))
    if (!target || !jumpToEntity(target.type, target.id)) {
      toast.error(t('wikiTargetNotFound'))
    }
  } catch (err) {
    reportError(err, 'NoteManagerPage.onPreviewClick')
  }
}

// 标签以逗号分隔输入，必须序列化成合法 JSON 数组。
//
// 早先版本手工拼 '["' + ... + '"]'：标签里一旦含引号或反斜杠就产出非法 JSON，
// 后端照样落库，之后 parseTagsS 解析失败又静默返回 []——用户写的标签全丢，
// 而且整个过程没有任何提示。交给 JSON.stringify 处理转义即可。
function buildTagsJSON(text: string): string {
  return JSON.stringify(text.split(',').map(x => x.trim()).filter(Boolean))
}

// 落盘当前文档（切文档/离开前调用）。先同步快照再 await，避免调用后被切换污染把内容存错文档。
// 失败按 R9 给 toast + 日志：flush 是显式落盘，失败必须让用户知道内容没存上。
async function flushPendingSave() {
  if (saveTimer) { clearTimeout(saveTimer); saveTimer = null }
  const id = selectedDocId.value
  if (!id) return
  const content = docContent.value
  try {
    const tagsJSON = buildTagsJSON(docTagsText.value)
    unwrap(await UpdateNoteDoc(id, content, tagsJSON))
    applyLocalDoc(id, content, tagsJSON)
  } catch (e) {
    logErr('NoteManager:flushPendingSave', e)
    saveStatus.value = 'failed'
    reportError(e, 'NoteManagerPage.flushPendingSave')
  }
}

/**
 * 批量打标签后只在本地同步 tags，不重拉整棵树。
 *
 * 正文保存走 applyLocalDoc（必须连 content 一起同步）；这里是批量动作，
 * 后端只改了 tags，不碰正文。不重拉树是因为 ListNotesTree 返回整库节点，
 * 大库下重排/重渲染整棵树会让滚动位置跳、输入卡顿。
 */
function applyLocalTags(id: string, tagsJSON: string) {
  for (const list of [nodes.value, allNodes.value]) {
    for (const n of list) if (n.id === id) n.tags = tagsJSON
  }
}

/**
 * 保存成功后同步本地树缓存里的正文 / 标签 / 时间。
 *
 * 树节点本身不带正文（ListNotesTree 已改成轻量字段），onDoc 是按 id 单取正文的；
 * 但本地缓存里保留一份最新正文仍有两处用处：重新打开同一篇时不必等一次 RPC，
 * 搜索结果的命中片段也拿它来渲染。以前这里只同步 tags + updatedAt，新建笔记
 * 保存成功后本地节点里的 content 仍是空串——切走再切回来时编辑器用空串覆盖，
 * 随后自动保存还会把空串写回 DB，显示异常就变成真正的内容丢失。
 *
 * 与 applyLocalTags 分开：批量打标签不改正文，那几处只动 tags 就够了。
 */
function applyLocalDoc(id: string, content: string, tagsJSON: string) {
  const stamp = new Date().toISOString()
  for (const list of [nodes.value, allNodes.value]) {
    const n = list.find(x => x.id === id)
    if (!n) continue
    n.content = content
    n.tags = tagsJSON
    n.updatedAt = stamp
  }
  // 「最近编辑」按后端 updatedAt 排序：本地快照虽改了时间，列表本身仍是旧顺序。
  // 两条保存路径（自动保存 / 显式保存）都走这里，落盘成功后静默重拉一次即可。
  void loadRecentEdited()
}

let docSwitchSeq = 0
async function onDoc(d: Note) {
  if (d.isFolder) return
  // 点当前已打开的文档：只强制落盘，不用树节点快照重置编辑器，
  // 否则防抖窗口内的输入会被旧 content 冲掉。
  if (d.id === selectedDocId.value) { await flushPendingSave(); return }
  const seq = ++docSwitchSeq
  await flushPendingSave() // 切文档前先落盘当前文档，避免防抖窗口内切换丢失内容
  // flush 是异步的，等待期间用户可能又点了另一篇；这次切换已过期，别覆盖新选择。
  if (seq !== docSwitchSeq) return
  aiOpen.value = false // 切走文档时关掉 AI 覆盖层：它贴在旧文档上，留着会写错地方
  savedCaret.value = -1
  if (saveStatus.value !== 'failed') saveStatus.value = 'idle'
  // 树里的 n 是 buildTree 浅拷出来的 TreeNode，可能还是保存前的旧快照；
  // 按 id 取本地最新节点，实在找不到（搜索子集）再退回传入对象。
  const fresh = nodes.value.find(x => x.id === d.id) ?? allNodes.value.find(x => x.id === d.id) ?? d
  // 树查询已经不带正文（5000 篇时整表 content 会把左栏拖住），正文改为按 id 单取。
  // 取失败绝不能继续切：编辑器会变成空白，随后任意一次自动保存就把空串写回库里，
  // 「打不开」会变成「内容没了」。留在当前文档并提示重试。
  let full: Note | null = null
  try {
    full = unwrap<Note | null>(await GetNoteDoc(fresh.id))
  } catch (e) {
    reportError(e, 'NoteManager:getDoc')
    return
  }
  if (seq !== docSwitchSeq) return
  selectedDocId.value = fresh.id
  docContent.value = full?.content ?? ''
  docTagsText.value = parseTagsS(full?.tags ?? fresh.tags).join(', ')
  // 展开祖先
  let cur = fresh.parentId
  const s = new Set(expanded.value)
  while (cur) {
    s.add(cur)
    const par = nodes.value.find(x => x.id === cur)
    cur = par?.parentId ?? ''
  }
  expanded.value = s
  // 修订历史贴着具体文档：切走后必须重载，否则列表还是上一篇的，
  // 点「恢复」会把旧正文写回旧文档，当前文档却提示「已恢复」。
  if (historyOpen.value) {
    historyPreview.value = null
    void loadRevisions()
  }
}
function onDocInput() {
  saveStatus.value = 'saving'
  if (saveTimer) clearTimeout(saveTimer)
  saveTimer = setTimeout(saveDoc, 800)
}

/**
 * 字数统计。
 *
 * 中英混排按「中文字数 + 英文单词数」算，这是中文写作工具的统一口径
 * （Word / 石墨 / 飞书都一样）：一个汉字算一个词，一串英文算一个词。
 * 字符数另算，用码点而不是 UTF-16 长度——否则 emoji 和生僻字会被算成 2 个。
 *
 * 单遍扫描：原来三条全文档正则（CJK / 英文词 / 换行 split）在每次输入时各跑一遍，
 * 长文档会放大成多次 O(n) + 三份匹配数组；现在一次遍历同时数完四项。
 */
const docStats = computed(() => {
  const s = renderContent.value || ''
  let chars = 0
  let cjk = 0
  let en = 0
  let lines = s ? 1 : 0
  let inWord = false
  for (const ch of s) {
    chars++
    const c = ch.codePointAt(0) ?? 0
    if (c === 0x0a) { lines++; inWord = false; continue }
    if ((c >= 0x3400 && c <= 0x4dbf) || (c >= 0x4e00 && c <= 0x9fff) || (c >= 0xf900 && c <= 0xfaff)) {
      cjk++
      inWord = false
      continue
    }
    const word = (c >= 0x30 && c <= 0x39) || (c >= 0x41 && c <= 0x5a) || (c >= 0x61 && c <= 0x7a)
      || c === 0x5f || c === 0x27 || c === 0x2d
    if (word) {
      if (!inWord) en++
      inWord = true
    } else {
      inWord = false
    }
  }
  return { chars, words: cjk + en, lines }
})

/**
 * 导出当前文档为 .md（纯文本导出，导出的是原文而不是渲染结果）。
 *
 * 头部写 YAML front-matter（title / tags / format）：不带元数据的话，
 * 单篇导出的文件再导入回来就只剩正文 —— 标题靠文件名（含转义与 .md 后缀），
 * 标签与 text 格式直接消失。值用 JSON.stringify 生成，JSON 是 YAML 1.2 的子集，
 * 引号与转义规则由它兜住（标题里有冒号、引号都不会破坏结构）。
 */
function exportDoc() {
  const doc = selectedDoc.value
  if (!doc) return
  const base = safeFileName(doc.name || doc.keyword || '', 'note')
  const tags = parseTagsS(buildTagsJSON(docTagsText.value))
  const meta = [
    '---',
    `title: ${JSON.stringify(doc.name || base)}`,
    `tags: ${JSON.stringify(tags)}`,
    `format: ${doc.format === 'text' ? 'text' : 'markdown'}`,
    '---',
    '',
  ].join('\n')
  downloadText(`${base}.md`, meta + docContent.value, 'text/markdown')
  toast.success(t('notesExported', { name: `${base}.md` }))
}

// 单篇导出 HTML / 打印为 PDF：复用已净化的预览 HTML（图片已还原为 dataURL），
// 套一份独立文档外壳，不依赖宿主样式与网络；打印走同源隐藏 iframe（邮件中心同款）。
const printFrame = ref<HTMLIFrameElement | null>(null)
function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
}
function buildNoteDocument(): string {
  const doc = selectedDoc.value
  if (!doc) return ''
  const title = escapeHtml(doc.name || 'Note')
  const tags = parseTagsS(docTagsText.value).map(escapeHtml)
  const meta = tags.length ? `<p class="meta">${tags.map(x => `<span>${x}</span>`).join('')}</p>` : ''
  return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>${title}</title>
<style>body{font:15px/1.7 system-ui,-apple-system,"Segoe UI",sans-serif;color:#1f2329;max-width:820px;margin:40px auto;padding:0 24px}h1{font-size:28px;border-bottom:1px solid #e5e7eb;padding-bottom:8px}h2{font-size:21px;margin-top:28px}h3{font-size:17px;margin-top:22px}img{max-width:100%}pre{background:#f5f6f8;padding:12px;border-radius:6px;overflow:auto}code{font-family:Consolas,monospace}:not(pre)>code{background:#f5f6f8;padding:2px 5px;border-radius:4px}blockquote{border-left:3px solid #d0d7de;margin:0;padding-left:14px;color:#57606a}table{border-collapse:collapse}td,th{border:1px solid #d0d7de;padding:6px 10px}.meta{display:flex;gap:8px;color:#57606a;font-size:13px}.meta span{background:#f0f2f5;padding:2px 8px;border-radius:4px}</style>
</head><body><h1>${title}</h1>${meta}<hr>${previewHtml.value}</body></html>`
}
function exportNoteHtml() {
  const doc = selectedDoc.value
  if (!doc) return
  const base = safeFileName(doc.name || doc.keyword || '', 'note')
  downloadText(`${base}.html`, buildNoteDocument(), 'text/html;charset=utf-8')
  toast.success(t('notesExported', { name: `${base}.html` }))
}
function printNote() {
  const fr = printFrame.value
  if (!fr || !selectedDoc.value) return
  fr.onload = () => { fr.contentWindow?.focus(); fr.contentWindow?.print() }
  fr.srcdoc = buildNoteDocument()
}

// ---- 批量导入 / 导出（整库）----
interface NoteExportItem { path: string; content: string; tags: string; format: string }
function dateStamp(): string {
  const d = new Date()
  return `${d.getFullYear()}${pad2(d.getMonth() + 1)}${pad2(d.getDate())}`
}
async function exportAll() {
  try {
    const list = unwrap<NoteExportItem[]>(await ExportNotes()) || []
    const blob = new Blob([JSON.stringify(list, null, 2)], { type: 'application/json;charset=utf-8' })
    downloadBlob(`quickdock-notes-${dateStamp()}.json`, blob)
    toast.success(t('notesExportDone', { count: list.length }))
  } catch (e) {
    reportError(e, 'NoteManager:exportAll')
  }
}
const importInput = ref<HTMLInputElement | null>(null)
function pickImportFile() { importInput.value?.click() }

/**
 * 解码导入文件。
 *
 * `file.text()` 恒按 UTF-8 解，GBK/GB18030 的 .md（Windows 记事本的老默认编码、
 * 大量中文 Markdown 教程文件）会静默变成一屏「锟斤拷」存进库里，原文件还看不出问题。
 * 所以自己读 ArrayBuffer：先剥 BOM，UTF-8 严格解码失败再按 GBK 试一次；
 * 两种都不成说明是 UTF-16 之外的非中文编码，直接告知转存，别把乱码写进笔记。
 * TextDecoder('gbk') 是浏览器内置能力（WebView2 支持），不引依赖。
 */
function decodeImportText(buf: ArrayBuffer): string {
  const bytes = new Uint8Array(buf)
  // BOM 优先级最高：UTF-16 文本按 UTF-8 解会失败，按 GBK 解**不会**失败但全是乱码。
  if (bytes.length >= 2 && bytes[0] === 0xff && bytes[1] === 0xfe) {
    return new TextDecoder('utf-16le').decode(bytes.subarray(2))
  }
  if (bytes.length >= 2 && bytes[0] === 0xfe && bytes[1] === 0xff) {
    return new TextDecoder('utf-16be').decode(bytes.subarray(2))
  }
  let start = 0
  if (bytes.length >= 3 && bytes[0] === 0xef && bytes[1] === 0xbb && bytes[2] === 0xbf) start = 3
  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(bytes.subarray(start))
  } catch { /* 不是合法 UTF-8，按 GBK 再试 */ }
  try {
    return new TextDecoder('gbk', { fatal: true }).decode(bytes.subarray(start))
  } catch {
    throw new Error(t('notesImportEncodingUnsupported'))
  }
}

/** 导入文件里到底有多少篇：JSON 备份按数组长度算，单篇 Markdown 恒为 1。 */
function countImportItems(text: string): number {
  if (!text.trimStart().startsWith('[')) return 1
  try {
    const arr = JSON.parse(text)
    return Array.isArray(arr) ? arr.length : 1
  } catch {
    return 1
  }
}

async function onImportFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  try {
    const text = decodeImportText(await file.arrayBuffer())
    const res = unwrap<{ created: number }>(await ImportNotes(text, '', file.name))
    const created = res?.created ?? 0
    // 后端 ImportNoteBatch 只回 created（绑定签名不变），覆盖数 = 总篇数 - 新建数：
    // 每个条目必然落在「新建」或「覆盖」之一，这个差值是准确的。
    const updated = Math.max(0, countImportItems(text) - created)
    toast.success(t('notesImportDoneDetail', { created, updated }))
    invalidateLinkTargets() // 批量导入的笔记也要立刻进互链候选
    await load()
  } catch (err) {
    reportError(err, 'NoteManager:importNotes')
  } finally {
    input.value = '' // 允许连续选同一个文件
  }
}

// 目录：从 markdown 源里抽 #/##/### 三级标题，纯前端、不依赖渲染结果。
// 长文档没有目录就得靠肉眼翻，对照着改结构时尤其难受。
// 目录与大纲共用这一次全文扫描（原来各扫一遍，输入时双倍开销）；大纲只多带行号。
const headings = computed<OutlineHeading[]>(() => {
  if (selectedDoc.value?.format === 'text') return []
  const out: OutlineHeading[] = []
  const lines = (renderContent.value || '').split('\n')
  for (let i = 0; i < lines.length; i++) {
    const m = /^(#{1,3})\s+(.+?)\s*#*\s*$/.exec(lines[i])
    if (m) out.push({ level: m[1].length, text: m[2].trim(), line: i + 1 })
  }
  return out
})
const tocItems = computed(() => headings.value.map(({ level, text, line }) => ({ level, text, line })))
const tocOpen = ref(false)

// ---- 关系图谱 / 块级大纲 ----
// 图谱是全局只读汇总视图，按约定挂回笔记页做 tab，不占侧栏导航；
// 大纲是编辑区右侧的第三个 flex 栏，与源码/预览并排，不遮挡内容。
const graphOpen = ref(false)
const outlineOpen = ref(false)
// 编辑器光标所在行（1-based），传给大纲做「当前标题」高亮；切文档/重建编辑器时归零。
const outlineActiveLine = ref(0)
interface OutlineHeading { level: number; text: string; line: number }
// 比 tocItems 多一个 1-based 行号：大纲要能把编辑器滚到该行并折叠该区段，
// 光有标题文本做不到（同名标题会跳错）。扫描与目录共用上面的 headings。
const outlineHeadings = computed<OutlineHeading[]>(() => headings.value)
function onOutlineJump(line: number) {
  docEditor?.revealLine(line)
  gotoHeading(line)
}
function onOutlineFold(line: number) { docEditor?.foldAt(line) }
function onOutlineUnfold(line: number) { docEditor?.unfoldAt(line) }
function onOutlineFoldAll() { docEditor?.foldAll() }
function onOutlineUnfoldAll() { docEditor?.unfoldAll() }
function onGraphOpenTarget(type: string, id: string, _label: string) {
  // 悬空目标（后端用 ~hash 伪 id）前端回传空 id，静默忽略，别跳到不存在的条目。
  if (!id) return
  graphOpen.value = false
  if (type === 'note') {
    const n = nodes.value.find(x => x.id === id)
    if (n) void onDoc(n)
  } else if (type === 'todo') {
    pendingOpenTodoId.value = id
    navigate('todo')
  } else {
    // 图谱实体只有 note/todo/item 三种（见后端 entity_link.go 的 validEntityType），
    // note/todo 已在上面分支处理，走到这里必是 item。WorkspacePage.parseLocate
    // 认的是 "scene|collection|item:原始id"，裸 id 会被当成无效目标静默忽略。
    navigateTo('workspace', 'item:' + id)
  }
}
function gotoHeading(line: number) {
  const preview = previewRef.value
  if (!preview) return
  // 按源码行号算出它是第几个标题，再定位对应的渲染节点；同名标题不再跳错。
  const ordinal = outlineHeadings.value.filter(h => h.line <= line).length
  const el = (Array.from(preview.querySelectorAll('h1,h2,h3')) as HTMLElement[])[ordinal - 1]
  if (el) {
    preview.scrollTo({ top: el.offsetTop - 8, behavior: 'smooth' })
    tocOpen.value = false
  }
}

// ---- 修订历史（覆盖层 tab，不卸载 CodeMirror）----
// 与「图谱」同级：作为覆盖层叠在编辑区上，编辑器宿主始终在 DOM 里，
// 切回文档时光标与撤销历史都还在（同 NoteGraphPanel 的挂法）。
//
// 列表 / 预览 / 恢复的状态与请求都在 useNoteHistory 里；这里只保留与「图谱」
// 互斥的那三个开关（它们要同时动 graphOpen），以及「恢复后怎么把新正文写回界面」
// ——节点树、编辑器内容、标签草稿都在本文件手里。
const {
  historyOpen, historyLoading, revisions, historyPreview,
  showRestoreConfirm, loadRevisions, previewRevision,
  askRestore, confirmRestore, revisionReasonLabel, revisionExcerpt,
} = useNoteHistory({
  selectedDocId,
  applyRestoredDoc: (d) => {
    const id = selectedDocId.value
    for (const list of [nodes.value, allNodes.value]) {
      const i = list.findIndex(n => n.id === id)
      if (i >= 0) list[i] = { ...list[i], ...d }
    }
    docContent.value = d.content || ''
    docTagsText.value = parseTagsS(d.tags).join(', ')
  },
})
const historyDiffMode = ref(false)
const historyDiff = computed(() => historyPreview.value
  ? noteUnifiedDiff(historyPreview.value.content, docContent.value)
  : '')
function closeOverlays() {
  graphOpen.value = false
  historyOpen.value = false
  historyPreview.value = null
  historyDiffMode.value = false
}
function openGraph() {
  historyOpen.value = false
  historyPreview.value = null
  historyDiffMode.value = false
  graphOpen.value = true
}
function openHistory() {
  graphOpen.value = false
  historyOpen.value = true
  historyPreview.value = null
  historyDiffMode.value = false
  void loadRevisions()
}

/** 搜索高亮切片：返回「命中段 / 普通段」交替的数组，模板里用 span 渲染。 */
function highlightParts(text: string, q: string): { s: string; hit: boolean }[] {
  const src = String(text || '')
  const needle = q.trim()
  if (!needle) return [{ s: src, hit: false }]
  // 不区分大小写的子串切分；正则元字符必须转义，否则搜 "a.b" 会被当通配符。
  const re = new RegExp(needle.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'gi')
  const out: { s: string; hit: boolean }[] = []
  let last = 0
  for (const m of src.matchAll(re)) {
    const at = m.index ?? 0
    if (at > last) out.push({ s: src.slice(last, at), hit: false })
    out.push({ s: m[0], hit: true })
    last = at + m[0].length
  }
  if (last < src.length) out.push({ s: src.slice(last), hit: false })
  return out.length ? out : [{ s: src, hit: false }]
}

/** 高亮切片缓存：只在 flatResults / searchQuery 变化时对每行重算一次。
 *  原来是模板 v-for 里直接调 highlightParts(...)，每次渲染全列表重跑正则。 */
const rowHighlightCache = computed(() => {
  const m = new Map<string, { s: string; hit: boolean }[]>()
  const q = searchQuery.value
  for (const n of flatResults.value) {
    const text = n.name || n.keyword || ''
    if (!m.has(text)) m.set(text, highlightParts(text, q))
  }
  return m
})

function rowHighlight(n: { name?: string; keyword?: string }) {
  const text = n.name || n.keyword || ''
  return rowHighlightCache.value.get(text) ?? highlightParts(text, searchQuery.value)
}

/**
 * 正文命中片段：把 content 压平换行后，围绕查询词截约 100 个 Unicode 码点
 * （rune 安全用 Array.from 切片，中文/emoji 都不会被从中间劈开），命中词照样高亮。
 * 文件夹、空正文、以及没有查询词（纯标签筛选）时返回空数组，不显示这一行。
 */
function snippetParts(content: string, q: string): { s: string; hit: boolean }[] {
  const flat = String(content || '').replace(/[\r\n\t]+/g, ' ').replace(/\s+/g, ' ').trim()
  if (!flat) return []
  const chars = Array.from(flat)
  const needle = q.trim()
  let start = 0
  if (needle) {
    const at = flat.toLowerCase().indexOf(needle.toLowerCase())
    if (at >= 0) start = Math.max(0, Array.from(flat.slice(0, at)).length - 30)
  }
  const parts = highlightParts(chars.slice(start, start + 100).join(''), needle)
  if (start > 0) parts.unshift({ s: '…', hit: false })
  if (start + 100 < chars.length) parts.push({ s: '…', hit: false })
  return parts
}

/** 片段缓存：只在 flatResults / searchQuery 变化时对每行算一次，避免模板里重复跑正则。 */
const rowSnippetCache = computed(() => {
  const m = new Map<string, { s: string; hit: boolean }[]>()
  const q = searchQuery.value
  if (!q.trim()) return m
  for (const n of flatResults.value) {
    if (n.isFolder) continue
    const p = snippetParts(n.content || '', q)
    if (p.length) m.set(n.id, p)
  }
  return m
})
function rowSnippet(n: { id: string }) { return rowSnippetCache.value.get(n.id) ?? [] }

// 预览区与编辑区的滚动联动。
//
// 两栏独立滚动时，左边改到第 40 行、右边还停在第 3 行，对照修改完全没法用。
// 按比例同步而不是逐行量化：markdown 渲染后行高不等（标题/代码块/图片），
// 换算成行号必然错位，按滚动百分比对齐至少始终「看到大致同一段」。
let syncing = false
function syncScroll(from: 'input' | 'preview') {
  // 防止 A→B→A 的回环：由对方事件引起的设置不再反向触发。
  if (syncing) return
  // 输入侧的滚动容器是 CodeMirror 的 .cm-scroller（不再是 textarea）
  const input = docEditor?.scrollEl() ?? null
  const preview = previewRef.value
  if (!input || !preview) return
  const src = from === 'input' ? input : preview
  const dst = from === 'input' ? preview : input
  const srcMax = src.scrollHeight - src.clientHeight
  const dstMax = dst.scrollHeight - dst.clientHeight
  if (srcMax <= 0 || dstMax <= 0) return
  syncing = true
  dst.scrollTop = (src.scrollTop / srcMax) * dstMax
  // 下一帧再解锁：scrollTop 赋值触发的 scroll 事件是异步派发的。
  requestAnimationFrame(() => { syncing = false })
}
async function saveDoc() {
  if (!selectedDocId.value) return
  const id = selectedDocId.value
  // 先快照：await 期间用户可能已经切到另一篇或继续输入，
  // 之后再读 docContent.value 会把别篇的正文写到这篇上。
  const content = docContent.value
  const tagsJSON = buildTagsJSON(docTagsText.value)
  saveStatus.value = 'saving'
  try {
    unwrap(await UpdateNoteDoc(id, content, tagsJSON))
    applyLocalDoc(id, content, tagsJSON)
    // 异步保存回来时若已切走，别把「已保存」贴到新文档头上。
    if (selectedDocId.value !== id) return
    saveStatus.value = 'saved'
    if (savedResetTimer) clearTimeout(savedResetTimer)
    savedResetTimer = setTimeout(() => { if (saveStatus.value === 'saved') saveStatus.value = 'idle' }, 2000)
  } catch (e) {
    logErr('NoteManager:saveDoc', e)
    if (selectedDocId.value === id) saveStatus.value = 'failed'
    reportError(e, 'NoteManagerPage.saveDoc')
  }
}
async function copyDoc() {
  if (!docContent.value) return
  try {
    unwrap(await CopyText(docContent.value))
    toast.success(t('copied'))
  } catch (e) {
    reportError(e, 'NoteManagerPage.copyDoc')
  }
}

// ---- 页内 AI ----
//
// AskAI 后端对任意文本都可用（services/note/ai.go，流式 + 4 个动作），
// 但此前唯一入口是快捷笔记浮窗里的 NoteAiPanel —— 在管理器里写长文时反而没有。
// 这里补一个：选中有内容就问选区，没选就问整篇。
const aiOpen = ref(false)
const aiText = ref('')
/** 打开面板前记下的光标位置；-1 = 当时没有焦点，写回时改为追加到末尾。 */
const savedCaret = ref(-1)
const previewRef = ref<HTMLElement | null>(null)

// —— 正文编辑器（CodeMirror） ——
//
// 原来这里是两个 v-model 的 textarea。换 CM 的收益不只是高亮：撤销历史、
// 行内查找、括号匹配这些都是白送的，markdown 源里的标题/列表/代码块也有了
// 视觉结构——一屏里能看出文章骨架，对写长文比纯文本强得多。
//
// 唯一要显式开的是**软换行**（lineWrapping）：CM 默认不折行，手抄 textarea 的
// 默认行为是折行的，不开的话一段中文会变成一条横向长龙。
const docEditorHost = ref<HTMLElement | null>(null)
// CM 走动态 import，加载失败时给一条可见提示，别让用户对着空白猜是不是样式坏了
const editorError = ref('')
let docEditor: CodeEditorHandle | null = null
let docEditorGen = 0
let offDocScroll: (() => void) | null = null

async function mountDocEditor() {
  editorError.value = ''
  outlineActiveLine.value = 0
  const gen = ++docEditorGen
  // 先拆旧的：切文档/切格式都走这里，旧实例的滚动监听要一起摘掉
  offDocScroll?.()
  offDocScroll = null
  docEditor?.destroy()
  docEditor = null

  const host = docEditorHost.value
  if (!host) return
  const isText = selectedDoc.value?.format === 'text'
  try {
    const h = await createCodeEditor(host, {
      value: docContent.value,
      // 文件名只用于选语言：.md 出 markdown 高亮，纯文本笔记不给语言包
      filename: isText ? 'note.txt' : 'note.md',
      fontSize: '13px',
      lineWrapping: true,
      placeholder: isText ? t('notesTextPh') : t('notesMarkdownPh'),
      // 写作场景 Tab 应该能移出输入框，而不是吃进缩进
      tabIndent: false,
      // 只有 markdown 开标题折叠：大纲侧栏的 foldAt/foldAll 依赖这个扩展。
      // 其它编辑器使用者（NotePanel / 文件编辑器）不传，行为不变。
      fold: !isText,
      onChange: (v) => {
        if (v === docContent.value) return
        docContent.value = v
        onDocInput()
      },
      // 光标行 → 大纲当前标题高亮。只在 MD 折叠开启时才有大纲，text 格式不传也无副作用。
      onSelectionChange: (line) => { outlineActiveLine.value = line },
      onSave: () => { void flushPendingSave() },
    })
    // await 期间用户可能已经切到另一篇：这次的实例直接丢掉，别挂错文档
    if (gen !== docEditorGen) { h.destroy(); return }
    docEditor = h
    offDocScroll = h.onScroll(() => syncScroll('input'))
    h.focus()
  } catch (e) {
    logErr('NoteManager:editor', e)
    editorError.value = e instanceof Error ? e.message : String(e)
  }
}

/** 粘贴图片：canvas 等比压到最长边 1600px、JPEG 0.82 转 dataURL，
 *  再交给后端按 sha256 去重落盘，正文只插相对路径。 */
function imageToDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const url = URL.createObjectURL(file)
    const img = new Image()
    img.onload = () => {
      try {
        const max = 1600
        const scale = Math.min(1, max / Math.max(img.naturalWidth, img.naturalHeight))
        const w = Math.max(1, Math.round(img.naturalWidth * scale))
        const h = Math.max(1, Math.round(img.naturalHeight * scale))
        const canvas = document.createElement('canvas')
        canvas.width = w
        canvas.height = h
        const ctx = canvas.getContext('2d')
        if (!ctx) throw new Error('canvas context unavailable')
        ctx.drawImage(img, 0, 0, w, h)
        resolve(canvas.toDataURL('image/jpeg', 0.82))
      } catch (err) { reject(err) } finally { URL.revokeObjectURL(url) }
    }
    img.onerror = () => { URL.revokeObjectURL(url); reject(new Error('image decode failed')) }
    img.src = url
  })
}
async function insertPastedImage(file: File) {
  try {
    const dataUrl = await imageToDataUrl(file)
    const rel = unwrap<string>(await SaveNoteImage(dataUrl))
    if (rel) docEditor?.insertAtCursor(`![图片](${rel})`)
  } catch (err) {
    reportError(err, 'NoteManager:pasteImage', { fallback: t('notesImagePasteFailed') })
  }
}
// 宿主 DOM 上捕获阶段监听：只拦带 image 文件的 paste，其余交给 CodeMirror 自己处理。
function onEditorPaste(e: ClipboardEvent) {
  if (!docEditor) return
  const items = e.clipboardData?.items
  if (!items) return
  const file = Array.from(items)
    .find(it => it.kind === 'file' && it.type.startsWith('image/'))
    ?.getAsFile()
  if (!file) return
  e.preventDefault()
  e.stopPropagation()
  void insertPastedImage(file)
}

// 切文档 / 切格式 → 重建实例。重建而不是 setValue：否则 Ctrl+Z 会退回上一篇的内容。
watch(
  () => [selectedDocId.value, selectedDoc.value?.format ?? ''] as const,
  async () => {
    await nextTick()
    void mountDocEditor()
  },
  { immediate: true },
)

// 外部改内容（AI 写回、新建文档、格式化）→ 同步进编辑器。
// 自身击键引起的变更会在这里撞上「内容相同直接 return」，不会打架。
watch(docContent, (v) => { docEditor?.setValue(v) })

function openAi() {
  if (!selectedDoc.value || selectedDoc.value.isFolder) return
  // CM 的选区存在 state 里，面板抢走焦点也不会丢——不像 textarea 失焦就归 0
  const sel = docEditor?.getSelection() ?? null
  savedCaret.value = sel ? sel.from : -1
  const selected = sel?.text ?? ''
  aiText.value = selected.trim() ? selected : docContent.value
  aiOpen.value = true
}

// 在笔记内查找：复用编辑器自带的查找栏（Ctrl+F 同款），给一个可见按钮入口。
function findInDoc() { docEditor?.openFind() }

// —— 轻量 markdown 工具条 ——
//
// 只做「把选区包一层标记 / 在光标处插一段骨架」，不引入富文本编辑器：
// 正文仍是纯 markdown 源，预览、导出、双链、AI 写回这些既有链路一个都不用改。
// 目标是省掉「手打 ** 和 ``` 」这一步，而不是把编辑器变成 Word。
//
// insertAtCursor 的语义是「替换选区」，所以选中文字点加粗会包住原文，
// 没选中则插入一段占位符——比只插两个星号、让光标卡在标记中间更省事。
type MdAction = 'heading' | 'bold' | 'list' | 'table' | 'code'

function applyMarkdown(action: MdAction) {
  const ed = docEditor
  if (!ed) return
  // 预览视图下编辑器是隐藏的，插入看不见也收不到焦点：先切到分屏
  if (noteView.value === 'preview') setNoteView('split')
  const sel = ed.getSelection()
  const text = sel.text
  switch (action) {
    case 'heading':
      ed.insertAtCursor(text ? `## ${text}` : '## ')
      break
    case 'bold':
      ed.insertAtCursor(text ? `**${text}**` : `**${t('notesMdBoldPh')}**`)
      break
    case 'list':
      // 多行选区逐行加 "- "：先清掉行首已有的列表标记，避免出现 "- - 项目"
      ed.insertAtCursor(
        text
          ? text.split('\n').map(l => `- ${l.replace(/^\s*(?:[-*+]|\d+\.)\s+/, '')}`).join('\n')
          : '- ',
      )
      break
    case 'table':
      ed.insertAtCursor('| A | B |\n| --- | --- |\n|  |  |')
      break
    case 'code':
      ed.insertAtCursor(text ? '```\n' + text + '\n```' : '```\n\n```')
      break
  }
  ed.focus()
}

// 选中段落 → 待办 / 另存为。CM 的选区存在 state 里，点工具条按钮丢了焦点也能取到
// （见 openAi 的注释）；共享层自己按首行生成标题，这里只取正文。
function currentSelection(): string {
  return (docEditor?.getSelection()?.text || '').trim()
}
function selToTodo() {
  const text = currentSelection()
  if (!text) return
  void sa.saveToTodo({ content: text })
}
function selSaveAs(e: MouseEvent) {
  const text = currentSelection()
  if (!text) return
  sa.open(
    { text, source: 'note', sourceMeta: { label: text.split('\n')[0]?.slice(0, 40) } },
    { x: e.clientX, y: e.clientY },
  )
}

function onAiWriteBack(text: string, mode: 'insert' | 'replace' | 'append') {
  if (mode === 'replace') {
    docContent.value = text
  } else if (mode === 'append') {
    docContent.value = docContent.value.trim()
      ? docContent.value.replace(/\s*$/, '') + '\n\n' + text
      : text
  } else if (savedCaret.value >= 0) {
    const pos = savedCaret.value
    docContent.value = docContent.value.slice(0, pos) + text + docContent.value.slice(pos)
  } else {
    // 打开面板时编辑区没焦点（可能刚点完树里的另一篇）→ 追加，别猜位置
    docContent.value = docContent.value.trim()
      ? docContent.value.replace(/\s*$/, '') + '\n\n' + text
      : text
  }
  aiOpen.value = false
  savedCaret.value = -1
  void saveDoc()
  toast.success(t('noteAiWrittenBack'))
}
// ---- 编辑器工具条：插入 wiki 链接 ----
// 只负责把 `[[type:标题]]` 插到当前光标处；关联表由后端保存正文时自行扫描重建，
// 前端绝不写关联表。候选复用 ListLinkTargets，与 EntityLinkPicker 同一份数据。
const showWikiPicker = ref(false)
const wikiQuery = ref('')
const wikiTargets = ref<LinkTargetGroups>({ notes: [], todos: [], items: [] })
// 与 EntityLinkPicker 同一套两级逻辑：三类候选平铺时每行都要重复「笔记」前缀，
// 标题被挤到右边，条目一多只能逐行比对。先按类型收窄，再在类型内搜索。
const wikiActiveType = ref<'all' | EntityType>('all')
const wikiTypeTabs = computed(() => {
  const n = {
    note: wikiTargets.value.notes?.length || 0,
    todo: wikiTargets.value.todos?.length || 0,
    item: wikiTargets.value.items?.length || 0,
  }
  return [
    { key: 'all' as const, label: t('linkTypeAll'), n: n.note + n.todo + n.item },
    { key: 'note' as EntityType, label: t('linkTypeNote'), n: n.note },
    { key: 'todo' as EntityType, label: t('linkTypeTodo'), n: n.todo },
    { key: 'item' as EntityType, label: t('linkTypeItem'), n: n.item },
  ].filter(x => x.key === 'all' || x.n > 0)
})
type WikiCand = { type: EntityType; id: string; label: string; hint?: string }

// 服务端候选搜索：本地候选被 LIMIT 截断后，靠它兜住「有这篇却搜不到」。
// 与 EntityLinkPicker 同一套策略：防抖 250ms，只补不替，失败静默。
const wikiRemoteHits = ref<WikiCand[]>([])
let wikiSearchSeq = 0

async function runWikiRemoteSearch() {
  const kw = wikiQuery.value.trim()
  if (!kw) { wikiRemoteHits.value = []; return }
  const seq = ++wikiSearchSeq
  try {
    const typ = wikiActiveType.value === 'all' ? '' : wikiActiveType.value
    const res = unwrap<LinkTargetGroups>(await SearchLinkTargets(kw, typ, 50))
    if (seq !== wikiSearchSeq) return
    wikiRemoteHits.value = [
      ...(res?.notes || []).map(x => ({ ...x, type: 'note' as EntityType })),
      ...(res?.todos || []).map(x => ({ ...x, type: 'todo' as EntityType })),
      ...(res?.items || []).map(x => ({ ...x, type: 'item' as EntityType })),
    ]
  } catch {
    // 补齐手段失败不影响本地结果
  }
}

// 250ms 输入防抖：每敲一个字都会打一次服务端 LIKE。
const scheduledWikiSearch = debounce(() => { void runWikiRemoteSearch() }, 250)

function scheduleWikiRemoteSearch() {
  // 清空输入立刻撤掉旧结果，不等防抖到点——否则列表还挂着上一次的关键词命中。
  if (!wikiQuery.value.trim()) {
    scheduledWikiSearch.cancel()
    wikiRemoteHits.value = []
    return
  }
  scheduledWikiSearch()
}

watch(wikiQuery, scheduleWikiRemoteSearch)
watch(wikiActiveType, () => {
  wikiRemoteHits.value = []
  if (wikiQuery.value.trim()) scheduleWikiRemoteSearch()
})

const wikiCandidates = computed(() => {
  const all: WikiCand[] = [
    ...(wikiTargets.value.notes || []).map(x => ({ ...x, type: 'note' as EntityType })),
    ...(wikiTargets.value.todos || []).map(x => ({ ...x, type: 'todo' as EntityType })),
    ...(wikiTargets.value.items || []).map(x => ({ ...x, type: 'item' as EntityType })),
  ]
  const scoped = wikiActiveType.value === 'all' ? all : all.filter(c => c.type === wikiActiveType.value)
  const local = scoped.filter(c => matchesTextOrPinyin([c.label], wikiQuery.value, 'wiki:' + c.type + ':' + c.id))
  if (!wikiQuery.value.trim() || !wikiRemoteHits.value.length) return local
  const seen = new Set(local.map(c => c.type + ':' + c.id))
  const extra = wikiRemoteHits.value.filter(c =>
    (wikiActiveType.value === 'all' || c.type === wikiActiveType.value) && !seen.has(c.type + ':' + c.id),
  )
  return [...local, ...extra]
})
function linkTypeLabel(type: string): string {
  if (type === 'note') return t('linkTypeNote')
  if (type === 'todo') return t('linkTypeTodo')
  if (type === 'item') return t('linkTypeItem')
  return type
}
// 点外部关闭：原先只有再点一次工具条上的链接按钮才收起，在正文里点一下、
// 或去点旁边别的按钮时浮层会一直挂着，挡住正文。
const wikiPopEl = ref<HTMLElement | null>(null)
const wikiBtnEl = ref<HTMLElement | null>(null)
function onWikiDocDown(e: MouseEvent) {
  if (!showWikiPicker.value) return
  const target = e.target as Node | null
  if (!target) return
  // 按钮自身的开合交给 @click 的 toggle，这里必须放过去，
  // 否则 mousedown 先关掉、紧接着 click 又打开，看起来像没反应。
  if (wikiPopEl.value?.contains(target) || wikiBtnEl.value?.contains(target)) return
  showWikiPicker.value = false
}

async function openWikiPicker() {
  showWikiPicker.value = !showWikiPicker.value
  if (!showWikiPicker.value) return
  try {
    wikiTargets.value = unwrap<LinkTargetGroups>(await ListLinkTargets()) || { notes: [], todos: [], items: [] }
    // 只有一类有候选时不必留「全部」档，直接落到该类型，少一次点击。
    const rest = wikiTypeTabs.value.filter(x => x.key !== 'all')
    wikiActiveType.value = rest.length === 1 ? (rest[0].key as EntityType) : 'all'
    wikiRemoteHits.value = []
    if (wikiQuery.value.trim()) scheduleWikiRemoteSearch()
  } catch (e) {
    reportError(e, 'NoteManagerPage.openWikiPicker')
  }
}
function insertWiki(c: { type: EntityType; label: string }) {
  // 带类型前缀，避免同名笔记/待办/条目让 ResolveWikiTarget 歧义。
  const text = '[[' + c.type + ':' + c.label + ']]'
  const sel = docEditor?.getSelection() ?? null
  const from = sel ? sel.from : docContent.value.length
  const to = sel ? sel.to : from
  docContent.value = docContent.value.slice(0, from) + text + docContent.value.slice(to)
  // watch(docContent) 会把新内容同步进 CM；这里只额外落一次盘并收起浮层。
  showWikiPicker.value = false
  wikiQuery.value = ''
  wikiRemoteHits.value = []
  void saveDoc()
  docEditor?.focus()
}

// ---- Markdown 语法速查浮层 ----
// 挂在工具条 ? 按钮上：hover 显示、点击固定、Esc / 点外部关闭。
// 语法样例是符号本身（不属于自然语言，按 CheatSheetModal 的惯例走数据不走 i18n），
// 只有右侧说明文字走 i18n key。
interface MdHelpRow { sample: string; descKey: string; insert?: string }
const MD_HELP_GROUPS: { titleKey: string; rows: MdHelpRow[] }[] = [
  {
    titleKey: 'mdHelpBasic',
    rows: [
      { sample: '# 标题', descKey: 'mdHelpHeading' },
      { sample: '**粗体**', descKey: 'mdHelpBold' },
      { sample: '*斜体*', descKey: 'mdHelpItalic' },
      { sample: '~~删除线~~', descKey: 'mdHelpStrike' },
      { sample: '`行内代码`', descKey: 'mdHelpInlineCode' },
      { sample: '> 引用', descKey: 'mdHelpQuote' },
    ],
  },
  {
    titleKey: 'mdHelpList',
    rows: [
      { sample: '- 列表项', descKey: 'mdHelpUl' },
      { sample: '1. 列表项', descKey: 'mdHelpOl' },
      { sample: '- [ ] 待办', descKey: 'mdHelpTask' },
    ],
  },
  {
    titleKey: 'mdHelpMedia',
    rows: [
      // 以下四行展示用简短样例，插入用可直接看到效果的完整示例数据（insert 覆盖 sample）。
      { sample: '[文字](链接)', descKey: 'mdHelpLink', insert: '[示例链接](https://example.com)' },
      { sample: '![说明](图片)', descKey: 'mdHelpImage', insert: '![示例图片](https://example.com/pic.png)' },
      { sample: '| 列1 | 列2 |', descKey: 'mdHelpTable', insert: '| 列1 | 列2 |\n| --- | --- |\n| 内容A | 内容B |' },
      { sample: '```js … ```', descKey: 'mdHelpCodeBlock', insert: '```js\nconsole.log("Hello")\n```' },
    ],
  },
  {
    titleKey: 'mdHelpAdvanced',
    rows: [
      { sample: '[[笔记名]]', descKey: 'mdHelpWiki' },
      { sample: '$x^2$', descKey: 'mdHelpMath' },
      { sample: '---', descKey: 'mdHelpDivider' },
    ],
  },
]
const mdHelpOpen = ref(false)
const mdHelpPinned = ref(false)
let mdHelpTimer: ReturnType<typeof setTimeout> | null = null
const mdHelpWrapEl = ref<HTMLElement | null>(null)
// 编辑器头部低频操作（导出 / wiki / 语法速查）收进「更多」溢出菜单；
// 没有现成的「更多操作」文案 key，标题用已有 key 拼出具体条目，不新增字典。
const moreWrapEl = ref<HTMLElement | null>(null)
const moreMenuTitle = computed(() => [t('notesExportMd'), t('wikiInsertLink'), t('mdHelpTitle')].join(' / '))

function cancelMdHelpClose() {
  if (mdHelpTimer) { clearTimeout(mdHelpTimer); mdHelpTimer = null }
}
function openMdHelp() {
  cancelMdHelpClose()
  mdHelpOpen.value = true
}
// 延迟关闭：鼠标从按钮穿过几像素间隙移到浮层时，pointerleave 会先触发；
// 给一点时间让浮层的 pointerenter 取消关闭，否则浮层一碰就闪退。
function scheduleMdHelpClose() {
  if (mdHelpPinned.value) return
  cancelMdHelpClose()
  mdHelpTimer = setTimeout(() => { mdHelpOpen.value = false; mdHelpTimer = null }, 180)
}
function clickMdHelp() {
  cancelMdHelpClose()
  if (mdHelpOpen.value && mdHelpPinned.value) {
    mdHelpOpen.value = false
    mdHelpPinned.value = false
  } else {
    mdHelpOpen.value = true
    mdHelpPinned.value = true
  }
}
function closeMdHelp() {
  cancelMdHelpClose()
  mdHelpOpen.value = false
  mdHelpPinned.value = false
}
function onMdHelpDocDown(e: MouseEvent) {
  if (!mdHelpOpen.value) return
  const target = e.target as Node | null
  if (target && (mdHelpWrapEl.value?.contains(target) || moreWrapEl.value?.contains(target))) return
  closeMdHelp()
}
function onMdHelpKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && mdHelpOpen.value) {
    e.stopPropagation()
    closeMdHelp()
  }
}
// 点击语法样例：把示例文本插到正文光标处。sample 是带占位的示例数据（如「# 标题」
// 「**粗体**」），少数需要完整结构才生效的（表格/代码块/链接）在 insert 字段里给
// 可直接看到效果的完整示例并覆盖 sample。插入后用户再改占位文字即可。
// insertAtCursor 走 CM dispatch → onChange → docContent → 800ms 防抖落盘，
// 与图片粘贴写回同一条链路，不另开后端接口。
function insertMdSample(sample: string) {
  if (!docEditor) {
    // 编辑器尚未挂载（动态 import 中/失败）：降级为追加到文末，不让点击落空
    docContent.value = docContent.value.trim()
      ? docContent.value.replace(/\s*$/, '') + '\n' + sample
      : sample
    closeMdHelp()
    void saveDoc()
    return
  }
  docEditor.insertAtCursor(sample)
  closeMdHelp()
  void saveDoc()
}

async function renameCurrent() {
  if (!selectedDoc.value) return
  try {
    unwrap(await RenameNoteNode(selectedDoc.value.id, selectedDoc.value.name))
    await load()
  } catch (e) {
    reportError(e, 'NoteManagerPage.renameCurrent')
    // 行内改名是直接 v-model 到树节点的（乐观更新），失败必须重读一次把名字还原，
    // 否则树和标题一直显示一个没落库的新名字，用户以为已经改好了。
    await load()
  }
}

// 笔记语音输入：转写文本插入当前文档光标处；Mic 状态机与快捷笔记、环境管理测试区共享。
const {
  sttReady: voiceSTTReady,
  recording: voiceRecording,
  transcribing: voiceTranscribing,
  seconds: voiceSeconds,
  liveText: voiceLiveText,
  toggleRecord: toggleVoiceRecord,
  cancelRecord: cancelVoiceRecord,
} = useVoiceInput()
let voiceStartedHere = false
function onNoteVoiceTranscript(text: string) {
  docEditor?.insertAtCursor(text)
}
async function toggleNoteVoice() {
  if (!voiceSTTReady.value) {
    toast.error(t('noteVoiceNotReady'))
    return
  }
  voiceStartedHere = !voiceRecording.value
  await toggleVoiceRecord(onNoteVoiceTranscript)
  if (!voiceRecording.value && !voiceTranscribing.value) voiceStartedHere = false
}
function cancelNoteVoice() {
  voiceStartedHere = false
  void cancelVoiceRecord()
}
watch(selectedDoc, () => {
  if (voiceStartedHere && voiceRecording.value) cancelNoteVoice()
})

let firstLoadDone = false
onMounted(async () => {
  void useVoiceInput().initVoiceInput()
  loadTreePrefs(); loadNoteView()
  // 窄窗断点只影响布局偏好，不落盘（离开窄窗恢复用户原来的树/大纲状态）。
  if (typeof window.matchMedia === 'function') {
    narrowMq = window.matchMedia('(max-width: 900px)')
    narrowMq.addEventListener('change', onNarrowMq)
    applyNarrow(narrowMq.matches)
  }
  // 「最近笔记」深链监听常驻（KeepAlive 组件只挂载一次）
  offPaletteLocate = Events.On('palette:locate', onPaletteLocate)
  offNoteChanged = Events.On('note:changed', () => { if (firstLoadDone) void load(true) })
  docEditorHost.value?.addEventListener('paste', onEditorPaste, true)
  document.addEventListener('mousedown', onWikiDocDown, true)
  document.addEventListener('mousedown', onMdHelpDocDown, true)
  document.addEventListener('mousedown', onTagDocDown, true)
  document.addEventListener('keydown', onMdHelpKeydown, true)
  // 先等树加载完再消费「新建笔记」请求：并发的两次 load 谁后回谁生效，
  // 先建后载会把刚建的那条从树上盖掉（详情已开、树里找不到）。
  await load()
  firstLoadDone = true
  consumeCreateNote()
})
onBeforeUnmount(() => {
  if (voiceStartedHere && voiceRecording.value) cancelNoteVoice()
  narrowMq?.removeEventListener('change', onNarrowMq)
  offPaletteLocate?.()
  offNoteChanged?.()
  docEditorHost.value?.removeEventListener('paste', onEditorPaste, true)
  document.removeEventListener('mousedown', onWikiDocDown, true)
  document.removeEventListener('mousedown', onMdHelpDocDown, true)
  document.removeEventListener('mousedown', onTagDocDown, true)
  document.removeEventListener('keydown', onMdHelpKeydown, true)
  cancelMdHelpClose()
  // 搜索防抖的尾巴要一起掐掉：卸载后 250ms 内若还触发一次 doSearch，
  // 会白打一趟后端 LIKE + 全量拼音扫描。
  runSearch.cancel()
  scheduledWikiSearch.cancel()
  syncRenderContent.cancel()
  if (undoTimer) clearTimeout(undoTimer)
  if (savedResetTimer) clearTimeout(savedResetTimer)
  void flushPendingSave()
  offDocScroll?.()
  docEditor?.destroy()
  docEditor = null
})

// 命令面板导航到本页后再写入 pendingOpenNoteId 的场景：load 完成后补开
watch(pendingOpenNoteId, (id) => {
  if (id && nodes.value.length) {
    const n = nodes.value.find(x => x.id === id)
    if (n) onDoc(n)
    pendingOpenNoteId.value = ''
  }
})

// 总览「新建笔记」快捷动作：标志在切页前写好，这里消费即清。
// 与 pendingCreateTodo 同一套口径；已挂载时走 watch，首次从总览跳过来靠 onMounted。
function consumeCreateNote() {
  if (!pendingCreateNote.value) return
  pendingCreateNote.value = false
  void newDocAt('')
}
watch(pendingCreateNote, consumeCreateNote)

// 命令面板「最近笔记」深链：浮窗广播 palette:locate(target='recent-edited')，
// 主窗口标记待定位；本页在 KeepAlive 白名单里、组件常驻，故在 onMounted 注册一次，
// 再用 watch + onActivated 保证切回本页（DOM 重新可见）后才滚动/高亮新分组。
const recentEditedBlockRef = ref<HTMLElement | null>(null)
const recentEditedFlash = ref(false)
const pendingRecentLocate = ref(false)
let offPaletteLocate: (() => void) | null = null
// 回收站恢复笔记后广播 note:changed（见 RecycleBinPage）：本页常驻，静默刷新即可。
let offNoteChanged: (() => void) | null = null
function onPaletteLocate(ev: unknown) {
  if (window.location.hash) return // 事件广播到所有窗口，独立窗口忽略
  const p = eventData<{ target?: string }>(ev)
  if (p?.target === 'recent-edited') pendingRecentLocate.value = true
}
async function locateRecentEdited() {
  await nextTick()
  const el = recentEditedBlockRef.value
  // KeepAlive 停用时 DOM 被移到脱离文档的容器，isConnected 为 false：
  // 留着 pending，等 onActivated 真正切回本页再定位，别让这次深链白丢。
  if (!el || !el.isConnected) return
  pendingRecentLocate.value = false
  recentEditedFlash.value = true
  el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  setTimeout(() => { recentEditedFlash.value = false }, 1600)
}
watch(pendingRecentLocate, (v) => { if (v) void locateRecentEdited() })
onActivated(() => {
  // 保活页切走期间可能在别处改过笔记（含回收站恢复）：回来静默重拉整棵树。
  // 首次挂载后的第一次激活跳过，onMounted 已经 load 过，避免重复请求。
  // load 不传 silent 时会闪空态，这里只保留旧树直到响应回来。
  if (firstLoadDone) {
    if (searchQuery.value.trim()) void doSearch()
    else void load(true)
  }
  if (pendingRecentLocate.value) void locateRecentEdited()
})
</script>

<template>
  <div class="notes-page">
    <input ref="importInput" type="file" class="ns-file-input" accept=".json,.md,.markdown,text/markdown,text/plain" @change="onImportFile" />
    <iframe ref="printFrame" class="ne-print-frame" title="note-print" />
    <!-- 顶部 -->
    <PageHeader class="is-tight">
      <template #titles>
        <h2 class="qd-page-title">{{ t('notesTitle') }}</h2>
        <span class="qd-page-sub">{{ t('notesSubtitle') }}</span>
      </template>
      <div class="qd-page-fill">
        <QdSearchBox
          v-model="searchQuery"
          class="notes-search"
          :icon-size="14"
          :placeholder="t('notesSearchPh')"
          @clear="clearSearch"
        />
        <div class="notes-tags">
          <button class="nt-chip" :class="{ active: activeTag === '' }" @click="activeTag = ''">{{ t('notesAllTags') }}</button>
          <button v-for="tg in backendTags" :key="tg" class="nt-chip" :class="{ active: activeTag === tg }"
                  @click="activeTag = activeTag === tg ? '' : tg" @contextmenu.prevent="openTagMenu($event, tg)">{{ tg }}</button>
        </div>
      </div>
      <div class="qd-page-actions">
        <button class="qd-btn" :title="t('notesExportAll')" @click="exportAll">
          <Download :size="13" />{{ t('notesExportAll') }}
        </button>
        <button class="qd-btn qd-btn-primary" @click="newDocAt('')">
          <Plus :size="13" />{{ t('notesNewDoc') }}
        </button>
      </div>
    </PageHeader>
    <!-- 标签 chip 右键菜单：重命名 / 删除走全库 tags 改写 -->
    <div v-if="tagMenu" class="nt-tag-menu" :style="{ left: tagMenu.x + 'px', top: tagMenu.y + 'px' }" @click.stop>
      <template v-if="tagMenu.renaming">
        <input v-model="tagMenu.newName" class="tb-input" :placeholder="t('notesTagNewName')"
               @keyup.enter="renameTag" @keyup.esc="tagMenu = null" />
        <div class="nt-tag-menu-actions">
          <button class="qd-btn qd-btn-sm" @click="renameTag">{{ t('notesTagRename') }}</button>
          <button class="qd-btn qd-btn-sm" @click="tagMenu = null">{{ t('cancel') }}</button>
        </div>
      </template>
      <template v-else>
        <button class="nt-tag-menu-item" @click="tagMenu.renaming = true">{{ t('notesTagRename') }}</button>
        <button class="nt-tag-menu-item danger" @click="deleteTag">{{ t('notesTagDelete') }}</button>
      </template>
    </div>

    <div class="notes-body">
      <!-- 左：树 -->
      <div class="notes-tree" :style="treeWidthStyle" v-show="treeVisible">
        <!-- 两组就够了：新建（会改变内容）/ 树与选择（只改变看法）。
             原来每两个图标就插一根分隔线，7 个按钮被切成 4 段，反而比不分组更碎。 -->
        <div class="tree-toolbar">
          <div class="tt-group">
            <button class="tt-btn" :title="t('notesNewFolder')" @click="newFolderAt('')"><FolderPlus :size="13" /></button>
            <button class="tt-btn" :title="t('notesNewDoc')" @click="newDocAt('')"><FileText :size="13" /></button>
            <div class="tt-menu-anchor">
              <button class="tt-btn" :class="{ on: tplOpen }" :title="t('notesTplMenu')" @click="tplOpen = !tplOpen"><FilePlus2 :size="13" /></button>
              <div v-if="tplOpen" class="tt-pop">
                <div v-for="tpl in templateMenu" :key="tpl.key" class="tt-pop-row">
                  <button class="tt-pop-item" @click="createFromTemplate(tpl)">{{ tpl.label }}</button>
                  <button v-if="tpl.custom" class="tt-pop-del" :title="t('notesTplDelete')" @click="removeCustomTemplate(tpl.key)"><X :size="12" /></button>
                </div>
              </div>
            </div>
          </div>
          <span class="tt-sep"></span>
          <div class="tt-group">
            <button class="tt-btn" :title="t('notesExpandAll')" @click="expandAllOpen"><ChevronDown :size="13" /></button>
            <button class="tt-btn" :title="t('notesCollapseAll')" @click="collapseAll"><PanelLeft :size="13" /></button>
            <button class="tt-btn" :class="{ on: selectMode }" :title="selectMode ? t('notesMultiSelectExit') : t('notesMultiSelect')" @click="toggleSelectMode">
              <component :is="selectMode ? CheckSquare : Square" :size="13" />
            </button>
            <button v-if="selectMode" class="tt-btn" :title="allSelected ? t('selectedCount', { count: selectedCount }) : t('notesSelectAllDocs')" @click="toggleSelectAll">
              <component :is="allSelected ? CheckSquare : Square" :size="13" />
            </button>
            <button class="tt-btn" :title="treeVisible ? t('notesCollapseTree') : t('notesExpandTree')" @click="toggleTreeCollapsed">
              <component :is="treeVisible ? PanelLeftClose : PanelLeft" :size="13" />
            </button>
          </div>
          <span class="tt-sep"></span>
          <div class="tt-group">
            <button class="tt-btn" :title="t('notesExportAll')" @click="exportAll"><Download :size="13" /></button>
            <button class="tt-btn" :title="t('notesImport')" @click="pickImportFile"><Upload :size="13" /></button>
          </div>
        </div>

        <!-- 多选模式下的批量操作栏 -->
        <div v-if="selectMode" class="tree-batch">
          <div class="tb-line">
            <span class="tb-count">{{ t('selectedCount', { count: selectedCount }) }}</span>
            <button class="tb-clear" :disabled="!selectedCount" @click="clearSelection">{{ t('clear') }}</button>
          </div>
          <div class="tb-line">
            <input v-model="batchTagText" class="tb-input" :placeholder="t('notesBatchTagPh')" @keyup.enter="batchTag" />
            <button class="qd-btn" :disabled="!batchTagText.trim() || !selectedCount" @click="batchTag">{{ t('notesBatchTagApply') }}</button>
          </div>
          <div class="tb-line">
            <input v-model="removeTagText" class="tb-input" :placeholder="t('notesBatchRemoveTag')" @keyup.enter="batchRemoveTag" />
            <button class="qd-btn" :disabled="!removeTagText.trim() || !selectedCount" @click="batchRemoveTag">{{ t('notesBatchRemoveTagApply') }}</button>
          </div>
          <div class="tb-line">
            <select v-model="moveTarget" class="tb-select">
              <option value="">{{ t('notesMoveTo') }}</option>
              <option v-for="f in folderOptions" :key="f.id" :value="f.id">{{ f.name }}</option>
            </select>
            <button class="qd-btn" :disabled="!moveTarget || !selectedCount" @click="batchMove">{{ t('notesBatchMove') }}</button>
          </div>
          <button class="qd-btn qd-btn-danger" :disabled="!selectedCount" @click="askBatchDelete">{{ t('notesBatchDelete') }}</button>
        </div>

        <div v-if="undoIds.length" class="nt-undo-bar">
          <span>{{ t('notesUndoDelete', { n: undoIds.length }) }}</span>
          <button class="qd-btn qd-btn-sm" @click="undoDelete">{{ t('notesUndo') }}</button>
        </div>

        <div class="tree-wrap">
          <template v-if="!searchQuery && !activeTag">
            <!-- 最近编辑：后端按 updatedAt 倒序，启动时树还没展开也能一键回到在写的文档 -->
            <div v-if="recentEditedDisplay.length" ref="recentEditedBlockRef" class="recent-block" :class="{ 'recent-located': recentEditedFlash }">
              <div class="recent-title">
                <Pencil :size="11" />
                <span class="rt-label">{{ t('notesRecentEdited') }}</span>
                <span class="rt-count">{{ recentEditedDisplay.length }}</span>
              </div>
              <div v-key-click
                v-for="n in recentEditedDisplay" :key="'recent-edited-'+n.id"
                class="qd-row recent-row"
                :class="{ active: !selectMode && selectedDocId === n.id, 'sel-on': selectMode && selectedIds.has(n.id) }"
                @click="selectMode ? toggleSelect(n.id) : onDoc(n)"
              >
                <input v-key-click v-if="selectMode" type="checkbox" class="tn-check" :checked="selectedIds.has(n.id)" @change="toggleSelect(n.id)" @click.stop />
                <FileText :size="13" class="tn-icon" />
                <div class="rn-text">
                  <div class="rn-line1">
                    <span class="rn-name">{{ n.name || n.keyword }}</span>
                    <span v-if="n.rel" class="rn-time">{{ n.rel }}</span>
                  </div>
                  <div v-if="n.parentName" class="rn-path">{{ n.parentName }}</div>
                </div>
              </div>
            </div>
            <div v-for="root in tree" :key="root.id">
              <NoteTreeNode
                :node="root" :depth="0"
                :expanded="expanded" :editing-id="editingId" :edit-name="editName"
                :selected-doc="selectedDocId"
                :select-mode="selectMode" :selected-set="selectedIds"
                @toggle="toggleFolder" @select="onDoc"
                @rename-start="startRename" @rename-commit="commitRename" @rename-input="onRenameInput" @rename-cancel="cancelRename"
                @del="askDelete" @create-folder="newFolderAt" @create-doc="newDocAt"
                @drop-node="handleDrop" @reorder="reorderNode"
                @toggle-select="toggleSelect"
              />
            </div>
            <div v-if="loadFailed && !loading && !tree.length" class="tree-empty tree-error">
              <span>{{ t('notesLoadFailed') }}</span>
              <button type="button" class="tree-retry" @click="load()">{{ t('retry') }}</button>
            </div>
            <EmptyStateSide
              v-else-if="!tree.length && !recentEdited.length && !loading"
              :icon="FileText"
              :title="t('notesEmpty')"
              :cta="t('notesNewDoc')"
              :cta-icon="Plus"
              @action="newDocAt('')"
            />
          </template>
          <!-- 搜索/标签结果：扁平展示 -->
          <template v-else>
            <div v-key-click v-for="n in flatResults" :key="'res-'+n.id" class="qd-row sr-row" :class="{ active: !selectMode && selectedDocId === n.id, 'sel-on': selectMode && selectedIds.has(n.id) }" @click="selectMode ? toggleSelect(n.id) : (n.isFolder ? revealSearchFolder(n) : onDoc(n))">
              <input v-key-click v-if="selectMode" type="checkbox" class="tn-check" :checked="selectedIds.has(n.id)" @change="toggleSelect(n.id)" @click.stop />
              <component :is="n.isFolder ? Folder : FileText" :size="13" class="tn-icon" />
              <div class="sr-text">
                <div class="sr-title"><template v-for="(p, i) in rowHighlight(n)" :key="i"><mark v-if="p.hit" class="tn-hl">{{ p.s }}</mark><template v-else>{{ p.s }}</template></template></div>
                <div v-if="rowSnippet(n).length" class="sr-snippet"><template v-for="(p, i) in rowSnippet(n)" :key="i"><mark v-if="p.hit" class="tn-hl">{{ p.s }}</mark><template v-else>{{ p.s }}</template></template></div>
              </div>
            </div>
            <!-- 搜索/标签无命中：v-for 空转会让左栏整块空白，必须显式给空态 -->
            <div v-if="!flatResults.length" class="tree-empty">
              <Search :size="20" class="tree-empty-icon" />
              <p class="tree-empty-text">{{ t('notesSearchEmpty') }}</p>
            </div>
          </template>
        </div>
      </div>

      <!-- 树收起后的恢复条 -->
      <div v-key-click v-if="!treeVisible" class="tree-reopen" :title="t('notesExpandTree')" @click="toggleTreeCollapsed">
        <PanelLeft :size="16" />
      </div>
      <!-- 可拖拽分割线：调树宽 -->
      <div v-if="treeVisible" class="tree-splitter" @mousedown="startResize" @dblclick="resetTreeWidth"></div>

      <!-- 右：文档编辑 -->
      <div class="notes-editor">
        <!-- 视图 tab：文档 / 关系图谱。图谱铺满编辑区但不卸载它，
             切回来时 CodeMirror 的光标与撤销历史都还在。 -->
        <div class="ne-viewtabs">
          <button :class="{ active: !graphOpen && !historyOpen }" @click="closeOverlays()">{{ t('notesTitle') }}</button>
          <button :class="{ active: graphOpen }" @click="openGraph()"><Network :size="13" />{{ t('graphTab') }}</button>
          <button :class="{ active: historyOpen }" @click="openHistory()"><History :size="13" />{{ t('notesHistory') }}</button>
          <span class="ne-viewtabs-spacer"></span>
          <button v-if="!graphOpen && !historyOpen && selectedDoc && outlineHeadings.length && !narrow" :class="{ active: outlineOpen }" :title="t('outlineTitle')" @click="outlineOpen = !outlineOpen"><PanelRight :size="13" /></button>
        </div>
        <NoteGraphPanel v-if="graphOpen" class="ne-graph-overlay" @close="graphOpen = false" @open-target="onGraphOpenTarget" />
        <!-- 修订历史：与图谱同级的覆盖层，不卸载编辑器宿主（光标/撤销历史保留） -->
        <div v-if="historyOpen" class="ne-history-overlay">
          <div class="nh-head">
            <History :size="14" class="nh-head-icon" />
            <span class="nh-title">{{ t('notesHistoryTitle') }}</span>
            <span class="nh-count">{{ t('notesHistoryCount', { count: revisions.length }) }}</span>
            <span class="nh-spacer"></span>
            <button class="nh-icon-btn" :title="t('notesHistoryRefresh')" @click="loadRevisions()"><RefreshCw :size="13" /></button>
            <button class="nh-icon-btn" :title="t('close')" @click="closeOverlays()"><X :size="13" /></button>
          </div>
          <div class="nh-body">
            <div class="nh-list">
              <div v-if="!selectedDocId" class="nh-empty">{{ t('notesHistoryNoDoc') }}</div>
              <div v-else-if="historyLoading" class="nh-loading"><span class="nh-spinner"></span></div>
              <div v-else-if="!revisions.length" class="nh-empty">{{ t('notesHistoryEmpty') }}</div>
              <template v-else>
                <button
                  v-for="r in revisions" :key="r.id"
                  class="nh-item"
                  :class="{ active: historyPreview?.id === r.id }"
                  @click="previewRevision(r.id)"
                >
                  <div class="nh-item-top">
                    <span class="nh-time">{{ formatTime(r.createdAt) }}</span>
                    <span class="nh-reason">{{ revisionReasonLabel(r.reason) }}</span>
                  </div>
                  <div class="nh-excerpt">{{ revisionExcerpt(r.content) }}</div>
                </button>
              </template>
            </div>
            <div class="nh-preview">
              <template v-if="historyPreview">
                <div class="nh-preview-meta">
                  <span class="nh-time">{{ formatTime(historyPreview.createdAt) }}</span>
                  <span class="nh-reason">{{ revisionReasonLabel(historyPreview.reason) }}</span>
                  <span class="nh-spacer"></span>
                  <button v-if="historyDiff" class="qd-btn qd-btn-sm" @click="historyDiffMode = !historyDiffMode">
                    {{ historyDiffMode ? t('notesHistoryFull') : t('notesHistoryDiff') }}
                  </button>
                </div>
                <AiDiffView v-if="historyDiffMode && historyDiff" class="nh-preview-diff" :diff="historyDiff" />
                <pre v-else class="nh-preview-text">{{ historyPreview.content }}</pre>
                <div class="nh-preview-foot">
                  <button class="qd-btn" @click="askRestore(historyPreview.id)">{{ t('notesHistoryRestore') }}</button>
                </div>
              </template>
              <div v-else class="nh-empty">{{ t('notesHistoryPick') }}</div>
            </div>
          </div>
        </div>
        <EmptyStateSide v-if="!selectedDoc" class="ne-pane-empty" :icon="FileText" :title="t('notesSelectHint')" />
        <template v-else-if="selectedDoc.isFolder">
          <EmptyStateSide class="ne-pane-empty" :icon="Folder" :title="t('notesIsFolder')" />
        </template>
        <template v-else>
          <div class="ne-head">
            <input v-model="selectedDoc.name" class="ne-name" @change="renameCurrent" />
            <span v-if="saveStatus !== 'idle'" class="ne-save" :class="saveStatus">
              <Loader2 v-if="saveStatus === 'saving'" :size="12" class="ne-save-spin" />
              <Check v-else-if="saveStatus === 'saved'" :size="12" />
              <AlertTriangle v-else-if="saveStatus === 'failed'" :size="12" />
              <template v-if="saveStatus === 'saving'">{{ t('notesSaveSaving') }}</template>
              <template v-else-if="saveStatus === 'saved'">{{ t('notesSaveSaved') }}</template>
              <template v-else-if="saveStatus === 'failed'">{{ t('notesSaveFailed') }}</template>
            </span>
            <button class="ne-copy" :title="t('notesFindInDoc')" @click="findInDoc()"><FileSearch :size="13" /></button>
            <button class="ne-copy" :title="t('noteAiTitle')" @click="openAi"><Sparkles :size="13" /></button>
            <button class="ne-copy" :title="t('copy')" @click="copyDoc"><CopyIcon :size="13" /></button>
            <button v-if="tocItems.length" class="ne-copy" :class="{ active: tocOpen }" :title="t('notesToc')" @click="tocOpen = !tocOpen"><List :size="13" /></button>
            <!-- 低频操作收进「更多」溢出菜单：hover / 键盘聚焦展开，复用浮层 token，不造新弹窗外壳。 -->
            <span ref="moreWrapEl" class="ne-more-wrap">
              <button class="ne-copy" :title="moreMenuTitle" :aria-label="moreMenuTitle"><MoreHorizontal :size="13" /></button>
              <div class="ne-more-pop">
                <button class="ne-more-item" @click="selToTodo"><ListTodo :size="13" />{{ t('noteSelToTodo') }}</button>
                <button class="ne-more-item" @click="selSaveAs"><Save :size="13" />{{ t('saveAsTitle') }}</button>
                <button class="ne-more-item" @click="exportDoc"><FileDown :size="13" />{{ t('notesExportMd') }}</button>
                <button class="ne-more-item" @click="exportNoteHtml"><FileDown :size="13" />{{ t('notesExportHtml') }}</button>
                <button class="ne-more-item" @click="printNote"><Printer :size="13" />{{ t('notesExportPdf') }}</button>
                <button class="ne-more-item" @click="saveCurrentAsTemplate"><FilePlus2 :size="13" />{{ t('notesSaveAsTemplate') }}</button>
                <button ref="wikiBtnEl" class="ne-more-item" @click="openWikiPicker"><Link2 :size="13" />{{ t('wikiInsertLink') }}</button>
                <button v-if="selectedDoc.format !== 'text'" class="ne-more-item" :class="{ active: mdHelpOpen }" @click="clickMdHelp"><CircleHelp :size="13" />{{ t('mdHelpTitle') }}</button>
              </div>
            </span>
            <!-- Markdown 语法速查浮层：由「更多」里的语法速查项打开，沿用原 hover 浮层。 -->
            <span v-if="selectedDoc.format !== 'text'"
                  ref="mdHelpWrapEl" class="md-help-wrap"
                  @pointerenter="openMdHelp" @pointerleave="scheduleMdHelpClose">
              <div v-if="mdHelpOpen" class="md-help-pop" role="dialog" :aria-label="t('mdHelpTitle')"
                   @pointerenter="cancelMdHelpClose" @pointerleave="scheduleMdHelpClose">
                <div class="md-help-head">
                  <span class="md-help-title">{{ t('mdHelpTitle') }}</span>
                  <button class="md-help-close" :title="t('close')" @click="closeMdHelp"><X :size="13" /></button>
                </div>
                <div class="md-help-body">
                  <section v-for="grp in MD_HELP_GROUPS" :key="grp.titleKey" class="md-help-group">
                    <h4 class="md-help-group-title">{{ t(grp.titleKey) }}</h4>
                    <button v-for="row in grp.rows" :key="row.sample" class="md-help-row"
                            :title="t('mdHelpInsert')" @click="insertMdSample(row.insert ?? row.sample)">
                      <code class="md-help-sample">{{ row.sample }}</code>
                      <span class="md-help-desc">{{ t(row.descKey) }}</span>
                    </button>
                  </section>
                </div>
                <div class="md-help-foot">{{ t('mdHelpInsertHint') }} · {{ mdHelpPinned ? t('mdHelpPinned') : t('mdHelpHint') }}</div>
                <div class="md-help-wiki">{{ t('mdHelpWikiNote') }}</div>
              </div>
            </span>
            <div v-if="showWikiPicker" ref="wikiPopEl" class="ne-wiki-pop">
              <div class="ne-wiki-search">
                <Search :size="12" />
                <input v-model="wikiQuery" class="ne-wiki-input" :placeholder="t('search')" spellcheck="false" @keydown.esc="showWikiPicker = false" />
              </div>
              <!-- 一级：按类型收窄，只有一类候选时不渲染 -->
              <div v-if="wikiTypeTabs.length > 1" class="ne-wiki-tabs">
                <button
                  v-for="tab in wikiTypeTabs"
                  :key="tab.key"
                  type="button"
                  class="ne-wiki-tab"
                  :class="{ on: wikiActiveType === tab.key }"
                  @click="wikiActiveType = tab.key"
                >{{ tab.label }}<span class="ne-wiki-tab-n">{{ tab.n }}</span></button>
              </div>
              <div class="ne-wiki-list">
                <div v-if="!wikiCandidates.length" class="ne-wiki-empty">{{ t('linkEmpty') }}</div>
                <button v-for="c in wikiCandidates" :key="c.type + ':' + c.id" class="ne-wiki-item" @click="insertWiki(c)">
                  <span v-if="wikiActiveType === 'all'" class="ne-wiki-type">{{ linkTypeLabel(c.type) }}</span>
                  <span class="ne-wiki-label">{{ c.label }}</span>
                  <!-- 重名靠 hint 区分：同名日报看父文件夹，同名待办看到期日 -->
                  <span v-if="c.hint" class="ne-wiki-hint">{{ c.hint }}</span>
                </button>
              </div>
            </div>
          </div>
          <div v-if="tocOpen && tocItems.length" class="ne-toc">
            <button v-for="(it, i) in tocItems" :key="i" class="ne-toc-item" :style="{ paddingLeft: 8 + (it.level - 1) * 14 + 'px' }" @click="gotoHeading(it.line)">
              {{ it.text }}
            </button>
          </div>
          <div class="ne-tags">
            <span class="ne-tags-label">{{ t('notesTag') }}</span>
            <input v-model="docTagsText" class="ne-tags-input" list="note-tag-options" :placeholder="t('notesTagsPh')" @change="saveDoc" />
            <datalist id="note-tag-options">
              <option v-for="tg in backendTags" :key="tg" :value="tg"></option>
            </datalist>
            <span v-if="formattedUpdated" class="ne-updated">{{ t('notesUpdatedAt', { time: formattedUpdated }) }}</span>
            <span class="ne-stats" :title="t('notesStatsTitle')">
              {{ t('notesStats', { words: docStats.words, chars: docStats.chars, lines: docStats.lines }) }}
            </span>
          </div>
          <!-- 条目互链：放在标签行下方，与文档正文同属一个视图；新建未保存由组件自己显示禁用态。 -->
          <EntityLinkPicker
            src-type="note"
            :src-id="selectedDocId"
            :src-label="selectedDoc?.name || ''"
            compact
          />
          <!-- 语音逐字预览：录音时贴着工具条上沿出现，不遮挡正文 -->
          <div v-if="voiceRecording && voiceLiveText" class="qd-voice-live ne-voice-live">
            <span class="qd-voice-live-label">{{ t('noteVoiceLiveLabel') }}</span>
            <span>{{ voiceLiveText }}</span>
          </div>
          <!-- 编辑区工具条：格式与视图都是「这篇怎么呈现」，贴在编辑区上沿，
               而不是和标题、文档操作图标挤在同一行（宽度不够时那一行会互相顶） -->
          <div class="ne-toolbar">
            <div class="ne-format">
              <button :class="{ active: selectedDoc.format !== 'text' }" @click="setFormat('markdown')">{{ t('notesFormatMd') }}</button>
              <button :class="{ active: selectedDoc.format === 'text' }" @click="setFormat('text')">{{ t('notesFormatText') }}</button>
            </div>
            <!-- 轻量 markdown 工具条：标题 / 加粗 / 列表 / 表格 / 代码块。
                 纯文本格式不出现——那里写标记只会变成字面量。 -->
            <div v-if="selectedDoc.format !== 'text'" class="ne-md-tools">
              <button :title="t('notesMdHeading')" @click="applyMarkdown('heading')"><Heading2 :size="13" /></button>
              <button :title="t('notesMdBold')" @click="applyMarkdown('bold')"><Bold :size="13" /></button>
              <button :title="t('notesMdList')" @click="applyMarkdown('list')"><List :size="13" /></button>
              <button :title="t('notesMdTable')" @click="applyMarkdown('table')"><Table :size="13" /></button>
              <button :title="t('notesMdCode')" @click="applyMarkdown('code')"><Code :size="13" /></button>
            </div>
            <span class="ne-toolbar-spacer"></span>
            <!-- 语音输入：转写结果插到当前光标处，markdown 与纯文本笔记都可用 -->
            <div class="ne-md-tools">
              <button
                :class="{ 'is-recording': voiceRecording }"
                :disabled="voiceTranscribing"
                :title="voiceRecording ? t('noteVoiceRecording') : t('noteVoiceMic')"
                @click="toggleNoteVoice"
              >
                <Loader2 v-if="voiceTranscribing" :size="13" class="ne-save-spin" />
                <Square v-else-if="voiceRecording" :size="12" />
                <Mic v-else :size="13" />
                <span v-if="voiceRecording" class="ne-voice-sec">{{ voiceSeconds }}s</span>
              </button>
              <button v-if="voiceRecording" :title="t('cancel')" @click="cancelNoteVoice"><X :size="13" /></button>
            </div>
            <!-- Markdown 视图三段切换：源码 / 分屏 / 预览（默认分屏）。纯文本格式没有预览，不显示。 -->
            <div v-if="selectedDoc.format !== 'text'" class="ne-view">
              <button :class="{ active: noteView === 'source' }" :title="t('notesViewSource')" @click="setNoteView('source')"><Code2 :size="13" /></button>
              <button :class="{ active: noteView === 'split' }" :title="t('notesViewSplit')" @click="setNoteView('split')"><Columns2 :size="13" /></button>
              <button :class="{ active: noteView === 'preview' }" :title="t('notesViewPreview')" @click="setNoteView('preview')"><Eye :size="13" /></button>
            </div>
          </div>
          <!-- markdown：左编辑 + 右预览，两栏滚动同步；纯文本：仅编辑区。
               两栏共用同一个编辑器宿主（格式切换只重建 CM，不动 DOM 结构）。
               视图模式只切「显隐」不卸载：编辑器宿主始终在 DOM 里，避免切换时
               CodeMirror 实例被销毁重建（丢光标/滚动/撤销历史）。隐藏用 v-show +
               父级 class，隐藏规则以 !important 压过 v-show 的内联 display:none。 -->
          <div class="ne-split" :class="'ne-view-' + noteView">
            <div
              ref="docEditorHost"
              class="ne-editor"
              :class="{ 'ne-editor-only': selectedDoc.format === 'text' }"
            ></div>
            <div v-key-click v-show="selectedDoc.format !== 'text' && noteView !== 'source'" ref="previewRef" class="ne-preview markdown-body" v-html="previewHtml"
              @scroll="syncScroll('preview')" @click="onPreviewClick"></div>
            <NoteOutlinePanel
              v-if="outlineOpen && outlineHeadings.length"
              class="ne-outline-dock"
              :headings="outlineHeadings"
              :active-line="outlineActiveLine"
              :doc-key="selectedDocId"
              @jump="onOutlineJump"
              @fold="onOutlineFold"
              @unfold="onOutlineUnfold"
              @fold-all="onOutlineFoldAll"
              @unfold-all="onOutlineUnfoldAll"
              @close="outlineOpen = false"
            />
          </div>

          <!-- 页内 AI：覆盖在编辑区上（与快捷笔记浮窗同一套面板） -->
          <NoteAiPanel
            v-if="aiOpen"
            :text="aiText"
            allow-write-back
            @close="aiOpen = false"
            @writeback="onAiWriteBack"
          />
          <!-- 编辑器动态 import 失败（dev 下依赖预构建 504 最常见）时，
               原来的 catch 只写日志，界面上就是一整片空白，极易误判成样式问题。
               详情放 title，正文给一句可操作的提示 + 重试入口。 -->
          <div v-if="editorError" class="ne-load-error" :title="editorError">
            <span>{{ t('notesEditorLoadFailed') }}</span>
            <button class="qd-btn" @click="mountDocEditor()">{{ t('retry') }}</button>
          </div>
        </template>
      </div>
    </div>

    <ConfirmDialog :visible="showDel" :message="deletingNode?.isFolder ? t('notesDelFolder') : t('notesDelDoc')"
      @confirm="confirmDeleteNode" @cancel="showDel = false" />
    <ConfirmDialog :visible="showBatchDel" :message="t('confirmDeleteBatch', { count: selectedCount })"
      @confirm="confirmBatchDelete" @cancel="showBatchDel = false" />
    <ConfirmDialog :visible="showRestoreConfirm" :message="t('notesHistoryConfirm')"
      @confirm="confirmRestore" @cancel="showRestoreConfirm = false" />
  </div>
</template>

<style scoped>
.notes-page { height: 100%; min-height: 0; display: flex; flex-direction: column; background: var(--color-bg-primary); }
/* 页头已统一到 styles/app.css 的 .qd-page-header（标题 + 搜索 + 标签三段式） */
/* 皮肤与图标留位都由 QdSearchBox 统一处理，这里只定宽。 */
.notes-search { width: 240px; flex-shrink: 0; }
.notes-tags { flex: 1; min-width: 0; display: flex; gap: var(--space-3); flex-wrap: wrap; align-items: center; margin-left: var(--space-4); }
.nt-chip { padding: var(--space-1) var(--space-3); border: none; background: transparent; color: var(--color-text-muted); font-size: var(--text-sm); cursor: pointer; font-family: inherit; flex-shrink: 0; line-height: 1; transition: color var(--transition-fast), font-weight var(--transition-fast); }
.nt-chip:hover { color: var(--color-text-primary); }
.nt-chip.active { color: var(--color-accent-ink); font-weight: 600; }
.nt-tag-menu {
  position: fixed; z-index: 90; min-width: 132px; padding: var(--space-2);
  display: flex; flex-direction: column; gap: var(--space-1);
  background: var(--color-popover-bg); border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-md); box-shadow: var(--shadow-md);
}
.nt-tag-menu-item {
  padding: 6px 8px; border: none; border-radius: var(--radius-xs); background: none;
  color: var(--color-text-primary); font-size: var(--text-sm); font-family: inherit; text-align: left; cursor: pointer;
}
.nt-tag-menu-item:hover { background: var(--color-bg-hover); }
.nt-tag-menu-item.danger { color: var(--color-danger-ink); }
.nt-tag-menu-actions { display: flex; gap: var(--space-1); }

.notes-body { flex: 1; display: flex; min-height: 0; margin: var(--page-gutter-tight); }
.notes-tree { width: clamp(160px, 18%, 480px); flex-shrink: 0; display: flex; flex-direction: column; }
/* 左树不再自己画右边线：那条线交给 .tree-splitter 的 ::after，
   否则线 + 拖拽条会各画一份，收不起也叠不齐。 */
/* 整组一起换行，单个图标不会散到第二行：树宽是用户可拖的，窄栏下
   原来 7 个图标各自折行，看起来像工具栏被拆坏了。 */
.tree-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-2); padding: var(--space-3) var(--space-4); border-bottom: 1px solid var(--color-border); }
.tt-group { display: flex; align-items: center; gap: var(--space-1); flex-shrink: 0; }
.tt-btn { width: 26px; height: 26px; flex-shrink: 0; display: flex; align-items: center; justify-content: center; border: none; background: none; color: var(--color-text-muted); cursor: pointer; border-radius: var(--radius-sm); }
.tt-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
/* 分组线只占图标高度的一半，不再是拉满整条工具栏的一根长线 */
.tt-sep { width: 1px; height: 14px; flex-shrink: 0; background: var(--color-border); margin: 0 var(--space-1); }
.tree-wrap { flex: 1; overflow-y: auto; padding: var(--space-2); }
.tree-empty {
  display: flex; flex-direction: column; align-items: center; gap: var(--space-3);
  color: var(--color-text-muted); font-size: var(--text-sm);
  padding: var(--space-7) var(--space-4); text-align: center;
}
.tree-empty-icon {
  width: 44px;
  height: 44px;
  box-sizing: border-box;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--color-text-muted);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: inset 0 1px 0 var(--color-hairline);
}
/* 空态里的行动按钮：文字空态用户只知道「这里没东西」，不知道下一步点哪。
   用次要按钮而不是主按钮——新建笔记在工具栏已经有一个，这里只是补一条近路。 */
.tree-empty-btn {
  display: inline-flex; align-items: center; gap: var(--space-2);
  padding: var(--space-2) var(--space-4);
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: var(--color-bg-hover); color: var(--color-text-secondary);
  font: inherit; font-size: var(--text-sm); cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast);
}
.tree-empty-btn:hover { background: var(--color-bg-tertiary); color: var(--color-text-primary); }
.tree-error { color: var(--color-danger-ink); display: flex; flex-direction: column; align-items: center; gap: var(--space-3); }
.tree-retry { padding: var(--space-1) var(--space-3); border: 1px solid var(--color-danger); border-radius: var(--radius-sm); background: transparent; color: var(--color-danger-ink); font-size: var(--text-sm); cursor: pointer; }
.tree-retry:hover { background: var(--color-danger); color: var(--color-bg-primary); }
.sr-row { display: flex; align-items: center; gap: var(--space-3); padding: var(--space-3); margin-bottom: 0; min-height: 26px; border-radius: var(--radius-sm); cursor: pointer; font-size: var(--text-md); }
.sr-row:hover { background: var(--color-bg-hover); }

.notes-editor { flex: 1; display: flex; flex-direction: column; min-width: 0; position: relative; }
/* 编辑区空态：排版交给 EmptyStateSide，这里只管「在编辑区里撑满并居中」——
   取消选中时右侧是一大片空白，空态贴在顶部会像渲染到一半停下了。 */
.ne-pane-empty {
  flex: 1;
  justify-content: center;
}
.ne-head { display: flex; align-items: center; gap: var(--space-3); padding: var(--space-3) var(--space-5); border-bottom: 1px solid var(--color-border); position: relative; }
.ne-name { flex: 1; padding: var(--space-3) var(--space-4); border: 1px solid var(--color-border); border-radius: var(--radius-sm); background: var(--color-bg-tertiary); color: var(--color-text-primary); font-size: var(--text-base); font-weight: 600; outline: none; font-family: inherit; }
.ne-name:focus { border-color: var(--color-border-focus-soft); }
.ne-format { display: flex; gap: var(--space-1); flex-shrink: 0; }
.ne-format button { padding: var(--space-2) var(--space-4); border: 1px solid var(--color-border); background: var(--color-bg-tertiary); color: var(--color-text-muted); font-size: var(--text-sm); cursor: pointer; font-family: inherit; }
/* 相邻分段按钮各带 1px 描边，中间会叠成 2px；负 1px 让两条边重合。
   这是描边重叠技巧而非间距，取 --space 档位（最小 2px）会把缝露出来，故保留裸值。 */
.ne-format button:first-child { border-radius: var(--radius-sm) 0 0 var(--radius-sm); }
.ne-format button:last-child { border-radius: 0 var(--radius-sm) var(--radius-sm) 0; margin-left: -1px; }
.ne-format button.active { color: var(--color-accent-ink); background: var(--color-accent-bg); border-color: var(--color-accent-border); }
.ne-format button:hover:not(.active) { color: var(--color-text-primary); }
/* 编辑区工具条：格式 + 视图，紧贴编辑区上沿。与标题行分开后，
   窄窗口下「文档名 + 一排图标」不再和分段按钮抢同一行宽度。 */
.ne-toolbar {
  display: flex; align-items: center; gap: var(--space-3);
  padding: var(--space-2) var(--space-5);
  border-bottom: 1px solid var(--color-border);
  flex-shrink: 0;
}
.ne-toolbar-spacer { flex: 1; }
/* 轻量 markdown 工具条：与格式分段、视图分段同排，样式复用同一套描边语言。
   图标按钮不是分段控件，各自独立圆角，不共享描边。 */
.ne-md-tools { display: flex; gap: var(--space-1); flex-shrink: 0; }
.ne-md-tools button {
  width: 26px; height: 26px; display: flex; align-items: center; justify-content: center;
  border: 1px solid var(--color-border); background: var(--color-bg-tertiary);
  color: var(--color-text-muted); cursor: pointer; font-family: inherit;
  border-radius: var(--radius-sm);
  transition: color var(--transition-fast), background var(--transition-fast);
}
.ne-md-tools button:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.ne-md-tools button.is-recording,
.ne-md-tools button.is-recording:disabled {
  width: auto; padding: 0 var(--space-2); gap: 3px;
  color: var(--color-danger-ink); background: var(--color-danger-bg); border-color: var(--color-danger-border);
}
.ne-voice-sec { font-size: 11px; font-variant-numeric: tabular-nums; }
.ne-voice-live { margin: 0; border-radius: 0; border-width: 0 0 1px 0; }
/* Markdown 视图三段切换（源码 / 分屏 / 预览）：仅 markdown 格式出现，与格式按钮同排 */
.ne-view { display: flex; gap: var(--space-1); flex-shrink: 0; }
.ne-view button { width: 26px; height: 26px; display: flex; align-items: center; justify-content: center; border: 1px solid var(--color-border); background: var(--color-bg-tertiary); color: var(--color-text-muted); cursor: pointer; font-family: inherit; border-radius: var(--radius-sm); }
.ne-view button:first-child { border-radius: var(--radius-sm) 0 0 var(--radius-sm); }
.ne-view button:last-child { border-radius: 0 var(--radius-sm) var(--radius-sm) 0; margin-left: -1px; }
.ne-view button.active { color: var(--color-accent-ink); background: var(--color-accent-bg); border-color: var(--color-accent-border); }
.ne-view button:hover:not(.active) { color: var(--color-text-primary); }
/* 视图模式：隐藏某一栏，另一栏撑满。预览用 v-show（内联 display:none），
   故这里必须 !important 才能压过内联样式；编辑器无 v-show，正常隐藏即可。 */
.ne-view-source .ne-preview { display: none !important; }
.ne-view-preview .ne-editor { display: none !important; }
/* 文档操作图标默认压低，鼠标进入标题行或键盘聚焦时才亮起来：
   它们常驻高对比度会把「文档名」这个主信息挤走。 */
.ne-copy { border: none; background: none; color: var(--color-text-muted); cursor: pointer; padding: var(--space-3); border-radius: var(--radius-sm); opacity: 0.55; transition: opacity var(--transition-fast), background var(--transition-fast), color var(--transition-fast); }
.ne-head:hover .ne-copy, .ne-copy:hover, .ne-copy:focus-visible, .ne-copy.active { opacity: 1; }
.ne-copy:hover { background: var(--color-bg-hover); color: var(--color-accent-ink); }
/* 大纲按钮的开启态。此前只有 :class="{ active: tocOpen }" 而没有任何 .active 规则，
   点了完全没反馈（11-12 补）。 */
.ne-copy.active { background: var(--color-accent-bg); color: var(--color-accent-ink); }
/* 低频操作溢出菜单：hover / focus-within 展开，沿用浮层 token */
.ne-more-wrap { position: relative; display: inline-flex; }
.ne-more-pop {
  display: none;
  position: absolute; top: 100%; right: 0; z-index: var(--z-dropdown);
  min-width: 168px; margin-top: var(--space-1); padding: var(--space-1);
  flex-direction: column; gap: var(--space-1);
  border: 1px solid var(--popover-border-color); border-radius: var(--radius-sm);
  background: var(--color-popover-bg); box-shadow: var(--shadow-md);
}
.ne-more-wrap:hover .ne-more-pop, .ne-more-wrap:focus-within .ne-more-pop { display: flex; }
.ne-more-item {
  display: flex; align-items: center; gap: var(--space-3);
  width: 100%; padding: var(--space-2) var(--space-3); border: none;
  border-radius: var(--radius-xs); background: transparent;
  color: var(--color-text-primary); text-align: left; white-space: nowrap;
  font-family: inherit; font-size: var(--text-sm); cursor: pointer;
}
.ne-more-item:hover { background: var(--color-bg-hover); }
.ne-more-item.active { color: var(--color-accent-ink); }
/* 插入 wiki 链接的候选浮层：挂在 .ne-head 上，absolute 不占布局高度 */
.ne-wiki-pop { position: absolute; top: 100%; right: var(--space-5); z-index: var(--z-dropdown); width: 260px; margin-top: var(--space-2); padding: var(--space-3); border: 1px solid var(--popover-border-color); border-radius: var(--radius-sm); background: var(--color-popover-bg); box-shadow: var(--shadow-sm); }
/* Markdown 语法速查浮层：锚在 ? 按钮所在 span（ne-head 内）。宽度按说明文字排布，
   高度上限 + 内部滚动，避免长语法表在小窗口里顶穿编辑区。 */
.md-help-wrap { position: relative; display: inline-flex; }
.md-help-pop {
  position: absolute; top: 100%; right: 0; z-index: var(--z-dropdown);
  width: 340px; max-width: calc(100vw - 32px); max-height: 420px;
  display: flex; flex-direction: column;
  margin-top: var(--space-2);
  border: 1px solid var(--popover-border-color); border-radius: var(--radius-md);
  background: var(--color-popover-bg); box-shadow: var(--shadow-lg);
}
.md-help-head { display: flex; align-items: center; gap: var(--space-3); padding: var(--space-3) var(--space-4); border-bottom: 1px solid var(--color-border); }
.md-help-title { flex: 1; font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); }
.md-help-close { display: inline-flex; align-items: center; justify-content: center; width: 22px; height: 22px; border: none; background: none; color: var(--color-text-muted); border-radius: var(--radius-sm); cursor: pointer; }
.md-help-close:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.md-help-body { flex: 1; min-height: 0; overflow-y: auto; padding: var(--space-2) var(--space-4) var(--space-3); }
.md-help-group + .md-help-group { margin-top: var(--space-3); padding-top: var(--space-2); border-top: 1px solid var(--color-border); }
.md-help-group-title { margin: 0 0 var(--space-2); font-size: var(--text-caption); font-weight: 600; color: var(--color-text-caption); }
.md-help-row { display: flex; align-items: baseline; gap: var(--space-3); width: 100%; padding: var(--space-1) var(--space-2); margin: 0; border: none; border-radius: var(--radius-sm); background: none; text-align: left; cursor: pointer; font-family: inherit; }
.md-help-row:hover { background: var(--color-bg-hover); }
.md-help-row:hover .md-help-sample { color: var(--color-text-primary); }
.md-help-sample { flex-shrink: 0; min-width: 108px; padding: var(--space-1) var(--space-2); border-radius: var(--radius-xs); background: var(--color-bg-tertiary); color: var(--color-accent-ink); font-family: var(--font-mono); font-size: var(--text-sm); white-space: nowrap; }
.md-help-desc { font-size: var(--text-sm); color: var(--color-text-secondary); }
.md-help-foot { padding: var(--space-2) var(--space-4); border-top: 1px solid var(--color-border); font-size: var(--text-caption); color: var(--color-text-caption); }
.md-help-wiki { padding: 0 var(--space-4) var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); }
.ne-wiki-search { display: flex; align-items: center; gap: var(--space-3); color: var(--color-text-muted); }
.ne-wiki-input { flex: 1; min-width: 0; padding: var(--space-2) var(--space-3); border: 1px solid var(--color-border); border-radius: var(--radius-sm); background: var(--color-bg-tertiary); color: var(--color-text-primary); font-size: var(--text-sm); outline: none; font-family: inherit; }
.ne-wiki-input:focus { border-color: var(--color-border-focus-soft); }
.ne-wiki-list { max-height: 180px; overflow-y: auto; margin-top: var(--space-3); }
/* 一级类型档位：pop 只有 260px 宽，四档要允许换行 */
.ne-wiki-tabs { display: flex; flex-wrap: wrap; gap: var(--space-1); margin-top: var(--space-2); }
.ne-wiki-tab { display: inline-flex; align-items: center; gap: var(--space-2); padding: var(--space-1) var(--space-4); border: none; border-radius: var(--radius-xs); background: transparent; color: var(--color-text-caption); font-family: inherit; font-size: var(--text-caption); cursor: pointer; }
.ne-wiki-tab:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ne-wiki-tab.on { background: var(--color-accent-bg); color: var(--color-accent-ink); }
.ne-wiki-tab-n { color: var(--color-text-muted); font-variant-numeric: tabular-nums; }
.ne-wiki-tab.on .ne-wiki-tab-n { color: inherit; opacity: 0.7; }
.ne-wiki-empty { padding: var(--space-3); color: var(--color-text-muted); font-size: var(--text-sm); }
.ne-wiki-item { display: flex; align-items: center; gap: var(--space-3); width: 100%; padding: var(--space-2) var(--space-3); border: none; border-radius: var(--radius-xs); background: transparent; color: var(--color-text-primary); text-align: left; cursor: pointer; font-family: inherit; font-size: var(--text-sm); }
.ne-wiki-item:hover { background: var(--color-bg-hover); }
.ne-wiki-type { flex-shrink: 0; color: var(--color-text-muted); }
.ne-wiki-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
/* 次要信息（父文件夹 / 到期日 / 所属集合）：只用来区分重名，不抢标题宽度 */
.ne-wiki-hint { flex-shrink: 0; max-width: 42%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--color-text-caption); font-size: var(--text-caption); }
.ne-tags { display: flex; align-items: center; gap: var(--space-3); padding: var(--space-2) var(--space-5); border-bottom: 1px solid var(--color-border); }
.ne-tags-label { font-size: var(--text-caption); color: var(--color-text-caption); flex-shrink: 0; }
.ne-tags-input { flex: 1; padding: var(--space-2) var(--space-4); border: 1px solid var(--color-border); border-radius: var(--radius-sm); background: var(--color-bg-tertiary); color: var(--color-text-primary); font-size: var(--text-sm); outline: none; font-family: inherit; }
.ne-tags-input:focus { border-color: var(--color-border-focus-soft); }
/* 字数统计：右对齐、弱化显示，写作时能瞄一眼但不抢注意力 */
.ne-stats { flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-caption); font-variant-numeric: tabular-nums; }

/* 目录：浮在编辑区顶部，长文档跳转到标题用。层级用左缩进表达，不画竖线保持轻。 */
.ne-toc {
  max-height: 180px; overflow-y: auto; padding: var(--space-3); border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-secondary); display: flex; flex-direction: column; gap: var(--space-1);
}
.ne-toc-item {
  text-align: left; padding: var(--space-2) var(--space-4); border: none; background: transparent; cursor: pointer;
  color: var(--color-text-muted); font-size: var(--text-sm); border-radius: var(--radius-sm); white-space: nowrap;
  overflow: hidden; text-overflow: ellipsis;
}
.ne-toc-item:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
/* 搜索命中高亮：只覆盖文字底色，不用 <mark> 的默认黄底（深色主题下会刺眼） */
.tn-hl { background: var(--color-accent-bg); color: var(--color-accent-ink); border-radius: var(--radius-2xs); padding: 0 var(--space-1); }
/* 视图 tab：文档 / 图谱。图谱是覆盖层，tab 必须压在它上面（z-index 更高）。 */
.ne-viewtabs { display: flex; align-items: center; gap: var(--space-2); padding: var(--space-1) var(--space-4); flex-shrink: 0; border-bottom: 1px solid var(--color-border); background: var(--color-bg-secondary); position: relative; z-index: calc(var(--z-dropdown) + 1); }
.ne-viewtabs button { display: flex; align-items: center; gap: var(--space-2); padding: var(--space-2) var(--space-4); border: 1px solid transparent; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-muted); font-size: var(--text-sm); cursor: pointer; font-family: inherit; }
.ne-viewtabs button:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ne-viewtabs button.active { color: var(--color-accent-ink); background: var(--color-accent-bg); border-color: var(--color-accent-border); }
.ne-viewtabs-spacer { flex: 1; }
.ne-graph-overlay { position: absolute; inset: 0; z-index: var(--z-dropdown); background: var(--color-bg-primary); }
/* 大纲侧栏：作为 ne-split 的第三个 flex 栏，与源码/预览并排，不遮挡内容。 */
.ne-outline-dock { flex: 0 0 240px; min-width: 0; border-left: 1px solid var(--color-border); }

.ne-split { flex: 1; display: flex; min-height: 0; }
/* 编辑区宿主：CodeMirror 撑满左栏（行号/高亮/undo 都在实例里，见 utils/aiCodeEditor.ts）。
   原来这里是 textarea，padding/border 直接写在控件上；现在要给宿主定边框，内边距落到
   CM 的 .cm-content 上——否则右边框会贴在文字上 */
.ne-editor { flex: 1; min-width: 0; display: flex; flex-direction: column; overflow: hidden; background: var(--color-editor-bg); border-right: 1px solid var(--color-border); }
.ne-editor.ne-editor-only { border-right: none; }
.ne-editor :deep(.cm-editor) { flex: 1; min-height: 0; }
/* 行号栏在主题里被写成 bg-tertiary（比编辑区再深一档），实色窄条压在 0.70 透的
   纸面上会割出一条更黑的竖边，像编辑器被切了两半。材质档下让它跟着纸面走，
   只保留右侧 1px 分隔线——行号仍读得清，边界也在。 */
html.qd-backdrop .ne-editor :deep(.cm-gutters) { background-color: transparent; }
.ne-editor :deep(.cm-content) { padding: var(--space-4) var(--space-6) var(--space-8) var(--space-2); }
/* 预览区必须显式放开划选：全局 body/html 是 user-select:none，继承下来后
   选区根本建立不起来（程序化 addRange 也会被立刻清空），
   表现为「预览没办法复制」。 */
.ne-preview { flex: 1; min-width: 0; overflow: auto; padding: var(--space-5) var(--space-6); background: var(--color-editor-bg); user-select: text; }
.ne-load-error {
  position: absolute; left: 50%; top: 50%; transform: translate(-50%, -50%); z-index: var(--z-modal);
  display: flex; align-items: center; gap: var(--space-4); padding: var(--space-5) var(--space-6);
  border: 1px solid var(--popover-border-color); border-radius: var(--radius-md);
  background: var(--color-popover-bg); box-shadow: var(--shadow-md);
  color: var(--color-text-primary); font-size: var(--text-md);
}

/* 工具栏按钮高亮态（多选/激活） */
.tt-btn.on { background: var(--color-accent-bg); color: var(--color-accent-ink); }

/* 勾选框统一走全局 input[type='checkbox']，这里只留布局属性（另见 .recent-row .tn-check） */
/* 选中态全页唯一画法：select-bg 实底 + 3px accent 竖条，文字不变蓝。
   单选走全局 .qd-row.active；多选 .sel-on 与树节点保持同一套（同 NoteTreeNode.vue）。 */
.sel-on { background: var(--color-select-bg); color: var(--color-text-primary); }
.sel-on::before {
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
.sel-on:hover { background: var(--color-select-bg); }
/* 本组件 scoped 的 .recent-row:hover / .sr-row:hover 特异性会压过上面那条，
   补一条更高特异性的，让选中/勾选行在 hover 时不闪回普通 hover 底色。 */
.recent-row.sel-on:hover, .sr-row.sel-on:hover,
.recent-row.active:hover, .sr-row.active:hover { background: var(--color-select-bg); }

/* 最近打开分区：融入式，靠顶部分隔线和树分开，不堆生硬卡片边框 */
.recent-block {
  margin: var(--space-2) 0 var(--space-3);
  padding: var(--space-3) var(--space-2) 0;
  border-top: 1px solid var(--color-border);
  transition: background-color var(--transition-fast);
}
/* 命令面板「最近笔记」深链命中时的短暂高亮（1.6s 后由脚本褪去） */
.recent-block.recent-located {
  background: var(--color-select-bg);
  border-radius: var(--radius-sm);
  box-shadow: inset 2px 0 0 var(--color-accent);
}
.recent-title {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--text-xs);
  color: var(--color-text-secondary);
  font-weight: 600;
  letter-spacing: 0.02em;
  padding: 0 var(--space-2) var(--space-2);
}
.recent-title :deep(svg) { color: var(--color-text-muted); opacity: 0.9; }
.recent-title .rt-label { flex: 1; }
.recent-title .rt-count {
  font-size: var(--text-2xs);
  color: var(--color-text-muted);
  font-weight: 500;
  background: var(--color-bg-secondary);
  border-radius: var(--radius-full);
  padding: var(--space-1) var(--space-3);
}
.recent-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-3);
  margin-bottom: 0; /* 抵消全局 .qd-row 的 2px 行距 */
  min-height: 0;    /* 抵消全局 .qd-row 的 34px 行高，保持双行文字自然高度 */
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background-color var(--transition-fast);
}
.recent-row:hover { background: var(--color-bg-hover); }
.recent-row .tn-icon { margin-top: var(--space-1); flex-shrink: 0; color: var(--color-text-muted); }
.recent-row .tn-check { margin-top: var(--space-1); flex-shrink: 0; }
.recent-row .rn-text { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.recent-row .rn-line1 { display: flex; align-items: baseline; gap: var(--space-3); }
.recent-row .rn-name { font-size: var(--text-md); color: var(--color-text-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: 1; min-width: 0; }
.recent-row .rn-time { font-size: var(--text-caption); color: var(--color-text-caption); flex-shrink: 0; }
.recent-row .rn-path { font-size: var(--text-caption); color: var(--color-text-caption); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* 批量操作栏 */
.tree-batch { border-bottom: 1px solid var(--color-border); padding: var(--space-3) var(--space-4); display: flex; flex-direction: column; gap: var(--space-3); background: var(--color-bg-secondary); }
.nt-undo-bar { display: flex; align-items: center; justify-content: space-between; gap: var(--space-2); padding: var(--space-2) var(--space-4); border-bottom: 1px solid var(--color-border); background: var(--color-bg-secondary); font-size: var(--text-xs); color: var(--color-text-muted); }
.tb-line { display: flex; gap: var(--space-2); align-items: center; }
.tb-count { flex: 1; font-size: var(--text-xs); color: var(--color-text-muted); }
.tb-clear { border: none; background: none; color: var(--color-text-caption); cursor: pointer; font-size: var(--text-caption); padding: var(--space-1) var(--space-3); border-radius: var(--radius-xs); }
.tb-clear:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.tb-clear:disabled { color: var(--color-text-disabled); cursor: default; }
.tb-input, .tb-select { flex: 1; min-width: 0; padding: var(--space-2) var(--space-3); border: 1px solid var(--color-border); border-radius: var(--radius-sm); background: var(--color-bg-tertiary); color: var(--color-text-primary); font-size: var(--text-sm); outline: none; font-family: inherit; }
.tb-input:focus, .tb-select:focus { border-color: var(--color-border-focus-soft); }

/* 树收起后的恢复条：窄竖条，hover 提示可展开 */
.tree-reopen {
  width: 14px; flex-shrink: 0; display: flex; align-items: center; justify-content: center;
  background: var(--color-bg-secondary); border-right: 1px solid var(--color-border);
  color: var(--color-text-muted); cursor: pointer;
}
.tree-reopen:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
/* 拖拽分割线：1px 视觉线由 ::after 画，命中区 5px，左右各 -2px 收回，
   布局占位回到 1px。原来这条是 4px 宽、透明、实实在在占位的，
   加上左树自己的 border-right，树与编辑区之间就多出 4px 空缝；
   hover 时整条又变成 4px 宽的蓝色块，看着像线突然变粗。 */
.tree-splitter {
  position: relative; width: 5px; flex: 0 0 5px; margin: 0 -2px; z-index: 2;
  cursor: col-resize; background: transparent;
  transition: background-color var(--transition-fast);
}
.tree-splitter::after {
  content: ''; position: absolute; top: 0; bottom: 0; left: 2px; width: 1px;
  background: var(--color-border);
  transition: background-color var(--transition-fast);
}
.tree-splitter:hover { background: var(--color-accent-bg); }
.tree-splitter:hover::after { background: var(--color-accent-border-strong); }

/* Markdown 渲染（复用统一插件样式） */
.markdown-body { color: var(--color-text-primary); font-size: var(--text-md); line-height: 1.7; word-break: break-word; }
.markdown-body :deep(h1), .markdown-body :deep(h2), .markdown-body :deep(h3), .markdown-body :deep(h4) { margin: var(--space-5) 0 var(--space-4); line-height: 1.3; }
.markdown-body :deep(h1) { font-size: var(--text-2xl); border-bottom: 1px solid var(--color-border); padding-bottom: var(--space-3); }
.markdown-body :deep(h2) { font-size: var(--text-xl); border-bottom: 1px solid var(--color-border); padding-bottom: var(--space-2); }
.markdown-body :deep(h3) { font-size: var(--text-lg); }
.markdown-body :deep(p) { margin: var(--space-4) 0; }
/* 链接：深色底下浏览器默认的「蓝字 + 实下划线」最刺眼，压成 accent 文字 + 极淡下划线，
   悬停才加亮。正文里的链接读起来应该像文字，不像被框住的东西。 */
.markdown-body :deep(a) {
  color: var(--color-accent-ink);
  text-decoration: none;
  border-bottom: 1px solid var(--color-accent-border);
  transition: color var(--transition-fast), border-color var(--transition-fast);
}
.markdown-body :deep(a:hover) { color: var(--color-accent-hover); border-bottom-color: var(--color-accent); }
/* wiki 链接没有 href（避免 DOMPurify 过滤伪协议），补手型与虚下划线让它可点 */
.markdown-body :deep(a.qd-wiki) {
  cursor: pointer;
  padding: 0 2px;
  border-radius: var(--radius-xs);
  border-bottom: 1px dashed var(--color-accent-border);
}
.markdown-body :deep(a.qd-wiki:hover) { background: var(--color-accent-bg); border-bottom-color: var(--color-accent); }
.markdown-body :deep(code) { background: var(--color-bg-tertiary); padding: var(--space-1) var(--space-2); border-radius: var(--radius-xs); font-family: var(--font-mono); font-size: var(--text-md); }
/* 代码块：容器承载「右下角复制」的定位，pre 自己管滚动 */
.markdown-body :deep(.md-code) { position: relative; margin: var(--space-4) 0; }
.markdown-body :deep(.md-code pre) { margin: 0; }
.markdown-body :deep(pre) { background: var(--color-bg-tertiary); padding: var(--space-4) var(--space-5); border-radius: var(--radius-sm); overflow: auto; }
.markdown-body :deep(.md-code-copy) {
  position: absolute;
  top: var(--space-2);
  right: var(--space-2);
  display: flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-popover-bg);
  color: var(--color-text-muted);
  cursor: pointer;
  opacity: 0;
  transition: opacity var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast);
}
.markdown-body :deep(.md-code:hover .md-code-copy),
.markdown-body :deep(.md-code-copy:focus-visible) { opacity: 1; }
.markdown-body :deep(.md-code-copy:hover) { color: var(--color-text-primary); border-color: var(--color-border-focus-soft); }
.markdown-body :deep(.md-code-copy svg) { width: 14px; height: 14px; }
.markdown-body :deep(pre code) { background: none; padding: 0; }
.markdown-body :deep(blockquote) { border-left: 3px solid var(--color-border-focus); margin: var(--space-4) 0; padding: var(--space-1) var(--space-5); color: var(--color-text-muted); }
.markdown-body :deep(ul), .markdown-body :deep(ol) { padding-left: var(--space-7); margin: var(--space-4) 0; }
.markdown-body :deep(table) { border-collapse: collapse; margin: var(--space-4) 0; }
.markdown-body :deep(th), .markdown-body :deep(td) { border: 1px solid var(--color-border); padding: var(--space-2) var(--space-4); }
.markdown-body :deep(img) { max-width: 100%; }
/* 数学公式：与 AI 对话页同一套容器规则（见 utils/mathMarkdown.ts） */
.markdown-body :deep(.md-math-inline) { display: inline; }
.markdown-body :deep(.md-math-block) { display: block; margin: var(--space-4) 0; overflow-x: auto; overflow-y: hidden; }
.markdown-body :deep(.md-math-block .katex-display) { margin: 0; }
.markdown-body :deep(.md-math-raw) {
  font-family: var(--font-mono); font-size: var(--text-sm);
  white-space: pre-wrap; word-break: break-word; color: var(--color-text-secondary);
}

/* 隐藏的导入 file input */
.ns-file-input { display: none; }
.ne-print-frame { position: absolute; left: -9999px; top: 0; width: 0; height: 0; border: none; }

/* 保存态：挤在 ne-head 那一行，不新增高度 */
.ne-save { display: inline-flex; align-items: center; gap: var(--space-1); flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-caption); }
.ne-save.saving { color: var(--color-text-muted); }
.ne-save.saved { color: var(--color-success-ink); }
.ne-save.failed { color: var(--color-danger-ink); }
.ne-save-spin { animation: ne-save-rotate 1s linear infinite; }
@keyframes ne-save-rotate { to { transform: rotate(360deg); } }
.ne-updated { flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-caption); }
.ne-tags datalist { display: none; }

/* 搜索结果：标题 + 正文命中片段两行 */
.sr-row .tn-icon { flex-shrink: 0; color: var(--color-text-muted); }
.sr-text { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.sr-title { font-size: var(--text-md); color: var(--color-text-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sr-snippet { font-size: var(--text-caption); color: var(--color-text-caption); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* 新建模板下拉：复用浮层那套 token（popover 底 + 边框 + 阴影），不另造色彩 */
.tt-menu-anchor { position: relative; flex-shrink: 0; }
.tt-pop {
  position: absolute; top: 100%; left: 0; z-index: var(--z-dropdown); min-width: 160px;
  margin-top: var(--space-1); padding: var(--space-1);
  display: flex; flex-direction: column; gap: var(--space-1);
  border: 1px solid var(--popover-border-color); border-radius: var(--radius-sm);
  background: var(--color-popover-bg); box-shadow: var(--shadow-md);
}
.tt-pop-item {
  padding: var(--space-2) var(--space-3); border: none; border-radius: var(--radius-xs);
  background: transparent; color: var(--color-text-primary); text-align: left;
  font-family: inherit; font-size: var(--text-sm); cursor: pointer; white-space: nowrap;
}
.tt-pop-item:hover { background: var(--color-bg-hover); }
.tt-pop-row { display: flex; align-items: center; gap: var(--space-1); }
.tt-pop-row .tt-pop-item { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.tt-pop-del {
  width: 22px; height: 22px; flex-shrink: 0; display: flex; align-items: center; justify-content: center;
  border: none; border-radius: var(--radius-xs); background: transparent;
  color: var(--color-text-muted); cursor: pointer;
}
.tt-pop-del:hover { background: var(--color-bg-hover); color: var(--color-danger-ink); }

/* 修订历史覆盖层：与 ne-graph-overlay 同款，铺满编辑区、z-index 10 压在内容上；
   顶部留一条 tab 高度，tab 栏（z-index 11）浮在最上面仍可点。 */
.ne-history-overlay {
  position: absolute; inset: 0; z-index: var(--z-dropdown); padding-top: var(--space-9);
  display: flex; flex-direction: column; background: var(--color-bg-primary);
}
.nh-head {
  display: flex; align-items: center; gap: var(--space-2); flex-shrink: 0;
  padding: var(--space-2) var(--space-4); border-bottom: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}
.nh-head-icon { color: var(--color-accent-ink); flex-shrink: 0; }
.nh-title { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); }
.nh-count { font-size: var(--text-xs); color: var(--color-text-muted); }
.nh-spacer { flex: 1; }
.nh-icon-btn {
  display: inline-flex; align-items: center; justify-content: center;
  width: 26px; height: 26px; flex-shrink: 0;
  border: 1px solid var(--color-border); border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary); color: var(--color-text-muted); cursor: pointer;
}
.nh-icon-btn:hover { color: var(--color-accent-ink); border-color: var(--color-accent-border); }
.nh-body { flex: 1; min-height: 0; display: flex; }
.nh-list {
  width: 300px; flex-shrink: 0; overflow-y: auto; padding: var(--space-2);
  border-right: 1px solid var(--color-border); background: var(--color-bg-secondary);
}
.nh-empty { padding: var(--space-6) var(--space-4); color: var(--color-text-caption); font-size: var(--text-caption); }
/* 右侧预览空态居中收口，不与左侧列表空态共用左上角对齐 */
.nh-preview > .nh-empty { flex: 1; display: flex; align-items: center; justify-content: center; text-align: center; }
.nh-loading { display: flex; align-items: center; justify-content: center; padding: var(--space-8); }
.nh-spinner {
  width: 22px; height: 22px; border: 2px solid var(--color-border);
  border-top-color: var(--color-accent); border-radius: var(--radius-full);
  animation: ne-save-rotate 0.9s linear infinite;
}
.nh-item {
  position: relative;
  display: block; width: 100%; text-align: left; margin-bottom: var(--space-1);
  padding: var(--space-2) var(--space-3);
  border: 1px solid transparent; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-primary); cursor: pointer; font-family: inherit;
}
.nh-item:hover { background: var(--color-bg-hover); }
.nh-item.active { background: var(--color-select-bg); }
.nh-item.active::before {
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
.nh-item-top { display: flex; align-items: baseline; gap: var(--space-2); }
.nh-time { font-size: var(--text-xs); color: var(--color-text-secondary); flex-shrink: 0; font-variant-numeric: tabular-nums; }
.nh-reason {
  font-size: var(--text-2xs); color: var(--color-accent-ink); flex-shrink: 0;
  padding: 0 var(--space-2); border-radius: var(--radius-full); background: var(--color-accent-bg);
}
.nh-excerpt {
  margin-top: var(--space-1); font-size: var(--text-caption); color: var(--color-text-caption);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.nh-preview { flex: 1; min-width: 0; display: flex; flex-direction: column; background: var(--color-bg-primary); }
.nh-preview-meta {
  display: flex; align-items: center; gap: var(--space-2); flex-shrink: 0;
  padding: var(--space-3) var(--space-4); border-bottom: 1px solid var(--color-border);
}
.nh-preview-diff { flex: 1; min-height: 0; overflow: auto; padding: var(--space-3) var(--space-4); }
.nh-preview-text {
  flex: 1; min-height: 0; margin: 0; padding: var(--space-4);
  overflow: auto; white-space: pre-wrap; word-break: break-word;
  color: var(--color-text-primary); font-family: var(--font-mono); font-size: var(--text-sm); line-height: 1.6;
}
.nh-preview-foot {
  flex-shrink: 0; display: flex; justify-content: flex-end;
  padding: var(--space-3) var(--space-4); border-top: 1px solid var(--color-border);
}

/* 900px 窄窗：树自动收起、大纲自动关闭后，分屏若仍左右并排，源码和预览
   各只剩半宽。这里改成上下单栏，两块各占一半高度、各自滚动。 */
@media (max-width: 900px) {
  .ne-split { flex-direction: column; }
  .ne-editor {
    flex: 1 1 0;
    border-right: none;
    border-bottom: 1px solid var(--color-border);
  }
  .ne-editor.ne-editor-only { border-bottom: none; }
  .ne-preview { flex: 1 1 0; min-height: 0; }
}
</style>
