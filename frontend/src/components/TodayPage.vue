<script setup lang="ts">
import PageHeader from './PageHeader.vue'
import { ref, computed, onMounted, onActivated } from 'vue'
import { useI18n } from 'vue-i18n'
import { CalendarDays, Clock3, BellRing, AlarmClock, Timer, RefreshCw, ChevronLeft, ChevronRight } from '@lucide/vue'
import { GetDayTimeline } from '../../bindings/quickdock/services/appservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { navigate, pendingOpenTodoId } from '../composables/bridge'
import { buildMonthCells, parseDateOnly, todayString, weekRange } from '../utils/calendarDates'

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
const visibleItems = computed(() => (itemsByDay.value.get(selectedDay.value) || []).slice().sort((a, b) => a.at.localeCompare(b.at)))
const dayCount = computed(() => items.value.length)

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [from, to] = range.value
    const res = await GetDayTimeline(from, to)
    items.value = (unwrap<TimelineItem[]>(res) || []) as TimelineItem[]
  } catch (e: any) {
    error.value = getErrorMessage(e)
    items.value = []
    logErr('today:load', e)
  } finally {
    loading.value = false
  }
}

onMounted(load)
onActivated(() => { void load() })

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

function openItem(x: TimelineItem) {
  if (x.refType === 'todo' && x.todoId) {
    pendingOpenTodoId.value = x.todoId
    navigate('todo')
    return
  }
  if (x.refType === 'schedule' && x.refId) {
    navigate('schedule')
  }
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
  <div class="today-page">
    <PageHeader>
      <template #titles>
        <h2 class="qd-page-title">{{ t('navToday') }}</h2>
        <span class="qd-page-sub">{{ t('todaySubtitle') }}</span>
      </template>
      <div class="qd-page-actions">
        <div class="view-toggle">
          <button :class="['vt-btn', { active: view === 'today' }]" @click="view = 'today'; void load()">{{ t('todayViewToday') }}</button>
          <button :class="['vt-btn', { active: view === 'week' }]" @click="view = 'week'; void load()">{{ t('todayViewWeek') }}</button>
        </div>
        <button class="qd-btn" :disabled="loading" @click="load"><RefreshCw :size="13" />{{ t('refresh') }}</button>
      </div>
    </PageHeader>

    <p v-if="error" class="today-error">{{ error }}</p>

    <div class="today-body">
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
          <span class="pane-total">{{ t('todayRangeCount', { n: dayCount }) }}</span>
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
  </div>
</template>

<style scoped>
.today-page { display: flex; flex-direction: column; height: 100%; overflow: hidden; background: var(--color-bg-primary); }
.today-error { margin: 10px var(--space-7) 0; padding: var(--space-4); border-radius: var(--radius-sm); font-size: var(--text-sm); color: var(--color-danger-text); background: var(--color-danger-bg); border: 1px solid var(--color-danger-border); }
.today-body { flex: 1; display: grid; grid-template-columns: minmax(260px, 340px) 1fr; gap: 14px; padding: 14px var(--space-7) var(--space-7); overflow: hidden; }
.pane { display: flex; flex-direction: column; overflow: hidden; border: 1px solid var(--card-border-color); border-radius: var(--radius-md); background: var(--color-card-bg); }
.view-toggle { display: flex; gap: 2px; padding: 2px; border-radius: var(--radius-md); background: var(--color-bg-tertiary); }
.vt-btn { padding: var(--space-1) var(--space-4); border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-secondary); font-family: inherit; font-size: var(--text-xs); cursor: pointer; }
.vt-btn.active { background: var(--color-accent-bg); color: var(--color-accent-ink); }
.cal-head { display: flex; align-items: center; justify-content: space-between; padding: var(--space-3) var(--space-4); border-bottom: 1px solid var(--color-border); }
.cal-title { font-size: var(--text-sm); color: var(--color-text-primary); font-variant-numeric: tabular-nums; }
.cal-nav { display: flex; align-items: center; justify-content: center; width: 24px; height: 24px; border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-muted); cursor: pointer; }
.cal-nav:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.cal-weekdays { display: grid; grid-template-columns: repeat(7, 1fr); padding: var(--space-2) var(--space-3); font-size: var(--text-xs); color: var(--color-text-muted); text-align: center; }
.cal-grid { display: grid; grid-template-columns: repeat(7, 1fr); gap: 2px; padding: 0 var(--space-3); }
.cal-cell { display: flex; flex-direction: column; align-items: center; gap: 2px; min-height: 42px; padding: var(--space-1) 0; border: 1px solid transparent; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-primary); font-family: inherit; font-size: var(--text-xs); cursor: pointer; }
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
.pane-count, .pane-total { font-size: var(--text-xs); color: var(--color-text-secondary); }
.pane-total { margin-left: auto; }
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
@media (max-width: 900px) { .today-body { grid-template-columns: 1fr; } .cal-pane { display: none; } }
</style>
