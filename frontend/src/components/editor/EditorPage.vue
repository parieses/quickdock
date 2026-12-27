<script setup lang="ts">
/**
 * 内置编辑器窗口页面（#/editor）。
 *
 * 三层分工：
 *   - 本页持有「文件状态」（内容基线 / 编码 / EOL / 摘要 / 只读原因 / 会话），
 *     负责读、存、冲突三选一、关闭确认、左侧树与搜索、Ctrl+P；
 *   - ConfigEditor 只当「文本面板」用（关掉它自带状态栏），不持有文件语义。
 *     一个文件只有一份真值，否则「存了没存」会两边各说一套；
 *   - Go 侧 services/editor 负责授权、编码保持、原子写、目录索引与内容搜索。
 *
 * 为什么不重写一个面板：SFTP 远端编辑/环境配置早就复用 ConfigEditor（见
 * SftpFileEditor 头注释），各自实现一套只会让快捷键、降级路径、配色慢慢漂移。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { Dialogs, Events } from '@wailsio/runtime'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle, ChevronRight, ChevronsLeft, FileDiff, FileText, Loader, X,
} from '@lucide/vue'
import ConfigEditor from '../ConfigEditor.vue'
import FilePreviewPane from '../FilePreviewPane.vue'
import QdModal from '../QdModal.vue'
import EditorTree from './EditorTree.vue'
import EditorSearchPane from './EditorSearchPane.vue'
import EditorScmPane from './EditorScmPane.vue'
import EditorDiffPane from './EditorDiffPane.vue'
import EditorDiffTable from './EditorDiffTable.vue'
import EditorHistoryPane from './EditorHistoryPane.vue'
import EditorAiDiffPane from './EditorAiDiffPane.vue'
import EditorAiPane from './EditorAiPane.vue'
import EditorTerminalPanel from './EditorTerminalPanel.vue'
import EditorQuickOpen from './EditorQuickOpen.vue'
import EditorOutlinePane from './EditorOutlinePane.vue'
import EditorMenuBar from './EditorMenuBar.vue'
import EditorProjectMenu from './EditorProjectMenu.vue'
import EditorTitleBar from './EditorTitleBar.vue'
import EditorRail from './EditorRail.vue'
import {
  EditorGrant, EditorAiComplete, EditorQuitDecision, EditorRead, EditorRecoveryDrop, EditorRecoveryDropAll,
  EditorRecoveryList, EditorRecoverySave, EditorRecoveryTake, EditorSave, EditorSessionLoad,
  EditorSessionSave, EditorSetDirtyCount, EditorStat, EditorTakeAiDiffRequest, EditorTakeOpenFolderRequest, EditorTakeOpenRequest,
} from '../../../bindings/quickdock/services/editor/editorservice'
import type {
  EditorPaneHandle, EditorTab, ScmBranches, ScmCommit, ScmConflictState, ScmStatus, ScmStash, SessionData, TreeMutation,
} from './editorTypes'
import type { OutlineEntry } from '../../utils/aiCodeEditor'
import { unwrap, apiErrorCode } from '../../utils/api'
import { RevealInExplorer } from '../../../bindings/quickdock/services/system/systemservice'
import { copyToClipboard } from '../../utils/clipboard'
import { baseName, dirOf, pathCovers, relUnder, replacePathPrefix, samePath, splitAbsolute } from '../../utils/editorPath'
import { defaultEolFor } from '../../utils/editorDefaults'
import { historyUnifiedDiff } from '../../utils/editorHistory'
import { useEditorChangeMarks } from './useEditorChangeMarks'
import { useEditorBlame } from './useEditorBlame'
import { useEditorViewPrefs } from './useEditorViewPrefs'
import { useEditorScm } from './useEditorScm'
import { useEditorShortcuts } from './useEditorShortcuts'
import { useEditorSession } from './useEditorSession'
import { useEditorTabs } from './useEditorTabs'
import { isMarkdownPath, previewKindOf } from '../../utils/editorPreview'
import { bumpIndexVersion, markRecent } from '../../utils/editorIndexCache'
import { scmHasConflicts, scmRelInRoot } from '../../utils/editorScm'
import FileIcon from './FileIcon.vue'
import { getErrorMessage } from '../../utils/error'
import { reportError } from '../../utils/reportError'
import { log } from '../../utils/logger'
import { useToast } from '../../composables/useToast'

/** Go 侧 editorFile 的镜像（返回体是 ApiResult.data，没有生成的 model 类型）。 */
interface EditorFile {
  path: string
  content: string
  encoding: string
  eol: string
  size: number
  digest: string
  modTime: string
  readOnly: boolean
  truncated: boolean
  mixedEOL: boolean
  note: string
}

interface EditorSaveResult {
  path: string
  digest: string
  size: number
  modTime: string
  encoding: string
  eol: string
}

type Tab = EditorTab

const { t } = useI18n()
const toast = useToast()

const tabs = ref<Tab[]>([])
const active = ref(0)
/** 冲突弹层：保存时磁盘摘要与基线不符。disk 是异步读回的磁盘正文，用来并排看差异 */
const conflict = ref<{
  tab: Tab
  digest: string
  modTime: string
  size: number
  disk: string
  diskLoading: boolean
  diskError: string
} | null>(null)
const conflictDiff = computed(() => {
  const c = conflict.value
  if (!c || c.diskLoading || c.diskError) return { diff: '', degraded: false }
  return historyUnifiedDiff(c.disk, c.tab.content, c.tab.name)
})
/**
 * 本地历史面板挂在哪个文件上（绝对路径）。null = 不显示。
 * 不是标签：历史是「某个文件的附视图」，不该占用标签栏、也不参与会话恢复。
 */
const historyFor = ref<string>('')
/** 关闭脏标签的确认。批量关闭（关闭其它/右侧/全部）时这里会有一组 */
const closingTabs = ref<Tab[]>([])

const sidebarOpen = ref(true)
const sidebarView = ref<'tree' | 'search' | 'scm' | 'outline' | 'ai'>('tree')
// 底部终端面板：首次打开才挂载（terminalMounted），之后常驻；开关只切 visible，
// 面板内部用 v-show 显隐，收起/切标签都不杀 shell。面板自己管标签与左右分屏。
const terminalMounted = ref(false)
const terminalOpen = ref(false)
const terminalPanel = ref<InstanceType<typeof EditorTerminalPanel> | null>(null)
const roots = ref<string[]>([])
const root = ref('')
const quickOpen = ref(false)

const searchRef = ref<InstanceType<typeof EditorSearchPane> | null>(null)

// —— SCM（源代码管理）状态与全部 Git 动作：已抽到 useEditorScm ——
const {
  scm, scmLoading, scmError, scmRepo, scmRepoRoot, scmConflict,
  scmCount, branchLabel, scmErrorText, scmBusy, scmHasStaged,
  scmAbsOfRepoRel, loadScm, scheduleScm, clearScmTimer, refreshScm,
  scmCommit, scmAiMessage, scmStageFiles, scmBranchList, scmCheckout, scmCreateBranch,
  scmPull, scmPush, scmMerge, scmFetch, scmAmend, scmDeleteBranch, scmCheckoutRemote,
  scmConflictContinue, scmConflictAbort, scmDiscard, scmLoadLog, scmLoadStashes,
  scmStashSave, scmStashApply, scmStashDrop,
} = useEditorScm({
  root, t, toast,
  onReplacedInFiles: (paths) => onReplacedInFiles(paths),
  onTreeMutated: (p) => onTreeMutated(p),
})


/**
 * 预览内搜索的开关状态。编辑器里暂不启用（Esc 归页面），只保证组件受控。
 * 预览标签用 v-if 挂载（见模板注释），没有跨标签的残留状态需要复位。
 */
const previewSearching = ref(false)
// ---- 视图偏好（只存本机）：抽在 useEditorViewPrefs（同目录） ----
const {
  showMinimap, lineWrap, indentSize, indentTabs, showChangeMarks, showBlame,
  edTheme, autoSave, autoSaveDelay, scrollPastEnd,
} = useEditorViewPrefs()
/** 缩进是全局视图偏好（与小地图/软换行同源），不对单个文件生效 */
const INDENTS = [
  { size: 2, tabs: false },
  { size: 4, tabs: false },
  { size: 8, tabs: false },
  { size: 4, tabs: true },
]
function indentLabel(size: number, tabs: boolean): string {
  return tabs ? t('editorIndentTabs', { n: size }) : t('editorIndentSpaces', { n: size })
}
function setIndent(size: number, tabs: boolean) {
  indentMenu.value = false
  indentSize.value = size
  indentTabs.value = tabs
}

/**
 * Git 未提交改动的行标记（gutter 竖线）：缓存、在飞合并、按标签判新旧那一整套
 * 都是自包含的，抽到了 useEditorChangeMarks（同目录），这里只拿回响应式表与操作。
 */
const { NO_MARKS, changeMarks, refreshChangeMarks, dropChangeMarks, clearChangeMarkCache } =
  useEditorChangeMarks(showChangeMarks)
/** 每个标签的 ConfigEditor 实例。用普通 Map：这些实例不需要响应式，只需要能调方法 */
const paneRefs = new Map<string, EditorPaneHandle>()
/**
 * 已经被激活过的标签。
 *
 * 编辑器面板用 v-show 保状态（undo 栈 / 滚动位置），但 v-show 一样会把组件真正
 * 挂载出来 —— 每个打开过的标签都常驻一个 CodeMirror。20 个标签就是 20 个内核，
 * 而用户通常只在看其中一个。这里改成「首次激活才挂载」：没看过的标签不建内核，
 * 看过的照旧 v-show 保活，行为和原来一致。
 */
const visitedTabs = reactive(new Set<Tab>())

const current = computed<Tab | undefined>(() => tabs.value[active.value])
const currentPath = computed(() => current.value?.path ?? '')
const currentDirty = computed(() => !!current.value && current.value.content !== current.value.saved)

// —— 标签栏交互（右键菜单 / 最近关闭 / 拖拽 / 滚轮）：已抽到 useEditorTabs ——
const {
  closedStack, tabCtx, dragging, dropAt, tabsEl,
  closeTab, closeNow, reopenClosed,
  onTabCtx, closeCtx, ctxClose, ctxCloseOthers, ctxCloseRight, ctxCloseAll,
  ctxCopyPath, ctxReveal, ctxSaveAs, ctxTogglePreview,
  onTabDragStart, onTabDragOver, onTabDrop, resetTabDrag,
  onTabsWheel, onTabsDragOver, revealTab,
} = useEditorTabs({
  tabs, active, current, requestClose, removeTab, openAt, load, saveAs, revealOn,
  focusPane: (path) => paneRefs.get(path)?.focus?.(),
  toast, t,
})
/**
 * 交给搜索面板的「未保存路径」名单。
 *
 * 不要在模板里写 `dirtyTabs.map(...)`：那会在**每次重渲染**都造一个新数组，
 * 父组件因为任何一个无关状态变化重渲染时，子组件的 props 引用都变，跟着白跑一遍。
 */
const dirtyTabPaths = computed(() => dirtyTabs.value.map((t) => t.path))
const lineCount = computed(() => {
  const s = current.value?.content ?? ''
  if (!s) return 1
  // 逐字符 charCodeAt 循环 + split('\n') 都不合适：split 会为每一行分配一个
  // 子串（3 万行的文件 = 3 万个字符串对象），而 computed 在每次击键都会重算，
  // 一秒内产生的垃圾够触发多轮 GC。indexOf 扫描是零分配，且比两者都快。
  let n = 1
  let i = -1
  while ((i = s.indexOf('\n', i + 1)) !== -1) n++
  return n
})

/**
 * 面包屑：树根（或盘符）到当前文件的逐级路径。
 *
 * 只显示根以内的相对段：绝对路径从 `E:` 开始铺一串，前几段对每个文件都一样，
 * 白白挤掉了真正有信息量的文件名。文件不在当前根里时退回绝对路径——
 * 那时「我在哪」比「省几个字」重要。
 */
interface Crumb {
  name: string
  path: string
  isDir: boolean
}
const crumbs = computed<Crumb[]>(() => {
  const p = current.value?.path
  if (!p) return []
  let segs = splitAbsolute(p)
  if (!segs.length) return []
  const r = root.value
  if (r && pathCovers(r, p)) {
    const idx = segs.findIndex((s) => samePath(s, r))
    if (idx >= 0) segs = segs.slice(idx)
  }
  return segs.map((s, i) => ({
    // 树根那一段用它的 basename（`E:/` 的 basename 是空串，退回原样）
    name: (r && samePath(s, r) ? baseName(r) : baseName(s)) || s,
    path: s,
    isDir: i < segs.length - 1,
  }))
})

/**
 * 会话恢复期间挂起两件会「逐个目录重载」的事：切树根、按当前文件展开定位。
 *
 * restoreSession 是一个 for 循环逐个 openAt，每次都会把 root 切到该标签所在目录、
 * 把 revealPath 指到该文件；树对这两个值各有一个 watch(reload)，于是刷新一次就把
 * 每个标签所在的目录都 ListDir 了一遍（用户看到侧栏好几个目录挨个转圈）。恢复期间
 * 一律不切，等循环结束后只定一次根、只展开当前标签那一条链。
 */
const restoring = ref(false)

// —— 会话恢复 / 恢复副本 / 退出确认 / 会话保存：已抽到 useEditorSession ——
const {
  isDirtyTab, dirtyTabs, recoveryOpen, recoveryBusy, recoveries, recoveryTime, sizeLabel,
  scheduleRecovery, flushRecovery, flushRecoveryNow, dropRecovery, loadRecoveries,
  onRecoveryRestore, onRecoveryDiscard, onRecoveryDiscardAll,
  quitAsk, quitAskBusy, quitSaveProgress,
  syncDirtyCount, onQuitRequest, onQuitCancel, onQuitDiscard, onQuitSaveAll,
  restoreSession, scheduleSessionSave, flushSession, onBeforeUnload,
  clearRecoveryTimer, clearSessionTimer,
} = useEditorSession({
  tabs, active, current, currentPath, roots, root, restoring,
  openAt, pushRoot, load, save, toast, t,
})

/** 面包屑点了目录之后，让树展开到那一层（清空时树跟随当前文件） */
const treeFocus = ref('')
const treeReveal = computed(() => (restoring.value ? '' : treeFocus.value || currentPath.value))

function openCrumb(c: Crumb) {
  if (!c.isDir) {
    currentPane()?.focus?.()
    return
  }
  sidebarOpen.value = true
  sidebarView.value = 'tree'
  treeFocus.value = c.path
}

// ---- 状态栏的编码 / 换行符切换 ----
// 只改「保存时写什么格式」，不动内存里的文本：用户切编码的意图是「把这份存成
// UTF-8」，而不是「现在就把我看到的字重新解释一遍」（后者会直接毁掉内容）。
const encMenu = ref(false)
const eolMenu = ref(false)
const indentMenu = ref(false)
const ENCODINGS = ['utf-8', 'utf-8-bom', 'gbk', 'utf-16le', 'utf-16be']
const EOLS = ['lf', 'crlf']

