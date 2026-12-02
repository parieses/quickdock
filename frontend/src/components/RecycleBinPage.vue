<script setup lang="ts">
import PageHeader from './PageHeader.vue'
import { ref, computed, watch, onMounted, inject, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { useWorkspaceStore } from '../stores/workspace'
import {
  ListRecycle, RestoreRecycle, RestoreRecycleToDefault, PurgeRecycle, ClearRecycle,
} from '../../bindings/quickdock/services/recycle/recycleservice'
import { Boxes, LayoutGrid, Layers, Bookmark, FileText, RefreshCw, Trash2, Undo2, Timer, MessageSquare, Folder, Activity, ListChecks } from '@lucide/vue'
import { Events } from '@wailsio/runtime'
import type { ToastAPI } from '../types'

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')
const store = useWorkspaceStore()

// embedded：嵌在设置的「历史」页里（与 ActivityPage 同款契约）。
// 页头标题与副标题由外层分段控件承担，这里只保留操作按钮（刷新 / 清空）。
const props = withDefaults(defineProps<{ embedded?: boolean }>(), { embedded: false })

// 与后端 db.Tombstone 同形（小写 tag —— 字段名错一个是整列空白）。
interface RecycleEntry {
  collection: string
  id: string
  label: string
  deletedAt: string
}

const entries = ref<RecycleEntry[]>([])
const loading = ref(false)
const error = ref('')
const busyKey = ref('') // 正在恢复/删除的那一条，避免整列表按钮同时禁用

// 类型筛选：删除的东西一多，最想先找的是「我刚才删的那个」，
// 按类型切一刀比在几十条里翻快。
const TYPE_FILTERS: { value: string; labelKey: string }[] = [
  { value: '', labelKey: 'recycleTypeAll' },
  { value: 'workspaces', labelKey: 'recycleTypeWorkspace' },
  { value: 'scenes', labelKey: 'recycleTypeScene' },
  { value: 'collections', labelKey: 'recycleTypeCollection' },
  { value: 'items', labelKey: 'recycleTypeItem' },
  { value: 'notes', labelKey: 'recycleTypeNote' },
  { value: 'todos', labelKey: 'recycleTypeTodo' },
  { value: 'schedules', labelKey: 'recycleTypeSchedule' },
  { value: 'ai_tasks', labelKey: 'recycleTypeAITask' },
  { value: 'ai_spaces', labelKey: 'recycleTypeAISpace' },
  { value: 'monitors', labelKey: 'recycleTypeMonitor' },
]
const typeFilter = ref('')

const TYPE_ICON: Record<string, Component> = {
  workspaces: Boxes,
  scenes: LayoutGrid,
  collections: Layers,
  items: Bookmark,
  notes: FileText,
  todos: ListChecks,
  schedules: Timer,
  // AI 任务与空间：空间带目录（文件夹图标），任务是单条对话。
  ai_tasks: MessageSquare,
  ai_spaces: Folder,
  monitors: Activity,
}

const TYPE_LABEL: Record<string, string> = {
  workspaces: 'recycleTypeWorkspace',
  scenes: 'recycleTypeScene',
  collections: 'recycleTypeCollection',
  items: 'recycleTypeItem',
  notes: 'recycleTypeNote',
  todos: 'recycleTypeTodo',
  schedules: 'recycleTypeSchedule',
  ai_tasks: 'recycleTypeAITask',
  ai_spaces: 'recycleTypeAISpace',
  monitors: 'recycleTypeMonitor',
}

// 只显示出现在筛选里的类型，避免假选项（某类型一条都没有时点进去是空页）
const visibleFilters = computed(() => {
  const present = new Set(entries.value.map(e => e.collection))
  return TYPE_FILTERS.filter(f => f.value === '' || present.has(f.value))
})

// 删掉当前筛选类型的最后一条后，chip 会消失但筛选状态还指着它，列表空得莫名其妙。
// 类型一旦不再存在就退回「全部」，让筛选状态始终和可见 chip 一致。
watch(visibleFilters, filters => {
  if (typeFilter.value && !filters.some(f => f.value === typeFilter.value)) typeFilter.value = ''
})

const visibleEntries = computed(() =>
  typeFilter.value ? entries.value.filter(e => e.collection === typeFilter.value) : entries.value)

function typeLabel(c: string): string {
  const key = TYPE_LABEL[c]
  return key ? t(key) : c
}

function keyOf(e: RecycleEntry): string {
  return e.collection + '/' + e.id
}

// 监控页是 KeepAlive 常驻页，自动刷新还可能被用户关掉。在回收站里恢复 /
// 彻底删除监控后主动喊一声，免得切回去还看到旧的软删状态。
function notifyMonitorsChanged() {
  try { Events.Emit('monitor:changed') } catch { /* 事件通道未就绪时静默 */ }
}

// 笔记页同样常驻：恢复/删除笔记后广播 note:changed（NoteManagerPage 里有监听）。
// 待办 / 日程没有现成的事件通道，且两页在 onActivated 已做 stale-while-revalidate
// 重拉，故这里不凭空发一个没人监听的事件。
function notifyNotesChanged() {
  try { Events.Emit('note:changed') } catch { /* 事件通道未就绪时静默 */ }
}

function notifyCollectionChanged(collection: string) {
  if (collection === 'monitors') notifyMonitorsChanged()
  else if (collection === 'notes') notifyNotesChanged()
}

function fmtTime(iso: string): string {
  if (!iso) return ''
  // 后端存的是 RFC3339（本地时区偏移已带上），直接交给本地化格式
  const d = new Date(iso)
  if (isNaN(d.getTime())) return iso
  return d.toLocaleString()
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    entries.value = (unwrap<RecycleEntry[]>(await ListRecycle()) || []) as RecycleEntry[]
  } catch (e: any) {
    error.value = getErrorMessage(e)
  } finally {
    loading.value = false
  }
}

