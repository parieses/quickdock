<script setup lang="ts">
/**
 * 组件中心（P1：小组件页签）
 *
 * 总览页头的「添加组件」入口打开这里。元数据只读 pages/dashboard/widgetMeta.ts，
 * 添加/显示直接落回 dashPrefs（app_state KV），与卡片设置浮层实时同步。
 *
 * 每张卡片是一组「尺寸轮播预览」：
 * - 预览块按当前尺寸档等比伸缩（宽高连续过渡，小方块 → 中扁块 → 大宽块），
 *   蓝色卡片底 + 居中紫色渐变图标带，直观反映上墙后占格；
 * - 鼠标在舞台四角移动时，预览块跟随指针做平滑 3D 倾斜（圆角固定）+ 高光扫过；
 * - 下方圆点对应可选尺寸档；鼠标滚轮 / 左右滑动 / 箭头 / 圆点都能切换，带动画；
 * - 点「添加」直接以当前预览的尺寸上墙。
 */
import { computed, onBeforeUnmount, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Activity, AlarmClock, Calculator, CalendarDays, ChevronLeft, ChevronRight, CircleDot, Clock, CloudSun, Cpu,
  Feather, Flag, Bookmark, Flame, FolderGit2, Gauge, Globe, Heart, History, Layers, ListTodo, Mail, Network,
  NotebookPen, Plug, Quote, Server, Sparkles, SquareCheckBig, Sun, Target, Terminal, Timer, Languages, TrendingUp, Utensils, Zap,
} from '@lucide/vue'
import QdModal from '../QdModal.vue'
import QdSearchBox from '../QdSearchBox.vue'
import { dashPrefs, type DashCardId, type WidgetSize } from '../../composables/useDashPrefs'
import { useToast } from '../../composables/useToast'
import { WIDGET_META, type WidgetCategory, type WidgetIcon, type WidgetMeta } from '../../pages/dashboard/widgetMeta'
import MuyuArt from './MuyuArt.vue'

const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean]; added: [id: string] }>()

const { t } = useI18n()
const toast = useToast()

const ICONS: Record<WidgetIcon, Component> = {
  CloudSun, ListTodo, Activity, Clock, Globe, History, Layers,
  SquareCheckBig, Terminal, Mail, Plug, Server, FolderGit2, Sparkles,
  TrendingUp, NotebookPen, CalendarDays, Flag, Utensils, Calculator,
  Heart, Target, CircleDot, Quote, Feather, Flame, Sun, Gauge,
  AlarmClock, Network, Cpu, Bookmark, Zap, Timer, Languages,
}

type CatKey = 'all' | WidgetCategory
const CAT_TABS: CatKey[] = ['all', 'efficiency', 'info', 'dev', 'life']
const CAT_LABEL: Record<CatKey, string> = {
  all: 'widgetCatAll',
  efficiency: 'widgetCatEfficiency',
  info: 'widgetCatInfo',
  dev: 'widgetCatDev',
  life: 'widgetCatLife',
}
/** 预览图标块配色：蓝色卡片底 + 居中彩色渐变图标带（插画色，深浅主题保持一致） */
const CAT_TILE: Record<WidgetCategory, { face: string; band: string }> = {
  efficiency: {
    face: 'linear-gradient(135deg, #4a90f5 0%, #5a7ef0 100%)',
    band: 'linear-gradient(135deg, #5b7bf0 0%, #7b4ce3 100%)',
  },
  info: {
    face: 'linear-gradient(135deg, #3aa8dd 0%, #4a8df5 100%)',
    band: 'linear-gradient(135deg, #4a8df5 0%, #6654e6 100%)',
  },
  dev: {
    face: 'linear-gradient(135deg, #4a90f5 0%, #44bfd8 100%)',
    band: 'linear-gradient(135deg, #4a90f5 0%, #6150e4 100%)',
  },
  life: {
    face: 'linear-gradient(135deg, #f5a45c 0%, #ef7a68 100%)',
    band: 'linear-gradient(135deg, #ef7a68 0%, #d8508b 100%)',
  },
}

