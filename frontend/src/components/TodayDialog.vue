<script setup lang="ts">
/**
 * 今日时间线弹框：从总览「接下来」卡片的「查看今日全部」进入。
 *
 * 原先「今日视图」是侧栏一级导航，但它的定位是「今天/这一周按时间怎么排」，
 * 与总览回答的「现在有什么要紧事」是同一件事的展开，不值得单占一格导航。
 * 12-09 起改为从总览打开；内容（日历 + 时间线）原样保留在弹框里。
 *
 * 数据 bug 修复：GetDayTimeline 返回 ApiResult.data = { from, to, items }，
 * 不是裸的 TimelineItem[]。旧 TodayPage 直接把整个对象赋给 items，v-for
 * 遍历不到数组 → 页面永远显示「这一天还没有安排」。这里按 .items 解包。
 */
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Clock3, BellRing, AlarmClock, Timer, RefreshCw, ChevronLeft, ChevronRight } from '@lucide/vue'
import QdModal from './QdModal.vue'
import { GetDayTimeline } from '../../bindings/quickdock/services/appservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { navigate, pendingOpenTodoId } from '../composables/bridge'
import { buildMonthCells, parseDateOnly, todayString, weekRange } from '../utils/calendarDates'

const props = defineProps<{ visible: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()

interface TimelineItem {
  id: string
  kind: string
  at: string
  endAt: string
  title: string
  sub: string
  todoId: string
  refType: string
  refId: string
  allDay: boolean
  done: boolean
  priority: string
}

const KIND_ICON: Record<string, typeof Clock3> = {
  todo: Clock3,
  reminder: BellRing,
  schedule: AlarmClock,
  focus: Timer,
  focus_running: Timer,
}
const KIND_LABEL: Record<string, string> = {
  todo: 'todayKindTodo',
  reminder: 'todayKindReminder',
  schedule: 'todayKindSchedule',
  focus: 'todayKindFocus',
  focus_running: 'todayKindFocusRunning',
}

const view = ref<'today' | 'week'>('today')
const items = ref<TimelineItem[]>([])
const loading = ref(false)
const error = ref('')
const today = todayString()
const selectedDay = ref(today)
const viewYear = ref(new Date().getFullYear())
const viewMonth = ref(new Date().getMonth())

const range = computed<[string, string]>(() =>
  view.value === 'week' ? weekRange(selectedDay.value) : [selectedDay.value, selectedDay.value],
)
const cells = computed(() => buildMonthCells(viewYear.value, viewMonth.value, today))
const itemsByDay = computed(() => {
  const m = new Map<string, TimelineItem[]>()
  for (const x of items.value) {
    const key = x.at.slice(0, 10)
    if (!m.has(key)) m.set(key, [])
    m.get(key)!.push(x)
  }
  return m
})
const visibleItems = computed(() =>
  (itemsByDay.value.get(selectedDay.value) || []).slice().sort((a, b) => a.at.localeCompare(b.at)),
)

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [from, to] = range.value
    const data = unwrap<{ items: TimelineItem[] }>(await GetDayTimeline(from, to))
    items.value = data?.items ?? []
  } catch (e: any) {
    error.value = getErrorMessage(e)
    items.value = []
    logErr('todayDialog:load', e)
  } finally {
    loading.value = false
  }
}

// 每次打开都重拉：总览是 KeepAlive 页，后台待办/定时任务可能在关闭期间变了。
watch(() => props.visible, (v) => { if (v) void load() })

function selectDay(date: string) {
  selectedDay.value = date
  const d = parseDateOnly(date)
  if (d) {
    viewYear.value = d.getFullYear()
    viewMonth.value = d.getMonth()
  }
  if (view.value === 'week') void load()
}
function shiftMonth(delta: number) {
  const d = new Date(viewYear.value, viewMonth.value + delta, 1)
  viewYear.value = d.getFullYear()
  viewMonth.value = d.getMonth()
}
function setView(v: 'today' | 'week') {
  view.value = v
  if (v === 'today') selectedDay.value = today
  void load()
}
function openItem(x: TimelineItem) {
  // 弹框 Teleport 到 body，切页后不会随总览卸载；必须先关掉再跳，
  // 否则新页面上会盖着一层时间线。
  emit('close')
  if (x.refType === 'todo' && x.todoId) {
    pendingOpenTodoId.value = x.todoId
    navigate('todo')
    return
  }
  if (x.refType === 'schedule' && x.refId) navigate('schedule')
}
function kindLabel(kind: string): string {
  const key = KIND_LABEL[kind]
  return key ? t(key) : kind
}
function timeOf(x: TimelineItem): string {
  return x.allDay ? t('todayAllDay') : x.at.slice(11, 16)
}
</script>

