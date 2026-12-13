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
  AlertTriangle, ChevronRight, ChevronsLeft, ChevronsRight, FileText, FolderTree, Loader, Search, X,
} from '@lucide/vue'
import ConfigEditor from '../ConfigEditor.vue'
import QdModal from '../QdModal.vue'
import EditorTree from './EditorTree.vue'
import EditorSearchPane from './EditorSearchPane.vue'
import EditorQuickOpen from './EditorQuickOpen.vue'
import EditorMenu from './EditorMenu.vue'
import {
  EditorGrant, EditorQuitDecision, EditorRead, EditorRecoveryDrop, EditorRecoveryDropAll,
  EditorRecoveryList, EditorRecoverySave, EditorRecoveryTake, EditorSave, EditorSessionLoad,
  EditorSessionSave, EditorSetDirtyCount, EditorStat, EditorTakeOpenRequest,
} from '../../../bindings/quickdock/services/editor/editorservice'
import type { SessionData, TreeMutation } from './editorTypes'
import { unwrap, apiErrorCode } from '../../utils/api'
import { RevealInExplorer } from '../../../bindings/quickdock/services/system/systemservice'
import { copyToClipboard } from '../../utils/clipboard'
import { baseName, dirOf, pathCovers, replacePathPrefix, samePath, splitAbsolute } from '../../utils/editorPath'
import { defaultEolFor } from '../../utils/editorDefaults'
import { bumpIndexVersion, markRecent } from '../../utils/editorIndexCache'
import FileIcon from './FileIcon.vue'
import { getErrorMessage } from '../../utils/error'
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
}

const { t } = useI18n()
const toast = useToast()

const tabs = ref<Tab[]>([])
const active = ref(0)
/** 冲突弹层：保存时磁盘摘要与基线不符 */
const conflict = ref<{ tab: Tab; digest: string; modTime: string; size: number } | null>(null)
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
const sidebarView = ref<'tree' | 'search'>('tree')
const roots = ref<string[]>([])
const root = ref('')
const quickOpen = ref(false)

const searchRef = ref<InstanceType<typeof EditorSearchPane> | null>(null)

// ---- 视图偏好（只存本机）：小地图/软换行是「这台机器上顺手」的选择，
// 跟着会话跨机器同步反而会让人换台电脑就发现布局变了。localStorage 在
// 同一 WebView2 数据目录下的所有窗口同源共享，不需要走后端设置表。
const PREF_KEY = 'qd_editor_view'
function loadPrefs(): { minimap: boolean; wrap: boolean } {
  try {
    const raw = localStorage.getItem(PREF_KEY)
    if (!raw) return { minimap: true, wrap: false }
    const o = JSON.parse(raw)
    return { minimap: o?.minimap !== false, wrap: o?.wrap === true }
  } catch {
    return { minimap: true, wrap: false }
  }
}
const prefs = loadPrefs()
const showMinimap = ref(prefs.minimap)
const lineWrap = ref(prefs.wrap)
watch([showMinimap, lineWrap], () => {
  try {
    localStorage.setItem(PREF_KEY, JSON.stringify({ minimap: showMinimap.value, wrap: lineWrap.value }))
  } catch {
    // 隐私模式下写不进去：偏好失效不值得打断使用
  }
})
/** 每个标签的 ConfigEditor 实例。用普通 Map：这些实例不需要响应式，只需要能调方法 */
const paneRefs = new Map<string, any>()