const q = ref('')
const cat = ref<CatKey>('all')
/** 每张卡当前预览的尺寸档下标 */
const previewIdx = ref<Record<string, number>>({})
/** 切换方向：1 下一档 / -1 上一档，决定过渡动画方向 */
const slideDir = ref<Record<string, number>>({})
/** 每张卡舞台 DOM：直接写入 CSS 变量，避免逐帧触发 Vue 重渲染 */
const stageEls = new Map<string, HTMLElement>()
interface TiltState {
  tid: string
  tile: HTMLElement | null
  rx: number; ry: number; rz: number; sc: number; mx: number; my: number
  tx: number; ty: number; tz: number; tsc: number; tmx: number; tmy: number
  raf: number
}
const tilts = new Map<string, TiltState>()
const lastWheel = new Map<string, number>()
let swipeStart: { id: string; x: number } | null = null

function bindStage(id: string, el: unknown) {
  if (el) stageEls.set(id, el as HTMLElement)
  else {
    stageEls.delete(id)
    const s = tilts.get(id)
    if (s) s.tile = null
  }
}
function tiltOf(id: string): TiltState {
  let s = tilts.get(id)
  if (!s) {
    s = { tid: id, tile: null, rx: 0, ry: 0, rz: 0, sc: 1, mx: 50, my: 50, tx: 0, ty: 0, tz: 0, tsc: 1, tmx: 50, tmy: 50, raf: 0 }
    tilts.set(id, s)
  }
  return s
}
function applyTilt(s: TiltState) {
  const tile = s.tile || stageEls.get(s.tid)?.querySelector<HTMLElement>('.wc-tile')
  if (!tile) return
  s.tile = tile
  tile.style.setProperty('--rx', `${s.rx.toFixed(2)}deg`)
  tile.style.setProperty('--ry', `${s.ry.toFixed(2)}deg`)
  tile.style.setProperty('--rz', `${s.rz.toFixed(2)}deg`)
  tile.style.setProperty('--sc', s.sc.toFixed(3))
  tile.style.setProperty('--mx', `${s.mx.toFixed(1)}%`)
  tile.style.setProperty('--my', `${s.my.toFixed(1)}%`)
}
/** 逐帧阻尼插值：指针移动时连续跟随，无 CSS transition 追帧的生硬感 */
function animateTilt(id: string) {
  const s = tiltOf(id)
  if (s.raf) return
  const tick = () => {
    const k = 0.16
    s.rx += (s.tx - s.rx) * k
    s.ry += (s.ty - s.ry) * k
    s.rz += (s.tz - s.rz) * k
    s.sc += (s.tsc - s.sc) * k
    s.mx += (s.tmx - s.mx) * k
    s.my += (s.tmy - s.my) * k
    const settled =
      Math.abs(s.tx - s.rx) < 0.02 && Math.abs(s.ty - s.ry) < 0.02 &&
      Math.abs(s.tz - s.rz) < 0.02 && Math.abs(s.tsc - s.sc) < 0.001 &&
      Math.abs(s.tmx - s.mx) < 0.1 && Math.abs(s.tmy - s.my) < 0.1
    if (settled) {
      s.rx = s.tx; s.ry = s.ty; s.rz = s.tz; s.sc = s.tsc
      s.mx = s.tmx; s.my = s.tmy
      applyTilt(s)
      s.raf = 0
      return
    }
    applyTilt(s)
    s.raf = requestAnimationFrame(tick)
  }
  s.raf = requestAnimationFrame(tick)
}

watch(() => props.modelValue, (open) => {
  if (open) {
    q.value = ''
    cat.value = 'all'
    previewIdx.value = {}
    slideDir.value = {}
    lastWheel.clear()
    for (const s of tilts.values()) if (s.raf) cancelAnimationFrame(s.raf)
    tilts.clear()
    stageEls.clear()
  }
})
onBeforeUnmount(() => {
  for (const s of tilts.values()) if (s.raf) cancelAnimationFrame(s.raf)
  tilts.clear()
  stageEls.clear()
})

const filtered = computed<WidgetMeta[]>(() => {
  const kw = q.value.trim().toLowerCase()
  return WIDGET_META.filter((m) => {
    if (cat.value !== 'all' && m.category !== cat.value) return false
    if (!kw) return true
    return t(m.titleKey).toLowerCase().includes(kw) || t(m.descKey).toLowerCase().includes(kw)
  })
})

