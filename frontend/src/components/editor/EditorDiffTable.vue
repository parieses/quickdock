<script setup lang="ts">
/**
 * 「更改前 / 更改后」并排表格：本地历史、保存冲突共用同一套渲染。
 *
 * 两侧标题可由调用方改（历史是「那一版 ↔ 当前」，冲突是「磁盘 ↔ 我的」），
 * 但行的着色、行号栏与截断提示只有这里一份——两处各画一张表，早晚会漂移。
 * 输入是 unified diff 文本（git 的、或 editorHistory 自己生成的都可以）。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { diffSideRows } from '../../utils/editorDiff'

const props = defineProps<{
  diff: string
  degraded?: boolean
  leftLabel?: string
  rightLabel?: string
  emptyText?: string
}>()

const { t } = useI18n()
const side = computed(() => diffSideRows(props.diff))
const left = computed(() => props.leftLabel || t('editorScmDiffBefore'))
const right = computed(() => props.rightLabel || t('editorScmDiffAfter'))
const empty = computed(() => props.emptyText || t('editorHistorySame'))
</script>

<template>
  <div class="dt">
    <div v-if="!diff" class="dt-empty">{{ empty }}</div>
    <template v-else>
      <div v-if="degraded" class="dt-degraded">{{ t('editorHistoryDegraded') }}</div>
      <div class="dt-wrap">
        <div class="dt-head">
          <span>{{ left }}</span>
          <span>{{ right }}</span>
        </div>
        <table class="dt-table">
          <colgroup><col class="dt-ln" /><col /><col class="dt-ln" /><col /></colgroup>
          <tbody>
            <tr v-for="(r, i) in side.rows" :key="i" class="dt-row" :class="r.cls">
              <template v-if="r.cls === 'hunk'">
                <td colspan="4" class="dt-full hunk">{{ r.text }}</td>
              </template>
              <template v-else>
                <td class="dt-ln-cell">{{ r.ln ?? '' }}</td>
                <td :class="['dt-code', r.cls]">{{ r.text }}</td>
                <td class="dt-ln-cell">{{ r.rn ?? '' }}</td>
                <td :class="['dt-code', r.rcls]">{{ r.rtext }}</td>
              </template>
            </tr>
          </tbody>
        </table>
        <p v-if="side.truncated" class="dt-trunc">… {{ t('editorScmDiffTruncated') }}</p>
      </div>
    </template>
  </div>
</template>

<style scoped>
.dt { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.dt-empty {
  display: flex; align-items: center; justify-content: center;
  min-height: 80px; padding: 18px 12px; color: var(--color-text-muted);
  font-size: var(--text-xs); text-align: center;
}
.dt-degraded { flex: none; padding: 4px 8px; color: var(--color-warning-ink); font-size: var(--text-xs); }
.dt-wrap { flex: 1; min-height: 0; overflow: auto; font-family: var(--font-mono); font-size: var(--text-xs); }
.dt-head {
  position: sticky; top: 0; z-index: 1; display: flex;
  background: var(--color-bg-secondary); border-bottom: 1px solid var(--color-border);
  color: var(--color-text-muted);
}
.dt-head span { flex: 1; padding: 3px var(--space-4); }
.dt-head span:first-child { border-right: 1px solid var(--color-border); }
.dt-table { width: 100%; border-collapse: collapse; table-layout: fixed; }
.dt-table .dt-ln { width: 48px; }
.dt-row { line-height: 1.6; }
.dt-ln-cell {
  padding: 0 var(--space-3); text-align: right; vertical-align: top;
  color: var(--color-text-muted); background: var(--color-bg-secondary);
  border-right: 1px solid var(--color-border); user-select: none;
}
.dt-code { padding: 0 var(--space-4); white-space: pre-wrap; word-break: break-all; vertical-align: top; }
.dt-code.del { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.dt-code.add { color: var(--color-success-ink); background: var(--color-success-bg); }
.dt-code.blank { background: var(--color-bg-secondary); }
.dt-table td:nth-of-type(2) { border-right: 1px solid var(--color-border); }
.dt-full { padding: 0 var(--space-4); white-space: pre-wrap; }
.dt-full.hunk { color: var(--color-accent-ink); background: var(--color-bg-tertiary); }
.dt-trunc { color: var(--color-text-muted); }
</style>
