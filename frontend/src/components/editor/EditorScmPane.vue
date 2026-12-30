<script setup lang="ts">
/**
 * 源代码管理面板：当前根目录的 git 状态 + 提交/暂存/分支/推拉动作。
 *
 * 数据由页面持有（见 EditorPage 的 scm 状态）：活动栏角标要显示改动数，而面板
 * 只在切到这个视图时才挂载——请求放页面里，角标和列表才共用同一次查询。
 *
 * 动作全部走 GitPage 同一条 GitService 绑定（不画第二套口径），path 由页面统一
 * 传仓库顶层。需要拿到结果的动作（提交成功清输入框、AI 生成提交信息、拉分支
 * 清单）用函数式 props，纯触发的动作用 emit——emit 拿不到返回值，硬绕会把
 * 状态流绕成两个方向。
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle, Archive, ArrowDown, ArrowUp, Check, ChevronDown, ChevronRight, CircleCheck,
  CloudDownload, GitBranch, GitMerge, Loader, Minus, MoreHorizontal, Pencil, Plus, RefreshCw, Sparkles, Trash2, Undo2, X,
} from '@lucide/vue'
import QdModal from '../QdModal.vue'
import type { ScmBranches, ScmCommit, ScmConflictState, ScmStatus, ScmStash } from './editorTypes'
import { baseName, dirOf, normPath, samePath } from '../../utils/editorPath'
import { isScmConflictCode, scmRelInRoot, scmRepoRel } from '../../utils/editorScm'
import { commitGraph, laneVar, LANE_W } from '../../utils/gitGraph'
import { blameLabel } from '../../utils/editorBlame'
import { copyToClipboard } from '../../utils/clipboard'
import { useToast } from '../../composables/useToast'

const props = defineProps<{
  status: ScmStatus | null
  loading: boolean
  /** 已经是本地化过的错误文案（页面用 t() 拼），这里只负责显示 */
  error: string
  activePath: string
  /** 树根：列表只显示它之下的改动，展示路径也相对它 */
  root: string
  /** 仓库顶层：status 里的路径相对它（树根常常只是它的子目录） */
  repoRoot: string
  /** 页面侧任一 git 动作进行中：所有按钮一起禁用，避免并发 git 打架 */
  busy: boolean
  /** 有没有进过暂存区的改动：决定提交按钮是「提交」还是「提交全部」 */
  hasStaged: boolean
  /** 冲突态（merge / rebase 等被打断）；没有冲突时为 null */
  conflict: ScmConflictState | null
  /** 返回 true = 提交成功，面板清掉输入框 */
  commit: (message: string) => Promise<boolean>
  /** 修改上次提交（message 为空保留原信息）；返回 true = 成功，清掉输入框 */
  amend: (message: string) => Promise<boolean>
  /** 删除本地分支：未合并时返回 'unmerged'，由面板再弹强制删除确认 */
  deleteBranch: (name: string, force: boolean) => Promise<'ok' | 'unmerged' | 'fail'>
  /** AI 生成提交信息，返回空串 = 失败（页面已 toast），输入框保持不动 */
  aiMessage: () => Promise<string>
  /** 拉分支清单（下拉打开时才请求）；null = 拉取失败 */
  loadBranches: () => Promise<ScmBranches | null>
  /** 拉提交历史（历史区展开时才请求）；null = 拉取失败 */
  loadLog: () => Promise<ScmCommit[] | null>
  /** 拉贮藏清单（贮藏弹层打开时才请求）；null = 拉取失败 */
  loadStashes: () => Promise<ScmStash[] | null>
}>()

const emit = defineEmits<{
  (e: 'refresh'): void
  /** 参数依次是：工作区绝对路径、仓库相对路径、porcelain 两位状态码 */
  (e: 'diff', abs: string, repoRel: string, status: string): void
  /** 用编辑器打开仓库相对路径的文件（冲突文件，或冲突横幅里的文件） */
  (e: 'open-file', repoRel: string): void
  (e: 'stage', files: string[], stage: boolean): void
  (e: 'checkout', name: string): void
  /** 把远程分支检出为本地跟踪分支（参数是 origin/xxx 全名） */
  (e: 'checkout-remote', remote: string): void
  (e: 'create-branch', name: string): void
  /** 把参数分支合并进当前分支 */
  (e: 'merge', name: string): void
  (e: 'pull'): void
  (e: 'push'): void
  (e: 'fetch'): void
  (e: 'conflict-continue'): void
  (e: 'conflict-abort'): void
  /** 放弃更改：rels 是仓库相对路径（GitDiscardChanges 自己分 untracked/tracked），
   *  untrackedAbs 是其中未跟踪文件的绝对路径（页面据此关闭对应标签） */
  (e: 'discard', rels: string[], untrackedAbs: string[]): void
  (e: 'stash-save'): void
  (e: 'stash-apply', ref: string, pop: boolean): void
  (e: 'stash-drop', ref: string): void
}>()

const { t } = useI18n()
const toast = useToast()

interface Row {
  abs: string
  /** 仓库顶层相对路径：git diff / stage 都用它，不能用树根相对路径 */
  repoRel: string
  name: string
  dir: string
  /** 显示用的状态字母（'MM' 这类只取首字母，完整码放 title） */
  code: string
  full: string
  /** mod = 改了 / add = 新增 / del = 删了 / conflict = 未合并冲突 / other = 其它 */
  tone: 'mod' | 'add' | 'del' | 'conflict' | 'other'
  untracked: boolean
  /** 未合并路径：不进暂存/普通改动组，单独列「冲突」，点击直接打开文件解决 */
  conflict: boolean
  /** porcelain 第一位非空格 => 已在索引区（冲突码不算已暂存） */
  staged: boolean
  deleted: boolean
}

/**
 * porcelain v1 的 code 两位：第一位是暂存区、第二位是工作区。
 * 冲突码单列 red，按「改了 / 新增 / 删了」上色；同一行 hover 出现暂存/取消暂存按钮。
 */
function toneOf(code: string): Row['tone'] {
  if (isScmConflictCode(code)) return 'conflict'
  if (code === '??' || code.startsWith('A')) return 'add'
  if (code.startsWith('D')) return 'del'
  if (code.startsWith('M') || code.startsWith('R') || code.startsWith('C')) return 'mod'
  return 'other'
}

const rows = computed<Row[]>(() => {
  const st = props.status
  if (!st) return []
  const out: Row[] = []
  for (const c of st.changes) {
    // 仓库相对 → 树根相对。改名只留新名、树根之外的改动直接跳过，都在工具函数里
    const rel = scmRelInRoot(props.root, props.repoRoot || st.path, c.path)
    if (!rel) continue
    const raw = c.status || ''
    const code = raw.trim()
    const first = raw.charAt(0)
    const conflict = isScmConflictCode(code)
    out.push({
      abs: `${normPath(props.root)}/${rel}`,
      repoRel: scmRepoRel(c.path),
      name: baseName(rel),
      dir: dirOf(rel) === '.' ? '' : dirOf(rel),
      // 冲突行用红色 ! 提醒（完整冲突码在 title），未跟踪用 U，其它取首字母
      code: conflict ? '!' : (code === '??' ? 'U' : code.charAt(0)),
      full: code,
      tone: toneOf(code),
      untracked: code === '??',
      conflict,
      staged: !conflict && first !== ' ' && first !== '?' && first !== '!',
      deleted: code.startsWith('D'),
    })
  }
  return out
})

