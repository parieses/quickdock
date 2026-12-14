<script setup lang="ts">
/**
 * 源代码管理面板：当前根目录的 git 状态（分支 / 领先落后 / 工作区改动）。
 *
 * 数据由页面持有（见 EditorPage 的 scm 状态）：活动栏角标要显示改动数，而面板
 * 只在切到这个视图时才挂载——请求放页面里，角标和列表才共用同一次查询，也不会
 * 为了一个角标在后台反复 spawn git。
 *
 * 这里只做三件事：把 status 摊成行、点行上报路径、刷新按钮上报。
 * 不提供暂存/提交/切分支：那些是「改动代码」的动作，属于完整 Git 页面
 * （services/git + GitPage），塞一份进来会有两套口径和两个按钮位置。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, ArrowDown, ArrowUp, CircleCheck, GitBranch, Loader, RefreshCw } from '@lucide/vue'
import type { ScmStatus } from './editorTypes'
import { baseName, dirOf, normPath, samePath } from '../../utils/editorPath'
import { scmRelInRoot, scmRepoRel } from '../../utils/editorScm'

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
}>()

const emit = defineEmits<{
  (e: 'refresh'): void
  /** 参数依次是：工作区绝对路径、仓库相对路径、porcelain 两位状态码 */
  (e: 'diff', abs: string, repoRel: string, status: string): void
}>()

const { t } = useI18n()

interface Row {
  abs: string
  /** 仓库顶层相对路径：git diff 要用它，不能用树根相对路径 */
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
 * 这里不区分暂存/工作区（本面板不提供暂存动作，分两组只会让人以为能点），
 * 只按「改了 / 新增 / 删了」上色。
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

/**
 * 三组而不是原来的「更改 / 未跟踪」两组：porcelain 的两位状态码里，第一位是索引、
 * 第二位是工作区。「 M」和「M 」都是 M，落在同一组会让用户以为自己没暂存过。
 * 「MM」归到已暂存组（点开默认看 HEAD ↔ 工作区，差异面板里还能切到「未暂存」那一面）。
 */
const groups = computed(() => {
  const all = rows.value
  const list = [
    { key: 'staged', label: t('editorScmGroupStaged', { n: all.filter((r) => r.staged).length }), rows: all.filter((r) => r.staged) },
    { key: 'changed', label: t('editorScmGroupChanges', { n: all.filter((r) => !r.staged && !r.untracked).length }), rows: all.filter((r) => !r.staged && !r.untracked) },
    { key: 'untracked', label: t('editorScmGroupUntracked', { n: all.filter((r) => r.untracked).length }), rows: all.filter((r) => r.untracked) },
  ]
  return list.filter((g) => g.rows.length)
})
const total = computed(() => rows.value.length)
</script>

<template>
  <div class="sc">
    <div class="sc-head">
      <GitBranch :size="13" class="sc-git" />
      <span class="sc-branch" :title="status?.upstream || status?.branch">
        {{ status?.branch || '—' }}
      </span>
      <span v-if="status && status.ahead > 0" class="sc-ab" :title="t('editorScmAhead')">
        <ArrowUp :size="11" />{{ status.ahead }}
      </span>
      <span v-if="status && status.behind > 0" class="sc-ab" :title="t('editorScmBehind')">
        <ArrowDown :size="11" />{{ status.behind }}
      </span>
      <span class="sc-spacer"></span>
      <button type="button" class="sc-btn" :title="t('editorScmRefresh')" @click="emit('refresh')">
        <RefreshCw :size="13" :class="{ 'sc-spin': loading }" />
      </button>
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
      <div v-else-if="status?.clean" class="sc-state sc-clean">
        <CircleCheck :size="14" />
        <span>{{ t('editorScmClean') }}</span>
      </div>
      <template v-else-if="status">
        <template v-for="g in groups" :key="g.key">
          <div class="sc-group">{{ g.label }}</div>
          <button
            v-for="r in g.rows"
            :key="r.abs"
            type="button"
            class="sc-row"
            :class="{ 'is-on': samePath(r.abs, activePath), 'is-del': r.deleted }"
            :title="t('editorScmDiffOpen') + ' · ' + r.abs"
            @click="emit('diff', r.abs, r.repoRel, r.full)"
          >
            <span class="sc-code" :class="`tone-${r.tone}`" :title="r.full">{{ r.code }}</span>
            <span class="sc-name">{{ r.name }}</span>
            <span v-if="r.dir" class="sc-dir">{{ r.dir }}</span>
          </button>
        </template>
        <!-- 仓库里有改动、但都不在当前树根下：不能什么都不显示，
             否则用户会以为面板坏了（真正的原因写在页面注释里：越界的不列） -->
        <div v-if="!total" class="sc-state sc-clean">
          <CircleCheck :size="14" />
          <span>{{ t('editorScmClean') }}</span>
        </div>
      </template>
      <div v-else class="sc-state">{{ t('editorScmHint') }}</div>
    </div>
  </div>
</template>

<style scoped>
.sc {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.sc-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 32px;
  padding: 0 6px 0 10px;
  border-bottom: 1px solid var(--color-border-light);
}

.sc-git { flex: none; color: var(--color-text-muted); }

.sc-branch {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-primary);
  font-size: var(--text-sm);
}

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
  padding: 6px 10px 3px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.sc-row {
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
.sc-row:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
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

/* 文件名与所在目录：名字优先不被挤掉（flex: 0 1 auto + min-width: 0 才会出省略号），
   目录吃剩余宽度——同一目录下多个改动时，目录段是重复信息，先让它被省略 */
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
</style>