function isAdded(id: string): boolean {
  // 自定义快捷方式是「模板」而非单张卡：永远显示「添加」，每点一次生成一个新实例
  if (id === 'shortcut') return false
  return dashPrefs.visibleCards.value.includes(id as DashCardId)
}

/** 尺寸档相对默认档的标签（默认 / 加宽 / 加高 …），与卡片设置浮层同一口径 */
function sizeLabel(m: WidgetMeta, sz: WidgetSize): string {
  const def = m.sizes[0] || [m.w, m.h]
  const dw = sz[0] - def[0]
  const dh = sz[1] - def[1]
  if (!dw && !dh) return t('dashwSizeDefault')
  if (dw > 0 && dh > 0) return t('dashwSizeBigger')
  if (dw > 0 && dh === 0) return t('dashwSizeWide')
  if (dw === 0 && dh > 0) return t('dashwSizeTall')
  if (dw > 0 && dh < 0) return t('dashwSizeWideLow')
  if (dw < 0 && dh === 0) return t('dashwSizeCompact')
  if (dw === 0 && dh < 0) return t('dashwSizeShort')
  if (dw < 0 && dh > 0) return t('dashwSizeHalfTall')
  return t('dashwSizeCompact')
}

function previewOf(m: WidgetMeta): number {
  const i = previewIdx.value[m.id] ?? 0
  return Math.min(i, m.sizes.length - 1)
}
function sizeOf(m: WidgetMeta): WidgetSize {
  return m.sizes[previewOf(m)] || [m.w, m.h]
}
function setPreview(m: WidgetMeta, idx: number, dir = 1) {
  if (idx < 0 || idx >= m.sizes.length || idx === previewOf(m)) return
  slideDir.value = { ...slideDir.value, [m.id]: dir }
  previewIdx.value = { ...previewIdx.value, [m.id]: idx }
}
function stepPreview(m: WidgetMeta, dir: number) {
  const n = m.sizes.length
  if (n <= 1) return
  setPreview(m, (previewOf(m) + dir + n) % n, dir)
}
function onWheel(m: WidgetMeta, e: WheelEvent) {
  if (m.sizes.length <= 1) return
  const delta = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY
  if (Math.abs(delta) < 8) return
  const now = Date.now()
  if (now - (lastWheel.get(m.id) ?? 0) < 240) return
  lastWheel.set(m.id, now)
  e.preventDefault()
  stepPreview(m, delta > 0 ? 1 : -1)
}
function onPointerDown(m: WidgetMeta, e: PointerEvent) {
  if (m.sizes.length <= 1) return
  swipeStart = { id: m.id, x: e.clientX }
}
function onPointerUp(m: WidgetMeta, e: PointerEvent) {
  if (!swipeStart || swipeStart.id !== m.id) return
  const dx = e.clientX - swipeStart.x
  swipeStart = null
  if (Math.abs(dx) > 28) stepPreview(m, dx < 0 ? 1 : -1)
}

/** 鼠标在舞台四角移动：整块卡片做平滑 3D 倾斜（圆角固定）+ 高光跟随 */
function onStageMove(m: WidgetMeta, e: PointerEvent) {
  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const nx = Math.max(-1, Math.min(1, ((e.clientX - rect.left) / rect.width) * 2 - 1))
  const ny = Math.max(-1, Math.min(1, ((e.clientY - rect.top) / rect.height) * 2 - 1))
  const s = tiltOf(m.id)
  s.tx = -ny * 14
  s.ty = nx * 14
  s.tz = nx * 2
  s.tsc = 1.03
  s.tmx = (nx + 1) * 50
  s.tmy = (ny + 1) * 50
  animateTilt(m.id)
}
function onStageLeave(m: WidgetMeta) {
  const s = tiltOf(m.id)
  s.tx = 0; s.ty = 0; s.tz = 0; s.tsc = 1; s.tmx = 50; s.tmy = 50
  animateTilt(m.id)
}