/** 改动列表的筛选词。只看名字/路径子串（不区分大小写），改动多时用来快速定位 */
const filter = ref('')
const groups = computed(() => {
  const q = filter.value.trim().toLowerCase()
  const all = q ? rows.value.filter((r) => `${r.dir}/${r.name}`.toLowerCase().includes(q)) : rows.value
  const list = [
    { key: 'conflict', label: t('editorScmGroupConflict', { n: all.filter((r) => r.conflict).length }), rows: all.filter((r) => r.conflict) },
    { key: 'staged', label: t('editorScmGroupStaged', { n: all.filter((r) => r.staged).length }), rows: all.filter((r) => r.staged) },
    { key: 'changed', label: t('editorScmGroupChanges', { n: all.filter((r) => !r.staged && !r.conflict && !r.untracked).length }), rows: all.filter((r) => !r.staged && !r.conflict && !r.untracked) },
    { key: 'untracked', label: t('editorScmGroupUntracked', { n: all.filter((r) => r.untracked).length }), rows: all.filter((r) => r.untracked) },
  ]
  return list.filter((g) => g.rows.length)
})
const total = computed(() => rows.value.length)
const hasFilter = computed(() => filter.value.trim() !== '')

/**
 * 分组头的批量暂存/取消暂存（VS Code 分组行上的 +/−）。
 * 已暂存组只发取消（全部退回工作区），更改/未跟踪组只发暂存——
 * 反方向在该组语义为空，按钮不出现。一次请求整组提交，不逐个文件打。
 */
function stageGroup(key: 'staged' | 'changed' | 'untracked') {
  const files = rows.value
    .filter((r) => (key === 'staged' ? r.staged : !r.staged && !r.conflict && (key === 'untracked' ? r.untracked : !r.untracked)))
    .map((r) => r.repoRel)
  if (files.length) emit('stage', files, key !== 'staged')
}

/** 冲突行必须逐个「解决并暂存」，不参与批量暂存/放弃，避免一键把带标记的文件标成已解决 */
function stageAllFiles(stage: boolean) {
  const files = rows.value
    .filter((r) => !r.conflict && (stage ? !r.staged : r.staged))
    .map((r) => r.repoRel)
  if (files.length) emit('stage', files, stage)
}

// —— 提交框 ——
const commitMsg = ref('')

async function doCommit() {
  const msg = commitMsg.value.trim()
  if (!msg || props.busy) return
  if (await props.commit(msg)) commitMsg.value = ''
}

/** Ctrl+Enter 提交（VS Code 同款）；Shift+Enter 换行是 textarea 天然行为 */
function onCommitKey(ev: KeyboardEvent) {
  if ((ev.ctrlKey || ev.metaKey) && ev.key === 'Enter') {
    ev.preventDefault()
    void doCommit()
  }
}

async function genAi() {
  if (props.busy) return
  const msg = await props.aiMessage()
  if (msg) commitMsg.value = msg
}

// —— 分支下拉 ——
const branchOpen = ref(false)
const moreOpen = ref(false)
const branchLoading = ref(false)
const branchList = ref<ScmBranches | null>(null)
const newBranch = ref('')

async function toggleBranches() {
  branchOpen.value = !branchOpen.value
  moreOpen.value = false
  if (!branchOpen.value) return
  branchList.value = null
  branchLoading.value = true
  branchList.value = await props.loadBranches()
  branchLoading.value = false
}

function closeBranches() {
  branchOpen.value = false
  newBranch.value = ''
}

function switchBranch(name: string) {
  if (props.busy) return
  // 当前分支不用再 checkout：直接收起下拉，避免攒一条无意义的 git 进程
  if (name === props.status?.branch) {
    closeBranches()
    return
  }
  closeBranches()
  emit('checkout', name)
}

function createBranch() {
  const name = newBranch.value.trim()
  if (!name || props.busy) return
  closeBranches()
  emit('create-branch', name)
}

// —— 分支级动作：合并 / 删除 / 远程分支检出 ——
function askMerge(name: string) {
  if (props.busy) return
  confirmState.value = {
    title: t('editorScmMergeTitle', { name }),
    detail: t('editorScmMergeDetail', { cur: props.status?.branch || '—' }),
    okLabel: t('editorScmMergeBtn'),
    run: () => {
      closeBranches()
      emit('merge', name)
    },
  }
}

/** 远程分支名 origin/feat/x → 本地分支名 feat/x */
function localNameOfRemote(remote: string): string {
  const i = remote.indexOf('/')
  return i > 0 ? remote.slice(i + 1) : remote
}
function hasLocalBranch(remote: string): boolean {
  const local = localNameOfRemote(remote)
  return !!branchList.value?.local.some((b) => b.name === local)
}
function onRemoteClick(remote: string) {
  if (props.busy) return
  // 本地已有同名分支：切过去（与点本地行等价），避免 checkout -b 直接报「已存在」
  if (hasLocalBranch(remote)) {
    switchBranch(localNameOfRemote(remote))
    return
  }
  closeBranches()
  emit('checkout-remote', remote)
}

async function doDeleteBranch(name: string, force: boolean) {
  const r = await props.deleteBranch(name, force)
  if (r === 'ok') {
    // 下拉开着时直接移除这一行，不等下一次重开清单
    if (branchList.value) {
      branchList.value = {
        ...branchList.value,
        local: branchList.value.local.filter((b) => b.name !== name),
      }
    }
    return
  }
  if (r === 'unmerged' && !force) {
    confirmState.value = {
      title: t('editorScmDeleteForceTitle', { name }),
      detail: t('editorScmDeleteForceDetail'),
      okLabel: t('editorScmDeleteForceBtn'),
      danger: true,
      run: () => doDeleteBranch(name, true),
    }
  }
}

function askDeleteBranch(name: string) {
  if (props.busy) return
  confirmState.value = {
    title: t('editorScmDeleteTitle', { name }),
    detail: t('editorScmDeleteDetail'),
    okLabel: t('editorScmDeleteBtn'),
    danger: true,
    run: () => doDeleteBranch(name, false),
  }
}

// —— 放弃更改 ——
/**
 * 不可逆动作，但没有现成的确认弹层可借：用「内联二次确认」——第一次点击只是
 * 进入待确认态（按钮变红、title 提示），3 秒内再点一次才真正 emit，超时自动复原。
 * 与弹确认框相比多一次点击，但不会把用户的视线拽到屏幕中央。
 */