function encLabel(enc: string): string {
  switch (enc) {
    case 'utf-8': return 'UTF-8'
    case 'utf-8-bom': return 'UTF-8 BOM'
    case 'gbk': return 'GBK'
    case 'utf-16le': return 'UTF-16 LE'
    case 'utf-16be': return 'UTF-16 BE'
    default: return enc ? enc.toUpperCase() : '—'
  }
}

function setEncoding(enc: string) {
  encMenu.value = false
  const tab = current.value
  if (!tab || tab.diff || tab.encoding === enc) return
  tab.encoding = enc
  tab.conv = t('editorConvertOnSave', { enc: encLabel(enc), eol: eolLabel(tab.eol) })
}

function setEol(eol: string) {
  eolMenu.value = false
  const tab = current.value
  if (!tab || tab.diff || tab.eol === eol) return
  tab.eol = eol
  tab.conv = t('editorConvertOnSave', { enc: encLabel(tab.encoding), eol: eolLabel(eol) })
}


function pushRoot(d: string) {
  if (!d) return
  if (roots.value.some((r) => pathCovers(r, d))) return
  roots.value = [...roots.value, d].slice(-8)
}

/**
 * 关闭一个「打开过的目录」：从列表里划掉 + 关掉它名下的标签。
 *
 * 「目录关了、它的文件还开着一排」是这一版之前的状态，用户当成 bug 报上来——
 * 划掉一个项目就是不再看这个项目，标签留在那儿既不说明来源，也挡着别的标签。
 *
 * 但有未保存内容的标签**不关**，与「删除文件」同一口径：文件还在磁盘上，
 * 关掉等于静默丢内容，而且 removeTab 会连恢复副本一起删（那是最后的兜底）。
 * 保留 + 提示，用户保存或自己关。
 *
 * 移除的是当前根时必须换到别的根：树指着一个不在列表里的目录，下拉里没有一项
 * 是选中态，用户点别的目录之后就再也切不回「幽灵根」。
 * 落点取原位置那一项（列表末尾就退一格），保持「划掉这一行，这一行让位给下一行」。
 */
function forgetRoot(r: string) {
  const idx = roots.value.findIndex((x) => samePath(x, r))
  if (idx < 0) return
  const next = roots.value.filter((_, i) => i !== idx)
  // 只剩一条时界面不给点（下拉里没有 ×），这里再兜一次底
  if (!next.length) return
  let keptDirty = 0
  for (const tb of [...tabs.value]) {
    if (!pathCovers(r, tb.path)) continue
    // 不用 isDirty(tb)：它是类型守卫，在 continue 之后会把 tb 收窄成 never
    if (tb.content !== tb.saved) {
      keptDirty += 1
      continue
    }
    paneRefs.delete(tb.path)
    removeTab(tb)
  }
  if (samePath(root.value, r)) root.value = next[Math.min(idx, next.length - 1)]
  roots.value = next
  if (keptDirty) toast.error(t('editorRootForgotKeptDirty', { n: keptDirty }))
}

// ---- 项目切换（顶部菜单栏「转到」后面那颗按钮） ----

/**
 * 「最近」清单跨会话留一份：编辑器窗口常开常关，只靠会话里的 roots 的话，
 * 重开窗口后下拉里就只剩本次打开过的目录，历史项目全没了。
 * localStorage 足够——路径敏感信息本来就落在用户自己机器上。
 */
const RECENT_ROOTS_KEY = 'qd-editor-recent-roots'

function readRecentRoots(): string[] {
  try {
    const raw: unknown = JSON.parse(localStorage.getItem(RECENT_ROOTS_KEY) || '[]')
    return Array.isArray(raw) ? raw.filter((x): x is string => typeof x === 'string') : []
  } catch {
    // 损坏的 localStorage 当空清单处理：历史记录不是关键数据，不值得打断开窗
    return []
  }
}

/** 只增不删的历史记录；下拉清单由 recentRoots computed 合并生成 */
const recentStored = ref<string[]>(readRecentRoots())

/**
 * 下拉里的清单：本次会话打开过的目录倒序在前（最近点开的最靠上），
 * 历史记录兜底排在后面。roots 按打开顺序存（slice(-8) 追加），所以要 reverse。
 */
const recentRoots = computed<string[]>(() => {
  const list: string[] = []
  for (const r of [...roots.value].reverse()) {
    if (!list.some((x) => samePath(x, r))) list.push(r)
  }
  for (const r of recentStored.value) {
    if (!list.some((x) => samePath(x, r))) list.push(r)
  }
  return list.slice(0, 12)
})

watch(recentRoots, (list) => {
  try {
    localStorage.setItem(RECENT_ROOTS_KEY, JSON.stringify(list))
  } catch {
    // 隐私模式写不进去就算了：下拉退化为只显示本次会话的目录
  }
})

/** 下拉里选中一个项目：授权 + 换根 + 回到资源管理器（与「打开文件夹」同一套落点） */
async function pickRecentRoot(d: string) {
  if (samePath(root.value, d)) {
    sidebarOpen.value = true
    sidebarView.value = 'tree'
    return
  }
  try {
    await EditorGrant(d)
    pushRoot(d)
    root.value = d
    sidebarOpen.value = true
    sidebarView.value = 'tree'
  } catch (e) {
    reportError(e, 'EditorPage.pickRecentRoot')
  }
}

/**
 * 下拉里的 ×：目录还在本次会话里就走 forgetRoot（连标签一起收），
 * 只是历史记录就直接划掉。
 */
function removeRecentRoot(d: string) {
  if (roots.value.some((x) => samePath(x, d))) {
    forgetRoot(d)
  } else {
    recentStored.value = recentStored.value.filter((x) => !samePath(x, d))
  }
}

/**
 * 打开文件后同步树根。
 * 当前根看不见这个文件就切过去——否则打开完文件，左侧树还指着别的地方，
 * 用户第一反应是「文件树坏了」。
 */
function syncRootShell(path: string) {
  const d = dirOf(path)
  if (restoring.value) return
  pushRoot(d)
  if (!root.value || !pathCovers(root.value, path)) root.value = d
}

/** 模板 ref 回调给的是组件实例，这里收口成 EditorPaneHandle（与 defineExpose 一一对应） */
function setPaneRef(path: string, el: unknown) {
  if (el) paneRefs.set(path, el as EditorPaneHandle)
  else paneRefs.delete(path)
}

function revealOn(tab: Tab, line: number) {
  if (line <= 0) return
  const inst = paneRefs.get(tab.path)
  if (inst && !tab.loading) {
    inst.revealLine?.(line)
    tab.pendingLine = 0
  } else {
    tab.pendingLine = line
  }
}

async function openAt(path: string, line = 0, silent = false) {
  // 未命名标签的伪路径只是内部 key，即便真有个文件同名也不能命中它——
  // 否则打开真文件会把用户还没保存的内容换成那个文件的内容。
  const exist = tabs.value.findIndex((x) => !x.diff && !x.aiDiff && !x.untitled && samePath(x.path, path))
  if (exist >= 0) {
    active.value = exist
    const hit = tabs.value[exist]
    // 已经开在预览里的 Markdown 被「跳到第 N 行」命中：先切回源码，
    // 否则 revealOn 写进去的 pendingLine 没有编辑器接，看起来就是没跳到。
    if (hit.preview && line > 0 && isMarkdownPath(hit.path)) {
      hit.preview = false
      await load(hit)
    } else if (hit.content === hit.saved && !hit.loading) await load(hit)
    revealOn(hit, line)
    syncRootShell(hit.path)
    markRecent(hit.path)
    return
  }
  const tab = reactive<Tab>({
    path,
    name: baseName(path),
    content: '',
    saved: '',
    encoding: '',
    eol: '',
    digest: '',
    readOnly: false,
    note: '',
    loading: true,
    error: '',
    caret: { line: 1, col: 1 },
    pendingLine: line,
    conv: '',
    size: 0,
    modTime: '',
    stale: false,
    // Markdown 默认预览；但带行号打开（搜索结果 Ctrl+Shift+F 命中第 30 行、
    // 会话恢复的光标位置）必须给源码——预览里没法跳到某一行的某一段，
    // 那样「点搜索结果」会变成「打开了这篇文档，自己找吧」。
    preview: previewKindOf(path) !== '' && !(line > 0 && isMarkdownPath(path)),
    diff: null,
    aiDiff: null,
    untitled: false,
  })
  tabs.value.push(tab)
  // 会话恢复期间不逐个激活：切到每个标签都会挂载它的 CodeMirror（见模板里的懒挂载），
  // 20 个标签就等于开窗时一口气建 20 个内核——哪怕只有最后一个留在屏幕上。
  // 整批结束由 restoreSession 统一设 active。
  if (!restoring.value) active.value = tabs.value.length - 1
  await load(tab)
  if (tab.error) {
    // 会话恢复时文件可能已被删除或授权被撤销：静默跳过，不要让用户每次启动
    // 都看到一排「读取失败」的红标签。用户主动打开的路径则保留错误便于排查。
    if (silent) removeTab(tab)
    return
  }
  syncRootShell(tab.path)
  revealOn(tab, line)
  // 「最近打开」只记真正读成功的文件：QuickOpen 里点一条打不开的路径，
  // 下次还会排在最前面，那一栏就成了错误提示收集器。
  markRecent(tab.path)
}

/**
 * 从源代码管理里点开一个文件：在编辑区开「更改前 / 更改后」对比标签。
 *
 * 不复用 openAt：那个会读文件内容把标签标成可编辑，而差异视图的数据来自 git，
 * 正文区根本不放 ConfigEditor。两者共用同一个 path 是刻意的——标签栏显示同一个
 * 文件名、树里也高亮它，用户不必猜「这个 diff 是哪个文件的」。
 */
function openDiff(absPath: string, repoRel: string, status: string) {
  const repoRoot = scmRepoRoot.value || root.value
  if (!repoRoot || !repoRel) return
  const hit = tabs.value.findIndex((x) => !!x.diff && samePath(x.path, absPath))
  if (hit >= 0) {
    active.value = hit
    return
  }
  tabs.value.push(reactive<Tab>({
    path: absPath,
    name: baseName(absPath),
    content: '',
    saved: '',
    encoding: '',
    eol: '',
    digest: '',
    readOnly: true,
    note: '',
    loading: false,
    error: '',
    caret: { line: 1, col: 1 },
    pendingLine: 0,
    conv: '',
    size: 0,
    modTime: '',
    stale: false,
    preview: false,
    diff: { repoRoot, file: repoRel, status },
    aiDiff: null,
    untitled: false,
  }))
  active.value = tabs.value.length - 1
}

/**
 * 从 AI 工具卡片送来的 diff：开一个只读的逐 hunk 视图标签。
 *
 * base 取当前磁盘正文（AI 刚写完的样子）。如果用户在收到 diff 后又手改过文件，
 * 逐块撤销前的行内容校验会挡住，不会拿旧行号去改错地方。
 */
async function openAiDiff(path: string, diff: string) {
  if (!path || !diff) return
  const hit = tabs.value.findIndex((x) => !!x.aiDiff && samePath(x.path, path))
  if (hit >= 0 && tabs.value[hit].aiDiff?.diff === diff) {
    active.value = hit
    return
  }
  try {
    const d = unwrap<EditorFile>(await EditorRead(path))
    if (!d) throw new Error('empty result')
    const tab = reactive<Tab>({
      path,
      name: baseName(path),
      content: '',
      saved: '',
      encoding: d.encoding,
      eol: d.eol,
      digest: d.digest,
      readOnly: true,
      note: '',
      loading: false,
      error: '',
      caret: { line: 1, col: 1 },
      pendingLine: 0,
      conv: '',
      size: d.size,
      modTime: d.modTime,
      stale: false,
      preview: false,
      diff: null,
      aiDiff: { path, diff, base: d.content },
      untitled: false,
    })
    // 同一文件已有上一轮 AI diff：替换，而不是堆一叠同名标签
    if (hit >= 0) tabs.value.splice(hit, 1, tab)
    else tabs.value.push(tab)
    active.value = hit >= 0 ? hit : tabs.value.length - 1
  } catch (e) {
    reportError(e, 'EditorPage.openAiDiff')
  }
}

/** 逐 hunk 勾选后落盘：走普通 EditorSave，摘要校验 / 编码 / 本地历史全复用 */
async function onAiDiffApply(text: string) {
  const tab = current.value
  const ai = tab?.aiDiff
  if (!tab || !ai) return
  try {
    const d = unwrap<EditorFile>(await EditorRead(ai.path))
    if (!d) throw new Error('empty result')
    const r = unwrap<EditorSaveResult>(await EditorSave(ai.path, text, d.digest, d.encoding, d.eol))
    if (!r) throw new Error('empty result')
    // 同一文件若也开着普通标签：没脏的同步到回滚后的内容，脏的只亮黄点
    for (const t of tabs.value) {
      if (t === tab || t.diff || t.aiDiff || t.untitled || !samePath(t.path, ai.path)) continue
      if (t.content === t.saved) {
        t.content = text
        t.saved = text
        t.digest = r.digest
        t.size = r.size
        t.modTime = r.modTime
        t.stale = false
        // 正文同步靠 ConfigEditor 对 modelValue 的 watch，这里不用再调 setValue
        // （它本来就没在 defineExpose 里，之前那行 `?.setValue?.()` 是一直没执行的死代码）
        void refreshChangeMarks(t)
      } else {
        t.stale = true
      }
    }
    removeTab(tab)
    scheduleScm(300)
    toast.success(t('editorAiDiffApplied'))
  } catch (e) {
    reportError(e, 'EditorPage.onAiDiffApply')
  }
}

async function openPaths(paths: string[]) {
  for (const p of paths) await openAt(p)
}

/** 打开一组目录作为工作区根（资源管理器「用 QuickDock 编辑器打开文件夹」）。 */
async function openRoots(roots: string[]) {
  for (const r of roots) {
    await EditorGrant(r)
    pushRoot(r)
    root.value = r
    sidebarOpen.value = true
    sidebarView.value = 'tree'
  }
}

/**
 * 树里完成了一次文件系统变动（新建 / 改名 / 移动 / 删除），同步标签与树根。
 *
 * 移动与删除的处理**必须**分开：
 *  - 移动/改名：标签换 path，目录移动要连子树下的标签一起换。路径一律用后端
 *    回的规范化值，不能用前端拼的——软链解引用、Windows 大小写会让拼出来的
 *    路径和授权表的口径错开，下一次保存直接撞「未授权」。
 *  - 删除：脏标签不关，留在原地标黄点。文件已经从磁盘上没了，直接关掉等于
 *    静默丢弃用户刚敲的内容；这正是 A1 恢复副本要兜住的场景，但能救一次就
 *    不该靠它兜。
 */