/** 预览块按真实卡片比例伸缩（格宽 34px、间距 4px），1×1 保底 56×56 方片 */
function tileStyle(m: WidgetMeta, sz: WidgetSize): Record<string, string> {
  const w = Math.max(56, Math.min(Math.max(sz[0], 1), 6) * 34 - 4)
  const h = Math.max(56, Math.min(Math.max(sz[1], 1), 3) * 34 - 4)
  return {
    width: `${w}px`,
    height: `${h}px`,
    '--tile-face': CAT_TILE[m.category].face,
    '--tile-band': CAT_TILE[m.category].band,
  }
}

function confirmAdd(m: WidgetMeta, sz: WidgetSize) {
  const id = m.id as DashCardId
  if (m.id === 'shortcut') {
    const sid = dashPrefs.addShortcut()
    if (!sid) { toast.error(t('widgetShortcutLimit')); return }
    toast.success(t('widgetAddedToast', { name: t(m.titleKey) }))
    emit('added', 'shortcut:' + sid)
    return
  }
  if (isAdded(id)) return
  dashPrefs.showCard(id)
  if (sz[0] !== m.w || sz[1] !== m.h) dashPrefs.setWidgetSize(id, sz[0], sz[1])
  toast.success(t('widgetAddedToast', { name: t(m.titleKey) }))
  emit('added', id)
}

function removeWidget(m: WidgetMeta) {
  const id = m.id as DashCardId
  if (!isAdded(id)) return
  if (!dashPrefs.hideCard(id)) {
    toast.error(t('dashCardKeepOne'))
    return
  }
  toast.success(t('widgetHiddenToast', { name: t(m.titleKey) }))
}
</script>

<template>
  <QdModal
    :model-value="props.modelValue"
    :title="t('widgetCenterTitle')"
    width="min(900px, 94vw)"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <div class="wc">
      <div class="wc-tools">
        <QdSearchBox
          v-model="q"
          class="wc-search"
          :placeholder="t('widgetCenterSearch')"
        />
        <div class="wc-cats" role="tablist" :aria-label="t('widgetCenterCategories')">
          <button
            v-for="c in CAT_TABS"
            :key="c"
            type="button"
            role="tab"
            :aria-selected="cat === c"
            :class="['wc-cat', { active: cat === c }]"
            @click="cat = c"
          >{{ t(CAT_LABEL[c]) }}</button>
        </div>
      </div>

      <div v-if="filtered.length" class="wc-grid">
        <article v-for="m in filtered" :key="m.id" class="wc-card">
          <div class="wc-head">
            <div class="wc-name-row">
              <span class="wc-name">{{ t(m.titleKey) }}</span>
              <span class="wc-tag">{{ t(CAT_LABEL[m.category]) }}</span>
            </div>
            <p class="wc-desc">{{ t(m.descKey) }}</p>
          </div>

          <div
            :ref="(el) => bindStage(m.id, el)"
            class="wc-stage"
            :class="{ 'is-static': m.sizes.length <= 1 }"
            @wheel="onWheel(m, $event)"
            @pointerdown="onPointerDown(m, $event)"
            @pointerup="onPointerUp(m, $event)"
            @pointermove="onStageMove(m, $event)"
            @pointerleave="onStageLeave(m)"
          >
            <button
              v-if="m.sizes.length > 1"
              type="button"
              class="wc-arrow left"
              :aria-label="t('dashwSizeCompact')"
              @click.stop="stepPreview(m, -1)"
            ><ChevronLeft :size="15" /></button>

            <div
              class="wc-tile"
              :style="tileStyle(m, sizeOf(m))"
              aria-hidden="true"
            >
              <div class="wc-tile-face">
                <span class="wc-tile-band" />
              </div>
              <span class="wc-tile-plus">+</span>
              <Transition :name="(slideDir[m.id] ?? 1) > 0 ? 'wc-next' : 'wc-prev'" mode="out-in">
                <div v-if="m.id === 'muyu'" :key="previewOf(m)" class="wc-tile-art">
                  <MuyuArt />
                </div>
                <component
                  v-else
                  :is="ICONS[m.icon]"
                  :key="previewOf(m)"
                  :size="26"
                  class="wc-tile-ic"
                />
              </Transition>
            </div>

            <button
              v-if="m.sizes.length > 1"
              type="button"
              class="wc-arrow right"
              :aria-label="t('dashwSizeBigger')"
              @click.stop="stepPreview(m, 1)"
            ><ChevronRight :size="15" /></button>
          </div>

          <div class="wc-dots" :aria-label="t('dashwCardSize')">
            <button
              v-for="(sz, i) in m.sizes"
              :key="sz[0] + 'x' + sz[1]"
              type="button"
              class="wc-dot"
              :class="{ on: i === previewOf(m) }"
              :title="`${sz[0]}×${sz[1]} · ${sizeLabel(m, sz)}`"
              @click="setPreview(m, i, i > previewOf(m) ? 1 : -1)"
            />
          </div>

          <div class="wc-foot">
            <span class="wc-size-caption">{{ sizeOf(m)[0] }}×{{ sizeOf(m)[1] }} · {{ sizeLabel(m, sizeOf(m)) }}</span>
            <button v-if="isAdded(m.id)" type="button" class="qd-btn" @click="removeWidget(m)">
              {{ t('widgetHide') }}
            </button>
            <button v-else type="button" class="qd-btn qd-btn-primary" @click="confirmAdd(m, sizeOf(m))">
              {{ t('widgetAdd') }}
            </button>
          </div>
        </article>
      </div>
      <div v-else class="wc-empty">{{ t('widgetCenterEmpty') }}</div>

      <p class="wc-hint">{{ t('widgetCenterHint') }}</p>
    </div>
  </QdModal>