const armed = ref('')
let armTimer = 0

function armThen(key: string, run: () => void) {
  if (props.busy) return
  if (armed.value === key) {
    disarm()
    run()
    return
  }
  armed.value = key
  window.clearTimeout(armTimer)
  armTimer = window.setTimeout(disarm, 3000)
}

function disarm() {
  armed.value = ''
  window.clearTimeout(armTimer)
}

/** 行内放弃：只对未暂存行出现（已暂存行先取消暂存再放弃，语义才干净） */
function discardRow(r: Row) {
  armThen(`row:${r.repoRel}`, () => emit('discard', [r.repoRel], r.untracked ? [r.abs] : []))
}

/** 批量放弃/暂存的目标：冲突行排除在外（必须逐个解决并暂存） */
function discardTargets(key: 'changed' | 'untracked') {
  return rows.value.filter((r) => !r.conflict && (key === 'untracked' ? r.untracked : !r.staged && !r.untracked))
}
function stageTargets(key: 'changed' | 'untracked') {
  return rows.value.filter((r) => !r.conflict && !r.staged && (key === 'untracked' ? r.untracked : !r.untracked))
}

/** 组级放弃：整组的仓库相对路径 + 其中未跟踪文件的绝对路径 */
function discardGroup(key: 'changed' | 'untracked') {
  const list = discardTargets(key)
  if (!list.length) return
  armThen(`group:${key}`, () =>
    emit('discard', list.map((r) => r.repoRel), list.filter((r) => r.untracked).map((r) => r.abs)),
  )
}

/** 行点击：冲突文件直接用编辑器打开（里面有 <<<<<<< 标记），其它走差异视图 */
function onRowClick(r: Row) {
  if (r.conflict) emit('open-file', r.repoRel)
  else emit('diff', r.abs, r.repoRel, r.full)
}

// —— 通用确认弹层（合并 / amend / 删除分支 / 退出冲突 / 放弃全部）——
interface ConfirmState {
  title: string
  detail: string
  okLabel: string
  danger?: boolean
  run: () => void | Promise<void>
}
const confirmState = ref<ConfirmState | null>(null)
const confirmBusy = ref(false)

function closeConfirm() {
  if (confirmBusy.value) return
  confirmState.value = null
}

async function runConfirm() {
  const c = confirmState.value
  if (!c || confirmBusy.value) return
  // 先关当前框再执行：动作本身可能再弹第二个确认（未合并分支的强制删除）
  confirmState.value = null
  confirmBusy.value = true
  try {
    await c.run()
  } finally {
    confirmBusy.value = false
  }
}

// —— 刷新后的「...」菜单 ——
function closeMore() {
  moreOpen.value = false
}
function toggleMore() {
  moreOpen.value = !moreOpen.value
  if (moreOpen.value) branchOpen.value = false
}

const hasUnstaged = computed(() => rows.value.some((r) => !r.conflict && !r.staged))
const unstagedList = computed(() => rows.value.filter((r) => !r.staged && !r.conflict))

function askAmend() {
  if (props.busy) return
  const msg = commitMsg.value.trim()
  confirmState.value = {
    title: t('editorScmAmendTitle'),
    detail: msg ? t('editorScmAmendDetailMsg', { msg }) : t('editorScmAmendDetailKeep'),
    okLabel: t('editorScmAmendBtn'),
    danger: true,
    run: async () => {
      if (await props.amend(msg)) commitMsg.value = ''
    },
  }
}

function askDiscardAll() {
  if (props.busy) return
  const list = unstagedList.value
  if (!list.length) return
  confirmState.value = {
    title: t('editorScmDiscardAllTitle'),
    detail: t('editorScmDiscardAllDetail', { n: list.length }),
    okLabel: t('editorScmDiscardAllBtn', { n: list.length }),
    danger: true,
    run: () => emit('discard', list.map((r) => r.repoRel), list.filter((r) => r.untracked).map((r) => r.abs)),
  }
}

// —— 冲突横幅：merge / rebase / cherry-pick / revert 被打断时置顶 ——
const conflictFiles = computed(() => {
  const list = props.conflict?.files ?? []
  const repo = props.repoRoot || props.root
  return list.map((f) => ({
    path: f.path,
    status: f.status,
    // 只有树根下的文件能直接打开：编辑器只授权了树根目录，树根外的交给 Git 页/终端
    inRoot: scmRelInRoot(props.root, repo, f.path) !== '',
  }))
})
const conflictOpLabel = computed(() => {
  switch (props.conflict?.op) {
    case 'merge': return t('editorScmConflictOpMerge')
    case 'rebase': return t('editorScmConflictOpRebase')
    case 'cherry-pick': return t('editorScmConflictOpCherryPick')
    case 'revert': return t('editorScmConflictOpRevert')
    default: return t('editorScmConflictOpNone')
  }
})
const conflictUnresolved = computed(() => (props.conflict?.files.length ?? 0) > 0)

function askAbortConflict() {
  if (props.busy) return
  const op = conflictOpLabel.value
  confirmState.value = {
    title: t('editorScmConflictAbortTitle', { op }),
    detail: t('editorScmConflictAbortDetail', { op }),
    okLabel: t('editorScmConflictAbortBtn', { op }),
    danger: true,
    run: () => emit('conflict-abort'),
  }
}

// —— 提交历史 ——
const histOpen = ref(false)
const histLoading = ref(false)
const histList = ref<ScmCommit[] | null>(null)

async function toggleHist() {
  histOpen.value = !histOpen.value
  if (!histOpen.value) return
  histList.value = null
  histLoading.value = true
  histList.value = await props.loadLog()
  histLoading.value = false
}

/** 展开状态下重复刷新：refresh 按钮与提交/切分支后都会调 */
async function refreshHist() {
  if (!histOpen.value) return
  histList.value = await props.loadLog()
}

const histGraph = computed(() => (histList.value ? commitGraph(histList.value) : null))

/** refs 首段显示成徽标：`HEAD -> main` 取 main，`tag: v1` 取 v1，其余取原样第一段 */
function refLabel(refs: string): string {
  const first = refs.split(',')[0]?.trim() || ''
  if (!first) return ''
  if (first.startsWith('HEAD -> ')) return first.slice(8)
  if (first.startsWith('tag: ')) return first.slice(5)
  return first
}

async function copyHash(c: ScmCommit) {
  if (await copyToClipboard(c.hash)) {
    toast.success(t('editorScmHashCopied'))
  } else {
    toast.error(t('copyFailed'))
  }
}

// —— 贮藏 ——
const stashOpen = ref(false)
const stashLoading = ref(false)
const stashList = ref<ScmStash[] | null>(null)