const current = computed<Tab | undefined>(() => tabs.value[active.value])
const currentPath = computed(() => current.value?.path ?? '')
const currentDirty = computed(() => !!current.value && current.value.content !== current.value.saved)
/** 所有未保存的标签。退出确认要用它，顺序即标签顺序（列表展示不会跳动）。 */
const dirtyTabs = computed(() => tabs.value.filter((t) => isDirty(t)))
const lineCount = computed(() => {
  const s = current.value?.content ?? ''
  if (!s) return 1
  let n = 1
  for (let i = 0; i < s.length; i++) {
    if (s.charCodeAt(i) === 10) n++
  }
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
  if (!tab || tab.encoding === enc) return
  tab.encoding = enc
  tab.conv = t('editorConvertOnSave', { enc: encLabel(enc), eol: eolLabel(tab.eol) })
}

function setEol(eol: string) {
  eolMenu.value = false
  const tab = current.value
  if (!tab || tab.eol === eol) return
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

function setPaneRef(path: string, el: unknown) {
  if (el) paneRefs.set(path, el)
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
  const exist = tabs.value.findIndex((x) => samePath(x.path, path))
  if (exist >= 0) {
    active.value = exist
    const hit = tabs.value[exist]
    // 已经开着的标签重读一次：磁盘可能在这期间被别处改过（脚本页保存、
    // AI 往同一个文件写、拖进同一个文件）。有未保存改动时一律不动——
    // 拿磁盘内容覆盖用户正在写的东西是最不能犯的错。
    if (hit.content === hit.saved && !hit.loading) await load(hit)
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
  })
  tabs.value.push(tab)
  active.value = tabs.value.length - 1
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
  for (const tb of [...tabs.value]) {
    if (tb.loading || tb.error) continue
    if (tb.content !== tb.saved) continue
    if (!paths.some((p) => samePath(p, tb.path))) continue
    await load(tb)
  }
}

// ---- 左上角菜单（EditorMenu 只画按钮与下拉，动作全在这里）----

/** 当前标签的编辑器实例。ConfigEditor 暴露的方法见它的 defineExpose */
function currentPane(): any {
  return current.value ? paneRefs.get(current.value.path) : null
}

function openSearchPane() {
  sidebarOpen.value = true
  sidebarView.value = 'search'
  void nextTick(() => searchRef.value?.focus())
}

/**
 * 新建文件：先向系统要一个目标路径。
 *
 * 目标已存在时**不写盘**，直接当打开处理——用「新建」清空一个既有文件是最容易
 * 造成数据丢失的误操作，而系统另存为对话框的「覆盖？」提示针对的是保存动作，
 * 用户点完回来发现文件被清空了，会认为编辑器吃掉了内容。
 */
async function newFile() {
  try {
    const raw = await Dialogs.SaveFile({
      Title: t('editorMenuNew'),
      Filename: 'untitled.txt',
      CanCreateDirectories: true,
    })
    const target = String(raw ?? '').trim()
    if (!target) return
    await EditorGrant(target)
    let exists = false
    try {
      await EditorRead(target)
      exists = true
    } catch (e) {
      if (apiErrorCode(e) !== 'editor_not_exist') throw e
    }
    if (!exists) {
      // 空内容也走后端写盘：编码/EOL 归一、原子写、授权校验都在那条路径上，
      // 绕过去在前面塞一个前端写文件等于开第二套实现。
      // EOL 按扩展名给：Windows 上 .bat/.cmd/.ps1/.ini 用 LF 会被解析器读错行尾。
      await EditorSave(target, '', '', 'utf-8', defaultEolFor(target))
    }
    await openAt(target)
    toast.success(exists ? t('editorOpenedExisting') : t('editorCreated'))
  } catch (e) {
    toast.error(getErrorMessage(e))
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
    toast.error(getErrorMessage(e))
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
    toast.error(getErrorMessage(e))
  }
}

/**
 * 另存为：内容写到新路径，当前标签改成指向新文件。
 *
 * 不新开一个标签——用户点「另存为」的意图是「从现在开始改这份」；留一个旧路径的
 * 标签，下次 Ctrl+S 就会存到已经不想再动的那份文件上。
 * baseDigest 传空：目标可能是已有文件，对话框已经替我们确认过一次覆盖。
 */
async function saveAs() {
  const tab = current.value
  if (!tab || tab.loading || tab.error) return
  try {
    const raw = await Dialogs.SaveFile({
      Title: t('editorMenuSaveAs'),
      Filename: tab.name,
      Directory: dirOf(tab.path),
      CanCreateDirectories: true,
    })
    const target = String(raw ?? '').trim()
    if (!target) return
    await EditorGrant(target)
    const r = unwrap<EditorSaveResult>(
      await EditorSave(target, tab.content, '', tab.encoding || 'utf-8', tab.eol || 'lf'),
    )
    if (!r) throw new Error('empty result')
    // 标签的 key 是 path：换路径会让 ConfigEditor 重建，先清掉旧实例引用，
    // 避免 paneRefs 里留一条永远不再被读到的僵尸。
    paneRefs.delete(tab.path)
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
    syncRootShell(tab.path)
    scheduleSessionSave(0)
    toast.success(t('editorSaved'))
  } catch (e) {
    toast.error(getErrorMessage(e))
  }
}

function onMenuAction(id: string) {
  const tab = current.value
  switch (id) {
    case 'new': void newFile(); break
    case 'open-file': void openFileDialog(); break
    case 'open-folder': void openFolderDialog(); break
    case 'save': if (tab) void save(tab); break
    case 'save-as': void saveAs(); break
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
    case 'quick-open': toggleQuickOpen(); break
    case 'fold-all': currentPane()?.foldAll?.(); break
    case 'unfold-all': currentPane()?.unfoldAll?.(); break
    case 'fold-cursor': currentPane()?.foldAtCursor?.(); break
    case 'toggle-minimap': showMinimap.value = !showMinimap.value; break
    case 'toggle-wrap': lineWrap.value = !lineWrap.value; break
  }
}

/** 状态栏的「语言」：按扩展名给个人话名字，认不出就显示大写后缀 */
function langLabel(p: string): string {
  const n = baseName(p)
  const i = n.lastIndexOf('.')
  if (i <= 0) return t('editorPlainText')
  const ext = n.slice(i + 1).toLowerCase()
  const names: Record<string, string> = {
    ts: 'TypeScript', tsx: 'TypeScript', js: 'JavaScript', jsx: 'JavaScript', mjs: 'JavaScript',
    vue: 'Vue', go: 'Go', py: 'Python', rs: 'Rust', java: 'Java', c: 'C', h: 'C',
    cpp: 'C++', cc: 'C++', hpp: 'C++', cs: 'C#', json: 'JSON', yml: 'YAML', yaml: 'YAML',
    md: 'Markdown', html: 'HTML', css: 'CSS', scss: 'SCSS', less: 'Less', sh: 'Shell',
    bash: 'Shell', sql: 'SQL', xml: 'XML', kt: 'Kotlin', kts: 'Kotlin', php: 'PHP',
    rb: 'Ruby', lua: 'Lua', toml: 'TOML', ini: 'INI', conf: 'Config', env: 'Env',
  }
  return names[ext] ?? ext.toUpperCase()
}

async function load(tab: Tab) {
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
  const list = pool.filter((t): t is Tab => !!t && !t.error && !t.loading && !!t.modTime)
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
    const tab = tabs.value.find((t) => samePath(t.path, r.path))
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

async function save(tab: Tab) {
  if (tab.loading || tab.error) return
  if (tab.readOnly) {
    toast.error(t('editorReadOnlyHint'))
    return
  }
  // 正文没变但用户切了编码/EOL：必须照样写一次，否则「转成 UTF-8」只会是
  // 状态栏上的一个字符串，磁盘上的文件一个字节都没动。
  if (tab.content === tab.saved && !tab.conv) return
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
    toast.success(t('editorSaved'))
  } catch (e) {
    if (apiErrorCode(e) === 'editor_changed') {
      const data = (e as any)?.data ?? {}
      conflict.value = {
        tab,
        digest: String(data.digest ?? ''),
        modTime: String(data.modTime ?? ''),
        size: Number(data.size ?? 0),
      }
      return
    }
    toast.error(getErrorMessage(e))
  }
}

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
  closedStack.value = [{ ...tab, caret: { ...tab.caret } }, ...closedStack.value].slice(0, 10)
}

