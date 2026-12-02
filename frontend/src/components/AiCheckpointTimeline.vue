<script setup lang="ts">
/**
 * 检查点时间线浮层：本会话所有编辑回滚点按时间排列，点一条回滚到它之前，
 * 或展开看这一步「改前 → 改后」到底动了什么。
 *
 * 挂在父级 .ai-main 上的绝对定位浮层（与大纲面板同一形态）：它只是
 * 「看一下改过哪些文件、随时退一步」，不值得走一遍模态框的遮罩流程。
 * 列表数据来自父组件已在内存的 checkpoints；diff 按需拉取（改前快照可能
 * 有几 MB，不该在列表里一次全读），组件本身只展示、不发请求。
 */
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Eye, EyeOff, History, Loader2, Undo2, X } from '@lucide/vue'
import AiDiffView from './AiDiffView.vue'
import type { AICheckpointDiffView, AICheckpointView } from '../types/ai'

const props = defineProps<{
  /** 本会话的回滚点列表（最近在前，父组件负责加载与刷新） */
  checkpoints: AICheckpointView[]
  /** 有工作目录绑定才有快照；没有时给出空态说明 */
  hasCwd: boolean
  /** 按需拉取的 diff，按 seq 索引 */
  diffs: Record<number, AICheckpointDiffView | undefined>
  /** 正在拉取的 seq */
  diffLoading: Record<number, boolean | undefined>
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'restore', cp: AICheckpointView): void
  (e: 'inspect', cp: AICheckpointView): void
}>()

const { t } = useI18n()

/** 当前展开看改动的 seq；null 表示全部收起。 */
const expanded = ref<number | null>(null)

/** 每个文件的展示视图：diff / before / after。key = `${seq}:${path}`。 */
type DiffTab = 'diff' | 'before' | 'after'
const diffTabs = ref<Record<string, DiffTab>>({})
const tabKey = (seq: number, path: string) => `${seq}:${path}`
function tabOf(seq: number, path: string): DiffTab {
  return diffTabs.value[tabKey(seq, path)] || 'diff'
}
function setTab(seq: number, path: string, v: DiffTab) {
  diffTabs.value[tabKey(seq, path)] = v
}

function toggleInspect(cp: AICheckpointView) {
  if (expanded.value === cp.seq) {
    expanded.value = null
    return
  }
  expanded.value = cp.seq
  emit('inspect', cp)
}

