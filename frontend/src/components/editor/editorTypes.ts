// 编辑器窗口用到的后端返回结构镜像。
//
// 单独一个文件而不是放在某个 .vue 的 <script setup> 里：script setup 不允许
// export 语句，而文件树、搜索、QuickOpen 三个组件都要用同一份定义；
// 各写一遍必然漂移。字段与 services/editor 的 json tag 一一对应。
import type { ChangeMark } from '../../utils/editorChangeMarks'
import type { OutlineEntry } from '../../utils/aiCodeEditor'

/** 一层目录里的一个条目（EditorListDir） */
export interface TreeEntry {
  name: string
  path: string
  isDir: boolean
  size: number
  modTime: string
}

/** 内容搜索的一条命中（EditorSearch） */
export interface SearchHit {
  line: number
  col: number
  text: string
}

export interface SearchFile {
  path: string
  rel: string
  matches: SearchHit[]
}

export interface SearchResult {
  root: string
  query: string
  files: SearchFile[]
  total: number
  scanned: number
  truncated: boolean
}

/**
 * 搜索/替换的开关。两边共用一份：面板上三个按钮改的是同一组值，
 * 搜一次和替换一次必须按同一套规则算，否则预览与实改的命中数会对不上。
 */
export interface SearchOptions {
  query: string
  caseSensitive: boolean
  wholeWord: boolean
  regex: boolean
  /** 逗号/空白分隔的 glob，`*` `?` 不跨目录，`**` 才跨 */
  include: string
  exclude: string
  respectGitignore: boolean
}

export interface ReplaceFile {
  path: string
  rel: string
  count: number
  /** changed / would-change / skip-dirty / failed */
  status: string
  message: string
}

export interface ReplaceResult {
  root: string
  query: string
  files: ReplaceFile[]
  changed: number
  hits: number
  skipped: number
  failed: number
  dryRun: boolean
  truncated: boolean
}

/** 文件名索引（EditorListFiles） */
export interface FileIndex {
  root: string
  files: string[]
  truncated: boolean
}

/** 会话（EditorSessionLoad / EditorSessionSave） */
export interface SessionTab {
  path: string
  line: number
  col: number
}

export interface SessionData {
  tabs: SessionTab[]
  active: number
  roots: string[]
}

/** EditorMove 的结果（规范化之后的绝对路径） */
export interface MoveResult {
  from: string
  to: string
}

/**
 * 树内联编辑状态。
 *
 * create 时 path 是「在哪个目录下新建」，rename 时 path 是被改名的目标本身——
 * 两者的共同点是「输入框显示在 path 这个节点里」，用同一个结构省掉两份状态机。
 */
export interface TreeEdit {
  kind: 'create' | 'rename'
  path: string
  /** create 时表示要建的是目录；rename 时表示被改名的条目是目录 */
  isDir: boolean
  /** 输入框初值：rename 用原名，create 用空串 */
  seed: string
}

/** 一次内联编辑的提交（name 已 trim，空串表示用户什么都没输） */
export interface TreeEditSubmit {
  kind: 'create' | 'rename'
  path: string
  isDir: boolean
  name: string
}

/** 一次拖拽落点 */
export interface TreeDrop {
  from: string
  toDir: string
}

/**
 * ConfigEditor 通过 defineExpose 暴露给编辑器页面的方法集。
 *
 * 页面在 paneRefs 里按 path 存实例句柄并到处调它们。之前这张表是 `Map<string, any>`，
 * 每个调用点都得写 `?.methods?.()` —— 拼错方法名不报错、只是静默不执行（`setValue`
 * 就是这么被调了两年才发现 ConfigEditor 根本没导出它，靠 props 的 watch 兜住的）。
 * 这里与 ConfigEditor.vue 的 defineExpose 一一对应：改那处要回来改这里，TS 会在
 * 调用点直接报出来。
 */
