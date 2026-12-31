<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { Calendar, CalendarClock, Clock } from '@lucide/vue'
import { useI18n } from 'vue-i18n'

// 一套选择器三种形态：datetime（日期+时间，单框单弹层）/ date / time。
// withSeconds 控制是否带秒（仅 datetime/time 有效）；输出均为 ISO 局部格式：
// date=YYYY-MM-DD，time=HH:MM[:SS]，datetime=YYYY-MM-DDTHH:MM[:SS]。
const props = withDefaults(defineProps<{
  modelValue: string
  mode?: 'datetime' | 'date' | 'time'
  withSeconds?: boolean
  ariaLabel?: string
  disabled?: boolean
}>(), { mode: 'datetime', withSeconds: false, ariaLabel: '', disabled: false })
const emit = defineEmits<{ (e: 'update:modelValue', v: string): void }>()

const { t } = useI18n()
type Part = 'h' | 'm' | 's'
const rootEl = ref<HTMLElement | null>(null)
const popEl = ref<HTMLElement | null>(null)
const open = ref(false)
const popStyle = ref<Record<string, string>>({})
const draft = ref('')
const weekdays = computed(() => t('qdDateWeekdays').split(','))
const hours = Array.from({ length: 24 }, (_, i) => i)
const mins = Array.from({ length: 60 }, (_, i) => i)
const today = new Date()
const viewY = ref(today.getFullYear())
const viewM = ref(today.getMonth())