/** RFC3339 → HH:mm:ss。解析失败原样返回（旧数据/异常串不该显示成 Invalid Date）。 */
function clock(s: string): string {
  const d = new Date(s)
  if (Number.isNaN(d.getTime())) return s
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

function baseName(p: string): string {
  const i = Math.max(p.lastIndexOf('\\'), p.lastIndexOf('/'))
  return i >= 0 ? p.slice(i + 1) : p
}
</script>

<template>
  <div class="ai-cptl">
    <div class="ai-cptl-head">
      <span class="ai-cptl-title"><History :size="13" />{{ t('aiCptlTitle') }}</span>
      <button class="ai-cptl-x" :title="t('close')" @click="emit('close')"><X :size="12" /></button>
    </div>
    <div class="ai-cptl-list">
      <template v-if="props.checkpoints.length">
        <div v-for="cp in props.checkpoints" :key="cp.id" class="ai-cptl-item">
          <span class="ai-cptl-dot" :class="{ 'is-restore': cp.tool === 'restore' }" />
          <div class="ai-cptl-body">
            <div class="ai-cptl-meta">
              <span class="ai-cptl-seq">#{{ cp.seq }}</span>
              <span class="ai-cptl-tool">{{ cp.tool === 'restore' ? t('aiCptlRestoreTag') : cp.tool }}</span>
              <span class="ai-cptl-time">{{ clock(cp.created_at) }}</span>
            </div>
            <div class="ai-cptl-files">
              <span v-for="f in cp.files" :key="f.path" class="ai-cptl-file" :title="f.path">
                {{ baseName(f.path) }}<template v-if="!f.existed"> +</template>
              </span>
              <span v-if="!cp.files.length" class="ai-cptl-empty">{{ t('aiCptlNoFiles') }}</span>
            </div>
            <div class="ai-cptl-actions">
              <button class="ai-cptl-look" :class="{ 'is-open': expanded === cp.seq }" :title="t('aiCptlInspectTip')" @click="toggleInspect(cp)">
                <component :is="expanded === cp.seq ? EyeOff : Eye" :size="12" />
                {{ t('aiCptlInspect') }}
              </button>
              <button class="ai-cptl-undo" :title="t('aiCptlUndoTip')" @click="emit('restore', cp)">
                <Undo2 :size="12" /> {{ t('aiCheckpointUndo') }}
              </button>
            </div>

            <!-- 按需 diff 区：展开才拉取，收起即释放（重新展开会再拉一次，
                 换来的是列表打开时零 IO——快照可能有几 MB）。 -->
            <div v-if="expanded === cp.seq" class="ai-cptl-diff">
              <div v-if="props.diffLoading[cp.seq]" class="ai-cptl-diff-loading">
                <Loader2 :size="12" class="is-spin" /> {{ t('aiCptlDiffLoading') }}
              </div>
              <template v-else-if="props.diffs[cp.seq]">
                <div v-for="f in props.diffs[cp.seq]!.files" :key="f.path" class="ai-cptl-diff-file">
                  <div class="ai-cptl-diff-head">
                    <span class="ai-cptl-diff-path" :title="f.path">{{ baseName(f.path) }}</span>
                    <span class="ai-cptl-diff-tabs">
                      <button :class="{ 'is-on': tabOf(cp.seq, f.path) === 'diff' }" @click="setTab(cp.seq, f.path, 'diff')">{{ t('aiCptlTabDiff') }}</button>
                      <button :class="{ 'is-on': tabOf(cp.seq, f.path) === 'before' }" @click="setTab(cp.seq, f.path, 'before')">{{ t('aiCptlTabBefore') }}</button>
                      <button :class="{ 'is-on': tabOf(cp.seq, f.path) === 'after' }" @click="setTab(cp.seq, f.path, 'after')">{{ t('aiCptlTabAfter') }}</button>
                    </span>
                  </div>
                  <p v-if="f.note" class="ai-cptl-diff-note">{{ f.note }}</p>
                  <AiDiffView v-if="tabOf(cp.seq, f.path) === 'diff' && f.diff" :diff="f.diff" />
                  <div v-else-if="tabOf(cp.seq, f.path) === 'diff'" class="ai-cptl-diff-note">{{ t('aiCptlNoDiff') }}</div>
                  <pre v-else-if="tabOf(cp.seq, f.path) === 'before'" class="ai-cptl-diff-text">{{ f.before || t('aiCptlEmptyBefore') }}</pre>
                  <pre v-else class="ai-cptl-diff-text">{{ f.after || t('aiCptlEmptyAfter') }}</pre>
                  <p v-if="f.truncated && tabOf(cp.seq, f.path) !== 'diff'" class="ai-cptl-diff-note">{{ t('aiCptlTruncated') }}</p>
                </div>
                <div v-if="!props.diffs[cp.seq]!.files.length" class="ai-cptl-empty">{{ t('aiCptlNoDiff') }}</div>
              </template>
              <div v-else class="ai-cptl-diff-note">{{ t('aiCptlDiffFailed') }}</div>
            </div>
          </div>
        </div>
      </template>
      <div v-else class="ai-cptl-empty-state">
        {{ props.hasCwd ? t('aiCptlEmpty') : t('aiCptlNoCwd') }}
      </div>
    </div>
    <p class="ai-cptl-hint">{{ t('aiCptlHint') }}</p>
  </div>
</template>

<style scoped>
.ai-cptl {
  position: absolute;
  top: 52px;
  right: 16px;
  z-index: 20;
  width: 420px;
  max-width: calc(100vw - 32px);
  max-height: 70vh;
  display: flex;
  flex-direction: column;
  background: var(--color-bg-primary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
}
.ai-cptl-head { display: flex; align-items: center; justify-content: space-between; padding: var(--space-4) 10px; border-bottom: 1px solid var(--color-border); font-size: var(--text-sm); font-weight: 600; color: var(--color-text-secondary); }
.ai-cptl-title { display: inline-flex; align-items: center; gap: var(--space-2); }
.ai-cptl-x { background: none; border: none; color: var(--color-text-muted); cursor: pointer; display: flex; padding: var(--space-1); border-radius: var(--radius-sm); }
.ai-cptl-x:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.ai-cptl-list { flex: 1; min-height: 0; overflow: auto; padding: var(--space-3) 10px; }
.ai-cptl-item { position: relative; display: flex; gap: var(--space-3); padding: var(--space-2) 0 var(--space-3) 0; }
/* 时间线竖线：串起每一步的圆点 */
.ai-cptl-item:not(:last-child)::before { content: ''; position: absolute; left: 4px; top: 16px; bottom: -4px; width: 1px; background: var(--color-border); }
.ai-cptl-dot { flex: 0 0 auto; width: 9px; height: 9px; margin-top: 6px; border-radius: 50%; background: var(--color-accent); }
.ai-cptl-dot.is-restore { background: var(--color-text-muted); }
.ai-cptl-body { flex: 1; min-width: 0; }
.ai-cptl-meta { display: flex; align-items: baseline; gap: var(--space-2); font-size: var(--text-xs); }
.ai-cptl-seq { font-weight: 600; color: var(--color-text-primary); }
.ai-cptl-tool { color: var(--color-text-secondary); word-break: break-all; }
.ai-cptl-time { margin-left: auto; color: var(--color-text-muted); flex: 0 0 auto; }
.ai-cptl-files { display: flex; flex-wrap: wrap; gap: var(--space-1); margin-top: var(--space-1); }
.ai-cptl-file { max-width: 100%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 0 var(--space-2); border-radius: var(--radius-xs); background: var(--color-bg-tertiary); font-family: var(--font-mono); font-size: var(--text-xs); color: var(--color-text-secondary); }
.ai-cptl-empty { font-size: var(--text-caption); color: var(--color-text-caption); }
.ai-cptl-actions { display: flex; align-items: center; gap: var(--space-2); margin-top: var(--space-2); }
.ai-cptl-look, .ai-cptl-undo { display: inline-flex; align-items: center; gap: var(--space-1); background: none; border: 1px solid var(--color-border); border-radius: var(--radius-sm); padding: 2px var(--space-2); font-size: var(--text-xs); color: var(--color-text-secondary); cursor: pointer; }
.ai-cptl-look:hover { color: var(--color-accent); border-color: var(--color-accent); }
.ai-cptl-look.is-open { color: var(--color-accent); background: var(--color-bg-tertiary); }
.ai-cptl-undo:hover { color: var(--color-danger-ink); border-color: var(--color-danger-border); background: var(--color-danger-bg); }
.ai-cptl-diff { margin-top: var(--space-2); border: 1px solid var(--color-border); border-radius: var(--radius-sm); background: var(--color-bg-secondary); }
.ai-cptl-diff-loading { display: flex; align-items: center; gap: var(--space-2); padding: var(--space-2) var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); }
.is-spin { animation: cptl-spin 1s linear infinite; }
@keyframes cptl-spin { to { transform: rotate(360deg); } }
.ai-cptl-diff-file { padding: var(--space-2) var(--space-3); border-bottom: 1px solid var(--color-border); }
.ai-cptl-diff-file:last-child { border-bottom: none; }
.ai-cptl-diff-head { display: flex; align-items: center; justify-content: space-between; gap: var(--space-2); }
.ai-cptl-diff-path { font-family: var(--font-mono); font-size: var(--text-xs); color: var(--color-text-primary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.ai-cptl-diff-tabs { display: inline-flex; flex: 0 0 auto; border: 1px solid var(--color-border); border-radius: var(--radius-sm); overflow: hidden; }
.ai-cptl-diff-tabs button { background: none; border: none; border-right: 1px solid var(--color-border); padding: 1px var(--space-2); font-size: var(--text-caption); color: var(--color-text-caption); cursor: pointer; }
.ai-cptl-diff-tabs button:last-child { border-right: none; }
.ai-cptl-diff-tabs button:hover { color: var(--color-text-primary); }
.ai-cptl-diff-tabs button.is-on { color: var(--color-accent); background: var(--color-bg-tertiary); }
.ai-cptl-diff-note { margin: var(--space-1) 0 0; font-size: var(--text-caption); line-height: 1.5; color: var(--color-text-caption); }
.ai-cptl-diff-text { margin: var(--space-2) 0 0; max-height: 160px; overflow: auto; padding: var(--space-2); border-radius: var(--radius-xs); background: var(--color-bg-tertiary); font-family: var(--font-mono); font-size: var(--text-xs); line-height: 1.5; white-space: pre-wrap; word-break: break-all; color: var(--color-text-secondary); }
.ai-cptl-empty-state { padding: var(--space-4) 0; font-size: var(--text-sm); color: var(--color-text-muted); text-align: center; }
.ai-cptl-hint { margin: 0; padding: var(--space-3) 10px; border-top: 1px solid var(--color-border); font-size: var(--text-caption); line-height: 1.6; color: var(--color-text-caption); }
</style>