function onTreeMutated(p: TreeMutation) {
  // 树的任何一次新建/改名/移动/删除都让 QuickOpen 的索引作废：
  // 那份缓存是模块级的，树刷新动不了它，不 bump 就会出现「刚建的文件 Ctrl+P 搜不到」。
  bumpIndexVersion()
  // 新建/删除/改名都会改变 git 看到的改动清单，重查一次（连续操作只跑最后一趟）
  scheduleScm(400)
  if (p.deleted) {
    const gone = p.deleted
    let keptDirty = 0
    for (const tb of [...tabs.value]) {
      if (!pathCovers(gone, tb.path)) continue
      // 不用 isDirty(tb)：它是 `t is Tab` 的类型守卫，在 `if (isDirty(tb)) {...continue}`
      // 之后会把 tb 收窄成 never，后面的 tb.path 就报「不存在于 never」。
      if (tb.content !== tb.saved) {
        // 内容还在这个标签里。标黄点 + 保住标签，由用户自己另存为到别处；
        // Ctrl+S 会因为目标不存在而失败，那正好是一次提醒。
        tb.stale = true
        keptDirty += 1
        continue
      }
      paneRefs.delete(tb.path)
      removeTab(tb)
    }
    if (keptDirty) toast.error(t('editorDeletedKeepDirty', { n: keptDirty }))
    // 根目录（或它的祖先）被删掉后树会指向一个不存在的路径，退到第一个还活着的根
    if (pathCovers(gone, root.value)) {
      const next = roots.value.find((r) => !pathCovers(gone, r))
      root.value = next ?? ''
    }
    return
  }
  const from = p.from
  const to = p.to
  if (!from || !to) return
  for (const tb of tabs.value) {
    const np = replacePathPrefix(tb.path, from, to)
    if (samePath(np, tb.path)) continue
    // 标签的 key 是 path：换路径会让 ConfigEditor 重建，先清掉旧实例引用，
    // 避免 paneRefs 里留一条永远不再被读到的僵尸（与另存为同一处理）。
    paneRefs.delete(tb.path)
    // 改动标记也按 path 存：不清旧 key，关掉这个标签时只删新 path，
    // 旧 path 那一份会一直留在 changeMarks 里
    dropChangeMarks(tb.path)
    tb.path = np
    tb.name = baseName(np)
  }
  for (let i = 0; i < roots.value.length; i += 1) {
    roots.value[i] = replacePathPrefix(roots.value[i], from, to)
  }
  if (pathCovers(from, root.value)) root.value = replacePathPrefix(root.value, from, to)
  scheduleSessionSave()
}

/**
 * 跨文件替换之后：把「磁盘内容变了、本地又没有未保存改动」的标签重读一遍。
 *
 * 有未保存改动的文件后端已经整批跳过（那条判断在 Go 侧，理由是用户正在写的内容
 * 优先），所以这里只处理干净标签。不重读的话，用户看到的是替换前的内容，
 * 下一次 Ctrl+S 还会按旧正文覆盖回去——替换等于白做。
 */
async function onReplacedInFiles(paths: string[]) {
  bumpIndexVersion()
  const targets: Tab[] = []
  for (const tb of [...tabs.value]) {
    if (tb.loading || tb.error) continue
    if (tb.content !== tb.saved) continue
    if (!paths.some((p) => samePath(p, tb.path))) continue
    targets.push(tb)
  }
  // 并行重读：一次跨文件替换可能命中几十个已打开标签，串行 await 会让界面
  // 等 N 次 IPC 往返。每个 load 只改自己那个 tab 的字段，互不依赖。
  await Promise.all(targets.map((tb) => load(tb)))
}

// ---- 顶部菜单栏动作（EditorMenuBar 只画一级标题与下拉，动作全在这里）----

/** 当前标签的编辑器实例。ConfigEditor 暴露的方法见它的 defineExpose */
function currentPane() {
  return current.value ? (paneRefs.get(current.value.path) ?? null) : null
}

function openSearchPane() {
  sidebarOpen.value = true
  sidebarView.value = 'search'
  void nextTick(() => searchRef.value?.focus())
}

/** Ctrl+Shift+O / 转到菜单「转到符号」：打开大纲面板并立刻抽一次符号 */
function gotoOutline() {
  sidebarOpen.value = true
  sidebarView.value = 'outline'
  scheduleOutline(0)
}

// ---- 左侧活动栏：资源管理器 / 搜索 / 源代码管理 ----

/**
 * 点活动栏图标。点「当前视图」= 收起侧栏，与桌面编辑器一致：
 * 三个入口常驻，多出来的那个「收起」按钮就不必每次都被找到。
 */
function selectView(v: 'tree' | 'search' | 'scm' | 'outline' | 'ai') {
  if (sidebarOpen.value && sidebarView.value === v) {
    sidebarOpen.value = false
    return
  }
  sidebarView.value = v
  sidebarOpen.value = true
  if (v === 'search') void nextTick(() => searchRef.value?.focus())
  if (v === 'scm') void loadScm()
  // 切到大纲时立刻按当前标签重抽一次：别把上次打开时残留的符号行号拿来点
  if (v === 'outline') scheduleOutline(0)
}

function openScmPane() {
  sidebarOpen.value = true
  sidebarView.value = 'scm'
  void loadScm()
}

// ---- AI 工作区（活动栏第 5 个视图）：对当前文件描述需求，AI 直接改文件 ----

/**
 * 当前激活的文本标签（AI 面板的「附带当前文件」chip 数据源）。预览/差异/未命名
 * 标签都不算：它们没有一份可指给 AI 的真实文件。
 */
const aiActiveFile = computed(() => {
  const tb = current.value
  if (!tb || tb.preview || tb.diff || tb.aiDiff || tb.untitled || tb.loading || tb.error) return null
  return { path: tb.path, name: tb.name }
})

/** 侧栏标题：跟着活动栏的选中项走，切了视图就得跟着换字，否则标题是一句谎话 */
const sideTitle = computed(() => {
  if (sidebarView.value === 'search') return t('editorSearchTitle')
  if (sidebarView.value === 'scm') return t('editorScmTitle')
  if (sidebarView.value === 'outline') return t('editorOutlineTitle')
  if (sidebarView.value === 'ai') return t('editorAiTitle')
  return t('editorTreeTitle')
})

// —— 行内 blame：行尾「作者 · 时间」。 ——
// 只画当前激活且干净的标签：blame 按行号归属，dirty 后行号会漂，宁可不画也不
// 画错位。文档一变扩展自己清装饰（见 aiCodeEditor 的 blameField），重算时机
// 只有三处：切标签、保存成功、外部重载完成——都是「行号重新可信」的时刻。
const { refreshBlame, clearBlameCache } = useEditorBlame({
  showBlame,
  current,
  scmRepo,
  scmRepoRoot,
  paneRefs,
})
watch([active, showBlame, scmRepoRoot, scmRepo], () => {
  void refreshBlame()
  scheduleOutline(150)
})

// —— 大纲面板：从激活标签的整篇语法树抽符号。 ——
// 树在编辑器内核里已按文档版本缓存（minimapTree），这里只是消费，不重新解析。
const outlineItems = ref<OutlineEntry[]>([])
let outlineTimer = 0
/** 立即重抽一次大纲（从当前标签的编辑器内核取，解析树有缓存，成本很低） */
function refreshOutlineNow() {
  window.clearTimeout(outlineTimer)
  const inst = current.value ? paneRefs.get(current.value.path) : null
  outlineItems.value = inst?.getOutline?.() ?? []
}
function scheduleOutline(delay = 250) {
  window.clearTimeout(outlineTimer)
  outlineTimer = window.setTimeout(refreshOutlineNow, delay)
}
function onOutlineGo(line: number) {
  const tab = current.value
  if (!tab || !Number.isFinite(line)) return
  const inst = paneRefs.get(tab.path)
  if (!inst) {
    // 编辑器实例还没挂上（懒挂载 / 正在重读）：先记待跳，onPaneReady 会补上
    tab.pendingLine = line
    return
  }
  inst.revealLine?.(line)
  inst.focus?.()
}

// —— AI 续写（窄版内联补全）：Ctrl+\ / 菜单「AI 续写」触发。 ——
// 拿光标前后上下文 → 后端一次性问模型 → ghost text 预览。Tab 才插入，Esc/打字
// 即消失；不做自动逐键补全（要 FIM 端点，多数 provider 不支持）。
const aiGhostBusy = ref(false)
async function aiCompleteAtCursor() {
  const tab = current.value
  if (!tab || aiGhostBusy.value || tab.preview || tab.diff || tab.aiDiff || tab.loading || tab.error) return
  const inst = paneRefs.get(tab.path)
  if (!inst) return
  const { prefix, suffix } = inst.getContext?.() ?? { prefix: '', suffix: '' }
  if (!prefix.trim() && !suffix.trim()) return
  aiGhostBusy.value = true
  try {
    const r = unwrap<{ text?: string }>(await EditorAiComplete(tab.path, prefix, suffix, tab.name))
    if (r?.text) inst.showGhost?.(r.text)
  } catch (e) {
    reportError(e, 'EditorPage.aiCompleteAtCursor')
  } finally {
    aiGhostBusy.value = false
  }
}

/**
 * 新建「未命名」标签：Ctrl+N / 菜单「新建」都只做这一件事——不弹系统对话框。
 *
 * 先问路径再写字是「还没打一个字就先决定放哪」，VS Code / 记事本都是先给空白页，
 * 保存时再问。伪路径只在标签系统内部当 key，任何读盘/写盘路径都必须先经过
 * saveAs 换成真实路径；它不进会话、不参与磁盘变化检测，关掉就没有了。
 */
let untitledSeq = 0
function newUntitled() {
  untitledSeq += 1
  const fake = `untitled-${untitledSeq}`
  const tab = reactive<Tab>({
    path: fake,
    name: t('editorUntitledName', { n: untitledSeq }),
    content: '',
    saved: '',
    encoding: 'utf-8',
    eol: defaultEolFor(''),
    digest: '',
    readOnly: false,
    note: '',
    loading: false,
    error: '',
    caret: { line: 1, col: 1 },
    pendingLine: 0,
    conv: '',
    size: 0,
    modTime: '',
    stale: false,
    preview: false,
    diff: null,
    aiDiff: null,
    untitled: true,
  })
  tabs.value.push(tab)
  active.value = tabs.value.length - 1
  void nextTick(() => paneRefs.get(fake)?.focus?.())
}

/** 目标是否已存在。未命名标签第一次保存时用它挡住「覆盖已有文件」 */
async function targetExists(path: string): Promise<boolean> {
  try {
    await EditorRead(path)
    return true
  } catch (e) {
    if (apiErrorCode(e) === 'editor_not_exist') return false
    throw e
  }
}

async function openFileDialog() {
  try {
    const raw = await Dialogs.OpenFile({
      Title: t('editorMenuOpenFile'),
      AllowsMultipleSelection: true,
      CanChooseDirectories: false,
    })
    const list = (Array.isArray(raw) ? raw : raw ? [raw] : []).filter(Boolean)
    if (!list.length) return
    // 对话框选中的路径本身就是「用户点名」，与文件搜索/打开方式同一条授权口径
    for (const p of list) await EditorGrant(p)
    await openPaths(list)
  } catch (e) {
    reportError(e, 'EditorPage.openFileDialog')
  }
}

async function openFolderDialog() {
  try {
    const raw = await Dialogs.OpenFile({
      Title: t('editorMenuOpenFolder'),
      CanChooseDirectories: true,
      CanChooseFiles: false,
    })
    const dir = (Array.isArray(raw) ? raw[0] : raw) || ''
    if (!dir) return
    await EditorGrant(dir)
    pushRoot(dir)
    root.value = dir
    sidebarOpen.value = true
    sidebarView.value = 'tree'
  } catch (e) {
    reportError(e, 'EditorPage.openFolderDialog')
  }
}

/**
 * 另存为：内容写到新路径，当前标签改成指向新文件。
 *
 * 不新开一个标签——用户点「另存为」的意图是「从现在开始改这份」；留一个旧路径的
 * 标签，下次 Ctrl+S 就会存到已经不想再动的那份文件上。
 * baseDigest 传空：目标可能是已有文件，对话框已经替我们确认过一次覆盖。
 */
async function saveAs(target?: Tab) {
  // 菜单/快捷键不传（用当前标签）；批量「保存并关闭」会把列表里的具体标签传进来，
  // 否则未命名标签的首次保存会存到别的标签上。
  const tab = target ?? current.value
  // 预览标签没有正文可另存：让它走到 EditorSave 就是把一个空文件写到新路径
  if (!tab || tab.preview || tab.diff || tab.aiDiff || tab.loading || tab.error) return
  try {
    const raw = await Dialogs.SaveFile({
      Title: t('editorMenuSaveAs'),
      Filename: tab.untitled ? 'untitled.txt' : tab.name,
      // 未命名标签没有「所在目录」这个概念：传空字段让对话框用上次访问的目录
      ...(tab.untitled ? {} : { Directory: dirOf(tab.path) }),
      CanCreateDirectories: true,
    })
    const target = String(raw ?? '').trim()
    if (!target) return
    await EditorGrant(target)
    // 未命名标签里一个字都没写就选了已有文件：保存对话框确认的是「另存为」，
    // 用户未必意识到那会清空一个既有文件。空正文时不覆盖，让他换个名字。
    if (tab.untitled && !tab.content.trim() && await targetExists(target)) {
      toast.error(t('editorUntitledExists'))
      return
    }
    // 第一次落盘不谈「保留磁盘格式」——按目标扩展名定 EOL（.bat/.ps1 用 LF 会出错）；
    // 但如果用户在状态栏手动切过格式（conv 非空），以他的选择为准。
    const eol = tab.untitled && !tab.conv ? defaultEolFor(target) : (tab.eol || 'lf')
    const r = unwrap<EditorSaveResult>(
      await EditorSave(target, tab.content, '', tab.encoding || 'utf-8', eol),
    )
    if (!r) throw new Error('empty result')
    // 标签的 key 是 path：换路径会让 ConfigEditor 重建，先清掉旧实例引用，
    // 避免 paneRefs 里留一条永远不再被读到的僵尸。
    paneRefs.delete(tab.path)
    dropChangeMarks(tab.path)
    // 自动保存定时器也按 path 存：旧 key 的定时器到点后仍会拿旧 path 去 save，
    // 而那个路径已经不该再被写了
    window.clearTimeout(autoSaveTimers.get(tab.path) ?? 0)
    autoSaveTimers.delete(tab.path)
    tab.path = r.path
    tab.name = baseName(r.path)
    tab.saved = tab.content
    tab.digest = r.digest
    tab.encoding = r.encoding
    tab.eol = r.eol
    tab.size = r.size
    tab.modTime = r.modTime
    tab.readOnly = false
    tab.note = ''
    tab.conv = ''
    tab.untitled = false
    syncRootShell(tab.path)
    scheduleSessionSave(0)
    scheduleScm(300)
    void refreshChangeMarks(tab)
    void refreshBlame()
    scheduleOutline(300)
    // 保存成功不弹「已保存」：标签上的未保存圆点消失本身就是反馈。
  } catch (e) {
    reportError(e, 'EditorPage.saveAs')
  }
}

