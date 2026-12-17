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
import LocalTerminal from './LocalTerminal.vue'
import EditorQuickOpen from './EditorQuickOpen.vue'
import EditorOutlinePane from './EditorOutlinePane.vue'
import EditorMenuBar from './EditorMenuBar.vue'
import EditorProjectMenu from './EditorProjectMenu.vue'
import EditorTitleBar from './EditorTitleBar.vue'
import EditorRail from './EditorRail.vue'
import {
  EditorGrant, EditorAiComplete, EditorQuitDecision, EditorRead, EditorRecoveryDrop, EditorRecoveryDropAll,
  EditorRecoveryList, EditorRecoverySave, EditorRecoveryTake, EditorSave, EditorSessionLoad,
  EditorSessionSave, EditorSetDirtyCount, EditorStat, EditorTakeAiDiffRequest, EditorTakeOpenRequest,
} from '../../../bindings/quickdock/services/editor/editorservice'
import {
  GitBranches, GitCheckout, GitCommit, GitCommitAmend, GitCommitMessageAI, GitConflictAbort,
  GitConflictContinue, GitConflictState, GitCreateBranch, GitDeleteBranch, GitDiscardChanges, GitFetch,
  GitFileDiff, GitLog, GitMerge, GitPull, GitPush, GitRepoRoot, GitRepoStatus, GitStage, GitStashApply,
  GitStashDrop, GitStashList, GitStashPop, GitStashSave, GitUnstage,
} from '../../../bindings/quickdock/services/git/gitservice'
import type {
  EditorPaneHandle, ScmBranches, ScmCommit, ScmConflictState, ScmStatus, ScmStash, SessionData, TreeMutation,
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

interface Tab {
  path: string
  name: string
  content: string
  /** 上次读/存时的正文。与 content 不同即未保存——不用单独一个 dirty 标记，避免两处不同步 */
  saved: string
  encoding: string
  eol: string
  digest: string
  readOnly: boolean
  note: string
  loading: boolean
  error: string
  caret: { line: number; col: number }
  /** 打开后要跳到的行（搜索结果/会话恢复）。0 = 不跳 */
  pendingLine: number
  /** 待写入的格式变更（用户从状态栏切了编码/EOL）。空 = 无 */
  conv: string
  /** 打开/保存时磁盘上的大小与修改时间。恢复副本靠它判断「磁盘上那份还是不是我开始编辑的那份」 */
  size: number
  modTime: string
  /** 磁盘上那份在我打开/保存之后被改过。只影响提示（黄点），不拦保存 */
  stale: boolean
  /**
   * 预览标签：图片 / PDF / 音视频 / Markdown 不走文本编辑器，直接用 FilePreviewPane 渲染。
   *
   * 用「一个布尔」而不是存 kind：渲染归 fsview 判定（.svg 可能坏、.pdf 可能缺页），
   * 这里只需要回答「要不要在正文区放编辑器」。预览标签**永远不脏**（content 与
   * saved 都是空串），所以 save / 退出握手 / 恢复副本全都自动跳过它。
   */
  preview: boolean
  /**
   * 差异标签：正文是「更改前 / 更改后」对比，不是文件内容。
   *
   * 用独立字段而不是把 diff 塞进 preview：预览 tab 的语义是「这个文件不该被当文本编辑」，
   * 差异 tab 则来自 git、有额外的维度状态。两者都不脏、都不参与保存，但渲染完全不同。
   */
  diff: { repoRoot: string; file: string; status: string } | null
  /**
   * AI 写文件后的逐 hunk 视图：base 是 AI 写完时读到的正文，diff 是那次改动的
   * unified 文本。与 git diff 标签互斥——两者都不是可编辑正文，但渲染完全不同。
   */
  aiDiff: { path: string; diff: string; base: string } | null
  /**
   * 尚未落盘的「未命名」标签：Ctrl+N 只建这样的标签，第一次 Ctrl+S 才问路径。
   *
   * path 是本地唯一的伪路径，绝不能拿它去读盘/保存/统计——所有写盘路径都要
   * 先经过 saveAs 换成真实路径。它不进会话、不参与磁盘变化检测，关掉就没有了。
   */
  untitled: boolean
}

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
/**
 * 「最近关闭」栈，Ctrl+Shift+T 从这里取。
 *
 * 存快照而不是路径：关掉那一刻还没保存的内容必须一起回来，否则「恢复关闭的标签」
 * 只恢复出一个文件名，用户会以为内容丢了。栈深 10 与 VS Code 一致，再多就是内存
 * 里长期压着十份正文。
 */
const closedStack = ref<Tab[]>([])
/** 标签右键菜单：位置是屏幕坐标，idx 是右键时那一条 */
const tabCtx = ref<{ idx: number; x: number; y: number } | null>(null)
/** 拖拽重排：dragging 是源下标，dropAt 是插入位（0..len，len 表示落到最后） */
const dragging = ref(-1)
const dropAt = ref(-1)
/** 标签栏容器：滚轮横滚与「活动标签滚进视野」都要它 */
const tabsEl = ref<HTMLElement | null>(null)

const sidebarOpen = ref(true)
const sidebarView = ref<'tree' | 'search' | 'scm' | 'outline' | 'ai' | 'terminal'>('tree')
// 终端视图首次选中后才挂载，之后常驻（v-show 显隐）：切换侧栏视图不该杀掉 shell
const terminalMounted = ref(false)
const roots = ref<string[]>([])
const root = ref('')
const quickOpen = ref(false)

const searchRef = ref<InstanceType<typeof EditorSearchPane> | null>(null)

/**
 * 当前目录的 git 状态。放在页面而不是 SCM 面板里：活动栏角标要显示改动数，
 * 而面板只在切到那个视图时才挂载——请求跟着页面走，角标和列表才共用一次查询。
 */
const scm = ref<ScmStatus | null>(null)
const scmLoading = ref(false)
const scmError = ref('')
/** 当前根不是 git 仓库（或没装 git）时置 false：之后不再为它反复 spawn git */
const scmRepo = ref(true)
/** 当前根所属仓库的顶层目录：status 的路径相对它，树根可能只是它的子目录 */
const scmRepoRoot = ref('')
/**
 * 冲突态（merge / rebase / cherry-pick / revert 被打断时非 null）。
 * 只在 status 出现未合并码、或上一轮已是冲突态（例如冲突都暂存了只剩「继续」）时才查，
 * 不跟着每次保存都多 spawn 两条 git。
 */
const scmConflict = ref<ScmConflictState | null>(null)
/** 改动数：活动栏角标 */
const scmCount = computed(() => scm.value?.changes.length ?? 0)
/**
 * 状态栏的分支读数：`main ↑2 ↓1`（ahead/behind 为 0 时不显示）。
 * 数据就在 scm 里（每次 loadScm 一起拿到），状态栏常显不必等切到 SCM 面板。
 */
const branchLabel = computed(() => {
  const s = scm.value
  if (!s?.branch) return ''
  let out = s.branch
  if (s.ahead > 0) out += ` ↑${s.ahead}`
  if (s.behind > 0) out += ` ↓${s.behind}`
  return out
})
let scmTimer = 0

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
/** 所有未保存的标签。退出确认要用它，顺序即标签顺序（列表展示不会跳动）。 */
const dirtyTabs = computed(() => tabs.value.filter((t) => isDirtyTab(t)))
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
function currentPane(): any {
  return current.value ? paneRefs.get(current.value.path) : null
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
function selectView(v: 'tree' | 'search' | 'scm' | 'outline' | 'ai' | 'terminal') {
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
  // 终端首次进入才创建本地 shell；之后再切走只是隐藏，不重复开进程
  if (v === 'terminal') terminalMounted.value = true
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
  if (sidebarView.value === 'terminal') return t('editorTerminalTitle')
  return t('editorTreeTitle')
})

/**
 * 读一次当前根的 git 状态。
 *
 * GitRepoStatus 在「不是仓库 / 没装 git」时也返回成功：错误写在 data.error 里。
 * 所以「不是仓库」要按文案归类后关掉 scmRepo，否则在普通目录里每存一次文件
 * 都会 spawn 一次 git 再拿一遍同样的错。手动刷新会把 scmRepo 打开（用户可能
 * 刚 git init 过）。
 *
 * 同时要一次仓库顶层：status 里的路径是**相对仓库顶层**的，而树根可能只是仓库的
 * 一个子目录（打开某个文件时树根就是它所在目录）。映射与越界过滤见 utils/editorScm。
 */
async function loadScm() {
  const r = root.value
  if (!r) {
    scm.value = null
    scmError.value = ''
    return
  }
  if (!scmRepo.value) return
  scmLoading.value = true
  try {
    const [st, rr] = await Promise.all([GitRepoStatus(r), GitRepoRoot(r)])
    const info = unwrap<ScmStatus>(st)
    const top = unwrap<{ root?: string }>(rr)
    const repoRoot = top?.root || r
    scmRepoRoot.value = repoRoot
    // 只留树根之下的改动：别的目录点开必然「未授权」，列出来只是噪音
    const changes = (info?.changes ?? []).filter((c) => scmRelInRoot(r, repoRoot, c.path) !== '')
    scm.value = info ? { ...info, changes } : null
    scmError.value = info?.error ?? ''
    // 冲突要按整个仓库看（不能只看树根过滤后的 changes）：未合并码出现、或上一轮
    // 仍在冲突态时，才再问一次详情。冲突详情里的 path 是仓库相对路径。
    const unmerged = scmHasConflicts(info?.changes)
    if (info && (unmerged || scmConflict.value?.active)) {
      try {
        scmConflict.value = unwrap<ScmConflictState>(await GitConflictState(repoRoot))
      } catch (e) {
        scmConflict.value = null
        log.warn('Editor', 'load conflict state failed', e)
      }
    } else {
      scmConflict.value = null
    }
    const msg = (info?.error ?? '').toLowerCase()
    if (msg.includes('not a git repository') || msg.includes('not a repository')) {
      scmRepo.value = false
    }
  } catch (e) {
    scmError.value = getErrorMessage(e)
  } finally {
    scmLoading.value = false
  }
}

/** 改动是「按需重查」：保存/新建/删除后 delay 一次，连续操作只跑最后一趟 */
function scheduleScm(delay = 400) {
  window.clearTimeout(scmTimer)
  scmTimer = window.setTimeout(() => void loadScm(), delay)
}

/** 面板上的刷新按钮：重开一次探测，非仓库目录在 git init 之后也能立刻看到变化 */
function refreshScm() {
  scmRepo.value = true
  scm.value = null
  void loadScm()
}

const scmErrorText = computed(() => (scmRepo.value ? scmError.value : t('editorScmNotRepo')))

/**
 * —— 源代码管理的动作面：提交 / 暂存 / 分支 / 推拉，全部在编辑器窗口闭环 ——
 *
 * 全部复用主窗口 Git 页同一条 GitService 绑定（不画第二套口径），path 一律传
 * 仓库顶层：status 的 porcelain 路径相对顶层，stage/commit 在顶层执行才能命中
 * 子目录树根下的文件。
 */
const scmBusy = ref(false)

function scmGitPath(): string {
  return scmRepoRoot.value || root.value || ''
}

/** 有没有进过暂存区的改动：决定「提交」按钮是只提交暂存区还是整包提交 */
const scmHasStaged = computed(() =>
  (scm.value?.changes ?? []).some((c) => {
    const f = c.status.charAt(0)
    return f !== ' ' && f !== '?' && f !== '!'
  }),
)

async function scmCommit(message: string): Promise<boolean> {
  const p = scmGitPath()
  const msg = message.trim()
  if (!p || !msg || scmBusy.value) return false
  scmBusy.value = true
  try {
    unwrap(await GitCommit(p, msg, !scmHasStaged.value))
    toast.success(t('editorScmCommitted'))
    scheduleScm(300)
    return true
  } catch (e) {
    reportError(e, 'EditorPage.scmCommit')
    return false
  } finally {
    scmBusy.value = false
  }
}

/** AI 生成提交信息（GitCommitMessageAI 自己选暂存区/全部改动）。失败静默返回空串，弹层留在面板输入框不动 */
async function scmAiMessage(): Promise<string> {
  const p = scmGitPath()
  if (!p) return ''
  scmBusy.value = true
  try {
    const r = unwrap<{ message?: string }>(await GitCommitMessageAI(p))
    return r?.message ?? ''
  } catch (e) {
    reportError(e, 'EditorPage.scmAiMessage')
    return ''
  } finally {
    scmBusy.value = false
  }
}

async function scmStageFiles(files: string[], stage: boolean) {
  const p = scmGitPath()
  if (!p || !files.length) return
  try {
    unwrap(stage ? await GitStage(p, files) : await GitUnstage(p, files))
    scheduleScm(200)
  } catch (e) {
    reportError(e, 'EditorPage.scmStageFiles')
  }
}

async function scmBranchList(): Promise<ScmBranches | null> {
  const p = scmGitPath()
  if (!p) return null
  try {
    return unwrap<ScmBranches>(await GitBranches(p))
  } catch (e) {
    reportError(e, 'EditorPage.scmBranchList')
    return null
  }
}

async function scmCheckout(name: string): Promise<boolean> {
  const p = scmGitPath()
  if (!p || scmBusy.value) return false
  scmBusy.value = true
  try {
    unwrap(await GitCheckout(p, name))
    toast.success(t('editorScmCheckedOut', { name }))
    // 切分支会成片改磁盘：SCM 立刻重查；树与标签交给 4s 磁盘轮询与 stat 检测
    scheduleScm(100)
    return true
  } catch (e) {
    reportError(e, 'EditorPage.scmCheckout')
    return false
  } finally {
    scmBusy.value = false
  }
}

/** 新建分支 = create + checkout（与 Git 页/主流面板一致：建完就切过去） */
async function scmCreateBranch(name: string): Promise<boolean> {
  const p = scmGitPath()
  if (!p || scmBusy.value) return false
  scmBusy.value = true
  try {
    unwrap(await GitCreateBranch(p, name, ''))
    unwrap(await GitCheckout(p, name))
    toast.success(t('editorScmCheckedOut', { name }))
    scheduleScm(100)
    return true
  } catch (e) {
    reportError(e, 'EditorPage.scmCreateBranch')
    return false
  } finally {
    scmBusy.value = false
  }
}

async function scmPull(): Promise<boolean> {
  const p = scmGitPath()
  if (!p || scmBusy.value) return false
  scmBusy.value = true
  try {
    unwrap(await GitPull(p))
    toast.success(t('editorScmPulled'))
    scheduleScm(100)
    return true
  } catch (e) {
    reportError(e, 'EditorPage.scmPull')
    return false
  } finally {
    scmBusy.value = false
  }
}

async function scmPush(): Promise<boolean> {
  const p = scmGitPath()
  if (!p || scmBusy.value) return false
  scmBusy.value = true
  try {
    // GitPush 自己兜底无上游的情况（自动 -u origin <branch>）
    unwrap(await GitPush(p))
    toast.success(t('editorScmPushed'))
    scheduleScm(100)
    return true
  } catch (e) {
    reportError(e, 'EditorPage.scmPush')
    return false
  } finally {
    scmBusy.value = false
  }
}

/** 合并分支到当前分支。冲突时 GitMerge 会失败、仓库停在合并中——重查状态后由冲突横幅接管 */
async function scmMerge(branch: string) {
  const p = scmGitPath()
  if (!p || scmBusy.value) return
  scmBusy.value = true
  try {
    unwrap(await GitMerge(p, branch))
    toast.success(t('editorScmMerged', { name: branch }))
    scheduleScm(100)
  } catch (e) {
    reportError(e, 'EditorPage.scmMerge')
    // 冲突也会走这里：下一轮 loadScm 看到未合并码就会拉 GitConflictState
    scheduleScm(100)
  } finally {
    scmBusy.value = false
  }
}

/** 抓取远端引用（不改工作区，安全） */
async function scmFetch() {
  const p = scmGitPath()
  if (!p || scmBusy.value) return
  scmBusy.value = true
  try {
    unwrap(await GitFetch(p))
    toast.success(t('editorScmFetched'))
    scheduleScm(100)
  } catch (e) {
    reportError(e, 'EditorPage.scmFetch')
  } finally {
    scmBusy.value = false
  }
}

/** 修改上次提交（amend）：message 为空 = 保留原提交信息（--no-edit） */
async function scmAmend(message: string): Promise<boolean> {
  const p = scmGitPath()
  if (!p || scmBusy.value) return false
  scmBusy.value = true
  try {
    unwrap(await GitCommitAmend(p, message))
    toast.success(t('editorScmAmended'))
    scheduleScm(300)
    return true
  } catch (e) {
    reportError(e, 'EditorPage.scmAmend')
    return false
  } finally {
    scmBusy.value = false
  }
}

/**
 * 删除本地分支。返回 'unmerged' 时页面不 toast，由面板弹「强制删除」二次确认
 * （GitPage 同款两段式：-d 被拒先告知有未合并提交，再确认才 -D）。
 */
async function scmDeleteBranch(name: string, force: boolean): Promise<'ok' | 'unmerged' | 'fail'> {
  const p = scmGitPath()
  if (!p || scmBusy.value) return 'fail'
  scmBusy.value = true
  try {
    unwrap(await GitDeleteBranch(p, name, force))
    toast.success(t('editorScmBranchDeleted', { name }))
    scheduleScm(100)
    return 'ok'
  } catch (e) {
    const msg = getErrorMessage(e)
    if (!force && msg.includes('未合并')) return 'unmerged'
    reportError(e, 'EditorPage.scmDeleteBranch')
    return 'fail'
  } finally {
    scmBusy.value = false
  }
}

/** 把远程分支检出为同名（去掉 remote 前缀）的本地跟踪分支并切过去 */
async function scmCheckoutRemote(remote: string) {
  const p = scmGitPath()
  const slash = remote.indexOf('/')
  const local = slash > 0 ? remote.slice(slash + 1) : remote
  if (!p || !local || scmBusy.value) return
  scmBusy.value = true
  try {
    // GitCreateBranch 本身就是 checkout -b name from：起点是远程跟踪分支时 git 会自动建立跟踪
    unwrap(await GitCreateBranch(p, local, remote))
    toast.success(t('editorScmCheckedOut', { name: local }))
    scheduleScm(100)
  } catch (e) {
    reportError(e, 'EditorPage.scmCheckoutRemote')
  } finally {
    scmBusy.value = false
  }
}

/** 冲突全部解决并暂存后，继续被冲突打断的 merge / rebase / cherry-pick / revert */
async function scmConflictContinue() {
  const p = scmGitPath()
  if (!p || scmBusy.value) return
  const files = (scmConflict.value?.files ?? []).map((f) => scmAbsOfRepoRel(f.path))
  scmBusy.value = true
  try {
    unwrap(await GitConflictContinue(p))
    toast.success(t('editorScmConflictContinued'))
    await onReplacedInFiles(files)
    scheduleScm(150)
  } catch (e) {
    reportError(e, 'EditorPage.scmConflictContinue')
    scheduleScm(100)
  } finally {
    scmBusy.value = false
  }
}

/** 退出被冲突打断的流程，回到操作前（面板已做二次确认） */
async function scmConflictAbort() {
  const p = scmGitPath()
  if (!p || scmBusy.value) return
  const files = (scmConflict.value?.files ?? []).map((f) => scmAbsOfRepoRel(f.path))
  scmBusy.value = true
  try {
    unwrap(await GitConflictAbort(p))
    toast.success(t('editorScmConflictAborted'))
    await onReplacedInFiles(files)
    scheduleScm(150)
  } catch (e) {
    reportError(e, 'EditorPage.scmConflictAbort')
    scheduleScm(100)
  } finally {
    scmBusy.value = false
  }
}

/** 仓库相对路径 → 绝对路径。分隔符跟 scmRepoRoot 走（Windows 下是反斜杠）。 */
function scmAbsOfRepoRel(rel: string): string {
  const rp = scmRepoRoot.value || root.value || ''
  const sep = rp.includes('\\') ? '\\' : '/'
  return rp.replace(/[\\/]+$/, '') + sep + rel.replace(/\//g, sep)
}

/**
 * 放弃更改（GitDiscardChanges）：后端自己分未跟踪（git clean -f -d）/已跟踪
 * （git restore），includeStaged 固定 false——面板只对未暂存行提供放弃，已暂存的
 * 要先取消暂存再放弃，语义才干净。动作分两路收尾：被删的未跟踪文件按树删除口径
 * 关标签（脏标签保留标黄点），被还原的文件重读干净标签。
 */
async function scmDiscard(rels: string[], untrackedAbs: string[]) {
  const p = scmGitPath()
  if (!p || !rels.length || scmBusy.value) return
  scmBusy.value = true
  try {
    unwrap(await GitDiscardChanges(p, rels, false))
    toast.success(t('editorScmDiscarded'))
    for (const abs of untrackedAbs) onTreeMutated({ deleted: abs })
    const restored = rels
      .map((r) => scmAbsOfRepoRel(r))
      .filter((abs) => !untrackedAbs.some((u) => samePath(u, abs)))
    await onReplacedInFiles(restored)
    scheduleScm(100)
  } catch (e) {
    reportError(e, 'EditorPage.scmDiscard')
  } finally {
    scmBusy.value = false
  }
}

/** 提交历史（面板折叠区展开时才请求）。null = 失败，面板显示自己的错误态 */
async function scmLoadLog(): Promise<ScmCommit[] | null> {
  const p = scmGitPath()
  if (!p) return null
  try {
    return unwrap<ScmCommit[]>(await GitLog(p, 30))
  } catch {
    return null
  }
}

/** 贮藏清单。失败返回 null，面板显示错误态 */
async function scmLoadStashes(): Promise<ScmStash[] | null> {
  const p = scmGitPath()
  if (!p) return null
  try {
    return unwrap<ScmStash[]>(await GitStashList(p))
  } catch {
    return null
  }
}

/** 贮藏当前全部改动（含未跟踪）。message 留空 = git 自动生成 WIP 文案 */
async function scmStashSave() {
  const p = scmGitPath()
  if (!p || scmBusy.value) return
  scmBusy.value = true
  try {
    unwrap(await GitStashSave(p, '', true))
    toast.success(t('editorScmStashSaved'))
    scheduleScm(200)
  } catch (e) {
    reportError(e, 'EditorPage.scmStashSave')
  } finally {
    scmBusy.value = false
  }
}

/** 恢复贮藏：pop = 同时删掉条目。恢复会改磁盘，但改了哪些文件拿不到——
 *  打开的标签靠 stale 黄点提示，不强行重读（脏标签重读会丢内容） */
async function scmStashApply(ref: string, pop: boolean) {
  const p = scmGitPath()
  if (!p || scmBusy.value) return
  scmBusy.value = true
  try {
    unwrap(await (pop ? GitStashPop(p, ref) : GitStashApply(p, ref)))
    toast.success(t(pop ? 'editorScmStashApplied' : 'editorScmStashSaved'))
    scheduleScm(200)
  } catch (e) {
    reportError(e, 'EditorPage.scmStashApply')
  } finally {
    scmBusy.value = false
  }
}

async function scmStashDrop(ref: string) {
  const p = scmGitPath()
  if (!p || scmBusy.value) return
  scmBusy.value = true
  try {
    unwrap(await GitStashDrop(p, ref))
    toast.success(t('editorScmStashDropped'))
    scheduleScm(200)
  } catch (e) {
    reportError(e, 'EditorPage.scmStashDrop')
  } finally {
    scmBusy.value = false
  }
}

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
      const data = (e as any)?.data ?? {}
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

function closeTab(tab: Tab) {
  requestClose([tab])
}

/**
 * 关闭请求的唯一入口。单关、中键、Ctrl+W、右键的「关闭其它/右侧/全部」都走这里。
 *
 * 批量关时只问一次：逐个弹框会让用户连着点三次「丢弃」，而第三次点下去之前
 * 他已经不看内容了——那正是误丢最容易发生的位置。
 */
function requestClose(list: Tab[]) {
  const uniq = [...new Set(list)].filter((t) => tabs.value.includes(t))
  if (!uniq.length) return
  if (uniq.some((t) => t.content !== t.saved)) {
    closingTabs.value = uniq
    return
  }
  closeNow(uniq)
}

function closeNow(list: Tab[]) {
  // 先记快照再删标签：removeTab 会把恢复副本一起清掉，顺序反了 Ctrl+Shift+T 就只剩名字
  for (const t of list) pushClosed(t)
  for (const t of list) removeTab(t)
}

function pushClosed(tab: Tab) {
  if (tab.diff || tab.aiDiff) return
  closedStack.value = [{ ...tab, caret: { ...tab.caret } }, ...closedStack.value].slice(0, 10)
}

/** 恢复最近关闭的标签（Ctrl+Shift+T）。只取一个：连按才继续往前翻 */
async function reopenClosed() {
  const snap = closedStack.value[0]
  // 没有可恢复的标签就静默：VS Code 也是什么都不做，这里弹一条提示反而像出了错
  if (!snap) return
  closedStack.value = closedStack.value.slice(1)
  if (snap.untitled) {
    // 不能走 openAt：那条路会拿伪路径去读盘，把「恢复未命名标签」变成一张红标签。
    // 快照里已经有全部内容，直接放回一个新标签即可（结构相同，但不要复用同一个代理）。
    const tab = reactive<Tab>({ ...snap, caret: { ...snap.caret } })
    tabs.value.push(tab)
    active.value = tabs.value.length - 1
    void nextTick(() => paneRefs.get(tab.path)?.focus?.())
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
  // 先按屏幕边缘 clamp：菜单高度约 286px（Markdown 标签会多出一条「预览/源码」），
  // 贴着底部右键时直接翻到上面去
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
 * Markdown 标签在「预览 / 源码」之间切换。
 *
 * 只给 Markdown：图片、PDF、音视频没有源码可看，切过去只是一片乱码。
 * 有未保存改动时不许切到预览——load 的预览分支会把 content/saved 一起清空，
 * 那等于静默丢掉刚敲的内容（磁盘上那份根本没有这些字）。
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
//
// 只写自定义 MIME，不写 text/plain：左侧树靠 text/plain 传源路径来移动文件，
// 标签拖拽若也写一份，把它拖到树上就会变成「移动这个文件」——一个动作两种后果。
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
  // 落在左半区 = 插到这一条前面，右半区 = 插到它后面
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

/** 竖直滚轮横滚标签栏。标签多到溢出时没有这个就只能去拖那条几乎看不见的滚动条 */
function onTabsWheel(ev: WheelEvent) {
  const el = tabsEl.value
  if (!el || el.scrollWidth <= el.clientWidth) return
  if (Math.abs(ev.deltaY) <= Math.abs(ev.deltaX)) return
  ev.preventDefault()
  el.scrollLeft += ev.deltaY
}

/**
 * 落在标签栏空白处（最后一个标签右边）时的兜底。
 *
 * 每个标签自己处理 dragover，但空白区不属于任何标签元素，那里 drop 不会触发
 * 任何 Handler，表现是「拖到最右侧松手，什么都没发生」。
 */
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
    const paths = unwrap<string[]>(await EditorTakeOpenRequest()) ?? []
    if (paths.length) {
      await openPaths(paths)
      return true
    }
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
    await EditorTakeOpenRequest()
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

// ---- 会话恢复 ----
async function restoreSession() {
  restoring.value = true
  try {
    const ses = unwrap<SessionData>(await EditorSessionLoad())
    if (!ses) return
    // 并行恢复：openAt 在第一个 await 之前同步 push 标签，map 的调用顺序就是
    // 标签顺序；每个文件各自读盘，不再串行等 N 次 IPC。restoring 期间
    // syncRootShell 本来就被挂起，读完统一设 active。
    const list: Array<{ path: string; line?: number }> = ses.tabs ?? []
    await Promise.all(list.map((tb) => openAt(tb.path, tb.line ?? 0, true)))
    if (tabs.value.length) {
      active.value = Math.min(Math.max(0, ses.active ?? 0), tabs.value.length - 1)
    }
    // 树的落点只在这里定一次（恢复期间 syncRootShell 全程挂起）：
    //  1. 会话里存的根（roots[0]，保存时把当前根排在第一位）
    //  2. 退一步用当前标签所在目录——roots 可能整体失效（目录被删/授权被撤销）
    //  3. 再退一步用第一个还活着的根
    // 只有这里改 root，树就只会 ListDir 一次。
    const wanted = ses.roots?.length ? [...ses.roots] : []
    if (wanted.length) roots.value = wanted
    const activeDir = currentPath.value ? dirOf(currentPath.value) : ''
    const pickOne = wanted[0] || activeDir || ses.roots?.[0] || ''
    if (pickOne) {
      pushRoot(activeDir || pickOne)
      root.value = pickOne
    }
  } catch (e) {
    log.warn('Editor', 'restore session failed', e)
  } finally {
    restoring.value = false
  }
}

// ---- 脏内容的热退出恢复 ----
//
// 关窗只是 hide（windows.go 的 WindowClosing 取消了关闭），正文还在 WebView 里；
// 但托盘退出、更新重启、dev 下的 Ctrl+R 刷新都不走任何前端收尾，脏标签直接丢。
// 这里只做一件事：有未保存改动时把正文另存一份到应用数据目录，下次启动用弹层还回去。
// 副本由「保存成功」（后端删）或「用户丢弃」（这里删）清理。
const RECOVERY_DELAY = 2000
let recoveryTimer = 0
/** 已写过的内容：切标签会重复触发落盘，正文没变就不必再走一次 IPC */
const recoveryWritten = new Map<string, string>()

interface RecoveryItem {
  path: string
  name: string
  savedAt: string
  size: number
  baseSize: number
  baseModTime: string
  encoding: string
  eol: string
  /** same / changed / missing / unknown */
  diskState: string
}

interface RecoveryRecord extends RecoveryItem {
  baseDigest: string
  content: string
}

const recoveries = ref<RecoveryItem[]>([])
const recoveryOpen = ref(false)
const recoveryBusy = ref(false)

/**
 * 纯布尔脏检查：只回答「这个标签有没有未保存的修改」，不做类型收窄。
 * 用于 filter / if 等布尔上下文，避免类型守卫在 || 取反时把 tab 收窄成 never。
 */
function isDirtyTab(tab: Tab | undefined): boolean {
  return !!tab && !tab.diff && !tab.aiDiff && !tab.error && !tab.loading && !tab.readOnly && tab.content !== tab.saved
}

/** 类型守卫版：需要把 tab 收窄成 Tab 时用（如 scheduleRecovery 的入参） */
function isDirty(tab: Tab | undefined): tab is Tab {
  return isDirtyTab(tab)
}

function scheduleRecovery(tab: Tab | undefined) {
  window.clearTimeout(recoveryTimer)
  // 这里用类型守卫版（isDirty 内部就是 isDirtyTab）：下面要拿收窄后的 tab 去闭包，
  // 布尔版不会让 TS 摘掉 undefined。
  if (!isDirty(tab)) return
  const target = tab
  recoveryTimer = window.setTimeout(() => void flushRecovery(target), RECOVERY_DELAY)
}

async function flushRecovery(tab: Tab) {
  // 未命名标签没有真实路径：恢复副本记在伪路径上，重启后也打不开，
  // 白白占一个槽位。它本来就是「关掉即消失」的临时标签。
  if (!isDirtyTab(tab) || tab.untitled) return
  if (recoveryWritten.get(tab.path) === tab.content) return
  try {
    await EditorRecoverySave(tab.path, tab.content, tab.digest, tab.size, tab.modTime, tab.encoding, tab.eol)
    recoveryWritten.set(tab.path, tab.content)
  } catch (e) {
    // 写副本失败不弹提示：它只是兜底，真正的保存路径一直是好的。
    // 为「兜底失败」打断用户，等于用保护动作制造新的焦虑。
    log.warn('Editor', 'recovery save failed: ' + tab.path, e)
  }
}

/** 切标签 / 窗口失焦 / 卸载时立刻落一次，不等 debounce */
async function flushRecoveryNow() {
  window.clearTimeout(recoveryTimer)
  await flushRecovery(current.value as Tab)
}

async function dropRecovery(path: string) {
  recoveryWritten.delete(path)
  try {
    await EditorRecoveryDrop(path)
  } catch (e) {
    log.warn('Editor', 'recovery drop failed: ' + path, e)
  }
}

async function loadRecoveries() {
  try {
    const r = unwrap<{ dir: string; items: RecoveryItem[] }>(await EditorRecoveryList())
    const items = r?.items ?? []
    if (!items.length) return
    recoveries.value = items
    recoveryOpen.value = true
  } catch (e) {
    log.warn('Editor', 'recovery list failed', e)
  }
}

/**
 * 恢复一条。磁盘上那份还在时直接塞回标签；不在了只能另存为——
 * 凭空在原文位置重建一个文件会把「文件被删」伪装成「恢复成功」。
 */
async function onRecoveryRestore(item: RecoveryItem) {
  if (recoveryBusy.value) return
  recoveryBusy.value = true
  try {
    const rec = unwrap<RecoveryRecord>(await EditorRecoveryTake(item.path))
    if (!rec) throw new Error('empty result')
    const applied = item.diskState === 'missing' ? await restoreAs(rec) : await restoreInto(rec)
    if (!applied) return
    recoveries.value = recoveries.value.filter((x) => !samePath(x.path, item.path))
    await dropRecovery(rec.path)
    if (!recoveries.value.length) recoveryOpen.value = false
  } catch (e) {
    reportError(e, 'EditorPage.onRecoveryRestore')
  } finally {
    recoveryBusy.value = false
  }
}

async function restoreInto(rec: RecoveryRecord): Promise<boolean> {
  await openAt(rec.path)
  const tab = tabs.value.find((x) => samePath(x.path, rec.path))
  if (!tab) return false
  // 标签可能是会话恢复失败的「红标签」（文件当时被权限拦了/正在被占用）：再试一次，
  // 还失败就把原因摆出来——点「恢复」毫无反应是最让人摸不着头脑的失败。
  if (tab.error) await load(tab)
  if (tab.error) {
    toast.error(tab.error)
    return false
  }
  tab.content = rec.content
  // digest 用副本记的基线而不是刷新成磁盘现状：编辑期间磁盘若被别处改过，
  // 下次保存会撞上冲突弹层，而不是静默把别人的改动盖掉。
  if (rec.baseDigest) tab.digest = rec.baseDigest
  if (rec.encoding) tab.encoding = rec.encoding
  if (rec.eol) tab.eol = rec.eol
  active.value = tabs.value.indexOf(tab)
  // 副本内容已经在磁盘外了，不必再写一遍同样的字节
  recoveryWritten.set(tab.path, tab.content)
  toast.success(t('editorRecoveryRestored', { file: tab.name }))
  return true
}

async function restoreAs(rec: RecoveryRecord): Promise<boolean> {
  const raw = await Dialogs.SaveFile({
    Title: t('editorRecoverySaveAs'),
    Filename: rec.name,
    CanCreateDirectories: true,
  })
  const target = String(raw ?? '').trim()
  if (!target) return false
  await EditorGrant(target)
  await EditorSave(target, rec.content, '', rec.encoding || 'utf-8', rec.eol || 'lf')
  await openAt(target)
  toast.success(t('editorRecoveryRestored', { file: baseName(target) }))
  return true
}

async function onRecoveryDiscard(item: RecoveryItem) {
  recoveries.value = recoveries.value.filter((x) => !samePath(x.path, item.path))
  await dropRecovery(item.path)
  if (!recoveries.value.length) recoveryOpen.value = false
}

async function onRecoveryDiscardAll() {
  try {
    await EditorRecoveryDropAll()
  } catch (e) {
    log.warn('Editor', 'recovery drop all failed', e)
  }
  recoveryWritten.clear()
  recoveries.value = []
  recoveryOpen.value = false
}

function recoveryTime(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString()
}

function sizeLabel(n: number): string {
  if (!n) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

// ---- 退出确认 ----

/**
 * 托盘「退出 / 重启」前由 Go 侧发起（requestQuit → Emit + 阻塞等待）。
 *
 * 为什么由前端决定去留而不是后端只查一个计数：后端只知道「有几个脏标签」，
 * 不知道用户想拿这几个标签怎么办。把它做成三选一，是让「保存 → 退出」走完；
 * 只做「有脏内容就拦一道」，用户还是得先关弹层、自己回去一个个存。
 */
const quitAsk = ref(false)
const quitAskBusy = ref(false)
/** 「保存全部并退出」的进度：null = 没在保存。批量存多个文件时用户要知道卡在哪一步 */
const quitSaveProgress = ref<{ done: number; total: number } | null>(null)

function syncDirtyCount(n: number) {
  // 同步失败不打扰用户：它只影响「退出时会不会多问一句」，不影响内容本身
  // （恢复文件照旧在写）。为一次内部计数上报弹错误，属于用噪声换安全感。
  void EditorSetDirtyCount(n).catch((e) => log.warn('Editor', 'sync dirty count failed', e))
}

function onQuitRequest(ev: any) {
  const n = Number(ev?.data?.dirty ?? ev?.dirty ?? dirtyTabs.value.length)
  if (n <= 0) {
    // Go 侧只在计数 >0 时才发这条事件；走到这里说明计数已经过期（比如刚存完）。
    // 立刻回话，别让用户对着一个空确认框点。
    void EditorQuitDecision('quit')
    return
  }
  quitAsk.value = true
}

async function answerQuit(choice: 'quit' | 'cancel') {
  quitAsk.value = false
  try {
    await EditorQuitDecision(choice)
  } catch (e) {
    // 回话失败也无解：Go 侧会等到超时按「不保存退出」处理，内容在恢复文件里。
    log.warn('Editor', 'quit decision failed', e)
  }
}

function onQuitCancel() {
  void answerQuit('cancel')
}

function onQuitDiscard() {
  void answerQuit('quit')
}

/**
 * 保存全部脏标签再退出。任一标签没存成功就中止退出——
 * 冲突会弹冲突框、只读会弹提示，这时候放行退出等于把冲突框和退出倒计时一起甩给用户。
 */
async function onQuitSaveAll() {
  if (quitAskBusy.value) return
  quitAskBusy.value = true
  const list = [...dirtyTabs.value]
  quitSaveProgress.value = { done: 0, total: list.length }
  try {
    for (const tab of list) {
      await save(tab)
      if (isDirtyTab(tab)) {
        // 没存上：冲突弹层已经弹出来了（或错误已 toast），退出先停下
        quitAsk.value = false
        await answerQuit('cancel')
        return
      }
      quitSaveProgress.value = { done: quitSaveProgress.value.done + 1, total: list.length }
    }
  } finally {
    quitAskBusy.value = false
    quitSaveProgress.value = null
  }
  await answerQuit('quit')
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

let saveTimer = 0
let saving = false
/** 保存进行中又来了新状态：结束后补存一次，否则最后一次改动会丢 */
let saveDirty = false

function scheduleSessionSave(delay = 600) {
  window.clearTimeout(saveTimer)
  saveTimer = window.setTimeout(() => void flushSession(), delay)
}

async function flushSession() {
  if (saving) {
    saveDirty = true
    return
  }
  saving = true
  try {
    // 当前根排在第一位：会话里只有当得下一个字段（roots[]），恢复时要靠顺序判断
    // 「上次看的是哪棵树」。不排的话 roots[0] 永远是最早打开的那个目录，刷新之后
    // 树会跳回很久以前那个根，而当前文件在另一个目录里。
    const ordered = root.value
      ? [root.value, ...roots.value.filter((r) => !samePath(r, root.value))]
      : roots.value
    // 差异标签不进会话：它依赖 git 状态与仓库顶层，重启后那次对比早就过期了。
    // 未命名标签也不进：它没有真实路径，恢复时会变成一个读不到文件的红标签。
    // 过滤掉之后必须重算 active——直接存 active.value 会让恢复时选中错误的标签。
    const savedTabs = tabs.value.filter((x) => !x.error && !x.diff && !x.aiDiff && !x.untitled)
    const savedActive = savedTabs.indexOf(current.value as Tab)
    const data: SessionData = {
      tabs: savedTabs.map((x) => ({ path: x.path, line: x.caret.line, col: x.caret.col })),
      active: savedActive >= 0 ? savedActive : 0,
      roots: ordered,
    }
    await EditorSessionSave(JSON.stringify(data))
  } catch (e) {
    log.warn('Editor', 'session save failed', e)
  } finally {
    saving = false
    if (saveDirty) {
      saveDirty = false
      scheduleSessionSave(200)
    }
  }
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

/**
 * 页面卸载（Ctrl+R 刷新）时把脏计数归零。
 *
 * 不归零的后果：刷新后若页面没能重新挂载（JS 报错、dev 下 vite 挂了），后端会一直
 * 认为「有 N 个文件没保存」，此后每次点退出都要空等 8 秒超时——用户看到的是
 * 「点了退出没反应」。归零的代价只是刷新那两秒里点退出不会多问一句，而这段时间
 * 的内容本来就在恢复文件里。
 */
function onBeforeUnload() {
  // 卸载在即，日志可能已经写不出去，但仍然不用空 catch：R9 之外还有一层原因——
  // 这里失败的唯一可能是桥已经断了，那时连 warn 也是噪音，记一次足够。
  void EditorSetDirtyCount(0).catch((e) => log.warn('Editor', 'reset dirty count failed', e))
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

// ---- 快捷键 ----
function toggleQuickOpen() {
  if (!root.value) return
  quickOpen.value = !quickOpen.value
}

function onQuickOpen(path: string) {
  quickOpen.value = false
  void openAt(path)
}

/** 循环切换标签。dir=1 下一个，-1 上一个。菜单里的「下一个/上一个标签」共用同一实现 */
function switchTab(dir: number) {
  const n = tabs.value.length
  if (n < 2) return
  active.value = (active.value + dir + n) % n
}

function onKeydown(ev: KeyboardEvent) {
  // 焦点在本地终端里时，Ctrl+W / Ctrl+H / Ctrl+S 等是 shell 自己的控制字符，
  // 不能被下面的编辑器快捷键截走（否则在终端里按 Ctrl+W 会关标签页、Ctrl+H 变替换）。
  if (ev.target instanceof Element && ev.target.closest('.lt')) return
  // 编辑器内核已经消费的快捷键（CodeMirror 的 Mod-s 会 preventDefault 后继续冒泡到
  // window）：不再重放一次，否则 Ctrl+S 同时触发 @save 和这里，发出两次保存请求。
  if (ev.defaultPrevented) return
  // Esc 先让历史面板/弹层收起：面板铺满工作区，不关掉它用户没法回到编辑
  if (ev.key === 'Escape' && !ev.ctrlKey && !ev.metaKey) {
    if (historyFor.value) { historyFor.value = ''; return }
  }
  const mod = ev.ctrlKey || ev.metaKey
  if (!mod) return
  const k = (ev.key || '').toLowerCase()
  if (k === 's') {
    ev.preventDefault()
    // Ctrl+Shift+S = 另存为。必须排在 Ctrl+S 前面，否则会被后面的分支吃掉
    if (ev.shiftKey) void saveAs()
    else if (current.value) void save(current.value)
    return
  }
  if (k === 'n' && !ev.shiftKey) {
    ev.preventDefault()
    newUntitled()
    return
  }
  if (k === 'o') {
    ev.preventDefault()
    // Ctrl+Alt+O 打开文件夹；Ctrl+Shift+O 让给「转到符号」（VS Code 同键位）。
    // 打开文件夹本来就有菜单入口、用得也少，而 O=outline 是代码编辑器的肌肉记忆。
    if (ev.altKey) void openFolderDialog()
    else if (ev.shiftKey) gotoOutline()
    else void openFileDialog()
    return
  }
  if (k === 'w' && !ev.shiftKey) {
    ev.preventDefault()
    if (current.value) closeTab(current.value)
    return
  }
  if (k === 't' && ev.shiftKey) {
    // Ctrl+Shift+T：恢复最近关闭的标签。必须排在 Ctrl+T 之前，更不会被浏览器
    // 「重新打开上次关闭的页签」抢走——WebView2 里那条是前台窗口的快捷键
    ev.preventDefault()
    void reopenClosed()
    return
  }
  if (/^[1-9]$/.test(k) && !ev.shiftKey && !ev.altKey) {
    // Ctrl+1..8 是第 n 个标签，Ctrl+9 是最后一个（浏览器与 VS Code 都是这个约定）
    ev.preventDefault()
    const i = k === '9' ? tabs.value.length - 1 : Number(k) - 1
    if (i >= 0 && i < tabs.value.length) active.value = i
    return
  }
  if (k === 'p' && !ev.shiftKey) {
    ev.preventDefault()
    toggleQuickOpen()
    return
  }
  if (k === 'b') {
    ev.preventDefault()
    sidebarOpen.value = !sidebarOpen.value
    return
  }
  if (k === 'f' && ev.shiftKey) {
    ev.preventDefault()
    openSearchPane()
    return
  }
  if (k === 'g' && ev.shiftKey) {
    // Ctrl+Shift+G：源代码管理。与 VS Code 同键；WebView2 没有占用这条
    ev.preventDefault()
    openScmPane()
    return
  }
  if (k === 'h' && !ev.shiftKey) {
    // WebView2 默认把 Ctrl+H 当「历史」，不拦会整个页面跳走
    ev.preventDefault()
    currentPane()?.openReplace?.()
    return
  }
  if (k === 'tab') {
    ev.preventDefault()
    switchTab(ev.shiftKey ? -1 : 1)
    return
  }
}

let offOpen: (() => void) | null = null
let offQuit: (() => void) | null = null
let offAiDiff: (() => void) | null = null

onMounted(async () => {
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('blur', onWindowBlur)
  window.addEventListener('focus', onWindowFocus)
  offOpen = Events.On('editor:open', (ev: any) => {
    const data = ev?.data ?? ev
    const paths: string[] = Array.isArray(data?.paths) ? data.paths : []
    if (paths.length) void openPaths(paths).finally(() => void drainPending())
  })
  offAiDiff = Events.On('editor:open-ai-diff', (ev: any) => {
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
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('blur', onWindowBlur)
  window.removeEventListener('focus', onWindowFocus)
  window.removeEventListener('beforeunload', onBeforeUnload)
  window.clearInterval(staleTimer)
  window.clearTimeout(scmTimer)
  window.clearTimeout(pendingRetryTimer)
  offOpen?.()
  offOpen = null
  offQuit?.()
  offQuit = null
  offAiDiff?.()
  offAiDiff = null
  window.clearTimeout(saveTimer)
  window.clearTimeout(recoveryTimer)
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

      <!-- 侧栏：三个视图共用一棵「根」，切换只换视图 -->
      <aside v-if="sidebarOpen && sidebarView !== 'terminal'" class="ed-side">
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

      <!-- 终端视图单独一块侧栏容器且常驻（首次选中才挂载）：
           切去资源管理器/搜索时只是 v-show 隐藏，本地 shell 会话与滚动缓冲都还在 -->
      <aside
        v-if="terminalMounted"
        v-show="sidebarOpen && sidebarView === 'terminal'"
        class="ed-side"
      >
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
        <LocalTerminal :root="root" :active="sidebarOpen && sidebarView === 'terminal'" />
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
  color: var(--color-danger);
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
  color: var(--color-warning);
}

.ed-ro {
  color: var(--color-warning);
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
  color: var(--color-warning);
  font-size: var(--text-xs);
}

/* 文件已经不在磁盘上了：这一条不是「提醒」，是「只能另存」，颜色要更明确 */
.ed-recovery-tag.is-strong {
  color: var(--color-danger);
}

.ed-recovery-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 8px;
}
</style>
