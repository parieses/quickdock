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
  GitBranch, Loader, Minus, Plus, RefreshCw, Sparkles, Undo2, X,
} from '@lucide/vue'
import type { ScmBranches, ScmCommit, ScmStatus, ScmStash } from './editorTypes'
import { baseName, dirOf, normPath, samePath } from '../../utils/editorPath'
import { scmRelInRoot, scmRepoRel } from '../../utils/editorScm'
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
  /** 返回 true = 提交成功，面板清掉输入框 */
  commit: (message: string) => Promise<boolean>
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
  (e: 'stage', files: string[], stage: boolean): void
  (e: 'checkout', name: string): void
  (e: 'create-branch', name: string): void
  (e: 'pull'): void
  (e: 'push'): void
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
  tone: 'mod' | 'add' | 'del' | 'other'
  untracked: boolean
  /** porcelain 第一位非空格 => 已在索引区 */
  staged: boolean
  deleted: boolean
}

/**
 * porcelain v1 的 code 两位：第一位是暂存区、第二位是工作区。
 * 按「改了 / 新增 / 删了」上色；同一行 hover 出现暂存/取消暂存按钮。
 */
function toneOf(code: string): Row['tone'] {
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
    out.push({
      abs: `${normPath(props.root)}/${rel}`,
      repoRel: scmRepoRel(c.path),
      name: baseName(rel),
      dir: dirOf(rel) === '.' ? '' : dirOf(rel),
      code: code === '??' ? 'U' : code.charAt(0),
      full: code,
      tone: toneOf(code),
      untracked: code === '??',
      staged: first !== ' ' && first !== '?' && first !== '!',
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
    { key: 'staged', label: t('editorScmGroupStaged', { n: all.filter((r) => r.staged).length }), rows: all.filter((r) => r.staged) },
    { key: 'changed', label: t('editorScmGroupChanges', { n: all.filter((r) => !r.staged && !r.untracked).length }), rows: all.filter((r) => !r.staged && !r.untracked) },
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
    .filter((r) => (key === 'staged' ? r.staged : !r.staged && (key === 'untracked' ? r.untracked : !r.untracked)))
    .map((r) => r.repoRel)
  if (files.length) emit('stage', files, key !== 'staged')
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
const branchLoading = ref(false)
const branchList = ref<ScmBranches | null>(null)
const newBranch = ref('')

async function toggleBranches() {
  branchOpen.value = !branchOpen.value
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
  closeBranches()
  emit('checkout', name)
}

function createBranch() {
  const name = newBranch.value.trim()
  if (!name || props.busy) return
  closeBranches()
  emit('create-branch', name)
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

/** 组级放弃：整组的仓库相对路径 + 其中未跟踪文件的绝对路径 */
function discardGroup(key: 'changed' | 'untracked') {
  const list = rows.value.filter((r) =>
    key === 'untracked' ? r.untracked : !r.staged && !r.untracked,
  )
  if (!list.length) return
  armThen(`group:${key}`, () =>
    emit('discard', list.map((r) => r.repoRel), list.filter((r) => r.untracked).map((r) => r.abs)),
  )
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
    </div>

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

    <!-- 分支下拉：盖在列表上，点外面 / Esc 关闭。动作按钮在页脚，分支切换点行即走 -->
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
            <button
              v-for="b in branchList.local" :key="b.name" type="button"
              class="sc-brow" :class="{ 'is-cur': b.current }" :title="b.name"
              @click="switchBranch(b.name)"
            >
              <span class="sc-bname">{{ b.name }}</span>
              <Check v-if="b.current" :size="12" />
            </button>
            <template v-if="branchList.remote.length">
              <div class="sc-bgroup">{{ t('editorScmRemoteBranches') }}</div>
              <div v-for="b in branchList.remote" :key="b.name" class="sc-brow is-remote" :title="b.name">
                <span class="sc-bname">{{ b.name }}</span>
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
        <button type="button" class="sc-cbtn" :disabled="busy || !total" :title="t('editorScmAiMsgTip')" @click="genAi">
          <Sparkles :size="12" />AI
        </button>
        <span class="sc-spacer"></span>
        <button type="button" class="sc-cbtn is-primary" :disabled="busy || !commitMsg.trim() || !total" @click="doCommit">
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
            <button
              v-if="g.key === 'staged'"
              type="button"
              class="sc-group-btn"
              :title="t('editorScmUnstageAllTip')"
              :disabled="busy"
              @click="stageGroup('staged')"
            >
              <Minus :size="12" />
            </button>
            <template v-else>
              <button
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
            :class="{ 'is-on': samePath(r.abs, activePath), 'is-del': r.deleted }"
            role="button" tabindex="0"
            :title="t('editorScmDiffOpen') + ' · ' + r.abs"
            @click="emit('diff', r.abs, r.repoRel, r.full)"
            @keydown.enter="emit('diff', r.abs, r.repoRel, r.full)"
          >
            <span class="sc-code" :class="`tone-${r.tone}`" :title="r.full">{{ r.code }}</span>
            <span class="sc-name">{{ r.name }}</span>
            <span v-if="r.dir" class="sc-dir">{{ r.dir }}</span>
            <button
              v-if="!r.staged"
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
              :title="r.staged ? t('editorScmUnstageTip') : t('editorScmStageTip')"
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
.sc-nb-input:focus { outline: none; border-color: var(--color-accent); }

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
  gap: 6px;
  width: 100%;
  height: 26px;
  padding: 0 10px;
  border: none;
  background: none;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  text-align: left;
  cursor: pointer;
}
.sc-brow:hover:not(.is-remote) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.sc-brow.is-cur { color: var(--color-accent-ink); }
.sc-brow.is-remote { cursor: default; color: var(--color-text-muted); font-size: var(--text-xs); }

.sc-bname { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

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
.sc-cmsg:focus { outline: none; border-color: var(--color-accent); }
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
.sc-filter-input:focus { border-color: var(--color-accent); }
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