/** 打开/聚焦底部终端面板。首次打开挂载面板，之后只是取消隐藏（会话保活）。 */
function openTerminal() {
  terminalMounted.value = true
  terminalOpen.value = true
}

/** Ctrl+` 与菜单「显示/隐藏终端」共用：有内容时收起，收起时恢复 */
function toggleTerminal() {
  if (!terminalOpen.value) terminalMounted.value = true
  terminalOpen.value = !terminalOpen.value
}

function onMenuAction(id: string) {
  const tab = current.value
  switch (id) {
    case 'new': newUntitled(); break
    case 'open-file': void openFileDialog(); break
    case 'open-folder': void openFolderDialog(); break
    case 'save': if (tab) void save(tab); break
    case 'save-as': void saveAs(); break
    case 'history': if (tab && !tab.diff && !tab.aiDiff && !tab.preview && !tab.untitled) historyFor.value = tab.path; break
    case 'close': if (tab) closeTab(tab); break
    case 'close-others': requestClose(tabs.value.filter((x) => x !== tab)); break
    case 'close-all': requestClose([...tabs.value]); break
    case 'reopen-closed': void reopenClosed(); break
    case 'next-tab':
    case 'prev-tab': switchTab(id === 'next-tab' ? 1 : -1); break
    case 'undo': currentPane()?.undo?.(); break
    case 'redo': currentPane()?.redo?.(); break
    case 'find': currentPane()?.openFind?.(); break
    case 'replace': currentPane()?.openReplace?.(); break
    case 'toggle-sidebar': sidebarOpen.value = !sidebarOpen.value; break
    case 'view-tree':
      sidebarOpen.value = true
      sidebarView.value = 'tree'
      break
    case 'view-search': openSearchPane(); break
    case 'view-scm': openScmPane(); break
    case 'view-ai':
      sidebarOpen.value = true
      sidebarView.value = 'ai'
      break
    case 'view-outline':
      sidebarOpen.value = true
      sidebarView.value = 'outline'
      scheduleOutline(50)
      break
    case 'goto-symbol': gotoOutline(); break
    case 'quick-open': toggleQuickOpen(); break
    case 'fold-all': currentPane()?.foldAll?.(); break
    case 'unfold-all': currentPane()?.unfoldAll?.(); break
    case 'fold-cursor': currentPane()?.foldAtCursor?.(); break
    case 'toggle-minimap': showMinimap.value = !showMinimap.value; break
    case 'toggle-wrap': lineWrap.value = !lineWrap.value; break
    case 'toggle-scroll-past-end': scrollPastEnd.value = !scrollPastEnd.value; break
    case 'toggle-changes':
      showChangeMarks.value = !showChangeMarks.value
      clearChangeMarkCache()
      for (const t of tabs.value) void refreshChangeMarks(t)
      break
    case 'toggle-blame':
      showBlame.value = !showBlame.value
      clearBlameCache()
      void refreshBlame()
      break
    case 'ai-complete': void aiCompleteAtCursor(); break
    case 'terminal-toggle': toggleTerminal(); break
    case 'terminal-new': openTerminal(); void nextTick(() => terminalPanel.value?.newTab()); break
    case 'terminal-split': openTerminal(); void nextTick(() => terminalPanel.value?.splitPane()); break
    case 'terminal-close-all': terminalPanel.value?.closeAll(); break
    case 'theme-default': edTheme.value = 'default'; break
    case 'theme-nord': edTheme.value = 'nord'; break
    case 'theme-dracula': edTheme.value = 'dracula'; break
    case 'theme-solarized': edTheme.value = 'solarized'; break
  }
}

/** 扩展名 → i18n key：语言显示名也走字典（R8），不再把英文名写死在页面里 */
const LANG_NAME_KEYS: Record<string, string> = {
  ts: 'editorLangTypeScript', tsx: 'editorLangTypeScript',
  js: 'editorLangJavaScript', jsx: 'editorLangJavaScript', mjs: 'editorLangJavaScript',
  vue: 'editorLangVue', go: 'editorLangGo', py: 'editorLangPython', rs: 'editorLangRust',
  java: 'editorLangJava', c: 'editorLangC', h: 'editorLangC', cpp: 'editorLangCpp',
  cc: 'editorLangCpp', hpp: 'editorLangCpp', cs: 'editorLangCSharp', json: 'editorLangJson',
  yml: 'editorLangYaml', yaml: 'editorLangYaml', md: 'editorLangMarkdown',
  html: 'editorLangHtml', css: 'editorLangCss', scss: 'editorLangScss', less: 'editorLangLess',
  sh: 'editorLangShell', bash: 'editorLangShell', sql: 'editorLangSql', xml: 'editorLangXml',
  kt: 'editorLangKotlin', kts: 'editorLangKotlin', php: 'editorLangPhp', rb: 'editorLangRuby',
  lua: 'editorLangLua', toml: 'editorLangToml', ini: 'editorLangIni', conf: 'editorLangConfig',
  env: 'editorLangEnv',
  // go.mod / go.sum 有自己的着色规则（见 aiCodeEditor 的 goModLanguage）
  mod: 'editorLangGoModule', sum: 'editorLangChecksum',
}

/** 状态栏的「语言」：按扩展名给个人话名字，认不出就显示大写后缀 */
function langLabel(p: string): string {
  const n = baseName(p)
  const i = n.lastIndexOf('.')
  if (i <= 0) return t('editorPlainText')
  const ext = n.slice(i + 1).toLowerCase()
  const key = LANG_NAME_KEYS[ext]
  return key ? t(key) : ext.toUpperCase()
}

async function load(tab: Tab) {
  // 预览标签不读正文：内容由 FilePreviewPane 自己按路径取（图片/PDF/音视频走
  // 本地媒体服务流式出，Markdown 读源码再渲染）。这里只把 loading 放掉，
  // 并把 content/saved 一起清成空串——预览标签因此「天然不脏」，
  // save、退出握手、恢复副本全都不必再加一遍 mode 判断。
  if (tab.preview) {
    tab.content = ''
    tab.saved = ''
    tab.conv = ''
    tab.stale = false
    tab.error = ''
    tab.loading = false
    return
  }
  tab.loading = true
  tab.error = ''
  try {
    const d = unwrap<EditorFile>(await EditorRead(tab.path))
    if (!d) throw new Error('empty result')
    tab.name = baseName(d.path)
    tab.content = d.content
    tab.saved = d.content
    tab.encoding = d.encoding
    tab.eol = d.eol
    tab.digest = d.digest
    tab.readOnly = d.readOnly
    tab.note = d.note
    tab.size = d.size
    tab.modTime = d.modTime
    tab.conv = ''
    // 刚按磁盘读了一遍，黄点自然该消失（下面 size/modTime 也换了新基线）
    tab.stale = false
  } catch (e) {
    tab.error = getErrorMessage(e)
    // 读失败已经变成「红标签」，黄点没有意义了（它就是磁盘出问题的提示）
    tab.stale = false
    log.warn('Editor', 'read failed: ' + tab.path, e)
  } finally {
    tab.loading = false
  }
  void refreshChangeMarks(tab)
  // blame 的 watch 只盯 active/showBlame/scmRepoRoot：active 变化发生在读盘之前，
  // 那一刻 tab 还在 loading，被「干净才画」拦下后就没人再补。读完后若是当前
  // 标签必须补一次，否则刚打开的文件永远不出 blame（保存/切标签才出现）。
  if (tabs.value[active.value] === tab && !tab.error) void refreshBlame()
}

interface StatResult {
  path: string
  exists: boolean
  changed: boolean
  modTime: string
  size: number
}

/**
 * 比对磁盘现状：切标签、窗口重新获得焦点、保存失败后各跑一次。
 *
 * 不脏的标签直接换成磁盘内容——用户没在这里改东西，以磁盘为准是对的（VS Code 同）。
 * 脏的只亮黄点等用户决定：拿磁盘内容覆盖用户手上正在写的东西，是这里唯一不能做的事。
 *
 * 只 stat 不回读：一次 IPC 搬 N 个 size/mtime，成本可忽略；回读会把每次切标签
 * 变成几百 KB 的 IO。
 */
async function checkStale(onlyActive = false) {
  const pool = onlyActive ? [current.value] : tabs.value
  const list = pool.filter((t): t is Tab => !!t && !t.untitled && !t.aiDiff && !t.error && !t.loading && !!t.modTime)
  if (!list.length) return
  let res: StatResult[] | null
  try {
    res = unwrap<StatResult[]>(
      await EditorStat(list.map((t) => ({ path: t.path, modTime: t.modTime, size: t.size }))),
    )
  } catch (e) {
    // 检测失败不打扰用户：它由后台时机触发，不是用户动作；真冲突还有保存时的摘要校验。
    log.warn('Editor', 'stat check failed', e)
    return
  }
  if (!res) return
  for (const r of res) {
    const tab = tabs.value.find((t) => !t.diff && !t.aiDiff && samePath(t.path, r.path))
    if (!tab) continue
    if (!r.changed) {
      if (tab.stale) tab.stale = false
      continue
    }
    // 磁盘那份没了也走黄点，不直接 load：load 会把它变成红标签（内容全丢），
    // 而用户手上可能还有改到一半的东西，得让他自己选。
    // tab.conv 非空也要拦：正文没变但用户切过编码/EOL，静默重读会把那个选择抹掉。
    // 这里不用 isDirty（它是 `tab is Tab` 守卫，在 || 里被否定后会把 tab 收窄成 never）。
    const dirty = tab.content !== tab.saved
    if (dirty || tab.conv || !r.exists) {
      tab.stale = true
      continue
    }
    await load(tab)
  }
}

/**
 * 正在写盘的标签。同一标签同时只允许一次 EditorSave。
 *
 * 没有这道闸时：自动保存（debounce 到点）与手动 Ctrl+S 撞在一起，两次请求带的是
 * **同一个** baseDigest；先到的那个成功并把磁盘摘要换了，后到的必然拿到
 * `editor_changed` —— 用户啥也没干，却弹出一个「文件已被外部修改」的冲突框。
 * 自动保存把这个概率从「手快点两下」放大到「每次打字停顿」。
 */
const savingPaths = new Set<string>()
/**
 * 写盘期间又被要求保存的标签 → 补存那次要不要静默。
 *
 * 只靠上面那道闸会漏一种情况：写入 v1 的过程中用户又敲了几个字变成 v2，接着按
 * Ctrl+S —— 请求被闸挡掉且不会再有下一次触发（自动保存关着时尤其明显），v2 就
 * 一直挂在那儿，而用户以为已经存了。这里记一笔，当前这趟写完后立刻补存。
 *
 * 静默与否取「合并后最响的那个」：自动保存和手动保存抢同一段时间时，手动那次
 * 必须给出反馈（成功/失败），否则用户按了 Ctrl+S 却什么都没看到。
 */
const pendingResave = new Map<string, boolean>()

async function save(tab: Tab, opts?: { silent?: boolean }) {
  // 未命名标签没有磁盘路径可写：Ctrl+S 的语义在这里就是「第一次保存」，
  // 直接走另存为问路径。存成功后 saveAs 会清掉 untitled 标记。
  if (tab.untitled) { void saveAs(tab); return }
  // 预览标签没有正文。这一句不能省：Ctrl+S 落到预览标签上时，下面那句
  // 「content === saved 就 return」看着会拦住，但用户一旦切过预览/源码
  // 或者标签刚建好（两者都是空串）以外的任何路径，EditorSave 就会拿空内容
  // 覆盖磁盘上的原文件——一个「看看图」的动作把文件清空，是最不能犯的错。
  if (tab.preview || tab.diff || tab.aiDiff) return
  if (tab.loading || tab.error) return
  if (tab.readOnly) {
    toast.error(t('editorReadOnlyHint'))
    return
  }
  // 正文没变但用户切了编码/EOL：必须照样写一次，否则「转成 UTF-8」只会是
  // 状态栏上的一个字符串，磁盘上的文件一个字节都没动。
  if (tab.content === tab.saved && !tab.conv) return
  // 同标签已有一次写在飞：记一笔待补存（见 pendingResave 的说明），不要并发写。
  if (savingPaths.has(tab.path)) {
    pendingResave.set(tab.path, (pendingResave.get(tab.path) ?? true) && !!opts?.silent)
    return
  }
  savingPaths.add(tab.path)
  try {
    const r = unwrap<EditorSaveResult>(
      await EditorSave(tab.path, tab.content, tab.digest, tab.encoding, tab.eol),
    )
    if (!r) throw new Error('empty result')
    tab.saved = tab.content
    tab.conv = ''
    tab.digest = r.digest
    tab.encoding = r.encoding
    tab.eol = r.eol
    tab.size = r.size
    tab.modTime = r.modTime
    // 刚写完盘，磁盘那份就是我这份：黄点必须清，否则 1s 后 stat 比对又会亮回来
    tab.stale = false
    void refreshChangeMarks(tab)
    void refreshBlame()
    scheduleOutline(300)
    // 保存成功不弹「已保存」：标签上的未保存圆点消失本身就是反馈（静默自动保存同款）。
    // 失败才打断：自动保存失败不打扰（转速一次就 toast 一次会刷屏），手动保存才报错。
    // （见下方 catch 的 opts?.silent 判断）
  } catch (e) {
    if (apiErrorCode(e) === 'editor_changed') {
      const data = (e as { data?: Record<string, unknown> })?.data ?? {}
      conflict.value = {
        tab,
        digest: String(data.digest ?? ''),
        modTime: String(data.modTime ?? ''),
        size: Number(data.size ?? 0),
        disk: '',
        diskLoading: true,
        diskError: '',
      }
      void loadConflictDisk(tab)
      return
    }
    // 自动保存失败不打扰用户：磁盘满/权限这类问题在手动保存时才值得打断，
    // 而自动保存每停顿一次就 toast 一次，会变成一屏红字。
    // 静默只压掉 toast，不是把失败整个吞掉：日志仍要留痕。
    reportError(e, 'EditorPage.save', { silent: !!opts?.silent })
  } finally {
    savingPaths.delete(tab.path)
    // 写完这一趟，把期间攒下的那次补存掉；静默标记沿用合并后的结果。
    // 标签已经关掉（用户选了「丢弃修改」）就不再补存——那等于把他刚丢的内容写回去。
    const pendingSilent = pendingResave.get(tab.path)
    if (pendingSilent !== undefined) {
      pendingResave.delete(tab.path)
      if (tabs.value.includes(tab)) void save(tab, { silent: pendingSilent })
    }
  }
}

// ---- 自动保存 ----

/** 每个标签的自动保存定时器，key 是 tab.path */
const autoSaveTimers = new Map<string, number>()