export interface EditorPaneHandle {
  focus(): void
  requestMeasure(): void
  revealLine(line: number): void
  undo(): void
  redo(): void
  openFind(): void
  openReplace(): void
  foldAll(): void
  unfoldAll(): void
  foldAtCursor(): void
  setIndent(size: number, useTabs: boolean): void
  setChangeMarkers(marks: ChangeMark[]): void
  setBlame(map: ReadonlyMap<number, string> | null): void
  showGhost(text: string): void
  getOutline(): OutlineEntry[]
  getContext(): { prefix: string; suffix: string }
}

/** 工作区里一条改动（`git status --porcelain` 的一行，字段对应 services/git.FileStat） */
export interface ScmChange {
  status: string
  path: string
  desc: string
}

/**
 * 当前根的仓库状态（GitRepoStatus 的 data，字段对应 services/git.RepoStatus）。
 *
 * 由页面持有而不是面板自己请求：左侧活动栏的角标要显示改动数，而面板只在切到
 * 那个视图时才挂载——请求放页面里，角标与列表才共用同一次查询。
 */
export interface ScmStatus {
  path: string
  branch: string
  upstream: string
  ahead: number
  behind: number
  changes: ScmChange[]
  clean: boolean
  noCommits: boolean
  gitMissing: boolean
  error: string
}

/** 一条分支 / 标签（GitBranches 的行，远程与标签只是多了标记位） */
export interface ScmBranch {
  name: string
  current: boolean
  remote?: boolean
  tag?: boolean
  ahead?: number
  behind?: number
}

export interface ScmBranches {
  local: ScmBranch[]
  remote: ScmBranch[]
  tags: ScmBranch[]
}

/** 一条提交（GitLog 的行，字段对应 services/git.Commit 的 json tag） */
export interface ScmCommit {
  hash: string
  parents?: string[]
  short: string
  author: string
  email: string
  ts: number
  subject: string
  refs: string
  /** 后端标好：是否在当前分支（HEAD）上 */
  onHead?: boolean
}

/** 一条贮藏（GitStashList 的行，字段对应 services/git.StashEntry） */
export interface ScmStash {
  ref: string
  index: number
  branch: string
  message: string
  auto: boolean
  ts: number
}

/** 一条未解决的冲突文件（GitConflictState.files 的行） */
export interface ScmConflictFile {
  path: string
  status: string
  base: string
  ours: string
  theirs: string
  work: string
}

/**
 * 仓库是否卡在被冲突打断的操作里（GitConflictState 的 data）。
 * op: none / merge / rebase / cherry-pick / revert；后端另有中文 opLabel，
 * 面板按 op 自己取 i18n 文案，英文界面才不会冒出中文。
 */
export interface ScmConflictState {
  active: boolean
  op: string
  opLabel: string
  files: ScmConflictFile[]
  canAbort: boolean
  canContinue: boolean
}

/**
 * 树里发生了一次文件系统变动。
 *
 * 页面据此同步标签：改名/移动要改 path，删除要关标签。只回「变动了什么」而
 * 不是「结果是什么」，是因为页面自己读后端返回的规范化路径更可靠。
 */
export interface TreeMutation {
  from?: string
  to?: string
  deleted?: string
}

/** 编辑器里的一个标签（页面、标签管理与恢复逻辑共用同一份结构）。 */
export interface EditorTab {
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
  /** 预览标签：图片 / PDF / 音视频 / Markdown 不走文本编辑器 */
  preview: boolean
  /** 差异标签：正文是「更改前 / 更改后」对比，不是文件内容 */
  diff: { repoRoot: string; file: string; status: string } | null
  /** AI 写文件后的逐 hunk 视图 */
  aiDiff: { path: string; diff: string; base: string } | null
  /** 尚未落盘的「未命名」标签：Ctrl+N 只建这样的标签，第一次 Ctrl+S 才问路径 */
  untitled: boolean
}