async function toggleStash() {
  stashOpen.value = !stashOpen.value
  if (stashOpen.value) {
    branchOpen.value = false
    moreOpen.value = false
  }
  if (!stashOpen.value) return
  stashList.value = null
  stashLoading.value = true
  stashList.value = await props.loadStashes()
  stashLoading.value = false
}

function closeStash() {
  stashOpen.value = false
}

async function refreshStash() {
  if (!stashOpen.value) return
  stashList.value = await props.loadStashes()
}

// 提交 / 切分支 / 暂存之后页面会重查 status：历史与贮藏已经展开的话跟着刷新，
// 不然列表停在动作前——刚提交完历史里看不到那条新提交，像坏了。
watch(() => props.status, () => {
  void refreshHist()
  void refreshStash()
})
</script>

<template>
  <div class="sc">
    <div class="sc-head">
      <button type="button" class="sc-branch-btn" :title="t('editorScmSwitchBranch')" @click="toggleBranches">
        <GitBranch :size="13" class="sc-git" />
        <span class="sc-branch">{{ status?.branch || '—' }}</span>
        <ChevronDown :size="11" class="sc-chev" :class="{ 'is-open': branchOpen }" />
      </button>
      <span v-if="status && status.ahead > 0" class="sc-ab" :title="t('editorScmAhead')">
        <ArrowUp :size="11" />{{ status.ahead }}
      </span>
      <span v-if="status && status.behind > 0" class="sc-ab" :title="t('editorScmBehind')">
        <ArrowDown :size="11" />{{ status.behind }}
      </span>
      <span class="sc-spacer"></span>
      <button type="button" class="sc-btn" :title="t('editorScmStashTitle')" @click="toggleStash">
        <Archive :size="13" />
      </button>
      <button type="button" class="sc-btn" :title="t('editorScmRefresh')" @click="emit('refresh')">
        <RefreshCw :size="13" :class="{ 'sc-spin': loading }" />
      </button>
      <!-- 刷新之后的「...」更多操作（抓取 / 拉取 / 推送 / amend / 批量暂存 / 放弃全部） -->
      <button
        v-if="status && !status.gitMissing && !status.error"
        type="button"
        class="sc-btn"
        :class="{ 'is-on': moreOpen }"
        :title="t('editorScmMore')"
        @click="toggleMore"
      >
        <MoreHorizontal :size="14" />
      </button>
    </div>

    <!-- 冲突横幅：merge / rebase 等卡住时置顶。逐条点开文件解决并暂存后，继续按钮才解禁 -->
    <div v-if="conflict?.active" class="sc-conflict">
      <div class="sc-conflict-head">
        <AlertTriangle :size="13" class="sc-conflict-icon" />
        <span class="sc-conflict-title">
          {{ conflictFiles.length
            ? t('editorScmConflictTitle', { op: conflictOpLabel, n: conflictFiles.length })
            : t('editorScmConflictAllResolvedTitle', { op: conflictOpLabel }) }}
        </span>
        <button
          v-if="conflict.canContinue"
          type="button"
          class="sc-cbtn is-primary sc-conflict-btn"
          :disabled="busy || conflictUnresolved"
          :title="conflictUnresolved ? t('editorScmConflictContinueBlocked') : t('editorScmConflictContinueTip', { op: conflictOpLabel })"
          @click="emit('conflict-continue')"
        >{{ t('editorScmConflictContinue') }}</button>
        <button
          v-if="conflict.canAbort"
          type="button"
          class="sc-cbtn sc-conflict-btn"
          :disabled="busy"
          :title="t('editorScmConflictAbortTip', { op: conflictOpLabel })"
          @click="askAbortConflict"
        >{{ t('editorScmConflictAbort') }}</button>
      </div>
      <div v-if="conflictFiles.length" class="sc-conflict-files">
        <template v-for="f in conflictFiles" :key="f.path">
          <button
            v-if="f.inRoot"
            type="button"
            class="sc-conflict-file"
            :title="t('editorScmOpenConflict') + ' · ' + f.path"
            @click="emit('open-file', f.path)"
          >
            <span class="sc-cf-code tone-conflict">{{ f.status }}</span>
            <span class="sc-cf-path">{{ f.path }}</span>
          </button>
          <!-- 树根外的冲突文件编辑器无权打开：只展示，交给 Git 页 / 终端处理 -->
          <span v-else class="sc-conflict-file is-out" :title="t('editorScmConflictOutside') + ' · ' + f.path">
            <span class="sc-cf-code tone-conflict">{{ f.status }}</span>
            <span class="sc-cf-path">{{ f.path }}</span>
          </span>
        </template>
      </div>
    </div>

    <!-- 「...」菜单：点外面关闭，动作执行后自动收起 -->
    <template v-if="moreOpen">
      <div class="sc-mask" @click="closeMore"></div>
      <div class="sc-more-pop">
        <button type="button" class="sc-more-item" :disabled="busy" @click="closeMore(); emit('fetch')">
          <CloudDownload :size="12" /><span>{{ t('editorScmFetch') }}</span>
        </button>
        <button type="button" class="sc-more-item" :disabled="busy" @click="closeMore(); emit('pull')">
          <ArrowDown :size="12" /><span>{{ t('editorScmPull') }}</span>
        </button>
        <button type="button" class="sc-more-item" :disabled="busy" @click="closeMore(); emit('push')">
          <ArrowUp :size="12" /><span>{{ t('editorScmPush') }}</span>
        </button>
        <div class="sc-more-sep"></div>
        <button type="button" class="sc-more-item" :disabled="busy" @click="closeMore(); askAmend()">
          <Pencil :size="12" /><span>{{ t('editorScmAmend') }}</span>
        </button>
        <div class="sc-more-sep"></div>
        <button type="button" class="sc-more-item" :disabled="busy || !hasUnstaged" @click="closeMore(); stageAllFiles(true)">
          <Plus :size="12" /><span>{{ t('editorScmStageAll') }}</span>
        </button>
        <button type="button" class="sc-more-item" :disabled="busy || !hasStaged" @click="closeMore(); stageAllFiles(false)">
          <Minus :size="12" /><span>{{ t('editorScmUnstageAll') }}</span>
        </button>
        <button
          type="button"
          class="sc-more-item is-danger"
          :disabled="busy || !unstagedList.length"
          @click="closeMore(); askDiscardAll()"
        >
          <Undo2 :size="12" /><span>{{ t('editorScmDiscardAll') }}</span>
        </button>
      </div>
    </template>

    <!-- 贮藏弹层：盖在列表上，点外面 / Esc 关闭。恢复时 pop = 同时删掉贮藏条目 -->
    <template v-if="stashOpen">
      <div class="sc-mask" @click="closeStash"></div>
      <div class="sc-pop sc-pop-stash">
        <button
          type="button" class="sc-nb-btn sc-stash-new" :disabled="busy || !total"
          :title="t('editorScmStashSaveTip')" @click="closeStash(); emit('stash-save')"
        >
          {{ t('editorScmStashSave') }}
        </button>
        <div class="sc-blist">
          <div v-if="stashLoading" class="sc-state"><Loader :size="14" class="sc-spin" /></div>
          <template v-else-if="stashList">
            <div v-if="!stashList.length" class="sc-state">{{ t('editorScmStashEmpty') }}</div>
            <div v-for="s in stashList" :key="s.ref" class="sc-stash-row" :title="s.message">
              <span class="sc-stash-msg">{{ s.message }}</span>
              <span class="sc-stash-time">{{ blameLabel('', s.ts) }}</span>
              <button type="button" class="sc-stash-btn is-pop" :disabled="busy" :title="t('editorScmStashPopTip')" @click="emit('stash-apply', s.ref, true)">
                {{ t('editorScmStashPop') }}
              </button>
              <button type="button" class="sc-stash-btn" :disabled="busy" :title="t('editorScmStashApplyTip')" @click="emit('stash-apply', s.ref, false)">
                {{ t('editorScmStashApply') }}
              </button>
              <button type="button" class="sc-stash-btn is-drop" :disabled="busy" :title="t('editorScmStashDropTip')" @click="emit('stash-drop', s.ref)">
                {{ t('editorScmStashDrop') }}
              </button>
            </div>
          </template>
          <div v-else class="sc-state">{{ t('editorScmStashFail') }}</div>
        </div>
      </div>
    </template>

    <!-- 分支下拉：点行切分支；每个非当前分支右侧有「合并到当前」「删除」，
         远程分支点名字检出为本地跟踪分支。点外面 / Esc 关闭 -->
    <template v-if="branchOpen">
      <div class="sc-mask" @click="closeBranches"></div>
      <div class="sc-pop">
        <div class="sc-newbranch">
          <input
            v-model="newBranch" type="text" class="sc-nb-input"
            :placeholder="t('editorScmNewBranch')"
            @click.stop @keydown.enter.prevent="createBranch"
          />
          <button type="button" class="sc-nb-btn" :disabled="!newBranch.trim() || busy" @click="createBranch">
            {{ t('editorScmCreateBranch') }}
          </button>
        </div>
        <div class="sc-blist">
          <div v-if="branchLoading" class="sc-state"><Loader :size="14" class="sc-spin" /></div>
          <template v-else-if="branchList">
            <div class="sc-bgroup">{{ t('editorScmLocalBranches') }}</div>
            <div
              v-for="b in branchList.local" :key="b.name"
              class="sc-brow" :class="{ 'is-cur': b.current }" :title="b.name"
            >
              <button
                type="button"
                class="sc-bmain"
                :disabled="b.current || busy"
                @click="switchBranch(b.name)"
              >
                <span class="sc-bname">{{ b.name }}</span>
                <span v-if="b.ahead && b.ahead > 0" class="sc-bab" :title="t('editorScmAhead')">↑{{ b.ahead }}</span>
                <span v-if="b.behind && b.behind > 0" class="sc-bab" :title="t('editorScmBehind')">↓{{ b.behind }}</span>
                <Check v-if="b.current" :size="12" />
              </button>
              <template v-if="!b.current">
                <button
                  type="button"
                  class="sc-bact"
                  :disabled="busy"
                  :title="t('editorScmMergeInto', { name: b.name, cur: status?.branch || '—' })"
                  @click="askMerge(b.name)"
                >
                  <GitMerge :size="12" />
                </button>
                <button
                  type="button"
                  class="sc-bact is-danger"
                  :disabled="busy"
                  :title="t('editorScmDeleteTitle', { name: b.name })"
                  @click="askDeleteBranch(b.name)"
                >
                  <Trash2 :size="12" />
                </button>
              </template>
            </div>
            <template v-if="branchList.remote.length">
              <div class="sc-bgroup">{{ t('editorScmRemoteBranches') }}</div>
              <div v-for="b in branchList.remote" :key="b.name" class="sc-brow is-remote" :title="b.name">
                <button
                  type="button"
                  class="sc-bmain"
                  :disabled="busy"
                  :title="hasLocalBranch(b.name)
                    ? t('editorScmSwitchLocalTip', { name: localNameOfRemote(b.name) })
                    : t('editorScmCheckoutRemoteTip', { name: localNameOfRemote(b.name) })"
                  @click="onRemoteClick(b.name)"
                >
                  <span class="sc-bname">{{ b.name }}</span>
                </button>
                <button
                  type="button"
                  class="sc-bact"
                  :disabled="busy"
                  :title="t('editorScmMergeInto', { name: b.name, cur: status?.branch || '—' })"
                  @click="askMerge(b.name)"
                >
                  <GitMerge :size="12" />
                </button>
              </div>
            </template>
          </template>
          <div v-else class="sc-state">{{ t('editorScmBranchFail') }}</div>
        </div>
        <div class="sc-bfoot">
          <button type="button" class="sc-foot-btn" :disabled="busy" :title="t('editorScmPullTip')" @click="closeBranches(); emit('pull')">
            <ArrowDown :size="12" />{{ t('editorScmPull') }}
          </button>
          <button type="button" class="sc-foot-btn" :disabled="busy" :title="t('editorScmPushTip')" @click="closeBranches(); emit('push')">
            <ArrowUp :size="12" />{{ t('editorScmPush') }}
          </button>
        </div>
      </div>
    </template>

    <!-- 提交框：工作区干净时也常显（VS Code 同款），只是按钮禁用——
         藏起来会让用户以为「提交功能没了」，其实只是没东西可提交 -->
    <div v-if="status && !status.gitMissing" class="sc-commit">
      <textarea
        v-model="commitMsg" class="sc-cmsg" rows="2"
        :placeholder="t('editorScmCommitPlaceholder')"
        @keydown="onCommitKey"
      ></textarea>
      <div class="sc-cbtns">
        <button
          type="button"
          class="sc-cbtn"
          :disabled="busy || !total || conflictUnresolved"
          :title="conflictUnresolved ? t('editorScmConflictCommitBlocked') : t('editorScmAiMsgTip')"
          @click="genAi"
        >
          <Sparkles :size="12" />AI
        </button>
        <span class="sc-spacer"></span>
        <button
          type="button"
          class="sc-cbtn is-primary"
          :disabled="busy || !commitMsg.trim() || !total || conflictUnresolved"
          :title="conflictUnresolved ? t('editorScmConflictCommitBlocked') : ''"
          @click="doCommit"
        >
          {{ hasStaged ? t('editorScmCommit') : t('editorScmCommitAll') }}
        </button>
      </div>
    </div>

    <div class="sc-body">
      <div v-if="loading && !status" class="sc-state">
        <Loader :size="14" class="sc-spin" />
      </div>
      <div v-else-if="error" class="sc-state sc-err">
        <AlertTriangle :size="14" />
        <span>{{ error }}</span>
      </div>
      <div v-else-if="status?.gitMissing" class="sc-state">{{ t('editorScmNoGit') }}</div>
      <template v-else-if="status">
        <!-- 改动列表筛选：改动多时按名字/路径子串过滤，只看名字不区分大小写 -->
        <div v-if="total" class="sc-filter">
          <input
            v-model="filter"
            type="text"
            class="sc-filter-input"
            :placeholder="t('editorScmFilter')"
            spellcheck="false"
          />
          <button v-if="hasFilter" type="button" class="sc-filter-clear" @click="filter = ''">
            <X :size="12" />
          </button>
        </div>
        <div v-if="status.clean" class="sc-state sc-clean">
          <CircleCheck :size="14" />
          <span>{{ t('editorScmClean') }}</span>
        </div>
        <div v-else-if="hasFilter && !groups.length" class="sc-state">
          {{ t('editorScmFilterEmpty') }}
        </div>
        <template v-for="g in groups" :key="g.key">
          <div class="sc-group">
            <span class="sc-group-label">{{ g.label }}</span>
            <!-- 冲突组没有批量动作：每个文件必须逐个解决并暂存 -->
            <template v-if="g.key === 'staged'">
              <button
                type="button"
                class="sc-group-btn"
                :title="t('editorScmUnstageAllTip')"
                :disabled="busy"
                @click="stageGroup('staged')"
              >
                <Minus :size="12" />
              </button>
            </template>
            <template v-else-if="g.key === 'changed' || g.key === 'untracked'">
              <button
                v-if="discardTargets(g.key as 'changed' | 'untracked').length"
                type="button"
                class="sc-group-btn is-armed"
                :class="{ 'is-danger': armed === `group:${g.key}` }"
                :title="armed === `group:${g.key}` ? t('editorScmDiscardConfirm') : t('editorScmDiscardAllTip')"
                :disabled="busy"
                @click="discardGroup(g.key as 'changed' | 'untracked')"
              >
                <Undo2 :size="12" />
              </button>
              <button
                v-if="stageTargets(g.key as 'changed' | 'untracked').length"
                type="button"
                class="sc-group-btn"
                :title="t('editorScmStageAllTip')"
                :disabled="busy"
                @click="stageGroup(g.key as 'changed' | 'untracked')"
              >
                <Plus :size="12" />
              </button>
            </template>
          </div>
          <div
            v-for="r in g.rows"
            :key="r.abs"
            class="sc-row"
            :class="{ 'is-on': samePath(r.abs, activePath), 'is-del': r.deleted, 'is-conflict': r.conflict }"
            role="button" tabindex="0"
            :title="(r.conflict ? t('editorScmOpenConflict') : t('editorScmDiffOpen')) + ' · ' + r.abs"
            @click="onRowClick(r)"
            @keydown.enter="onRowClick(r)"
          >
            <span class="sc-code" :class="`tone-${r.tone}`" :title="r.full">{{ r.code }}</span>
            <span class="sc-name">{{ r.name }}</span>
            <span v-if="r.dir" class="sc-dir">{{ r.dir }}</span>
            <button
              v-if="!r.staged && !r.conflict"
              type="button" class="sc-stage"
              :class="{ 'is-danger': armed === `row:${r.repoRel}` }"
              :title="armed === `row:${r.repoRel}` ? t('editorScmDiscardConfirm') : t('editorScmDiscardTip')"
              :disabled="busy"
              @click.stop="discardRow(r)"
            >
              <Undo2 :size="12" />
            </button>
            <button
              type="button" class="sc-stage"
              :title="r.conflict ? t('editorScmResolveTip') : (r.staged ? t('editorScmUnstageTip') : t('editorScmStageTip'))"
              :disabled="busy"
              @click.stop="emit('stage', [r.repoRel], !r.staged)"
            >
              <Minus v-if="r.staged" :size="12" />
              <Plus v-else :size="12" />
            </button>
          </div>
        </template>
        <!-- 仓库里有改动、但都不在当前树根下：不能什么都不显示，
             否则用户会以为面板坏了（真正的原因写在页面注释里：越界的不列） -->
        <div v-if="!total && !status.clean" class="sc-state sc-clean">
          <CircleCheck :size="14" />
          <span>{{ t('editorScmClean') }}</span>
        </div>

        <!-- 提交历史：折叠区。干净工作区也能看历史，这正是面板常被忽略的那半边 -->
        <div class="sc-hist">
          <button type="button" class="sc-hist-head" :title="t('editorScmHistory')" @click="toggleHist">
            <ChevronRight :size="12" class="sc-chev" :class="{ 'is-open': histOpen }" />
            <span>{{ t('editorScmHistory') }}</span>
          </button>
          <div v-if="histOpen" class="sc-hist-body">
            <div v-if="histLoading" class="sc-state"><Loader :size="14" class="sc-spin" /></div>
            <div v-else-if="histList === null" class="sc-state">{{ t('editorScmHistoryFail') }}</div>
            <div v-else-if="!histList.length" class="sc-state">{{ t('editorScmHistoryEmpty') }}</div>
            <template v-else>
              <!-- 与 GitPage 同款：每行一个 SVG（viewBox 纵向归一化 0-100，随行高自适应），
                   圆点用绝对定位的 span——preserveAspectRatio=none 会把 SVG 里的圆压成椭圆 -->
              <div
                v-for="(c, i) in histList"
                :key="c.hash"
                class="sc-hist-row"
                role="button" tabindex="0"
                :title="t('editorScmCopyHash') + ' · ' + c.hash"
                @click="copyHash(c)"
                @keydown.enter="copyHash(c)"
              >
                <span class="sc-hist-graph" :style="{ width: (histGraph?.width || LANE_W) + 'px' }">
                  <svg :viewBox="`0 0 ${histGraph?.width || LANE_W} 100`" preserveAspectRatio="none" aria-hidden="true">
                    <path
                      v-for="(p, j) in (histGraph?.rows[i]?.paths || [])" :key="j"
                      :d="p.d" :stroke="laneVar(p.color)" stroke-width="1.3"
                      fill="none" stroke-linecap="round" vector-effect="non-scaling-stroke"
                    />
                  </svg>
                  <span
                    v-if="histGraph?.rows[i]"
                    class="sc-hist-dot"
                    :style="{ left: histGraph.rows[i].x + 'px', background: laneVar(histGraph.rows[i].color) }"
                  ></span>
                </span>
                <span class="sc-hist-subject">{{ c.subject }}</span>
                <span v-if="i === 0 && refLabel(c.refs)" class="sc-hist-ref">{{ refLabel(c.refs) }}</span>
                <span class="sc-hist-meta">{{ blameLabel(c.author, c.ts) }}</span>
              </div>
            </template>
          </div>
        </div>
      </template>
      <div v-else class="sc-state">{{ t('editorScmHint') }}</div>
    </div>

    <!-- 通用确认弹层：合并 / amend / 删除分支（含强制）/ 退出冲突 / 放弃全部未暂存 -->
    <QdModal
      v-if="confirmState"
      :model-value="true"
      :title="confirmState.title"
      width="400px"
      @update:model-value="closeConfirm"
    >
      <p class="sc-confirm-text">{{ confirmState.detail }}</p>
      <template #footer>
        <button type="button" class="sc-cbtn" :disabled="confirmBusy" @click="closeConfirm">{{ t('cancel') }}</button>
        <button
          type="button"
          class="sc-cbtn"
          :class="confirmState.danger ? 'is-danger' : 'is-primary'"
          :disabled="confirmBusy || busy"
          @click="runConfirm"
        >{{ confirmState.okLabel }}</button>
      </template>
    </QdModal>
  </div>