// 恢复后要让主界面立刻能看到回来的数据：只刷新「当前打开的那条链路」，
// 不动工作空间选择状态（恢复不该把用户当前视野踢走）。
async function refreshWorkspace() {
  try {
    if (store.activeWorkspaceId) await store.fetchScenes(store.activeWorkspaceId)
    if (store.activeSceneId) await store.fetchCollections(store.activeSceneId)
    if (store.activeCollectionId) await store.fetchItems(store.activeCollectionId)
    // 恢复的可能是一个被整个删掉的工作空间 → 列表本身也要重取
    await store.fetchWorkspaces()
  } catch { /* 刷新失败不影响恢复结果，下次进入自动重载 */ }
}

async function restore(e: RecycleEntry) {
  const k = keyOf(e)
  if (busyKey.value) return
  busyKey.value = k
  try {
    const res = await RestoreRecycle(e.collection, e.id)
    // Code=2：父链缺失。这不是错误，是让用户选一次：原样恢复不可能成功，
    // 但数据还在墓碑里。只有快捷项能「改挂到默认集合」，集合/场景缺父级时
    // 只能提示先恢复父级，别把用户引到一个必然失败的按钮上。
    if (res && res.code === 2) {
      if (e.collection !== 'items') {
        toast?.error?.(t('recycleRestoreFailed', { msg: res.msg || '' }))
        return
      }
      const name = e.label || typeLabel(e.collection)
      const ok = toast?.confirm ? await toast.confirm(t('recycleParentMissingConfirm', { name })) : false
      if (!ok) return
      unwrap(await RestoreRecycleToDefault(e.collection, e.id))
    } else {
      unwrap(res)
    }
    entries.value = entries.value.filter(x => keyOf(x) !== k)
    toast?.success?.(t('recycleRestored', { name: e.label || typeLabel(e.collection) }))
    notifyCollectionChanged(e.collection)
    await refreshWorkspace()
  } catch (err: any) {
    toast?.error?.(getErrorMessage(err))
    await load()
  } finally {
    busyKey.value = ''
  }
}

async function purge(e: RecycleEntry) {
  const k = keyOf(e)
  if (busyKey.value) return
  if (toast?.confirm) {
    const name = e.label || typeLabel(e.collection)
    // 监控的彻底删除会连检测日志一起抹掉，通用文案没提这层代价。
    const msg = e.collection === 'monitors'
      ? t('recyclePurgeMonitorConfirm', { name })
      : t('recyclePurgeConfirm', { name })
    const ok = await toast.confirm(msg)
    if (!ok) return
  }
  busyKey.value = k
  try {
    unwrap(await PurgeRecycle(e.collection, e.id))
    entries.value = entries.value.filter(x => keyOf(x) !== k)
    notifyCollectionChanged(e.collection)
  } catch (err: any) {
    toast?.error?.(getErrorMessage(err))
  } finally {
    busyKey.value = ''
  }
}