/**
 * 自动保存：用户改动后 debounce 一段时间写盘。
 *
 * 挂在编辑器的 update:modelValue 上而不是 watch(content)：watch 在**切标签**时
 * 也会触发（换成了另一个标签的正文），于是「点开一个带未保存内容的标签看一眼」
 * 就会把它自动写进磁盘——恢复副本里那份用户还没确认的内容被静默落盘，是最不该
 * 发生的事。只有真正敲键盘产生的 onChange 才排这一趟。
 */
function scheduleAutoSave(tab: Tab) {
  if (!autoSave.value) return
  if (tab.preview || tab.diff || tab.aiDiff || tab.untitled || tab.loading || tab.error || tab.readOnly) return
  if (tab.content === tab.saved && !tab.conv) return
  // 磁盘已被外部改过（黄点）时不自动写：那一定撞摘要校验、当场弹冲突框，
  // 而用户此刻正在打字，弹框会打断他。等他按 Ctrl+S 或点黄点自己决定。
  if (tab.stale) return
  window.clearTimeout(autoSaveTimers.get(tab.path) ?? 0)
  autoSaveTimers.set(tab.path, window.setTimeout(() => {
    autoSaveTimers.delete(tab.path)
    // 若此刻已有一次写在飞，save 会把它记进 pendingResave 并在写完后补存，
    // 不必在这里自己重排（那样会和那次补存重复写一遍）。
    void save(tab, { silent: true })
  }, autoSaveDelay.value))
}

/** 关掉自动保存时，把还在排队的定时器一起撤掉（否则关掉开关后仍会写一次盘） */
watch(autoSave, (on) => {
  if (on) return
  for (const t of autoSaveTimers.values()) window.clearTimeout(t)
  autoSaveTimers.clear()
})

function requestClose(list: Tab[]) {
  const uniq = [...new Set(list)].filter((t) => tabs.value.includes(t))
  if (!uniq.length) return
  if (uniq.some((t) => t.content !== t.saved)) {
    closingTabs.value = uniq
    return
  }
  closeNow(uniq)
}

function removeTab(tab: Tab) {
  const i = tabs.value.indexOf(tab)
  if (i < 0) return
  // 清掉自动保存定时器与「写完后补存」的标记，避免标签关掉后还会被保存
  window.clearTimeout(autoSaveTimers.get(tab.path) ?? 0)
  autoSaveTimers.delete(tab.path)
  pendingResave.delete(tab.path)
  // 懒挂载的「已知集合」也要摘掉，否则 Set 一直拿着已关标签的引用（内存泄漏）
  visitedTabs.delete(tab)
  // 只有最后一个同路径的标签关掉时才摘改动标记：diff 标签与普通标签共用同一个
  // path，先关 diff 就把标记删了，普通标签的 gutter 会突然空掉。
  if (!tabs.value.some((x) => x !== tab && samePath(x.path, tab.path))) dropChangeMarks(tab.path)
  // 副本跟着标签走：它保护的是「这个标签还没存的内容」，标签都没了再在下次启动
  // 弹出来提示恢复，等于让用户重新面对一份他刚刚明确丢弃的东西。
  // 但 diff 标签共用源文件的真实 path——关掉它不该把同一文件普通标签的副本清掉。
  if (!tab.diff && !tab.aiDiff) void dropRecovery(tab.path)
  tabs.value.splice(i, 1)
  if (tabs.value.length === 0) {
    active.value = 0
  } else if (active.value >= tabs.value.length) {
    active.value = tabs.value.length - 1
  } else if (active.value > i) {
    active.value -= 1
  }
}

/**
 * 从本地历史恢复某一版：只把正文放回标签，**不直接写盘**。
 * 用户还得按 Ctrl+S，走正常的摘要校验 + 编码/EOL 保持 —— 这也是「又存了一版」
 * 的时机，旧版因此不会凭空消失（新一次保存又会把恢复前的当前版存进历史）。
 */
function onHistoryRestore(content: string, encoding: string, eol: string) {
  const tab = tabs.value.find((x) => !x.diff && !x.aiDiff && !x.preview && samePath(x.path, historyFor.value))
  historyFor.value = ''
  if (!tab || tab.loading || tab.readOnly) return
  tab.content = content
  const encChanged = !!encoding && encoding !== tab.encoding
  const eolChanged = !!eol && eol !== tab.eol
  if (encChanged) tab.encoding = encoding
  if (eolChanged) tab.eol = eol
  // 格式和旧版不同才算「待转换」；一致就不给状态栏挂一条无意义的 conv 提示
  tab.conv = encChanged || eolChanged
    ? t('editorConvertOnSave', { enc: encLabel(tab.encoding), eol: eolLabel(tab.eol) })
    : ''
  // 正文写回 tab.content 后，ConfigEditor 会根据 modelValue 的 watch 同步到 CodeMirror
  // （关闭面板后用户看到的就是恢复的内容）；这里不再另调 setValue。
  toast.success(t('editorHistoryRestored'))
}

/**
 * 冲突弹层要让用户看见「磁盘上现在是什么」，而不只是 size/mtime 三个数字。
 * 读的是当前磁盘正文（EditorRead 不校验摘要，正是这里想要的）；读失败只显示错误，
 * 不偷偷把「我的内容」当成磁盘版画进表里——那会让对比变成一句谎言。
 */
async function loadConflictDisk(tab: Tab) {
  try {
    const d = unwrap<EditorFile>(await EditorRead(tab.path))
    if (!d) throw new Error('empty result')
    if (conflict.value?.tab !== tab) return
    conflict.value.disk = d.content
    conflict.value.diskError = ''
  } catch (e) {
    if (conflict.value?.tab === tab) conflict.value.diskError = getErrorMessage(e)
  } finally {
    if (conflict.value?.tab === tab) conflict.value.diskLoading = false
  }
}

async function onConflictReload() {
  const c = conflict.value
  conflict.value = null
  if (c) await load(c.tab)
}

async function onConflictOverwrite() {
  const c = conflict.value
  conflict.value = null
  if (!c) return
  // 用磁盘上的新摘要重试：这是用户明确选择「以我的内容为准」。
  // 不等 disk 对比正文读完——覆盖只需要冲突返回的摘要，不需要读盘结果。
  c.tab.digest = c.digest
  await save(c.tab)
}

async function onCloseSaveAndClose() {
  const list = closingTabs.value
  closingTabs.value = []
  if (!list.length) return
  const failed: string[] = []
  for (const tab of list) {
    if (tab.content === tab.saved) {
      closeNow([tab])
      continue
    }
    if (tab.untitled) {
      // 第一次保存会弹路径对话框。取消/失败时 untitled 标记还在，不能关；
      // 成功后 saveAs 已把标记清掉并填好 saved，这时才允许关闭。
      await saveAs(tab)
      if (tab.untitled) {
        failed.push(tab.name)
        break
      }
      closeNow([tab])
      continue
    }
    await save(tab)
    // 保存失败（冲突/只读）时这条和后面的都不关：让用户先处理，
    // 否则「保存并关闭」在冲突时等于静默丢弃——那是这条路径唯一不能犯的错
    if (tab.content !== tab.saved) {
      failed.push(tab.name)
      break
    }
    closeNow([tab])
  }
  if (failed.length) toast.error(t('editorCloseSaveFailed', { files: failed.join(', ') }))
}

function onCloseDiscard() {
  const list = closingTabs.value
  closingTabs.value = []
  if (list.length) closeNow(list)
}

function onCaret(tab: Tab, line: number, col: number) {
  tab.caret = { line, col }
}

function eolLabel(eol: string): string {
  return eol ? eol.toUpperCase() : '—'
}

// ---- 标签切换后补一次布局测量 ----
// v-show 隐藏的编辑器在切回来时 display 由 none 变回 flex，CM 的自动测量偶尔晚一拍，
// 表现就是「切过去是空白的，再切一次才正常」。
watch(active, async (n, old) => {
  // 记下「看过」：新激活的那个要挂载，刚离开的那个要继续保活（v-show）
  for (const idx of [old, n]) {
    const t = tabs.value[idx]
    if (t) visitedTabs.add(t)
  }
  await nextTick()
  const tab = tabs.value[active.value]
  if (tab) paneRefs.get(tab.path)?.requestMeasure?.()
  // 标签溢出时（Ctrl+Tab / Ctrl+3 切到屏幕外的那条）要把它滚进来，
  // 否则用户按了快捷键但看不出切到了哪个文件
  revealTab(active.value)
  // 切到这个标签时只查它自己：一次 IO 而不是 N 次，切标签是高频动作。
  // 窗口重新获得焦点时才查全部（那时用户刚从别的程序回来，被改的往往不止一个）。
  void checkStale(true)
  if (tab) void refreshChangeMarks(tab)
})

function onPaneReady(tab: Tab) {
  void refreshChangeMarks(tab)
  // 内容装载完成 = 行号重新可信，blame 与大纲都在这一刻补算
  void refreshBlame()
  scheduleOutline(250)
  void nextTick(() => {
    const inst = paneRefs.get(tab.path)
    inst?.requestMeasure?.()
    if (tab.pendingLine > 0) {
      inst?.revealLine?.(tab.pendingLine)
      tab.pendingLine = 0
    }
  })
}

// ---- 打开请求：窗口首次加载期间发的事件收不到，mount 后主动取一次队列 ----
async function takePending() {
  try {
    const [pathsRes, rootsRes] = await Promise.all([EditorTakeOpenRequest(), EditorTakeOpenFolderRequest()])
    const paths = unwrap<string[]>(pathsRes) ?? []
    const roots = unwrap<string[]>(rootsRes) ?? []
    if (roots.length) await openRoots(roots)
    if (paths.length) await openPaths(paths)
    if (paths.length || roots.length) return true
  } catch (e) {
    log.warn('Editor', 'take open request failed', e)
  }
  return false
}

/**
 * 窗口是「首次创建」时，Go 侧的事件几乎肯定发在页面 JS 就绪之前，唯一可靠的
 * 通道是 pending 队列。但队列的写入与页面 mount 是两个线程上的事，先后没有
 * 硬保证；这里在初始拉取之外再退避兜几次，避免出现「第一次打开是空的、
 * 再点一次才出来」。
 */
let pendingRetryTimer = 0
async function takePendingWithRetry() {
  if (await takePending()) return
  // 首次加载慢时 800ms 一次兜底仍可能扑空：改为递增等待（400ms → 800ms → 1600ms
  // → 3000ms），总窗口约 5.8s，拿到即停；定时器在卸载时撤销。
  const delays = [400, 800, 1600, 3000]
  let i = 0
  const again = () => {
    pendingRetryTimer = window.setTimeout(async () => {
      if (await takePending()) return
      i += 1
      if (i < delays.length) again()
    }, delays[i])
  }
  again()
}

/**
 * 事件已经送达 = 这批打开请求已被消费，把队列里的同一批清掉。
 * 不清的话，拖进来的路径会一直留在 pending 里，下次窗口/进程重启时
 * 被当成「没处理过的请求」再打开一遍，像是自己冒出几个标签。
 */
async function drainPending() {
  try {
    await Promise.all([EditorTakeOpenRequest(), EditorTakeOpenFolderRequest()])
  } catch (e) {
    log.warn('Editor', 'drain open request failed', e)
  }
}

/** AI diff 的 pending 队列：与 paths 同一套「窗口尚未加载完」的兜底 */
async function takePendingAiDiff() {
  try {
    const list = unwrap<Array<{ path: string; diff: string }>>(await EditorTakeAiDiffRequest()) ?? []
    for (const r of list) await openAiDiff(String(r.path ?? ''), String(r.diff ?? ''))
    return list.length > 0
  } catch (e) {
    log.warn('Editor', 'take AI diff request failed', e)
    return false
  }
}

async function drainPendingAiDiff() {
  try {
    await EditorTakeAiDiffRequest()
  } catch (e) {
    log.warn('Editor', 'drain AI diff request failed', e)
  }
}

// ---- 外部改动提示 ----

/** 正在问「重新加载还是保留我的」的标签。null = 没有弹层 */
const staleTab = ref<Tab | null>(null)

function onStaleClick(tab: Tab) {
  staleTab.value = tab
}

async function onStaleReload() {
  const tab = staleTab.value
  staleTab.value = null
  if (!tab) return
  await load(tab)
}

function onStaleKeep() {
  const tab = staleTab.value
  staleTab.value = null
  // 只清提示，不动 digest/基线：用户真按 Ctrl+S 时摘要校验照样会撞冲突弹层，
  // 「以谁的为准」这个决定留给真正要写盘的那一刻，比现在猜更准。
  if (tab) tab.stale = false
}

watch(
  [() => tabs.value.map((x) => x.path).join('|'), active, roots],
  () => scheduleSessionSave(),
)
// 光标位置也进会话（下次打开回到上次停的地方），但不值得每次停顿都写一次盘：
// 一次写就是一次后端 JSON 落盘，而它只是「恢复时的光标准星」。抬到 4s，
// 并且失焦（切到别的程序/准备关窗）时立刻补写，补上「刚移动完就切走」那一档。
watch(
  [() => current.value?.caret.line, () => current.value?.caret.col],
  () => scheduleSessionSave(4000),
)
// 正文一变就排一次副本落盘。debounce 只有一个定时器，所以切标签时先把手头那个
// 立即写完（下面那个 watch），否则它会被新标签的排期清掉，A 的最后一次改动就丢了。
watch(() => current.value?.content, () => scheduleRecovery(current.value as Tab))
watch(active, (_n, oldIdx) => {
  const prev = tabs.value[oldIdx]
  if (prev) void flushRecovery(prev)
})

// 脏标签数同步给后端。用「长度」而不是逐个比 content：标签增删改都会换掉 computed
// 的引用，长度是唯一会被退出路径真正用到的那个数，多传没有收益。
watch(() => dirtyTabs.value.length, (n) => syncDirtyCount(n))

// 换根就重新探测仓库状态：新根可能压根不是 git 仓库，留着旧列表会指错文件。
// 清空 scm 而不是留着旧的：SCM 面板里一份「上个目录」的改动清单比空白更危险。
watch(root, () => {
  scmRepo.value = true
  scm.value = null
  scmError.value = ''
  scmRepoRoot.value = ''
  scmConflict.value = null
  scheduleScm(0)
})

/** 切到别的程序时提前落一次：用户很可能就此关掉进程或重启机器 */
function onWindowBlur() {
  void flushRecoveryNow()
  // 会话（标签 / 光标 / 根）也补写一次：上面把光标那条 debounce 抬到 4s 了，
  // 光移动完光标就切走的话，不补这一下，下次打开还停在旧位置。
  void flushSession()
}

// ---- 外部改动检测的时机 ----

/** 轮询间隔。4s 与文件树的磁盘检测同频（见 EditorTree 的 TREE_WATCH_INTERVAL）：
    stat 一批文件的 size/mtime 只有 N 个 syscall，秒级跟进不肉疼；窗口隐藏时整轮
    跳过，回到前台由 focus 那次全量补上。 */
const STALE_INTERVAL = 4000
let staleTimer = 0