<template>
  <QdModal
    v-if="visible"
    :model-value="true"
    :title="t('navToday')"
    width="min(760px, 94vw)"
    @update:model-value="emit('close')"
  >
    <div class="td-toolbar">
      <div class="view-toggle">
        <button :class="['vt-btn', { active: view === 'today' }]" @click="setView('today')">{{ t('todayViewToday') }}</button>
        <button :class="['vt-btn', { active: view === 'week' }]" @click="setView('week')">{{ t('todayViewWeek') }}</button>
      </div>
      <button class="qd-btn" :disabled="loading" @click="load"><RefreshCw :size="13" />{{ t('refresh') }}</button>
    </div>

    <p v-if="error" class="td-error">{{ error }}</p>

    <div class="td-body">
      <section class="pane cal-pane">
        <div class="cal-head">
          <button class="cal-nav" :title="t('todayPrevMonth')" @click="shiftMonth(-1)"><ChevronLeft :size="14" /></button>
          <span class="cal-title">{{ viewYear }}-{{ String(viewMonth + 1).padStart(2, '0') }}</span>
          <button class="cal-nav" :title="t('todayNextMonth')" @click="shiftMonth(1)"><ChevronRight :size="14" /></button>
        </div>
        <div class="cal-weekdays"><span v-for="w in 7" :key="w">{{ t('todayWeekday' + w) }}</span></div>
        <div class="cal-grid">
          <button v-for="c in cells" :key="c.date"
            :class="['cal-cell', { 'out-month': !c.inMonth, 'is-today': c.isToday, 'is-selected': c.date === selectedDay, 'has-items': (itemsByDay.get(c.date) || []).length > 0 }]"
            @click="selectDay(c.date)">
            <span class="cal-day">{{ c.day }}</span>
            <span class="cal-dots"><i v-for="x in (itemsByDay.get(c.date) || []).slice(0, 3)" :key="x.id" :class="['dot', 'k-' + x.kind]"></i></span>
          </button>
        </div>
        <p class="cal-hint">{{ t('todayCalendarHint') }}</p>
      </section>

      <section class="pane list-pane">
        <div class="pane-head">
          <span>{{ selectedDay }}</span>
          <span class="pane-count">{{ visibleItems.length }}</span>
        </div>
        <div class="pane-body">
          <p v-if="loading" class="pane-empty">{{ t('loading') }}</p>
          <p v-else-if="!visibleItems.length" class="pane-empty">{{ t('todayEmpty') }}</p>
          <div v-else class="tl-list">
            <button v-for="x in visibleItems" :key="x.id" class="tl-item" @click="openItem(x)">
              <span class="tl-time mono">{{ timeOf(x) }}</span>
              <component :is="KIND_ICON[x.kind] || Clock3" :size="14" class="tl-icon" />
              <span class="tl-main">
                <span class="tl-title" :class="{ done: x.done }">{{ x.title }}</span>
                <span class="tl-sub">{{ kindLabel(x.kind) }}<template v-if="x.sub"> · {{ x.sub }}</template></span>
              </span>
            </button>
          </div>
        </div>
      </section>
    </div>
  </QdModal>
</template>