async function clearAll() {
  if (toast?.confirm) {
    const ok = await toast.confirm(t('recycleClearConfirm', { n: entries.value.length }))
    if (!ok) return
  }
  // 清空会连带硬删所有软删监控 / 笔记，即便用户没在那两页也要让它们重取一次。
  const hadMonitors = entries.value.some(e => e.collection === 'monitors')
  const hadNotes = entries.value.some(e => e.collection === 'notes')
  try {
    unwrap(await ClearRecycle())
    entries.value = []
    if (hadMonitors) notifyMonitorsChanged()
    if (hadNotes) notifyNotesChanged()
  } catch (e: any) {
    toast?.error?.(getErrorMessage(e))
  }
}

onMounted(load)
</script>

<template>
  <div class="recycle-page" :class="{ embedded: props.embedded }">
    <PageHeader>
      <!-- titles 插槽：见 ActivityPage 同名插槽（同一套嵌入契约） -->
      <template #titles>
        <slot name="titles">
          <h2 v-if="!props.embedded" class="qd-page-title">{{ t('recycleBin') }}</h2>
          <span v-if="!props.embedded" class="qd-page-sub">{{ t('recycleSubtitle') }}</span>
        </slot>
      </template>
      <div class="qd-page-actions">
        <button class="qd-btn" :disabled="loading" @click="load">
          <RefreshCw :size="13" /> {{ t('logRefresh') }}
        </button>
        <button class="qd-btn" :disabled="loading || !entries.length" @click="clearAll">
          <Trash2 :size="13" /> {{ t('recycleClear') }}
        </button>
      </div>
    </PageHeader>

    <div class="recycle-filters">
      <button
        v-for="f in visibleFilters"
        :key="f.value"
        :class="['rc-chip', { active: typeFilter === f.value }]"
        @click="typeFilter = f.value"
      >{{ t(f.labelKey) }}</button>
    </div>

    <div v-if="error" class="recycle-error">{{ error }}</div>

    <div class="recycle-body">
      <div v-if="visibleEntries.length" class="rc-list">
        <div v-for="e in visibleEntries" :key="keyOf(e)" class="rc-row">
          <span class="rc-icon" :data-type="e.collection">
            <component :is="TYPE_ICON[e.collection] || Bookmark" :size="15" />
          </span>
          <div class="rc-main">
            <div class="rc-line">
              <span class="rc-name">{{ e.label || t('activityUnknown') }}</span>
              <span class="rc-badge">{{ typeLabel(e.collection) }}</span>
            </div>
            <div class="rc-time">{{ fmtTime(e.deletedAt) }}</div>
          </div>
          <div class="rc-actions">
            <button class="rc-btn restore" :disabled="!!busyKey" @click="restore(e)">
              <Undo2 :size="12" /> {{ t('recycleRestore') }}
            </button>
            <button class="rc-btn danger" :disabled="!!busyKey" :title="t('recyclePurge')" @click="purge(e)">
              <Trash2 :size="12" />
            </button>
          </div>
        </div>
      </div>
      <div v-else-if="loading" class="rc-empty">{{ t('loading') }}</div>
      <p v-else-if="entries.length" class="rc-empty">{{ t('recycleFilterEmpty') }}</p>
      <div v-else class="rc-empty">
        <Trash2 :size="20" class="rc-empty-icon" />
        <p class="rc-empty-title">{{ t('recycleEmpty') }}</p>
        <p class="rc-empty-hint">{{ t('recycleEmptyHint') }}</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.recycle-page {
  display: flex; flex-direction: column; height: 100%; overflow: hidden;
  background: transparent;
}
/* 嵌入设置时：页头降级（标题由外层分段控件给），与 ActivityPage.embedded 保持一致 */
.recycle-page.embedded .qd-page-header { padding: 0 14px; min-height: 40px; box-shadow: none; }
/* 页头已统一为 .qd-page-header（见 styles/app.css） */