</template>

<style scoped>
.sc {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  /* 提交图 lane 配色：与 GitPage 同一套（借语义色 + style.css 里的三个补充色相） */
  --git-lane-1: var(--color-accent);
  --git-lane-2: var(--color-warning);
  --git-lane-3: var(--color-git-lane-3);
  --git-lane-4: var(--color-success);
  --git-lane-5: var(--color-git-lane-5);
  --git-lane-6: var(--color-git-lane-6);
}

.sc-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 32px;
  padding: 0 6px 0 6px;
  border-bottom: 1px solid var(--color-border-light);
}

.sc-branch-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  max-width: 70%;
  height: 24px;
  padding: 0 4px 0 6px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-sm);
  cursor: pointer;
}
.sc-branch-btn:hover { background: var(--color-bg-hover); }

.sc-git { flex: none; color: var(--color-text-muted); }

.sc-branch {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sc-chev { flex: none; color: var(--color-text-muted); transition: transform 0.12s; }
.sc-chev.is-open { transform: rotate(180deg); }

.sc-ab {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 1px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.sc-spacer { flex: 1; }

.sc-btn {
  flex: none;
  width: 24px;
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
.sc-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-btn.is-on { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* 每个编辑器子组件各自一条 spin：全局没有通用类，跨组件复用要动 style.css */
.sc-spin { animation: sc-spin 0.9s linear infinite; }
@keyframes sc-spin {
  to { transform: rotate(360deg); }
}

/* 放弃更改的待确认态：第一次点击后按钮变红，3 秒内再点才真执行 */
.sc-stage.is-danger,
.sc-group-btn.is-danger {
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
}
.sc-stage.is-danger:hover:not(:disabled),
.sc-group-btn.is-danger:hover:not(:disabled) {
  background: var(--color-danger);
  color: var(--color-danger-text);
}

/* —— 冲突横幅 —— */
.sc-conflict {
  flex: none;
  padding: 6px 8px;
  border-bottom: 1px solid var(--color-border-light);
  background: var(--color-warning-bg);
  color: var(--color-warning-ink);
}
.sc-conflict-head {
  display: flex;
  align-items: center;
  gap: 5px;
  min-height: 22px;
}
.sc-conflict-icon { flex: none; }
.sc-conflict-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--text-xs);
  font-weight: 600;
}
.sc-conflict-btn {
  flex: none;
  height: 22px;
  padding: 0 7px;
  /* 横幅底色是 warning 色系，按钮自身带背景/边框才压得住 */
  background: var(--color-popover-bg);
  color: var(--color-text-secondary);
}
.sc-conflict-btn.is-primary {
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
}
.sc-conflict-files {
  max-height: 84px;
  overflow: auto;
  margin-top: 4px;
  border-radius: var(--radius-sm);
  background: var(--color-popover-bg);
}
.sc-conflict-file {
  display: flex;
  align-items: center;
  gap: 5px;
  width: 100%;
  height: 24px;
  padding: 0 6px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  text-align: left;
  cursor: pointer;
}
.sc-conflict-file:not(.is-out):hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-conflict-file.is-out { cursor: default; opacity: 0.7; }
.sc-cf-code {
  flex: none;
  width: 16px;
  font-family: var(--font-mono);
  font-weight: 600;
}
.sc-cf-path {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* —— 「...」更多菜单 —— */
.sc-more-pop {
  position: absolute;
  top: 32px;
  right: 6px;
  z-index: 41;
  width: 190px;
  padding: 4px;
  display: flex;
  flex-direction: column;
  background: var(--color-popover-bg);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-md);
}
.sc-more-item {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  height: 26px;
  padding: 0 8px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  text-align: left;
  cursor: pointer;
}
.sc-more-item:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-more-item:disabled { opacity: 0.45; cursor: default; }
.sc-more-item.is-danger:not(:disabled) { color: var(--color-danger-ink); }
.sc-more-item.is-danger:hover:not(:disabled) { background: var(--color-danger-bg); color: var(--color-danger-ink); }
.sc-more-sep {
  height: 1px;
  margin: 4px 2px;
  background: var(--color-border-light);
}

/* —— 分支下拉 —— */
.sc-mask { position: fixed; inset: 0; z-index: 40; }

.sc-pop {
  position: absolute;
  top: 32px;
  left: 6px;
  right: 6px;
  z-index: 41;
  display: flex;
  flex-direction: column;
  max-height: 70%;
  background: var(--color-popover-bg);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-md);
}

.sc-newbranch {
  flex: none;
  display: flex;
  gap: 6px;
  padding: 8px;
  border-bottom: 1px solid var(--color-border-light);
}

.sc-nb-input {
  flex: 1;
  min-width: 0;
  height: 26px;
  padding: 0 8px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-sm);
}
.sc-nb-input:focus { outline: none; border-color: var(--color-border-focus-soft); }