<style scoped>
/* QdModal 的 body 已提供 padding 与滚动，这里只做工具栏 + 两栏布局。 */
.td-toolbar { display: flex; align-items: center; justify-content: space-between; gap: var(--space-4); margin-bottom: var(--space-4); }
.view-toggle { display: flex; gap: 2px; padding: 2px; border-radius: var(--radius-md); background: var(--color-bg-tertiary); }
.vt-btn { padding: var(--space-1) var(--space-4); border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-secondary); font-family: inherit; font-size: var(--text-xs); cursor: pointer; }
.vt-btn.active { background: var(--color-accent-bg); color: var(--color-accent-ink); }
.td-error { margin: 0 0 var(--space-4); padding: var(--space-4); border-radius: var(--radius-sm); font-size: var(--text-sm); color: var(--color-danger-text); background: var(--color-danger-bg); border: 1px solid var(--color-danger-border); }
.td-body { display: grid; grid-template-columns: minmax(220px, 280px) 1fr; gap: 14px; min-height: 420px; }
.pane { display: flex; flex-direction: column; min-height: 0; overflow: hidden; border: 1px solid var(--card-border-color); border-radius: var(--radius-md); background: var(--color-card-bg); }
.cal-head { display: flex; align-items: center; justify-content: space-between; padding: var(--space-3) var(--space-4); border-bottom: 1px solid var(--color-border); }
.cal-title { font-size: var(--text-sm); color: var(--color-text-primary); font-variant-numeric: tabular-nums; }
.cal-nav { display: flex; align-items: center; justify-content: center; width: 24px; height: 24px; border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-muted); cursor: pointer; }
.cal-nav:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.cal-weekdays { display: grid; grid-template-columns: repeat(7, 1fr); padding: var(--space-2) var(--space-3); font-size: var(--text-xs); color: var(--color-text-muted); text-align: center; }
.cal-grid { display: grid; grid-template-columns: repeat(7, 1fr); gap: 2px; padding: 0 var(--space-3); }
.cal-cell { display: flex; flex-direction: column; align-items: center; gap: 2px; min-height: 38px; padding: var(--space-1) 0; border: 1px solid transparent; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-primary); font-family: inherit; font-size: var(--text-xs); cursor: pointer; }
.cal-cell:hover { background: var(--color-bg-hover); }
.cal-cell.out-month { color: var(--color-text-muted); }
.cal-cell.is-today .cal-day { color: var(--color-accent-ink); font-weight: 600; }
.cal-cell.is-selected { border-color: var(--color-accent); background: var(--color-accent-bg); }
.cal-dots { display: flex; gap: 2px; height: 6px; }
.dot { width: 4px; height: 4px; border-radius: 50%; background: var(--color-accent); }
.dot.k-reminder { background: var(--color-warning); }
.dot.k-schedule { background: var(--color-danger); }
.dot.k-focus, .dot.k-focus_running { background: var(--color-success); }
.cal-hint { margin: auto var(--space-4) var(--space-4); font-size: var(--text-xs); color: var(--color-text-muted); line-height: 1.5; }
.pane-head { display: flex; align-items: center; gap: var(--space-3); padding: 9px var(--space-5); flex-shrink: 0; font-size: var(--text-sm); color: var(--color-text-primary); border-bottom: 1px solid var(--color-border); }
.pane-count { font-size: var(--text-xs); color: var(--color-text-secondary); }
.pane-body { flex: 1; overflow-y: auto; padding: var(--space-3); }
.pane-empty { margin: 0; padding: var(--space-8) var(--space-5); font-size: var(--text-sm); color: var(--color-text-muted); }
.tl-list { display: flex; flex-direction: column; gap: 2px; }
.tl-item { display: flex; align-items: center; gap: var(--space-4); width: 100%; padding: var(--space-3) var(--space-4); border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-primary); font-family: inherit; text-align: left; cursor: pointer; }
.tl-item:hover { background: var(--color-bg-hover); }
.tl-time { flex-shrink: 0; width: 44px; font-size: var(--text-xs); color: var(--color-text-secondary); }
.tl-icon { flex-shrink: 0; color: var(--color-text-muted); }
.tl-main { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.tl-title { font-size: var(--text-sm); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tl-title.done { color: var(--color-text-muted); text-decoration: line-through; }
.tl-sub { font-size: var(--text-xs); color: var(--color-text-muted); }
@media (max-width: 720px) { .td-body { grid-template-columns: 1fr; } .cal-pane { display: none; } }
</style>