</template>

<style scoped>
.wc {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.wc-tools {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-wrap: wrap;
}
.wc-search {
  flex: 1 1 220px;
  min-width: 180px;
}
.wc-cats {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}
.wc-cat {
  height: 28px;
  padding: 0 var(--space-4);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-sm);
  font-family: inherit;
  cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast);
}
.wc-cat:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.wc-cat.active {
  background: var(--color-accent-bg);
  border-color: var(--color-accent-border);
  color: var(--color-accent-ink);
}
.wc-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-4);
  align-content: start;
  max-height: min(540px, 62vh);
  overflow-y: auto;
  padding-right: 2px;
}
.wc-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-bg-primary);
  transition: border-color var(--transition-fast), box-shadow var(--transition-fast);
}
.wc-card:hover {
  border-color: var(--color-accent-border);
  box-shadow: 0 6px 20px var(--dash-shadow-card);
}
.wc-head { display: flex; flex-direction: column; gap: 3px; }
.wc-name-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}
.wc-name {
  font-size: var(--text-md);
  font-weight: 600;
  color: var(--color-text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.wc-tag {
  flex: none;
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary);
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  line-height: 18px;
}
.wc-desc {
  margin: 0;
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--color-text-secondary);
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
}

/* 尺寸轮播舞台 */
.wc-stage {
  position: relative;
  height: 142px;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--radius-md);
  background: radial-gradient(ellipse at center, var(--color-bg-tertiary), var(--color-bg-secondary));
  overflow: hidden;
  user-select: none;
  touch-action: pan-y;
}
.wc-stage:not(.is-static) { cursor: grab; }
.wc-stage:not(.is-static):active { cursor: grabbing; }