.sc-nb-btn {
  flex: none;
  height: 26px;
  padding: 0 10px;
  border: none;
  border-radius: var(--radius-sm);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  font-size: var(--text-xs);
  cursor: pointer;
}
.sc-nb-btn:hover:not(:disabled) { background: var(--color-accent-bg); filter: brightness(1.1); }
.sc-nb-btn:disabled { opacity: 0.5; cursor: default; }

.sc-blist { flex: 1; min-height: 0; overflow: auto; padding: 4px 0; }

.sc-bgroup {
  padding: 5px 10px 3px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.sc-brow {
  display: flex;
  align-items: center;
  gap: 2px;
  width: 100%;
  height: 26px;
  padding: 0 6px 0 0;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
}
.sc-brow:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-brow.is-cur { color: var(--color-accent-ink); }
.sc-brow.is-remote { color: var(--color-text-muted); font-size: var(--text-xs); }
.sc-brow.is-remote:hover { color: var(--color-text-primary); }

/* 行内主按钮（分支名 / 勾选）：点击切分支 */
.sc-bmain {
  flex: 1;
  min-width: 0;
  height: 100%;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 0 4px 0 10px;
  border: none;
  background: transparent;
  color: inherit;
  font-family: inherit;
  font-size: inherit;
  text-align: left;
  cursor: pointer;
}
.sc-bmain:disabled { cursor: default; }
.sc-bmain:hover:not(:disabled) { color: var(--color-text-primary); }

.sc-bname { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sc-bab {
  flex: none;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

/* 行尾图标动作：合并到当前 / 删除分支，hover 高亮 */
.sc-bact {
  flex: none;
  width: 22px;
  height: 22px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.sc-bact:hover:not(:disabled) { background: var(--color-bg-tertiary); color: var(--color-text-primary); }
.sc-bact.is-danger:hover:not(:disabled) { background: var(--color-danger-bg); color: var(--color-danger-ink); }
.sc-bact:disabled { opacity: 0.4; cursor: default; }

.sc-bfoot {
  flex: none;
  display: flex;
  gap: 6px;
  padding: 8px;
  border-top: 1px solid var(--color-border-light);
}

.sc-foot-btn {
  flex: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 26px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
}
.sc-foot-btn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-foot-btn:disabled { opacity: 0.5; cursor: default; }

/* —— 提交框 —— */
.sc-commit {
  flex: none;
  padding: 8px;
  border-bottom: 1px solid var(--color-border-light);
}

.sc-cmsg {
  width: 100%;
  min-height: 44px;
  max-height: 120px;
  padding: 6px 8px;
  box-sizing: border-box;
  resize: vertical;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-sm);
  line-height: 1.5;
}
.sc-cmsg:focus { outline: none; border-color: var(--color-border-focus-soft); }
.sc-cmsg::placeholder { color: var(--color-text-muted); }

.sc-cbtns {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 6px;
}

.sc-cbtn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
}
.sc-cbtn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-cbtn:disabled { opacity: 0.5; cursor: default; }

.sc-cbtn.is-primary {
  border-color: var(--color-accent);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  font-weight: 600;
}
.sc-cbtn.is-primary:hover:not(:disabled) { filter: brightness(1.1); background: var(--color-accent-bg); }
/* 危险确认按钮（合并冲突退出 / amend / 删除分支 / 放弃全部）：红色描边 + 底色 */
.sc-cbtn.is-danger {
  border-color: var(--color-danger);
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
  font-weight: 600;
}
.sc-cbtn.is-danger:hover:not(:disabled) {
  background: var(--color-danger);
  color: var(--color-danger-text);
}

/* 确认弹层里的说明文字（QdModal 插槽内容，父组件的 scoped 样式仍生效） */
.sc-confirm-text {
  margin: 0;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  line-height: 1.6;
  white-space: pre-wrap;
}

/* —— 改动列表筛选 —— */
.sc-filter {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 4px 10px;
  border-bottom: 1px solid var(--color-border-light);
}
.sc-filter-input {
  flex: 1;
  min-width: 0;
  height: 24px;
  padding: 0 6px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-xs);
  outline: none;
}
.sc-filter-input:focus { border-color: var(--color-border-focus-soft); }
.sc-filter-input::placeholder { color: var(--color-text-muted); }
.sc-filter-clear {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.sc-filter-clear:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* —— 改动列表 —— */
.sc-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 4px 0 8px;
}

.sc-state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 18px 12px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  line-height: 1.7;
  text-align: center;
}
.sc-err { color: var(--color-danger-ink); text-align: left; }
.sc-clean { color: var(--color-text-muted); }

