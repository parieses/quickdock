<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { History, RefreshCw } from '@lucide/vue'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { ListActivity } from '../../bindings/quickdock/services/appservice'
import QdModal from './QdModal.vue'

/**
 * 单个条目的打开历史。
 *
 * 后端没有「按 refID 查流水」的接口，所以走已有的 ListActivity(limit) 在本地
 * 过滤——limit 取 500，与 ActivityPage 的口径一致。清除也不在这里做：
 * ClearActivityWhere 只能按 kind/时间批量清，做不到只清某一条，给出假按钮
 * 比没有按钮更糟。
 */
const props = defineProps<{
  visible: boolean
  item: { id: string; name: string } | null
}>()
const emit = defineEmits<{ (e: 'cancel'): void }>()
const { t } = useI18n()

interface ActivityRow {
  id: string
  kind: string
  refId: string
  text: string
  source: string
  createdTs: number
}

const LIMIT = 500
const rows = ref<ActivityRow[]>([])
const loading = ref(false)
const error = ref('')
const now = ref(Date.now())

/** 按 refID 过滤：流水里的 refId 就是打开时落库的条目 id。 */
const shown = computed(() => rows.value.filter(a => a.refId === props.item?.id))

function ago(ts: number): string {
  if (!ts) return ''
  const diff = now.value - ts
  if (diff < 0) return t('activityJustNow')
  if (diff < 60_000) return t('activityJustNow')
  if (diff < 3_600_000) return t('activityMinAgo', { n: Math.floor(diff / 60_000) })
  if (diff < 86_400_000) return t('activityHourAgo', { n: Math.floor(diff / 3_600_000) })
  return t('activityDayAgo', { n: Math.floor(diff / 86_400_000) })
}

function sourceLabel(source: string): string {
  return source === 'mcp' ? t('activitySourceMcp') : t('activitySourceUi')
}

async function load() {
  if (!props.item) return
  loading.value = true
  error.value = ''
  try {
    rows.value = unwrap<ActivityRow[]>(await ListActivity(LIMIT)) ?? []
    now.value = Date.now()
  } catch (e) {
    error.value = getErrorMessage(e)
    rows.value = []
  } finally {
    loading.value = false
  }
}

watch(
  () => [props.visible, props.item?.id],
  ([v]) => { if (v) void load() },
  { immediate: true },
)

function close() { emit('cancel') }
</script>

<template>
  <QdModal v-if="visible" :model-value="true" width="520px" @update:model-value="close">
    <template #header>
      <div class="dlg-title">
        <History :size="16" />
        <span>{{ t('itemOpenHistoryTitle') }}</span>
      </div>
      <div v-if="item" class="dlg-sub" :title="item.name">{{ item.name }}</div>
      <button class="qd-icon-btn" :disabled="loading" :title="t('refresh')" @click="load">
        <RefreshCw :size="13" />
      </button>
    </template>

    <div v-if="error" class="dlg-error">{{ error }}</div>

    <div v-if="loading" class="dlg-empty">{{ t('itemOpenHistoryLoading') }}</div>
    <div v-else-if="!shown.length && !error" class="dlg-empty">{{ t('itemOpenHistoryEmpty') }}</div>
    <ol v-else class="history-list">
      <li v-for="a in shown" :key="a.id" class="history-row">
        <span class="history-time" :title="new Date(a.createdTs).toLocaleString()">{{ ago(a.createdTs) }}</span>
        <span class="history-name">{{ a.text || item?.name }}</span>
        <span class="history-source">{{ sourceLabel(a.source) }}</span>
      </li>
    </ol>

    <template #footer>
      <div class="dlg-foot">
        <span class="dlg-hint">{{ t('itemOpenHistoryLimit', { n: LIMIT }) }}</span>
        <button class="qd-btn" @click="close">{{ t('cancel') }}</button>
      </div>
    </template>
  </QdModal>
</template>

<style scoped>
/* 外壳（遮罩 / 卡片 / 关闭按钮 / 头部内边距）由 QdModal 提供，这里只留内容自身样式。 */
.dlg-title {
  flex: 1; min-width: 0;
  display: flex; align-items: center; gap: 7px;
  font-size: var(--text-base); font-weight: 600; color: var(--color-text-primary);
}
.dlg-sub {
  flex: none; max-width: 180px;
  font-size: var(--text-sm); color: var(--color-text-muted);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.dlg-error {
  margin-bottom: var(--space-3); padding: var(--space-4) var(--space-5);
  font-size: var(--text-sm); color: var(--color-danger-ink);
  background: var(--color-danger-bg); border: 1px solid var(--color-danger-border);
  border-radius: var(--radius-md);
}
.dlg-empty {
  padding: var(--space-8) var(--space-4); text-align: center;
  color: var(--color-text-muted); font-size: var(--text-md);
}
.history-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: var(--space-2); }
.history-row {
  display: grid; grid-template-columns: 88px 1fr 48px; align-items: center; gap: var(--space-3);
  padding: var(--space-3) 10px;
  background: var(--color-card-bg); border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
}
.history-time { font-size: var(--text-sm); color: var(--color-text-secondary); white-space: nowrap; }
.history-name {
  min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--text-sm); color: var(--color-text-primary);
}
.history-source { font-size: var(--text-xs); color: var(--color-text-caption); text-align: right; }
.dlg-foot { display: flex; align-items: center; justify-content: space-between; width: 100%; }
.dlg-hint { font-size: var(--text-caption); color: var(--color-text-caption); }
</style>
