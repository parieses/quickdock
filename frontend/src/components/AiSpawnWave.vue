<script setup lang="ts">
// —— 子任务波块：过程条/归档时间线里的一小节团队成员 ——
//
// 时间线（思考中 + 已完成）按派活轮次分波：第一轮开的和第三轮开的各自成块、
// 各插在各轮后面（2026-12-03 用户反馈拆分）。两个视图渲染同一个组件，
// 归档后不再换形态——这是「时间线统一」的一部分。
//
// 色点用全局 .qd-run-dot（与团队卡同源）；状态文案由父级的 spawnRowOf 预计算，
// 这里只排版，不做状态判断。
import { useI18n } from 'vue-i18n'
import type { AISpawnRow } from '../types/ai'

const { t } = useI18n()

defineProps<{ round: number; rows: AISpawnRow[] }>()
</script>

<template>
  <div class="ai-process-sub">
    <div class="ai-process-sub-head">{{ t('aiSpawnRound', { n: round }) }} · {{ t('aiTeamMembers', { n: rows.length }) }}</div>
    <div v-for="s in rows" :key="s.id" class="ai-process-sub-row">
      <span class="ai-process-sub-name">{{ s.name }}</span>
      <span v-if="s.round" class="ai-process-sub-round">{{ t('aiSpawnRound', { n: s.round }) }}</span>
      <span v-if="s.tool" class="ai-process-sub-tool" :title="s.tool">{{ s.tool }}</span>
      <span class="ai-process-sub-status" :class="'is-' + s.cls">
        <span class="qd-run-dot" :class="'is-' + s.cls"></span>{{ s.statusText }}
      </span>
    </div>
  </div>
</template>

<style scoped>
/* 子任务轮次小节：成员名 · 第 N 轮 · 工具动词 · 状态点。
   从 AiMessageList 原样迁来（scoped 后父级样式够不到子组件内部）。 */
.ai-process-sub {
  margin-top: var(--space-2);
  padding-top: var(--space-2);
  border-top: 1px solid var(--color-border);
}
.ai-process-sub-head { font-size: var(--text-caption); color: var(--color-text-caption); margin-bottom: var(--space-1); }
.ai-process-sub-row {
  display: flex; align-items: center; gap: 8px;
  padding: 2px 0; font-size: var(--text-sm); color: var(--color-text-secondary);
}
.ai-process-sub-name { flex-shrink: 0; font-weight: 500; color: var(--color-text-primary); }
.ai-process-sub-round { flex-shrink: 0; color: var(--color-text-muted); }
.ai-process-sub-tool {
  min-width: 0; color: var(--color-text-muted);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.ai-process-sub-status {
  margin-left: auto; flex-shrink: 0;
  display: inline-flex; align-items: center; gap: 4px;
  font-size: var(--text-caption); color: var(--color-text-caption);
}
.ai-process-sub-status.is-running { color: var(--color-accent); }
</style>