.wc-tile {
  --rx: 0deg;
  --ry: 0deg;
  --rz: 0deg;
  --sc: 1;
  --mx: 50%;
  --my: 50%;
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: 14px;
  color: #fff;
  box-shadow: 0 10px 24px rgba(31, 38, 66, .26), inset 0 1px 0 rgba(255, 255, 255, .3);
  /* transform 由 rAF 阻尼插值逐帧更新，不加 transition，避免追帧卡顿 */
  transform: perspective(520px) rotateX(var(--rx)) rotateY(var(--ry)) rotateZ(var(--rz)) scale(var(--sc));
  transform-style: preserve-3d;
  will-change: transform, width, height;
  transition:
    width .42s cubic-bezier(.34, 1.25, .64, 1),
    height .42s cubic-bezier(.34, 1.25, .64, 1);
}
.wc-tile-face {
  position: absolute;
  inset: 0;
  border-radius: inherit;
  overflow: hidden;
  background: var(--tile-face);
}
/* 居中渐变带：小方块时铺满整块，尺寸变大后两侧露出蓝色卡片底 */
.wc-tile-band {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 50%;
  width: 56px;
  transform: translateX(-50%);
  background: var(--tile-band);
}
.wc-tile-face::after {
  content: '';
  position: absolute;
  inset: 0;
  background: radial-gradient(circle at var(--mx) var(--my), rgba(255, 255, 255, .32), transparent 58%);
  opacity: 0;
  transition: opacity .25s ease;
  pointer-events: none;
}
.wc-stage:hover .wc-tile-face::after { opacity: 1; }
.wc-tile-ic {
  position: relative;
  z-index: 1;
  filter: drop-shadow(0 2px 5px rgba(20, 24, 52, .28));
}
/* 木鱼用手绘 SVG，垫白色圆角小卡，接近组件中心插画预览 */
.wc-tile-art {
  position: relative;
  z-index: 1;
  width: 68%;
  max-width: 78px;
  aspect-ratio: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 6px;
  border-radius: 12px;
  background: #fff;
  box-shadow: 0 4px 14px rgba(20, 24, 52, .22);
}
.wc-tile-art :deep(svg) { width: 100%; height: 100%; display: block; filter: none; }
.wc-tile-plus {
  position: absolute;
  top: -7px;
  left: -7px;
  z-index: 2;
  width: 20px;
  height: 20px;
  border-radius: 50%;
  background: var(--color-success);
  color: #fff;
  font-size: 14px;
  font-weight: 700;
  line-height: 20px;
  text-align: center;
  box-shadow: 0 2px 6px rgba(0, 0, 0, .24);
}
.wc-arrow {
  position: absolute;
  top: 50%;
  z-index: 3;
  width: 28px;
  height: 28px;
  margin-top: -14px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--color-border-light);
  border-radius: 50%;
  background: var(--color-bg-hover);
  color: var(--color-text-secondary);
  opacity: .8;
  cursor: pointer;
  transition: opacity var(--transition-fast), transform var(--transition-fast), background-color var(--transition-fast);
}
.wc-arrow.left { left: 10px; }
.wc-arrow.right { right: 10px; }
.wc-stage:hover .wc-arrow { opacity: 1; }
.wc-arrow:hover { background: var(--color-accent-bg); color: var(--color-accent-ink); transform: scale(1.1); }

/* 下方圆点 = 尺寸档指示器 */
.wc-dots {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  min-height: 12px;
}
.wc-dot {
  width: 6px;
  height: 6px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-full);
  background: var(--color-text-disabled);
  opacity: .45;
  cursor: pointer;
  transition: width .22s ease, height .22s ease, opacity .22s ease, background-color .22s ease, transform .22s ease;
}
.wc-dot:hover { opacity: .85; }
.wc-dot.on {
  width: 8px;
  height: 8px;
  opacity: 1;
  background: var(--color-text-primary);
  box-shadow: 0 0 0 3px var(--color-accent-bg);
}

.wc-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  margin-top: auto;
}
.wc-size-caption {
  font-size: var(--text-xs);
  color: var(--color-text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 尺寸切换时图标微滑入，外层预览块本身则连续缩放 */
.wc-next-enter-active, .wc-next-leave-active,
.wc-prev-enter-active, .wc-prev-leave-active {
  transition: transform .24s cubic-bezier(.34, 1.25, .64, 1), opacity .2s ease;
}
.wc-next-enter-from { opacity: 0; transform: translateX(18px) scale(.8); }
.wc-next-leave-to { opacity: 0; transform: translateX(-18px) scale(.8); }
.wc-prev-enter-from { opacity: 0; transform: translateX(-18px) scale(.8); }
.wc-prev-leave-to { opacity: 0; transform: translateX(18px) scale(.8); }

.wc-empty {
  padding: var(--space-7) 0;
  text-align: center;
  color: var(--color-text-muted);
  font-size: var(--text-sm);
}
.wc-hint {
  margin: 0;
  padding-top: var(--space-3);
  border-top: 1px solid var(--color-border);
  font-size: var(--text-xs);
  color: var(--color-text-muted);
}
@media (max-width: 640px) {
  .wc-grid { grid-template-columns: 1fr; }
}
</style>