.recycle-filters {
  display: flex; gap: var(--space-2); flex-wrap: wrap; flex-shrink: 0;
  padding: var(--space-4) var(--space-6); border-bottom: 1px solid var(--color-border);
}
.rc-chip {
  padding: var(--space-1) 9px; border-radius: var(--radius-md);
  border: 1px solid var(--color-border); background: transparent;
  color: var(--color-text-secondary); font-size: var(--text-xs); font-family: inherit;
  cursor: pointer; white-space: nowrap;
  transition: background-color 0.1s, color 0.1s, border-color 0.1s;
}
.rc-chip:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.rc-chip.active {
  background: var(--color-accent-bg); border-color: var(--color-accent); color: var(--color-accent-ink);
}

.recycle-error {
  margin: 10px var(--space-6) 0; padding: var(--space-4) var(--space-5); border-radius: var(--radius-sm); font-size: var(--text-sm);
  color: var(--color-danger-text); background: var(--color-danger-bg); border: 1px solid var(--color-danger-border);
}

.recycle-body { flex: 1; overflow-y: auto; padding: var(--space-4) var(--space-5) var(--space-6); }
.rc-list { display: flex; flex-direction: column; gap: var(--space-2); }
.rc-row {
  display: flex; align-items: center; gap: 10px;
  padding: var(--space-4) 10px; border-radius: var(--radius-sm);
  border: 1px solid var(--card-border-color); background: var(--color-card-bg);
}
.rc-row:hover { background: var(--color-bg-hover); }
.rc-icon {
  width: 28px; height: 28px; flex-shrink: 0; border-radius: var(--radius-sm);
  display: flex; align-items: center; justify-content: center;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  color: var(--color-text-secondary);
}
.rc-icon[data-type='workspaces'] { color: var(--color-accent-ink); border-color: var(--color-accent-border); }
.rc-icon[data-type='scenes'] { color: var(--color-log-info); }
.rc-icon[data-type='collections'] { color: var(--color-success-ink); border-color: var(--color-success-border); }
.rc-icon[data-type='notes'] { color: var(--color-warning-ink); }
.rc-icon[data-type='monitors'] { color: var(--color-log-info); }
.rc-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 1px; }
.rc-line { display: flex; align-items: center; gap: var(--space-3); min-width: 0; }
.rc-name {
  font-size: var(--text-sm); color: var(--color-text-primary);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.rc-badge {
  flex-shrink: 0; font-size: var(--text-2xs); padding: 0 5px; border-radius: var(--radius-sm);
  color: var(--color-text-secondary); background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
}
.rc-time { font-size: var(--text-caption); color: var(--color-text-caption); }
.rc-actions { display: flex; align-items: center; gap: var(--space-2); flex-shrink: 0; }
.rc-btn {
  display: flex; align-items: center; gap: var(--space-2); font-size: var(--text-xs);
  height: 24px; padding: 0 var(--space-4); border-radius: var(--radius-sm); cursor: pointer;
  border: 1px solid var(--color-border); background: var(--color-bg-primary);
  color: var(--color-text-primary); font-family: inherit;
}
.rc-btn:hover:not(:disabled) { background: var(--color-bg-active); }
.rc-btn:disabled { color: var(--color-text-disabled); cursor: default; }
.rc-btn.restore:hover:not(:disabled) { color: var(--color-accent-ink); border-color: var(--color-accent); }
.rc-btn.danger { border-radius: var(--radius-sm); padding: 3px var(--space-3); color: var(--color-text-muted); }
.rc-btn.danger:hover:not(:disabled) { color: var(--color-danger-ink); border-color: var(--color-danger-border); }

.rc-empty {
  display: flex; flex-direction: column; align-items: center; gap: var(--space-2);
  padding: var(--space-9) var(--space-6); margin: 0; text-align: center;
  font-size: var(--text-sm); color: var(--color-text-muted);
}
/* 空态图标：44 方底 + 细边（同 .qd-empty-icon）。此前只有 muted 色 + opacity .6，
   细线图标浮在整片深底上既没落点、又被透明度洗淡。 */
.rc-empty-icon {
  width: 44px;
  height: 44px;
  box-sizing: border-box;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--color-text-muted);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: inset 0 1px 0 var(--color-hairline);
  margin-bottom: var(--space-2);
}
.rc-empty-title { margin: 0; font-size: var(--text-md); color: var(--color-text-secondary); }
.rc-empty-hint { margin: 0; line-height: 1.6; }
</style>