/** 恢复最近关闭的标签（Ctrl+Shift+T）。只取一个：连按才继续往前翻 */
async function reopenClosed() {
  const snap = closedStack.value[0]
  // 没有可恢复的标签就静默：VS Code 也是什么都不做，这里弹一条提示反而像出了错
  if (!snap) return
  closedStack.value = closedStack.value.slice(1)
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
  // 先按屏幕边缘 clamp：菜单高度约 250px，贴着底部右键时直接翻到上面去
  const w = 200
  const h = 258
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
    toast.error(getErrorMessage(e))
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
    toast.error(getErrorMessage(e))
  }
}

async function ctxSaveAs() {
  closeCtx()
  if (current.value) await saveAs()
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
  // 副本跟着标签走：它保护的是「这个标签还没存的内容」，标签都没了再在下次启动
  // 弹出来提示恢复，等于让用户重新面对一份他刚刚明确丢弃的东西。
  void dropRecovery(tab.path)
  tabs.value.splice(i, 1)
  if (tabs.value.length === 0) {
    active.value = 0
  } else if (active.value >= tabs.value.length) {
    active.value = tabs.value.length - 1
  } else if (active.value > i) {
    active.value -= 1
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
watch(active, async () => {
  await nextTick()
  const tab = tabs.value[active.value]
  if (tab) paneRefs.get(tab.path)?.requestMeasure?.()
  // 标签溢出时（Ctrl+Tab / Ctrl+3 切到屏幕外的那条）要把它滚进来，
  // 否则用户按了快捷键但看不出切到了哪个文件
  revealTab(active.value)
  // 切到这个标签时只查它自己：一次 IO 而不是 N 次，切标签是高频动作。
  // 窗口重新获得焦点时才查全部（那时用户刚从别的程序回来，被改的往往不止一个）。
  void checkStale(true)
})

function onPaneReady(tab: Tab) {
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
 * 硬保证；这里再兜一次（只一次、只在什么都没打开时），避免出现「第一次打开
 * 是空的、再点一次才出来」。
 */
async function takePendingWithRetry() {
  if (await takePending()) return
  window.setTimeout(() => {
    void takePending()
  }, 800)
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

// ---- 会话恢复 ----
async function restoreSession() {
  restoring.value = true
  try {
    const ses = unwrap<SessionData>(await EditorSessionLoad())
    if (!ses) return
    for (const tb of ses.tabs ?? []) await openAt(tb.path, tb.line ?? 0, true)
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

function isDirty(tab: Tab | undefined): tab is Tab {
  return !!tab && !tab.error && !tab.loading && !tab.readOnly && tab.content !== tab.saved
}

function scheduleRecovery(tab: Tab | undefined) {
  window.clearTimeout(recoveryTimer)
  if (!isDirty(tab)) return
  const target = tab
  recoveryTimer = window.setTimeout(() => void flushRecovery(target), RECOVERY_DELAY)
}

async function flushRecovery(tab: Tab) {
  if (!isDirty(tab)) return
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
    toast.error(getErrorMessage(e))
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
  try {
    for (const tab of [...dirtyTabs.value]) {
      await save(tab)
      if (isDirty(tab)) {
        // 没存上：冲突弹层已经弹出来了（或错误已 toast），退出先停下
        quitAsk.value = false
        await answerQuit('cancel')
        return
      }
    }
  } finally {
    quitAskBusy.value = false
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
    const data: SessionData = {
      tabs: tabs.value
        .filter((x) => !x.error)
        .map((x) => ({ path: x.path, line: x.caret.line, col: x.caret.col })),
      active: active.value,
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
watch(
  [() => current.value?.caret.line, () => current.value?.caret.col],
  () => scheduleSessionSave(1800),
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

/** 切到别的程序时提前落一次：用户很可能就此关掉进程或重启机器 */
function onWindowBlur() {
  void flushRecoveryNow()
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

/** 轮询间隔。8s 是「用户还能感觉到及时」与「后台 IO 不刺眼」的折中：
    8s 内被改的文件，用户切回来时几乎必然会被 focus 那次补上。 */
const STALE_INTERVAL = 8000
let staleTimer = 0

/**
 * 从别的程序切回来：git 切分支、脚本写盘、AI 落盘都发生在窗口不在前台的时候，
 * 这是「磁盘被改」最典型的时间点，所以这里查全部标签而不是只查当前那个。
 */
function onWindowFocus() {
  void checkStale()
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
    void newFile()
    return
  }
  if (k === 'o') {
    ev.preventDefault()
    if (ev.shiftKey) void openFolderDialog()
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

onMounted(async () => {
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('blur', onWindowBlur)
  window.addEventListener('focus', onWindowFocus)
  offOpen = Events.On('editor:open', (ev: any) => {
    const data = ev?.data ?? ev
    const paths: string[] = Array.isArray(data?.paths) ? data.paths : []
    if (paths.length) void openPaths(paths).finally(() => void drainPending())
  })
  offQuit = Events.On('editor:quit-request', onQuitRequest)
  window.addEventListener('beforeunload', onBeforeUnload)
  await nextTick()
  // 先恢复上次的标签，再追加「窗口还没就绪时攒下的待打开路径」：
  // 后者是用户刚刚点的，必须最后打开并成为活动标签。
  await restoreSession()
  await takePendingWithRetry()
  if (!root.value && tabs.value.length) root.value = dirOf(tabs.value[0].path)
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
  offOpen?.()
  offOpen = null
  offQuit?.()
  offQuit = null
  window.clearTimeout(saveTimer)
  window.clearTimeout(recoveryTimer)
  void flushRecoveryNow()
  void flushSession()
})
</script>

<template>
  <!-- id + data-file-drop-target：Wails 只把拖放投递给标了这个属性的元素，
       真实路径由宿主的 WindowFilesDropped 事件带回来（见 windows.go 的同名 hook）。
       整个窗口都是落点：编辑器里拖文件进来只可能是「打开它」。 -->
  <div id="ed-drop" data-file-drop-target class="ed-root">
    <div class="ed-main">
      <!-- 左侧：文件树 / 目录搜索。两者共用一棵「根」，切换只换视图 -->
      <aside v-if="sidebarOpen" class="ed-side">
        <div class="ed-side-head">
          <EditorMenu
            :has-tab="!!current"
            :tab-count="tabs.length"
            :minimap="showMinimap"
            :wrap="lineWrap"
            @action="onMenuAction"
          />
          <button
            type="button"
            class="ed-side-tab"
            :class="{ 'is-on': sidebarView === 'tree' }"
            :title="t('editorTreeTitle')"
            @click="sidebarView = 'tree'"
          >
            <FolderTree :size="15" />
          </button>
          <button
            type="button"
            class="ed-side-tab"
            :class="{ 'is-on': sidebarView === 'search' }"
            :title="t('editorSearchTitle')"
            @click="sidebarView = 'search'"
          >
            <Search :size="15" />
          </button>
          <span class="ed-side-spacer"></span>
          <button
            type="button"
            class="ed-side-tab"
            :title="t('editorSidebarCollapse')"
            @click="sidebarOpen = false"
          >
            <ChevronsLeft :size="15" />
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
          :dirty-paths="dirtyTabs.map((x) => x.path)"
          @open="(p, l) => openAt(p, l)"
          @close="sidebarView = 'tree'"
          @replaced="onReplacedInFiles"
        />
        <div v-else class="ed-side-empty">{{ t('editorTreeNoRoot') }}</div>
      </aside>
      <div
        v-else
        class="ed-rail"
      >
        <EditorMenu
            :has-tab="!!current"
            :tab-count="tabs.length"
            :minimap="showMinimap"
            :wrap="lineWrap"
            @action="onMenuAction"
          />
        <button
          type="button"
          class="ed-rail-btn"
          :title="t('editorSidebarExpand')"
          @click="sidebarOpen = true"
        >
          <ChevronsRight :size="15" />
        </button>
      </div>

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
            :key="tab.path"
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
            <button type="button" class="ed-mi" @click="ctxSaveAs">{{ t('saveAsTitle') }}</button>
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
              <span><kbd>Ctrl</kbd>+<kbd>B</kbd> {{ t('editorSidebarCollapse') }}</span>
            </div>
          </div>

          <template v-for="(tab, i) in tabs" :key="tab.path">
            <div v-show="i === active && !tab.error" class="ed-pane">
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
                bare
                @update:model-value="tab.content = $event"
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
          <span class="ed-sep">·</span>
          <span class="ed-st-wrap">
            <button
              type="button"
              class="ed-st-btn"
              :title="t('editorEol')"
              @click="eolMenu = !eolMenu; encMenu = false"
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
              @click="encMenu = !encMenu; eolMenu = false"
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
          <span v-if="currentDirty" class="ed-dirty">{{ t('editorUnsaved') }}</span>
          <span v-if="current.conv" class="ed-conv" :title="current.conv">{{ current.conv }}</span>
          <span v-if="current.readOnly" class="ed-ro">{{ t('editorReadOnly') }}</span>
          <span class="ed-spacer"></span>
          <span v-if="current.note" class="ed-note" :title="current.note">{{ current.note }}</span>
          <span class="ed-keys">Ctrl+S {{ t('save') }} · Ctrl+Shift+S {{ t('editorMenuSaveAs') }} · Ctrl+P {{ t('editorQuickOpenName') }}</span>
        </div>
      </section>
    </div>

    <EditorQuickOpen
      v-if="quickOpen && root"
      :root="root"
      @open="onQuickOpen"
      @close="quickOpen = false"
    />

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
    <QdModal v-if="conflict" :model-value="true" :title="t('editorConflictTitle')" @update:model-value="conflict = null">
      <p class="ed-modal-text">{{ t('editorConflictBody', { file: conflict.tab.name }) }}</p>
      <p class="ed-modal-meta">{{ conflict.modTime }} · {{ conflict.size }} B</p>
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
.ed-root {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100vh;
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  overflow: hidden;
}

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
  padding: 0 4px;
  border-bottom: 1px solid var(--color-border-light);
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

.ed-side-tab.is-on {
  color: var(--color-accent-ink);
  background: var(--color-accent-bg);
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

/* 折叠后的窄条：只留一个展开按钮，比整条消失更好找 */
.ed-rail {
  flex: none;
  width: 26px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  padding-top: 4px;
  border-right: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
}

.ed-rail-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}

.ed-rail-btn:hover {
  color: var(--color-text-primary);
  background: var(--color-bg-hover);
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