function pad(n: number) { return String(n).padStart(2, '0') }
function fmtDate(d: Date) { return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}` }
function parseDate(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec((s || '').trim())
  if (!m) return null
  const y = Number(m[1]), mo = Number(m[2]), d = Number(m[3])
  const dt = new Date(y, mo - 1, d)
  return dt.getFullYear() === y && dt.getMonth() === mo - 1 && dt.getDate() === d ? dt : null
}
function parseTime(v: string): { h: number; m: number; s: number } | null {
  const m = /^(\d{1,2}):(\d{2})(?::(\d{2}))?$/.exec((v || '').trim())
  if (!m) return null
  const h = Number(m[1]), mi = Number(m[2]), s = Number(m[3] || 0)
  return h <= 23 && mi <= 59 && s <= 59 ? { h, m: mi, s } : null
}
function fmtTime(p: { h: number; m: number; s: number }) {
  return pad(p.h) + ':' + pad(p.m) + (props.withSeconds ? ':' + pad(p.s) : '')
}
const todayText = fmtDate(today)
const defaultTime = computed(() => (props.withSeconds ? '09:00:00' : '09:00'))
const selectedDate = computed(() => parseDate(props.modelValue.slice(0, 10)))
const curTime = computed(() => {
  const s = props.mode === 'time' ? props.modelValue : props.modelValue.slice(11)
  return parseTime(s) || { h: 0, m: 0, s: 0 }
})
const placeholder = computed(() => {
  if (props.mode === 'date') return 'YYYY-MM-DD'
  return props.withSeconds ? 'HH:MM:SS' : 'HH:MM'
})
const icon = computed(() => props.mode === 'date' ? Calendar : props.mode === 'time' ? Clock : CalendarClock)
const cols = computed(() => {
  const list: { key: Part; label: string; items: number[] }[] = [
    { key: 'h', label: t('qdTimeHour'), items: hours },
    { key: 'm', label: t('qdTimeMinute'), items: mins },
  ]
  if (props.withSeconds) list.push({ key: 's', label: t('qdTimeSecond'), items: mins })
  return list
})
const cells = computed(() => {
  const first = new Date(viewY.value, viewM.value, 1)
  const start = new Date(viewY.value, viewM.value, 1 - (first.getDay() + 6) % 7)
  return Array.from({ length: 42 }, (_, i) => {
    const d = new Date(start.getFullYear(), start.getMonth(), start.getDate() + i)
    return { str: fmtDate(d), day: d.getDate(), inMonth: d.getMonth() === viewM.value }
  })
})

watch(() => props.modelValue, (v) => { draft.value = v || '' }, { immediate: true })

function curDateStr() { return props.modelValue.slice(0, 10) }
function curTimeStr() { return (props.mode === 'time' ? props.modelValue : props.modelValue.slice(11)) }
// datetime 单弹层选完日期/时间不关闭（还要继续选另一半），点「确定」或外部才收起；
// date/time 单形态保持选中即关的原手感。
function emitDate(str: string) {
  if (props.mode === 'datetime') emit('update:modelValue', `${str}T${curTimeStr() || defaultTime.value}`)
  else { emit('update:modelValue', str); close() }
}
function emitTime(str: string) {
  if (props.mode === 'datetime') emit('update:modelValue', `${curDateStr() || todayText}T${str}`)
  else { emit('update:modelValue', str); close() }
}
function shiftMonth(delta: number) {
  const d = new Date(viewY.value, viewM.value + delta, 1)
  viewY.value = d.getFullYear()
  viewM.value = d.getMonth()
}
function pickTime(part: Part, n: number) {
  const p = curTime.value
  emitTime(fmtTime({ h: part === 'h' ? n : p.h, m: part === 'm' ? n : p.m, s: part === 's' ? n : p.s }))
}
function pickNow() {
  const d = new Date()
  emitTime(fmtTime({ h: d.getHours(), m: d.getMinutes(), s: d.getSeconds() }))
}
function onInput(e: Event) { draft.value = (e.target as HTMLInputElement).value }
function normalize() {
  const raw = draft.value.trim()
  if (props.mode === 'date') {
    const d = parseDate(raw)
    if (d) { draft.value = fmtDate(d); emit('update:modelValue', draft.value) }
    else draft.value = props.modelValue || ''
    return
  }
  if (props.mode === 'time') {
    const p = parseTime(raw)
    if (p) { draft.value = fmtTime(p); emit('update:modelValue', draft.value) }
    else draft.value = props.modelValue || ''
    return
  }
  // datetime：兼容空格分隔（后端存的是 YYYY-MM-DD HH:MM:SS）
  const m = /^(\d{4}-\d{2}-\d{2})[T ](\d{1,2}:\d{2}(?::\d{2})?)$/.exec(raw)
  const d = m ? parseDate(m[1]) : null
  const p = m ? parseTime(m[2]) : null
  if (d && p) {
    draft.value = `${fmtDate(d)}T${fmtTime(p)}`
    emit('update:modelValue', draft.value)
  } else {
    draft.value = props.modelValue || ''
  }
}
function close() { open.value = false }
async function toggle() {
  if (props.disabled) return
  if (open.value) { close(); return }
  const sel = selectedDate.value || today
  viewY.value = sel.getFullYear()
  viewM.value = sel.getMonth()
  open.value = true
  await nextTick()
  const r = rootEl.value?.getBoundingClientRect()
  if (!r) return
  const el = popEl.value
  const height = el?.offsetHeight || 260
  const width = el?.offsetWidth || 400
  const top = r.bottom + 4 + height > window.innerHeight ? Math.max(4, r.top - height - 4) : r.bottom + 4
  const left = Math.min(Math.max(4, r.left), Math.max(4, window.innerWidth - width - 4))
  popStyle.value = { top: top + 'px', left: left + 'px' }
  el?.querySelector('.is-selected')?.scrollIntoView?.({ block: 'center' })
}
function onDocDown(e: MouseEvent) {
  if (!open.value) return
  const target = e.target as Node
  if (rootEl.value?.contains(target) || popEl.value?.contains(target)) return
  close()
}
function onKey(e: KeyboardEvent) { if (e.key === 'Escape' && open.value) close() }
watch(open, (v) => {
  if (v) {
    document.addEventListener('mousedown', onDocDown)
    document.addEventListener('keydown', onKey)
  } else {
    document.removeEventListener('mousedown', onDocDown)
    document.removeEventListener('keydown', onKey)
  }
})
onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocDown)
  document.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div ref="rootEl" class="qd-dt-picker">
    <input
      class="qd-dt-text"
      :value="draft"
      :disabled="disabled"
      :aria-label="ariaLabel"
      :placeholder="mode === 'datetime' ? `YYYY-MM-DDTHH:MM${withSeconds ? ':SS' : ''}` : placeholder"
      inputmode="numeric"
      spellcheck="false"
      @input="onInput"
      @blur="normalize"
      @keydown.enter="normalize"
      @focus="close"
    />
    <button type="button" class="qd-dt-trigger" :disabled="disabled" :title="ariaLabel" @click="toggle">
      <component :is="icon" :size="13" />
    </button>
    <Teleport to="body">
      <div v-if="open" ref="popEl" class="qd-dt-pop" :style="popStyle">
        <div class="qd-dt-body">
          <div v-if="mode !== 'time'" class="qd-dt-date">
            <div class="qd-dt-head">
              <button type="button" class="qd-dt-nav" :title="t('qdDatePrev')" @click="shiftMonth(-1)">‹</button>
              <span class="qd-dt-title">{{ viewY }}-{{ pad(viewM + 1) }}</span>
              <button type="button" class="qd-dt-nav" :title="t('qdDateNext')" @click="shiftMonth(1)">›</button>
            </div>
            <div class="qd-dt-weekdays">
              <span v-for="w in weekdays" :key="w">{{ w }}</span>
            </div>
            <div class="qd-dt-grid">
              <button
                v-for="c in cells"
                :key="c.str"
                type="button"
                :class="['qd-dt-cell', { 'is-out': !c.inMonth, 'is-selected': c.str === curDateStr(), 'is-today': c.str === todayText }]"
                @click="emitDate(c.str)"
              >{{ c.day }}</button>
            </div>
          </div>
          <div v-if="mode !== 'date'" class="qd-dt-time">
            <div class="qd-dt-cols">
              <div v-for="col in cols" :key="col.key" class="qd-dt-col">
                <div class="qd-dt-col-label">{{ col.label }}</div>
                <div class="qd-dt-list">
                  <button
                    v-for="n in col.items"
                    :key="n"
                    type="button"
                    :class="['qd-dt-time-cell', { 'is-selected': curTime[col.key] === n }]"
                    @click="pickTime(col.key, n)"
                  >{{ pad(n) }}</button>
                </div>
              </div>
            </div>
          </div>
        </div>
        <div class="qd-dt-foot">
          <button v-if="mode !== 'time'" type="button" class="qd-dt-foot-btn" @click="emitDate(todayText)">{{ t('qdDateToday') }}</button>
          <button v-if="mode !== 'date'" type="button" class="qd-dt-foot-btn" @click="pickNow">{{ t('qdTimeNow') }}</button>
          <button v-if="mode === 'datetime'" type="button" class="qd-dt-foot-btn is-confirm" @click="close">{{ t('qdDateConfirm') }}</button>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.qd-dt-picker { position: relative; display: flex; align-items: center; box-sizing: border-box; }
.qd-dt-text {
  flex: 1; min-width: 0; padding: 0; border: 0; outline: none; background: transparent;
  color: inherit; font: inherit; font-variant-numeric: tabular-nums;
}
.qd-dt-trigger {
  flex: 0 0 auto; display: inline-flex; align-items: center; justify-content: center;
  padding: var(--space-1); border: 0; background: transparent; color: var(--color-text-muted); cursor: pointer;
}
.qd-dt-trigger:hover { color: var(--color-text-primary); }
.qd-dt-pop {
  position: fixed; z-index: calc(var(--z-modal) + 10); max-width: calc(100vw - 8px); box-sizing: border-box;
  padding: var(--space-3); background: var(--color-bg-secondary);
  border: 1px solid var(--color-border-light); border-radius: var(--radius-md); box-shadow: var(--shadow-pop);
}
.qd-dt-body { display: flex; gap: var(--space-3); }
.qd-dt-date { width: 224px; }
.qd-dt-time { width: 176px; }
.qd-dt-head { display: flex; align-items: center; justify-content: space-between; margin-bottom: var(--space-2); }
.qd-dt-title { font-size: var(--text-sm); color: var(--color-text-primary); font-variant-numeric: tabular-nums; }
.qd-dt-nav {
  width: 24px; height: 24px; border: 0; border-radius: var(--radius-xs); background: transparent;
  color: var(--color-text-muted); font-size: var(--text-md); cursor: pointer;
}
.qd-dt-nav:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.qd-dt-weekdays, .qd-dt-grid { display: grid; grid-template-columns: repeat(7, 1fr); gap: var(--space-1); }
.qd-dt-weekdays span { text-align: center; font-size: var(--text-xs); color: var(--color-text-muted); padding: var(--space-1) 0; }
.qd-dt-cell {
  height: 26px; border: 1px solid transparent; border-radius: var(--radius-xs); background: transparent;
  color: var(--color-text-primary); font-size: var(--text-sm); font-variant-numeric: tabular-nums; cursor: pointer;
}
.qd-dt-cell:hover { background: var(--color-bg-hover); }
.qd-dt-cell.is-out { color: var(--color-text-disabled); }
.qd-dt-cell.is-today { border-color: var(--color-border-focus-soft); }
.qd-dt-cell.is-selected { background: var(--color-accent-bg); color: var(--color-accent-ink); }
.qd-dt-cols { display: flex; gap: var(--space-2); }
.qd-dt-col { flex: 1; min-width: 0; }
.qd-dt-col-label { padding: var(--space-1) 0 var(--space-2); text-align: center; font-size: var(--text-xs); color: var(--color-text-muted); }
.qd-dt-list { height: 168px; overflow-y: auto; display: flex; flex-direction: column; gap: var(--space-1); }
.qd-dt-time-cell {
  height: 24px; border: 0; border-radius: var(--radius-xs); background: transparent;
  color: var(--color-text-secondary); font-size: var(--text-sm); font-variant-numeric: tabular-nums; cursor: pointer;
}
.qd-dt-time-cell:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.qd-dt-time-cell.is-selected { background: var(--color-accent-bg); color: var(--color-accent-ink); }
.qd-dt-foot { margin-top: var(--space-2); padding-top: var(--space-2); border-top: 1px solid var(--color-border); display: flex; justify-content: flex-end; gap: var(--space-1); }
.qd-dt-foot-btn {
  padding: var(--space-1) var(--space-2); border: 0; border-radius: var(--radius-xs);
  background: transparent; color: var(--color-text-muted); font-size: var(--text-xs); cursor: pointer;
}
.qd-dt-foot-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.qd-dt-foot-btn.is-confirm { color: var(--color-accent-ink); background: var(--color-accent-bg); }
</style>