/**
 * 从别的程序切回来：git 切分支、脚本写盘、AI 落盘都发生在窗口不在前台的时候，
 * 这是「磁盘被改」最典型的时间点，所以这里查全部标签而不是只查当前那个。
 */
function onWindowFocus() {
  void checkStale()
  // 回到前台时补一次仓库状态：刚在别的工具里改过文件，SCM 列表不该还是旧的
  scheduleScm(200)
}

function startStaleWatch() {
  window.clearInterval(staleTimer)
  staleTimer = window.setInterval(() => {
    // 窗口隐藏（最小化/在别的虚拟桌面）时不查：看不见的东西不会为「刚被改过」
    // 困扰，回到前台由 focus 补一次全量。
    if (document.hidden) return
    void checkStale()
  }, STALE_INTERVAL)
}

// ---- 快捷键：分发逻辑已抽到 useEditorShortcuts ----
const { toggleQuickOpen, onQuickOpen, switchTab } = useEditorShortcuts({
  hasRoot: () => !!root.value,
  quickOpen,
  openAt,
  historyFor,
  tabs,
  active,
  current,
  saveAs,
  save,
  newUntitled,
  openFolderDialog,
  openFileDialog,
  gotoOutline,
  closeTab,
  reopenClosed,
  sidebarOpen,
  openSearchPane,
  openScmPane,
  openReplace: () => currentPane()?.openReplace?.(),
  toggleTerminal,
  newTerminal: () => { openTerminal(); void nextTick(() => terminalPanel.value?.newTab()) },
  splitTerminal: () => { openTerminal(); void nextTick(() => terminalPanel.value?.splitPane()) },
})

let offOpen: (() => void) | null = null
let offQuit: (() => void) | null = null
let offAiDiff: (() => void) | null = null

onMounted(async () => {
  window.addEventListener('blur', onWindowBlur)
  window.addEventListener('focus', onWindowFocus)
  offOpen = Events.On('editor:open', (ev) => {
    const data = ev?.data ?? ev
    const paths: string[] = Array.isArray(data?.paths) ? data.paths : []
    const roots: string[] = Array.isArray(data?.roots) ? data.roots : []
    if (!paths.length && !roots.length) return
    void (async () => {
      if (roots.length) await openRoots(roots)
      if (paths.length) await openPaths(paths)
    })().finally(() => void drainPending())
  })
  offAiDiff = Events.On('editor:open-ai-diff', (ev) => {
    const data = ev?.data ?? ev
    if (data?.path && data?.diff) {
      void openAiDiff(String(data.path), String(data.diff)).finally(() => void drainPendingAiDiff())
    }
  })
  offQuit = Events.On('editor:quit-request', onQuitRequest)
  window.addEventListener('beforeunload', onBeforeUnload)
  await nextTick()
  // 先恢复上次的标签，再追加「窗口还没就绪时攒下的待打开路径」：
  // 后者是用户刚刚点的，必须最后打开并成为活动标签。
  await restoreSession()
  await takePendingWithRetry()
  await takePendingAiDiff()
  if (!root.value && tabs.value.length) root.value = dirOf(tabs.value[0].path)
  // 根一确定就查一次仓库状态：活动栏的角标开机就该是对的，不能等用户点进 SCM 才出现
  void loadScm()
  // 恢复副本要等会话恢复完再查：同一条路径已经作为标签打开时，恢复动作得塞进
  // 那个标签，而不是再开一个一模一样的。
  void loadRecoveries()
  // watch 只在长度变化时才同步，会话恢复的标签全是「和磁盘一致」的，长度一直是 0，
  // 不会触发。这里显式报一次，免得页面重载后后端还留着上一次的计数。
  syncDirtyCount(dirtyTabs.value.length)
  // 会话恢复完才开轮询：在那之前 tabs 是空的，查也白查。
  void checkStale()
  startStaleWatch()
  scheduleSessionSave()
})

onBeforeUnmount(() => {
  window.removeEventListener('blur', onWindowBlur)
  window.removeEventListener('focus', onWindowFocus)
  window.removeEventListener('beforeunload', onBeforeUnload)
  window.clearInterval(staleTimer)
  clearScmTimer()
  window.clearTimeout(pendingRetryTimer)
  offOpen?.()
  offOpen = null
  offQuit?.()
  offQuit = null
  offAiDiff?.()
  offAiDiff = null
  clearSessionTimer()
  clearRecoveryTimer()
  for (const t of autoSaveTimers.values()) window.clearTimeout(t)
  autoSaveTimers.clear()
  void flushRecoveryNow()
  void flushSession()
})
</script>