.sc-group {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 6px 4px 3px 10px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.sc-group-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 分组行的批量暂存/取消：常态只露一个小图标，hover 提亮 */
.sc-group-btn {
  flex: none;
  width: 20px;
  height: 20px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.sc-group-btn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-group-btn:disabled { opacity: 0.4; cursor: default; }

.sc-row {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  height: 26px;
  padding: 0 6px 0 10px;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  cursor: pointer;
  user-select: none;
}
.sc-row:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-row.is-on { background: var(--color-accent-bg); color: var(--color-accent-ink); }

.sc-code {
  flex: none;
  width: 12px;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  font-weight: 600;
  text-align: center;
}
/* 改动状态上色：改=黄、新增=绿、删除=红。与 Git 页面的状态色同一套语义 */
.tone-mod { color: var(--color-warning-ink); }
.tone-add { color: var(--color-success-ink); }
.tone-del { color: var(--color-danger-ink); }
.tone-conflict { color: var(--color-danger-ink); }
.tone-other { color: var(--color-text-muted); }

/* 文件名与所在目录：名字优先不被挤掉，目录吃剩余宽度；
   行尾的暂存按钮 hover 才显形，不占常态宽度 */
.sc-name {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sc-dir {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.sc-stage {
  flex: none;
  width: 20px;
  height: 20px;
  display: none;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.sc-row:hover .sc-stage { display: inline-flex; }
.sc-stage:hover:not(:disabled) { background: var(--color-bg-tertiary); color: var(--color-text-primary); }
.sc-stage:disabled { opacity: 0.4; cursor: default; }

/* —— 贮藏弹层 —— */
.sc-pop-stash { top: 32px; }

.sc-stash-new {
  margin: 8px 8px 0;
  width: calc(100% - 16px);
  height: 26px;
}

.sc-stash-row {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 0 8px 0 10px;
  height: 26px;
  font-size: var(--text-xs);
  color: var(--color-text-secondary);
}

.sc-stash-msg {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sc-stash-time {
  flex: none;
  color: var(--color-text-muted);
}

.sc-stash-btn {
  flex: none;
  height: 20px;
  padding: 0 6px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
}
.sc-stash-btn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-stash-btn:disabled { opacity: 0.4; cursor: default; }
.sc-stash-btn.is-pop { color: var(--color-accent-ink); border-color: var(--color-accent); }
.sc-stash-btn.is-drop:hover:not(:disabled) {
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
  border-color: var(--color-danger-border);
}

/* —— 提交历史 —— */
.sc-hist {
  flex: none;
  margin-top: 4px;
  border-top: 1px solid var(--color-border-light);
}

.sc-hist-head {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  height: 26px;
  padding: 0 8px;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  font-family: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
}
.sc-hist-head:hover { color: var(--color-text-primary); }

.sc-hist-body { padding-bottom: 6px; }

.sc-hist-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 8px 0 2px;
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
  cursor: pointer;
  user-select: none;
}
.sc-hist-row:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* 图列：固定宽 = lane 数 × LANE_W（内联 style 给定），SVG 铺满行高画连线 */
.sc-hist-graph {
  position: relative;
  flex: none;
  align-self: stretch;
  min-width: 12px;
}
.sc-hist-graph svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
}

.sc-hist-dot {
  position: absolute;
  top: 50%;
  width: 7px;
  height: 7px;
  transform: translate(-50%, -50%);
  border-radius: 50%;
}

.sc-hist-subject {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sc-hist-ref {
  flex: none;
  max-width: 30%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 0 5px;
  border-radius: var(--radius-sm);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  font-size: var(--text-xs);
}

.sc-hist-meta {
  flex: 1 0 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  text-align: right;
}
</style>