<template>
  <!-- id + data-file-drop-target：Wails 只把拖放投递给标了这个属性的元素，
       真实路径由宿主的 WindowFilesDropped 事件带回来（见 windows.go 的同名 hook）。
       整个窗口都是落点：编辑器里拖文件进来只可能是「打开它」。 -->
  <div id="ed-drop" data-file-drop-target class="ed-root" :data-edtheme="edTheme">
    <!-- 自绘标题栏：菜单（文件 / 编辑 / 查看 / 转到）+ 最小化 / 最大化 / 关闭。
         窗口是无边框的（见 windows.go），所以系统标题栏那一行由这里顶上去 -->
    <EditorTitleBar>
      <EditorMenuBar
        :has-tab="!!current"
        :tab-count="tabs.length"
        :minimap="showMinimap"
        :wrap="lineWrap"
        :scroll-past-end="scrollPastEnd"
        :changes="showChangeMarks"
        :blame="showBlame"
        :theme="edTheme"
        :sidebar-open="sidebarOpen"
        :sidebar-view="sidebarView"
        @action="onMenuAction"
      />
      <!-- 项目切换器：排在「转到」后面，显示当前根目录名 -->
      <EditorProjectMenu
        :root="root"
        :recent="recentRoots"
        @open-folder="openFolderDialog"
        @pick="pickRecentRoot"
        @remove="removeRecentRoot"
      />
    </EditorTitleBar>

    <div class="ed-main">
      <!-- 活动栏：资源管理器 / 搜索 / 源代码管理。侧栏收起时它仍然在，一键能切回来 -->
      <EditorRail
        :view="sidebarView"
        :open="sidebarOpen"
        :scm-count="scmCount"
        @select="selectView"
        @toggle="sidebarOpen = !sidebarOpen"
      />

      <!-- 侧栏：几个视图共用一棵「根」，切换只换视图 -->
      <aside v-if="sidebarOpen" class="ed-side">
        <div class="ed-side-head">
          <span class="ed-side-title">{{ sideTitle }}</span>
          <span class="ed-side-spacer"></span>
          <button
            type="button"
            class="ed-side-tab"
            :title="t('editorSidebarCollapse')"
            @click="sidebarOpen = false"
          >
            <ChevronsLeft :size="14" />
          </button>
        </div>

        <EditorTree
          v-if="sidebarView === 'tree' && root"
          :root="root"
          :roots="roots"
          :active-path="currentPath"
          :reveal-path="treeReveal"
          @open="(p) => openAt(p)"
          @change-root="root = $event"
          @forget-root="forgetRoot"
          @mutated="onTreeMutated"
        />
        <EditorSearchPane
          v-else-if="sidebarView === 'search' && root"
          ref="searchRef"
          :root="root"
          :dirty-paths="dirtyTabPaths"
          @open="(p, l) => openAt(p, l)"
          @close="sidebarView = 'tree'"
          @replaced="onReplacedInFiles"
        />
        <EditorScmPane
          v-else-if="sidebarView === 'scm' && root"
          :status="scm"
          :loading="scmLoading"
          :error="scmErrorText"
          :active-path="currentPath"
          :root="root"
          :repo-root="scmRepoRoot"
          :busy="scmBusy"
          :has-staged="scmHasStaged"
          :conflict="scmConflict"
          :amend="scmAmend"
          :delete-branch="scmDeleteBranch"
          @refresh="refreshScm"
          @diff="openDiff"
          @open-file="(rel) => openAt(scmAbsOfRepoRel(rel))"
          :commit="scmCommit"
          :ai-message="scmAiMessage"
          :load-branches="scmBranchList"
          :load-log="scmLoadLog"
          :load-stashes="scmLoadStashes"
          @stage="(f, s) => scmStageFiles(f, s)"
          @checkout="(n) => scmCheckout(n)"
          @checkout-remote="scmCheckoutRemote"
          @create-branch="(n) => scmCreateBranch(n)"
          @merge="scmMerge"
          @pull="scmPull"
          @push="scmPush"
          @fetch="scmFetch"
          @conflict-continue="scmConflictContinue"
          @conflict-abort="scmConflictAbort"
          @discard="(rels, untrackedAbs) => scmDiscard(rels, untrackedAbs)"
          @stash-save="scmStashSave"
          @stash-apply="(ref, pop) => scmStashApply(ref, pop)"
          @stash-drop="(ref) => scmStashDrop(ref)"
        />
        <EditorOutlinePane
          v-else-if="sidebarView === 'outline' && root"
          :items="outlineItems"
          :caret-line="current?.caret?.line ?? 0"
          @go="onOutlineGo"
        />
        <EditorAiPane
          v-else-if="sidebarView === 'ai'"
          :root="root"
          :active-file="aiActiveFile"
        />
        <div v-else class="ed-side-empty">{{ t('editorTreeNoRoot') }}</div>
      </aside>

      <section class="ed-work">
        <!-- 标签栏：路径重复打开会聚焦既有标签，不会开第二份相同文件 -->
        <div
          v-if="tabs.length"
          class="ed-tabs"
          role="tablist"
          ref="tabsEl"
          @wheel="onTabsWheel"
          @dragover="onTabsDragOver"
          @drop.prevent="onTabDrop"
        >
          <div
            v-for="(tab, i) in tabs"
            :key="tab.path + (tab.diff ? '#diff' : '') + (tab.aiDiff ? '#ai' : '')"
            class="ed-tab"
            :class="{
              'is-active': i === active,
              'has-error': !!tab.error,
              'is-drop-left': dragging >= 0 && dropAt === i,
              'is-drop-right': dragging >= 0 && dropAt === i + 1,
            }"
            role="tab"
            :aria-selected="i === active"
            :title="tab.path"
            draggable="true"
            @click="active = i"
            @auxclick.middle.prevent="closeTab(tab)"
            @contextmenu.prevent="onTabCtx(i, $event)"
            @dragstart="onTabDragStart(i, $event)"
            @dragover="onTabDragOver(i, $event)"
            @drop.prevent="onTabDrop"
            @dragend="resetTabDrag"
          >
            <Loader v-if="tab.loading" :size="12" class="ed-spin" />
            <AlertTriangle v-else-if="tab.error" :size="12" />
            <FileDiff v-else-if="tab.diff" :size="14" />
            <FileIcon v-else :name="tab.name" :size="14" />
            <span class="ed-tab-name">{{ tab.name }}</span>
            <span
              v-if="tab.stale"
              class="ed-stale"
              role="button"
              :title="t('editorStaleHint')"
              @click.stop="onStaleClick(tab)"
            ></span>
            <span
              v-if="tab.content !== tab.saved || tab.conv"
              class="ed-dot"
              :title="t('editorUnsaved')"
            ></span>
            <button
              type="button"
              class="ed-tab-close"
              :aria-label="t('editorCloseTab')"
              @click.stop="closeTab(tab)"
            >
              <X :size="12" />
            </button>
          </div>
        </div>

        <!-- 标签右键菜单。与树的右键菜单同规格（同一套尺寸与 hover 底色），
             单独写一份是因为它的条目完全不同，塞进树菜单会让两边都长出 if -->
        <template v-if="tabCtx">
          <div class="ed-ctx-backdrop" @click="closeCtx" @contextmenu.prevent="closeCtx"></div>
          <div
            class="ed-tabmenu"
            :style="{ left: tabCtx.x + 'px', top: tabCtx.y + 'px' }"
          >
            <button type="button" class="ed-mi" @click="ctxClose">{{ t('editorCloseTab') }}</button>
            <button
              type="button"
              class="ed-mi"
              :disabled="tabs.length < 2"
              @click="ctxCloseOthers"
            >{{ t('editorCloseOthers') }}</button>
            <button
              type="button"
              class="ed-mi"
              :disabled="tabCtx.idx >= tabs.length - 1"
              @click="ctxCloseRight"
            >{{ t('editorCloseRight') }}</button>
            <button type="button" class="ed-mi" @click="ctxCloseAll">{{ t('editorCloseAll') }}</button>
            <div class="ed-mi-sep"></div>
            <button v-if="!tabs[tabCtx.idx]?.diff" type="button" class="ed-mi" @click="ctxSaveAs">{{ t('saveAsTitle') }}</button>
            <!-- 只有 Markdown 能切：别的预览标签没有「源码」这一面 -->
            <button
              v-if="!tabs[tabCtx.idx]?.diff && isMarkdownPath(tabs[tabCtx.idx]?.path ?? '')"
              type="button"
              class="ed-mi"
              @click="ctxTogglePreview"
            >{{ tabs[tabCtx.idx]?.preview ? t('editorViewSource') : t('editorViewPreview') }}</button>
            <div class="ed-mi-sep"></div>
            <button type="button" class="ed-mi" @click="ctxCopyPath">{{ t('copyPath') }}</button>
            <button type="button" class="ed-mi" @click="ctxReveal">{{ t('openInExplorer') }}</button>
          </div>
        </template>

        <!-- 面包屑：从树根到当前文件。目录段可点，点了让左侧树展开到那一层 -->
        <div v-if="current" class="ed-crumbs">
          <template v-for="(c, i) in crumbs" :key="c.path">
            <ChevronRight v-if="i > 0" :size="11" class="ed-crumb-sep" />
            <button
              type="button"
              class="ed-crumb"
              :class="{ 'is-last': i === crumbs.length - 1 }"
              :title="c.path"
              @click="openCrumb(c)"
            >
              <FileIcon
                v-if="i === crumbs.length - 1"
                :name="c.name"
                :size="13"
              />
              <span class="ed-crumb-name">{{ c.name }}</span>
            </button>
          </template>
        </div>

        <div class="ed-body">
          <div v-if="!tabs.length" class="ed-empty">
            <FileText :size="28" />
            <p class="ed-empty-title">{{ t('editorEmptyTitle') }}</p>
            <p class="ed-empty-hint">{{ t('editorEmptyHint') }}</p>
            <div class="ed-empty-keys">
              <span><kbd>Ctrl</kbd>+<kbd>N</kbd> {{ t('editorMenuNew') }}</span>
              <span><kbd>Ctrl</kbd>+<kbd>O</kbd> {{ t('editorMenuOpenFile') }}</span>
              <span><kbd>Ctrl</kbd>+<kbd>P</kbd> {{ t('editorQuickOpenName') }}</span>
              <span><kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>F</kbd> {{ t('editorSearchTitle') }}</span>
              <span><kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>G</kbd> {{ t('editorScmTitle') }}</span>
              <span><kbd>Ctrl</kbd>+<kbd>B</kbd> {{ t('editorSidebarCollapse') }}</span>
            </div>
          </div>

          <template v-for="(tab, i) in tabs" :key="tab.path + (tab.diff ? '#diff' : '') + (tab.aiDiff ? '#ai' : '')">
            <!-- 差异标签同样只在激活时挂载：GitFileDiff 要 spawn git，
                 十个标签同时挂着就是十条 git diff。v-if 而不是 v-show 正是这个意思 -->
            <div v-if="i === active && !!tab.diff" class="ed-pane ediff-pane">
              <EditorDiffPane
                :repo-root="tab.diff.repoRoot"
                :file="tab.diff.file"
                :abs-path="tab.path"
                :status="tab.diff.status"
                @open-source="openAt(tab.path)"
                @changed="refreshScm"
              />
            </div>
            <!-- AI 改动标签：逐 hunk 勾选后一次性写盘。只在激活时挂载 -->
            <div v-if="i === active && !!tab.aiDiff" class="ed-pane ediff-pane">
              <EditorAiDiffPane
                :path="tab.aiDiff.path"
                :diff="tab.aiDiff.diff"
                :base="tab.aiDiff.base"
                @apply="onAiDiffApply"
                @open-source="openAt(tab.aiDiff!.path)"
                @close="closeTab(tab)"
              />
            </div>
            <!-- 预览标签用 v-if 只在激活时挂载，而不是像编辑器那样 v-show 常驻：
                 一是切回来就重新取一次（图片/Markdown 可能已被别处改过，fsview 侧
                 按 size+mtime 有缓存，命中几乎零成本）；二是十个标签开十个
                 FilePreviewPane 会并发发十个预览请求并各留一份 DOM。
                 代价是没激活的预览不保留滚动位置，对长文档可接受。 -->
            <div v-if="i === active && tab.preview && !tab.error" class="ed-pane">
              <FilePreviewPane
                :path="tab.path"
                :searching="previewSearching"
                :expanded="false"
                :expandable="false"
                @update:searching="previewSearching = $event"
              />
            </div>
            <!-- 首次激活才挂载（visitedTabs），之后照旧 v-show 保活：未看过的标签不建
                 CodeMirror 内核，切过去才创建；看过的保持 undo/滚动状态。
                 pendingLine / revealLine 走「没实例就先记下」那条路，首次挂载后 onPaneReady 补跳 -->
            <div
              v-if="i === active || visitedTabs.has(tab)"
              v-show="i === active && !tab.preview && !tab.diff && !tab.aiDiff && !tab.error"
              class="ed-pane"
            >
              <div v-if="tab.loading" class="ed-pane-state">
                <Loader :size="16" class="ed-spin" /> {{ t('loading') }}
              </div>
              <ConfigEditor
                v-else
                :ref="(el) => setPaneRef(tab.path, el)"
                :model-value="tab.content"
                :filename="tab.path"
                :readonly="tab.readOnly"
                :status-bar="false"
                :minimap="showMinimap"
                :line-wrapping="lineWrap"
                :scroll-past-end="scrollPastEnd"
                :indent-size="indentSize"
                :indent-tabs="indentTabs"
                :change-markers="showChangeMarks ? (changeMarks[tab.path] || NO_MARKS) : NO_MARKS"
                :on-ai-complete="aiCompleteAtCursor"
                bare
                @update:model-value="tab.content = $event; scheduleOutline(400); scheduleAutoSave(tab)"
                @save="save(tab)"
                @caret="(l, c) => onCaret(tab, l, c)"
                @ready="onPaneReady(tab)"
              />
            </div>
            <div v-if="i === active && tab.error" class="ed-error">
              <AlertTriangle :size="18" />
              <p>{{ tab.error }}</p>
              <button class="qd-btn qd-btn-sm" type="button" @click="load(tab)">{{ t('ceRetry') }}</button>
            </div>
          </template>
        </div>

        <!-- 底部终端面板：编辑区与状态栏之间，首次打开才挂载。
             标签/左右分屏/高度拖拽都在面板内部，这里只管显示开关与项目根目录。 -->
        <EditorTerminalPanel
          v-if="terminalMounted"
          ref="terminalPanel"
          :root="root"
          :visible="terminalOpen"
          @close="terminalOpen = false"
        />

        <!-- 状态栏：语言/编码/EOL/行列/行数都收在这一条里（ConfigEditor 自带那条已关） -->
        <div v-if="current" class="ed-status">
          <span class="ed-st">{{ langLabel(current.path) }}</span>
          <!-- git 分支常显：不用切到 SCM 面板也知道当前在哪个分支上 -->
          <template v-if="branchLabel">
            <span class="ed-sep">·</span>
            <span class="ed-st ed-branch" :title="t('editorStatusBranch')">{{ branchLabel }}</span>
          </template>
          <!-- 预览标签没有编码/换行/行列：它根本没有可编辑的正文，
               把这些读数摆上去只会让人以为「这个文件的行数是 0」 -->
          <span v-if="current.aiDiff" class="ed-st">{{ t('editorAiDiffTitle') }}</span>
          <span v-else-if="current.diff" class="ed-st">{{ t('editorScmDiffTag') }}</span>
          <span v-else-if="current.preview" class="ed-st">{{ t('editorPreviewTag') }}</span>
          <template v-else>
          <span class="ed-sep">·</span>
          <span class="ed-st-wrap">
            <button
              type="button"
              class="ed-st-btn"
              :title="t('editorIndent')"
              @click="indentMenu = !indentMenu; encMenu = false; eolMenu = false"
            >{{ indentLabel(indentSize, indentTabs) }}</button>
            <div v-if="indentMenu" class="ed-pop-backdrop" @click="indentMenu = false"></div>
            <div v-if="indentMenu" class="ed-pop">
              <button
                v-for="o in INDENTS" :key="`${o.size}-${o.tabs}`"
                type="button"
                class="ed-pop-i"
                :class="{ 'is-on': o.size === indentSize && o.tabs === indentTabs }"
                @click="setIndent(o.size, o.tabs)"
              >{{ indentLabel(o.size, o.tabs) }}</button>
            </div>
          </span>
          <span class="ed-sep">·</span>
          <span class="ed-st-wrap">
            <button
              type="button"
              class="ed-st-btn"
              :title="t('editorEol')"
              @click="eolMenu = !eolMenu; encMenu = false; indentMenu = false"
            >{{ eolLabel(current.eol) }}</button>
            <div v-if="eolMenu" class="ed-pop-backdrop" @click="eolMenu = false"></div>
            <div v-if="eolMenu" class="ed-pop">
              <button
                v-for="v in EOLS"
                :key="v"
                type="button"
                class="ed-pop-i"
                :class="{ 'is-on': v === current.eol }"
                @click="setEol(v)"
              >{{ eolLabel(v) }}</button>
            </div>
          </span>
          <span class="ed-sep">·</span>
          <span class="ed-st-wrap">
            <button
              type="button"
              class="ed-st-btn"
              :title="t('editorEncoding')"
              @click="encMenu = !encMenu; eolMenu = false; indentMenu = false"
            >{{ encLabel(current.encoding) }}</button>
            <div v-if="encMenu" class="ed-pop-backdrop" @click="encMenu = false"></div>
            <div v-if="encMenu" class="ed-pop">
              <button
                v-for="v in ENCODINGS"
                :key="v"
                type="button"
                class="ed-pop-i"
                :class="{ 'is-on': v === current.encoding }"
                @click="setEncoding(v)"
              >{{ encLabel(v) }}</button>
            </div>
          </span>
          <span class="ed-sep">·</span>
          <span class="ed-st">{{ t('ceLineCol', { line: current.caret.line, col: current.caret.col }) }}</span>
          <span class="ed-sep">·</span>
          <span class="ed-st">{{ t('editorLines', { n: lineCount }) }}</span>
          </template>
          <!-- 自动保存开关：点击切换，状态栏常显当前状态 -->
          <button
            v-if="!current.preview && !current.diff && !current.aiDiff"
            type="button"
            class="ed-st-btn ed-auto-save"
            :class="{ 'is-on': autoSave }"
            :title="autoSave ? t('editorAutoSaveOn') : t('editorAutoSaveOff')"
            @click="autoSave = !autoSave"
          >{{ autoSave ? t('editorAutoSaveOn') : t('editorAutoSaveOff') }}</button>
          <span v-if="currentDirty" class="ed-dirty">{{ t('editorUnsaved') }}</span>
          <span v-if="current.conv" class="ed-conv" :title="current.conv">{{ current.conv }}</span>
          <span v-if="current.readOnly && !current.preview" class="ed-ro">{{ t('editorReadOnly') }}</span>
          <span class="ed-spacer"></span>
          <span v-if="current.note" class="ed-note" :title="current.note">{{ current.note }}</span>
          <span v-if="!current.preview && !current.diff && !current.aiDiff" class="ed-keys">Ctrl+S {{ t('save') }} · Ctrl+Shift+S {{ t('editorMenuSaveAs') }} · Ctrl+P {{ t('editorQuickOpenName') }}</span>
        </div>
      </section>
    </div>

    <EditorQuickOpen
      v-if="quickOpen && root"
      :root="root"
      @open="onQuickOpen"
      @close="quickOpen = false"
    />

    <!-- 本地历史：当前文件的「上一次保存」附视图，铺满工作区（标题栏之下）。
         Esc 关闭见 onKeydown；这里只管渲染与恢复写回。 -->
    <div v-if="historyFor" class="ed-history-overlay">
      <EditorHistoryPane
        :path="historyFor"
        :current="tabs.find((x) => !x.diff && samePath(x.path, historyFor))?.content ?? ''"
        @restore="onHistoryRestore"
        @close="historyFor = ''"
      />
    </div>

    <!-- 关闭脏标签。批量关（关闭其它/右侧/全部）时列出所有还没存的文件名：
         只说「N 个文件」用户无法确认自己是不是漏了什么还在写的东西 -->
    <QdModal
      v-if="closingTabs.length"
      :model-value="true"
      :title="t('editorCloseDirtyTitle')"
      @update:model-value="closingTabs = []"
    >
      <p v-if="closingTabs.length === 1" class="ed-modal-text">
        {{ t('editorCloseDirtyBody', { file: closingTabs[0].name }) }}
      </p>
      <template v-else>
        <p class="ed-modal-text">{{ t('editorCloseDirtyBodyMany', { n: closingTabs.length }) }}</p>
        <ul class="ed-close-list">
          <li v-for="tb in closingTabs" :key="tb.path" :title="tb.path">{{ tb.name }}</li>
        </ul>
      </template>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" @click="closingTabs = []">{{ t('cancel') }}</button>
        <button class="qd-btn qd-btn-sm" type="button" @click="onCloseDiscard">{{ t('editorDiscard') }}</button>
        <button class="qd-btn qd-btn-sm qd-btn-primary" type="button" @click="onCloseSaveAndClose">{{ t('save') }}</button>
      </template>
    </QdModal>

    <!-- 外部改动：重载 / 覆盖 / 取消。绝不静默覆盖 —— 静默的那一次通常就是别人的改动 -->
    <QdModal
      v-if="conflict" :model-value="true" :title="t('editorConflictTitle')"
      width="900px" @update:model-value="conflict = null"
    >
      <p class="ed-modal-text">{{ t('editorConflictBody', { file: conflict.tab.name }) }}</p>
      <p class="ed-modal-meta">{{ conflict.modTime }} · {{ conflict.size }} B</p>
      <div class="ed-conflict-diff">
        <p class="ed-conflict-hint">{{ t('editorConflictHint') }}</p>
        <div v-if="conflict.diskLoading" class="ed-conflict-state">
          <Loader :size="14" class="ed-spin" /> {{ t('loading') }}
        </div>
        <div v-else-if="conflict.diskError" class="ed-conflict-state ed-conflict-err">
          <AlertTriangle :size="14" /> {{ conflict.diskError }}
        </div>
        <EditorDiffTable
          v-else
          :diff="conflictDiff.diff"
          :degraded="conflictDiff.degraded"
          :left-label="t('editorConflictDisk')"
          :right-label="t('editorConflictMine')"
          :empty-text="t('editorConflictSame')"
        />
      </div>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" @click="conflict = null">{{ t('cancel') }}</button>
        <button class="qd-btn qd-btn-sm" type="button" @click="onConflictReload">{{ t('editorReload') }}</button>
        <button class="qd-btn qd-btn-sm qd-btn-primary" type="button" @click="onConflictOverwrite">{{ t('editorOverwrite') }}</button>
      </template>
    </QdModal>

    <!-- 退出前确认。三选一，不给「默认动作」：默认保存会覆盖磁盘上的新内容，
         默认丢弃会在用户没看清时删掉他刚打的字。 -->
    <QdModal
      v-if="quitAsk"
      :model-value="true"
      :title="t('editorQuitTitle')"
      @update:model-value="onQuitCancel"
    >
      <p class="ed-modal-text">{{ t('editorQuitBody', { n: dirtyTabs.length }) }}</p>
      <p v-if="quitSaveProgress" class="ed-modal-meta">
        {{ t('editorQuitSaving', { done: quitSaveProgress.done, total: quitSaveProgress.total }) }}
      </p>
      <ul class="ed-quit-list">
        <li v-for="tab in dirtyTabs.slice(0, 5)" :key="tab.path" class="ed-quit-item">
          <FileIcon :name="tab.name" :size="14" />
          <span class="ed-quit-name">{{ tab.name }}</span>
          <span class="ed-quit-path" :title="tab.path">{{ tab.path }}</span>
        </li>
        <li v-if="dirtyTabs.length > 5" class="ed-quit-more">
          {{ t('editorQuitMore', { n: dirtyTabs.length - 5 }) }}
        </li>
      </ul>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" :disabled="quitAskBusy" @click="onQuitCancel">
          {{ t('editorQuitCancel') }}
        </button>
        <button class="qd-btn qd-btn-sm" type="button" :disabled="quitAskBusy" @click="onQuitDiscard">
          {{ t('editorQuitDiscard') }}
        </button>
        <button
          class="qd-btn qd-btn-sm qd-btn-primary"
          type="button"
          :disabled="quitAskBusy"
          @click="onQuitSaveAll"
        >
          {{ t('editorQuitSave') }}
        </button>
      </template>
    </QdModal>

    <!-- 磁盘那份被外部改过。两条路都明确写在字面上：重载会丢这里的改动，
         保留则以你这里为准、保存时才撞冲突。不做「合并」——没有三方才智的合并
         只会造出一份谁都没写过的内容。 -->
    <QdModal
      v-if="staleTab"
      :model-value="true"
      :title="t('editorStaleTitle')"
      @update:model-value="staleTab = null"
    >
      <p class="ed-modal-text">{{ t('editorStaleBody', { file: staleTab.name }) }}</p>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" @click="onStaleKeep">
          {{ t('editorStaleKeep') }}
        </button>
        <button class="qd-btn qd-btn-sm qd-btn-primary" type="button" @click="onStaleReload">
          {{ t('editorStaleReload') }}
        </button>
      </template>
    </QdModal>

    <!-- 上次退出时没保存的内容。关掉 = 留到下次启动，不做任何默认动作：
         默认恢复会悄悄覆盖磁盘，默认丢弃会悄悄删掉用户唯一的一份。 -->
    <QdModal
      v-if="recoveryOpen && recoveries.length"
      :model-value="true"
      :title="t('editorRecoveryTitle')"
      @update:model-value="recoveryOpen = false"
    >
      <p class="ed-modal-text">{{ t('editorRecoveryBody', { n: recoveries.length }) }}</p>
      <ul class="ed-recovery-list">
        <li v-for="it in recoveries" :key="it.path" class="ed-recovery-item">
          <div class="ed-recovery-head">
            <FileIcon :name="it.name" :size="14" />
            <span class="ed-recovery-name">{{ it.name }}</span>
            <span class="ed-recovery-meta">{{ recoveryTime(it.savedAt) }} · {{ sizeLabel(it.size) }}</span>
          </div>
          <div class="ed-recovery-sub">
            <span class="ed-recovery-path" :title="it.path">{{ it.path }}</span>
            <span v-if="it.diskState === 'changed'" class="ed-recovery-tag">{{ t('editorRecoveryChanged') }}</span>
            <span v-else-if="it.diskState === 'missing'" class="ed-recovery-tag is-strong">
              {{ t('editorRecoveryMissing') }}
            </span>
          </div>
          <div class="ed-recovery-actions">
            <button class="qd-btn qd-btn-sm" type="button" @click="onRecoveryDiscard(it)">
              {{ t('editorDiscard') }}
            </button>
            <button
              class="qd-btn qd-btn-sm qd-btn-primary"
              type="button"
              :disabled="recoveryBusy"
              @click="onRecoveryRestore(it)"
            >
              {{ it.diskState === 'missing' ? t('editorRecoverySaveAs') : t('editorRecoveryRestore') }}
            </button>
          </div>
        </li>
      </ul>
      <template #footer>
        <button class="qd-btn qd-btn-sm" type="button" @click="onRecoveryDiscardAll">
          {{ t('editorRecoveryDiscardAll') }}
        </button>
        <button class="qd-btn qd-btn-sm qd-btn-primary" type="button" @click="recoveryOpen = false">
          {{ t('editorRecoveryLater') }}
        </button>
      </template>
    </QdModal>
  </div>
</template>

<style scoped>
/* 本地历史附视图：铺满标题栏（32px）以下的工作区，z 高于编辑区但低于模态 */
.ed-history-overlay {
  position: absolute;
  top: 32px;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 20;
  display: flex;
}

.ed-root {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100vh;
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  overflow: hidden;
}

/* —— 编辑器配色预设（nord / dracula / solarized）——
   定义已收口到 src/style.css 末尾的「编辑器配色预设」一节：那是 token 取值本身，
   按约定所有颜色定义都放那里。这里只保留 data-edtheme 的挂载点：.ed-root 上的
   属性会让 style.css 里那三组作用域覆盖级联给侧栏/标签/CodeMirror。 */

/* 拖拽悬停：Wails 在 dragenter 时给落点加 .file-drop-target-active。
   整窗落点不适合刷底色（会闪一大片），改用内描边，边距感也更像「投递框」。 */
.ed-root.file-drop-target-active {
  outline: 2px dashed var(--color-accent);
  outline-offset: -6px;
}

.ed-main {
  flex: 1;
  min-height: 0;
  display: flex;
}

/* ---- 左侧栏 ---- */
.ed-side {
  flex: none;
  width: 244px;
  min-width: 180px;
  display: flex;
  flex-direction: column;
  min-height: 0;
  border-right: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}

.ed-side-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 2px;
  height: 32px;
  padding: 0 4px 0 10px;
  border-bottom: 1px solid var(--color-border-light);
}

/* 侧栏标题：跟着活动栏走（资源管理器 / 搜索 / 源代码管理）。
   字重与字号比正文小一档，起「分区」作用而不是抢内容 */
.ed-side-title {
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
  font-weight: 600;
  letter-spacing: 0.02em;
}

.ed-side-tab {
  flex: none;
  width: 26px;
  height: 24px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.ed-side-tab:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.ed-side-spacer {
  flex: 1;
}

.ed-side-empty {
  padding: 18px 12px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  line-height: 1.7;
  text-align: center;
}

/* ---- 右侧工作区 ---- */
.ed-work {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  min-height: 0;
}

/* 标签栏与状态栏都不参与滚动，中间编辑区独占剩余高度 */
.ed-tabs {
  flex: none;
  display: flex;
  align-items: stretch;
  gap: 2px;
  padding: 6px 8px 0;
  overflow-x: auto;
  border-bottom: 1px solid var(--color-border-light);
  background: var(--color-bg-secondary);
}

.ed-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 220px;
  padding: 6px 8px;
  border: 1px solid transparent;
  border-bottom: none;
  border-radius: var(--radius-md) var(--radius-md) 0 0;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}

.ed-tab.is-active {
  color: var(--color-text-primary);
  background: var(--color-bg-primary);
  border-color: var(--color-border-light);
}

.ed-tab.has-error {
  color: var(--color-danger-ink);
}

.ed-tab-name {
  overflow: hidden;
  text-overflow: ellipsis;
}

.ed-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--color-accent);
  flex: none;
}

/* 外部改动：橙色实心点，与未保存的蓝色点区分。
   两件事同时成立时并排显示——「改了没存 + 磁盘又被别人改过」是最需要一眼看到的
   组合，合成一个点等于把这件事藏起来。点本身可点：它是打开「重新加载/保留我的」
   的唯一入口，标签上不放第二个按钮（标签本来就窄）。 */
.ed-stale {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--color-warning-ink);
  flex: none;
  cursor: pointer;
}

.ed-stale:hover {
  box-shadow: 0 0 0 3px var(--color-warning-bg);
}

.ed-tab-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: inherit;
  cursor: pointer;
  /* 只在悬停/活动标签上显形：标签一多，每条都挂一个 × 会让文件名被截得更短。
     宽度始终占位、只切可见性——真把位置让出来，鼠标划过时整排标签会左右跳 */
  opacity: 0;
  transition: opacity 0.12s ease;
}

.ed-tab:hover .ed-tab-close,
.ed-tab.is-active .ed-tab-close,
.ed-tab-close:focus-visible {
  opacity: 0.7;
}

.ed-tab-close:hover {
  opacity: 1;
  background: var(--color-bg-hover);
}

/* 拖拽插入位：贴边画一条 2px 竖线。不改宽度/边距，否则拖动过程中整排标签都在跳 */
.ed-tab.is-drop-left {
  box-shadow: inset 2px 0 0 var(--color-accent);
}

.ed-tab.is-drop-right {
  box-shadow: inset -2px 0 0 var(--color-accent);
}

/* 标签右键菜单。与树的右键菜单同规格（popover 层 + 模糊 + 同尺寸条目），
   单独写一份是因为条目完全不同，合并会让两边都长出分支 */
.ed-ctx-backdrop {
  position: fixed;
  inset: 0;
  z-index: var(--z-dropdown);
}

.ed-tabmenu {
  position: fixed;
  z-index: calc(var(--z-dropdown) + 1);
  min-width: 180px;
  padding: 4px;
  background: var(--color-popover-bg);
  backdrop-filter: blur(12px);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-md);
}

.ed-mi {
  display: flex;
  align-items: center;
  width: 100%;
  padding: 5px 8px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
}

.ed-mi:hover:not(:disabled) {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.ed-mi:disabled {
  opacity: 0.4;
  cursor: default;
}

.ed-mi-sep {
  height: 1px;
  margin: 4px 6px;
  background: var(--color-border-light);
}

.ed-close-list {
  margin: 6px 0 0;
  padding-left: 18px;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
}

.ed-spin {
  animation: ed-spin 0.9s linear infinite;
}

@keyframes ed-spin {
  to { transform: rotate(360deg); }
}

/* ---- 面包屑 ---- */
.ed-crumbs {
  flex: none;
  display: flex;
  align-items: center;
  gap: 1px;
  height: 26px;
  padding: 0 10px;
  overflow-x: auto;
  border-bottom: 1px solid var(--color-border-light);
  background: var(--color-bg-primary);
  font-size: var(--text-xs);
  color: var(--color-text-muted);
  white-space: nowrap;
}

.ed-crumb {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  padding: 0 4px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
}

.ed-crumb:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

/* 末段是当前文件：不高亮、不 hover 变色，避免看着像还能再点进去 */
.ed-crumb.is-last {
  color: var(--color-text-secondary);
  cursor: default;
}

.ed-crumb.is-last:hover {
  background: transparent;
  color: var(--color-text-primary);
}

.ed-crumb-sep {
  flex: none;
  opacity: 0.5;
}

.ed-crumb-name {
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ed-body {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
}

.ed-pane {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.ed-pane :deep(.ce) {
  flex: 1;
  min-height: 0;
}

/* 预览标签：fp-root 自己写了 height:100%，这里再给一条 flex 兜底。
   父级是 flex column 时 100% 依赖祖先有确定高度，缺一层就会塌成 0 高。 */
.ed-pane :deep(.fp-root) {
  flex: 1;
  min-height: 0;
}

.ed-pane-state,
.ed-error {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
}

.ed-empty {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: var(--color-text-muted);
}

.ed-empty-title {
  margin: 4px 0 0;
  font-size: var(--text-lg);
  color: var(--color-text-secondary);
}

.ed-empty-hint {
  margin: 0;
  max-width: 460px;
  text-align: center;
  font-size: var(--text-sm);
  line-height: 1.6;
}

.ed-empty-keys {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 14px;
  margin-top: 10px;
  font-size: var(--text-xs);
  color: var(--color-text-muted);
}

.ed-empty-keys kbd {
  display: inline-block;
  min-width: 18px;
  margin: 0 2px;
  padding: 1px 5px;
  border: 1px solid var(--color-border);
  border-bottom-width: 2px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  font-family: var(--font-mono);
  font-size: 10px;
  text-align: center;
  color: var(--color-text-secondary);
}

.ed-status {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 12px;
  border-top: 1px solid var(--color-border-light);
  background: var(--color-bg-secondary);
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  white-space: nowrap;
  /* 不能 hidden：编码/EOL 的下拉是相对状态栏里的小容器定位的，裁掉就等于点不开 */
  overflow: visible;
}

/* ---- 状态栏里的可点项（编码 / 换行符）---- */
.ed-st-wrap {
  position: relative;
  display: inline-flex;
}

.ed-st-btn {
  height: 18px;
  padding: 0 4px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
}

.ed-st-btn:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

/* 自动保存开关：开启时着色提示当前状态 */
.ed-auto-save.is-on {
  color: var(--color-accent);
  background: var(--color-accent-bg);
}

.ed-auto-save.is-on:hover {
  color: var(--color-accent-ink);
}

.ed-pop-backdrop {
  position: fixed;
  inset: 0;
  z-index: 40;
}

.ed-pop {
  position: absolute;
  bottom: 22px;
  left: 0;
  z-index: 41;
  display: flex;
  flex-direction: column;
  min-width: 120px;
  padding: 4px;
  background: var(--color-popover-bg);
  backdrop-filter: blur(12px);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-md);
}

.ed-pop-i {
  padding: 4px 8px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font: inherit;
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
}

.ed-pop-i:hover {
  background: var(--color-bg-hover);
  color: var(--color-text-primary);
}

.ed-pop-i.is-on {
  color: var(--color-accent-ink);
  background: var(--color-accent-bg);
}

.ed-conv {
  color: var(--color-warning-ink);
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 30%;
}

.ed-sep {
  opacity: 0.5;
}

.ed-dirty {
  color: var(--color-warning-ink);
}

.ed-ro {
  color: var(--color-warning-ink);
}

.ed-spacer {
  flex: 1;
}

.ed-note {
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 46%;
}

.ed-keys {
  opacity: 0.7;
}

.ed-modal-text {
  margin: 0 0 8px;
  font-size: var(--text-sm);
  line-height: 1.6;
}

.ed-modal-meta {
  margin: 0;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

/* 保存冲突的并排对比：模态本身限高 88vh，这里再给表格一个固定高度，
   否则 QdModal 的 body 会跟着内容一路长下去，把「取消/重载/覆盖」挤出屏幕。 */
.ed-conflict-diff {
  display: flex; flex-direction: column; height: 52vh; min-height: 160px; margin-top: 10px;
  border: 1px solid var(--color-border); border-radius: var(--radius-sm); overflow: hidden;
}
.ed-conflict-hint {
  flex: none; margin: 0; padding: 6px 8px;
  border-bottom: 1px solid var(--color-border-light);
  color: var(--color-text-muted); font-size: var(--text-xs);
}
.ed-conflict-state {
  display: flex; align-items: center; justify-content: center; gap: 6px;
  flex: 1; color: var(--color-text-muted); font-size: var(--text-xs);
}
.ed-conflict-err { color: var(--color-danger-ink); }

/* 退出确认的清单：只列名字和路径，不给勾选框。
   这里不是「挑几个保存」的场景——用户要么全存要么全不存，多一层选择只会
   让一次本来就是「确认」的交互变成一次配置。 */
.ed-quit-list {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
  max-height: 34vh;
  overflow: auto;
}

.ed-quit-item {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 0;
  font-size: var(--text-sm);
  min-width: 0;
}

.ed-quit-name {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  flex: 0 1 auto;
}

.ed-quit-path {
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  direction: rtl;
  flex: 1 1 auto;
  min-width: 0;
  text-align: left;
}

.ed-quit-more {
  padding: 4px 0;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

/* 恢复副本列表：每条一眼看出「哪个文件、什么时候、多大、磁盘还在不在」，
   路径单独一行截断——长路径铺开会把操作按钮挤出可视区。 */
.ed-recovery-list {
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
  max-height: 46vh;
  overflow: auto;
}

.ed-recovery-item {
  padding: 10px 0;
  border-top: 1px solid var(--color-border);
}

.ed-recovery-item:first-child {
  border-top: none;
  padding-top: 2px;
}

.ed-recovery-head {
  display: flex;
  align-items: center;
  gap: 6px;
}

.ed-recovery-name {
  font-size: var(--text-sm);
  color: var(--color-text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ed-recovery-meta {
  margin-left: auto;
  flex: none;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.ed-recovery-sub {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 3px;
  min-width: 0;
}

.ed-recovery-path {
  flex: 1;
  min-width: 0;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ed-recovery-tag {
  flex: none;
  padding: 0 5px;
  border-radius: var(--radius-sm);
  background: var(--color-bg-hover);
  color: var(--color-warning-ink);
  font-size: var(--text-xs);
}

/* 文件已经不在磁盘上了：这一条不是「提醒」，是「只能另存」，颜色要更明确 */
.ed-recovery-tag.is-strong {
  color: var(--color-danger-ink);
}

.ed-recovery-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 8px;
}
</style>
