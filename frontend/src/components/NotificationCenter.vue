<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, nextTick, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bell, BellOff, CheckCheck, Trash2, X } from '@lucide/vue'
import QdSearchBox from './QdSearchBox.vue'
import { Events } from '@wailsio/runtime'
import { unwrap } from '../utils/api'
import { useToast } from '../composables/useToast'
// 页面跳转统一复用 bridge 的 navigateTo / pendingTarget 深链，不再走组件自定义
// emit('navigate') 那条事件链：后者只能切页、带不了 refId，还得绕过 Sidebar 转发一次。
import { navigate, navigateTo, pendingOpenTodoId } from '../composables/bridge'
// 用注册表校验目标页确实存在（带 component），避免跳到一个没有内容页的 id 出现空白。
import { findContentPage } from '../pages/registry'
import {
  NotifyList, NotifyUnread, NotifyMarkRead, NotifyMarkAllRead, NotifyDelete, NotifyClear, NotifyKinds,
} from '../../bindings/quickdock/services/notify/notifyservice'
import { reportError } from '../utils/reportError'
// 通知条目的形状。刻意在本地声明而不是从 bindings 引：
// Wails 的模型生成只为「出现在方法签名里的具名类型」产出接口，经 ApiResult.Data
// 传回来的结构一律是 any；本文件夹里 LogFile / CrashFile 等也都是本地声明，
// 保持同一种做法，比手写一份"看起来像生成的"镜像类型更好维护。
interface NotifyItem {
  id: string
  kind: string
  level: string
  title: string
  body: string
  /** 结构化 i18n 文案（JSON：{title:[{key,args}|{text}], body:[...]}）；空 = 显示原文 */
  i18n?: string
  refType: string
  refId: string
  read: boolean
  createdTs: number
}

interface NotifyPart {
  text?: string
  key?: string
  args?: Record<string, unknown>
}
interface NotifyI18nDoc {
  title?: NotifyPart[]
  body?: NotifyPart[]
}

const { t } = useI18n()
const toast = useToast()
const emit = defineEmits<{
  // 保留 'navigate' 声明仅为兼容 Sidebar 现有的 @navigate 监听（本组件已不再触发它）：
  // 切页改走 bridge 的 navigateTo，好把 refId 一并挂到 pendingTarget 深链上。
  (e: 'navigate', page: string): void
  (e: 'open-settings', page: string): void
}>()

const open = ref(false)
const unread = ref(0)
const items = ref<NotifyItem[]>([])
// 三个筛选维度彼此独立、可叠加（AND）：类型 / 未读 / 关键字。
// 原先揉成一个互斥的单选 filter，「只看未读的监控通知」这类组合做不到。
const kindFilter = ref('all')
const unreadOnly = ref(false)
const search = ref('')
// 后端 NotifyKinds 给出的类型全集（含最近 200 条之外的历史类型），
// 用它动态生成类型标签，新增 kind 不必再改前端硬编码列表。
const backendKinds = ref<string[]>([])
const loading = ref(false)
// 拉取失败：与「真的没有通知」分开，失败时给出就地错误 + 重试
const loadFailed = ref(false)
/** 写操作防连点：markAll / clearAll / removeOne / 标已读共用一个闸，
    避免同一条通知被并发写、或清空与标记已读互相踩。 */
const busy = ref(false)

// 定位：面板挂在侧栏底部，从按钮右侧弹出。
// 用 fixed + 实时量按钮位置，而不是把它塞进侧栏 DOM——侧栏是 overflow:hidden，
// 面板一超出就被裁掉，而且侧栏可以折叠，宽度变化时面板会被挤成一列字。
const btnEl = ref<HTMLElement | null>(null)
const panelEl = ref<HTMLElement | null>(null)
const pos = ref({ left: 0, bottom: 0 })

function placePanel() {
  const el = btnEl.value
  if (!el) return
  const r = el.getBoundingClientRect()
  pos.value = {
    left: Math.round(r.right + 10),
    // 面板底部对齐按钮底部：通知条数变化只影响向上生长，不会顶到屏幕外
    bottom: Math.round(window.innerHeight - r.bottom),
  }
}

// 类型标签 = 后端统计的类型全集 ∪ 当前列表里出现过的类型，再补一个「全部」。
// 取并集是两边各补短板：NotifyKinds 只在打开面板时抓一次，之后 notify:new 新到的
// 类型由 items 即时补上；而 items 只留 200 条，更早出现过的类型由后端那侧补齐。
const kindOptions = computed(() => {
  const set = new Set<string>(backendKinds.value)
  for (const n of items.value) set.add(n.kind)
  set.delete('all')
  set.delete('unread')
  return ['all', ...[...set].sort()]
})

// 标签条数按当前列表本地算，不用 NotifyKinds 的返回快照：标记已读 / 删一条 /
// 清空都会即时改列表，本地 computed 能自动跟随；后端计数是打开那一刻的值，
// 留着会和眼前列表对不上。
function kindCount(k: string): number {
  if (k === 'all') return items.value.length
  return items.value.filter((n) => n.kind === k).length
}

// 把后端存的结构化文案按当前界面语言渲染出来：key 走字典、text 原样拼。
// 缺 key/解析失败/旧记录没有 i18n 时一律退回记录里的 title/body 原文。
function renderParts(fallback: string, parts: NotifyPart[] | undefined): string {
  if (!parts?.length) return fallback
  let out = ''
  for (const p of parts) {
    if (p && typeof p.key === 'string' && p.key) {
      out += t(p.key, (p.args || {}) as Record<string, unknown>)
    } else if (p && p.text != null) {
      out += String(p.text)
    }
  }
  return out || fallback
}

function parseI18n(n: NotifyItem): NotifyI18nDoc | null {
  if (!n.i18n) return null
  try {
    const doc = JSON.parse(n.i18n)
    return doc && typeof doc === 'object' ? (doc as NotifyI18nDoc) : null
  } catch {
    return null
  }
}

function notifyTitle(n: NotifyItem): string {
  return renderParts(n.title, parseI18n(n)?.title)
}

function notifyBody(n: NotifyItem): string {
  return renderParts(n.body, parseI18n(n)?.body)
}

const shown = computed(() => {
  const q = search.value.trim().toLowerCase()
  return items.value.filter((n) =>
    (kindFilter.value === 'all' || n.kind === kindFilter.value) &&
    (!unreadOnly.value || !n.read) &&
    (!q || notifyTitle(n).toLowerCase().includes(q) || notifyBody(n).toLowerCase().includes(q)),
  )
})

const emptyText = computed(() => {
  if (!items.value.length) return t('ncEmpty')
  if (unreadOnly.value && kindFilter.value === 'all' && !search.value.trim()) return t('ncEmptyUnread')
  return t('ncEmptyFiltered')
})

const hasUnread = computed(() => unread.value > 0)

async function load() {
  loading.value = true
  try {
    const [list, n] = await Promise.all([
      NotifyList(200, false),
      NotifyUnread(),
    ])
    items.value = unwrap<{ items: NotifyItem[] }>(list)?.items || []
    unread.value = unwrap<number>(n) || 0
    loadFailed.value = false
  } catch (e) {
    // 拉取失败不能渲染成「暂无通知」：标记失败、保留旧数据并提示原因。
    loadFailed.value = true
    reportError(e, 'notify.load')
  } finally {
    loading.value = false
  }
  // 类型全集单独取：它只是筛选标签的数据源，失败时降级到「由当前列表推导」，
  // 不能让一个辅助接口出错连累主列表加载。只取返回体的 key（计数见 kindCount）。
  try {
    const counts = unwrap<Record<string, number>>(await NotifyKinds()) || {}
    backendKinds.value = Object.keys(counts).filter((k) => k !== 'all' && k !== 'unread')
  } catch { /* 保留已有类型；kindOptions 会用 items 兜底 */ }
}

async function toggle() {
  if (open.value) { open.value = false; return }
  placePanel()
  open.value = true
  await load()
  await nextTick()
  placePanel()
}

function close() { open.value = false }

// 点击外部关闭。用 mousedown 而不是 click：
// 面板里的按钮在 click 阶段处理，若监听 click 会在同一次事件里先关面板、
// 按钮的 click 就永远收不到（Vue 的 @click 绑在元素上，DOM 已被移除）。
function onDocDown(e: MouseEvent) {
  if (!open.value) return
  const target = e.target as Node | null
  if (panelEl.value?.contains(target || document.body)) return
  if (btnEl.value?.contains(target || document.body)) return
  close()
}

// 相对时间：通知列表的价值在于「多久之前」，绝对时间戳反而要多读一遍才反应过来。
function relTime(ts: number): string {
  const diff = Date.now() - ts
  if (diff < 60_000) return t('ncJustNow')
  if (diff < 3_600_000) return t('ncMinutesAgo', { n: Math.floor(diff / 60_000) })
  if (diff < 86_400_000) return t('ncHoursAgo', { n: Math.floor(diff / 3_600_000) })
  return t('ncDaysAgo', { n: Math.floor(diff / 86_400_000) })
}

const kindLabel = (k: string) => {
  switch (k) {
    case 'monitor': return t('ncKindMonitor')
    case 'schedule': return t('ncKindSchedule')
    case 'todo': return t('ncKindTodo')
    case 'ai': return t('ncKindAi')
    case 'imap': return t('ncKindMail')
    default: return t('ncKindSystem')
  }
}

// kind → 目标页面 id。以 pages/registry.ts 里真实存在的内容页为准：
// 邮件(imap)的验证码卡片在总览页、没有独立「邮件页」，故落 dashboard；
// 提醒(todo)落待办页。值来自各业务写入 PushNotification 时传入的 kind。
const KIND_PAGE: Record<string, string> = {
  monitor: 'monitor',
  schedule: 'schedule',
  todo: 'todo',
  ai: 'ai',
  imap: 'dashboard',
  // 书签的「N 个网页内容有更新」：落到阅读页的书签 tab，由 BookmarkPage
  // 按 pendingTarget 切到「已变化」。（页面 id 是复数 bookmarks，不是 bookmark）
  bookmark: 'bookmarks',
}

type NavTarget = { page: string; target: string } | { settingsPage: string }

// 把一条通知解析成「去哪个页 + 定位哪个 id」。任一步不满足就返回 null，
// 调用方只标已读、不跳转——沿用它一贯的保守降级：硬跳一个不存在的页面
// 或空白详情页，比不跳更糟（用户会以为功能坏了）。
function resolveTarget(n: NotifyItem): NavTarget | null {
  // 设置页是模态框，不在页面注册表里，单独走原有的事件通道。
  if (n.refType.startsWith('settings:')) {
    const p = n.refType.slice(9).trim()
    return p ? { settingsPage: p } : null
  }
  // 优先按 kind 定页；kind 表没覆盖时兼容历史数据里的 page:xxx / 直接等于页 id 的 refType。
  let page = KIND_PAGE[n.kind] || ''
  if (!page) {
    const rt = n.refType
    page = rt.startsWith('page:') ? rt.slice(5) : rt
  }
  // 只认注册表中确实带 component 的内容页：ssh/dsh 这类窗口入口或拼错的 id
  // 会把内容区切到空白，findContentPage 正好把它们挡在外面。
  if (!page || !findContentPage(page)) return null
  // refId 为空（AI 的「回答已停止」等本就没有具体条目）时选择「不跳转」作为降级。
  // 条目已被删除的情况前端无从预知：navigateTo 只是把 id 挂到 pendingTarget，
  // 目标页 watch 按 id 找不到时静默忽略即可，不会抛错也不会落到空白详情页。
  const target = (n.refId || '').trim()
  if (!target) return null
  return { page, target }
}

async function activate(n: NotifyItem) {
  if (busy.value) return
  busy.value = true
  try {
    if (!n.read) {
      const before = unread.value
      unread.value = Math.max(0, before - 1)
      const decrement = before - unread.value // 本次真正扣掉的量（0 或 1）
      n.read = true
      try { unwrap(await NotifyMarkRead(n.id)) } catch (e) {
        // 只回滚本次扣掉的那一份：await 期间若有新通知抬高 unread，直接写回
        // before 会把并发新增的未读一起抹掉。
        n.read = false
        unread.value += decrement
        reportError(e, 'notify.markRead')
      }
    }
    close()
    const dest = resolveTarget(n)
    if (!dest) {
      // 没有可跳转的目标：条目已在上面标记已读，明确告诉用户，避免「点了没反应」。
      toast.success(t('ncNoTarget'))
      return
    }
    if ('settingsPage' in dest) { emit('open-settings', dest.settingsPage); return }
    // 待办页已有 pendingOpenTodoId 深链（滚动 + 高亮），复用它能真正落到那一条；
    // 其余页统一用 bridge 的 navigateTo 把 refId 挂到 pendingTarget，目标页 watch 取走。
    if (dest.page === 'todo') {
      pendingOpenTodoId.value = dest.target
      navigate('todo')
    } else {
      navigateTo(dest.page, dest.target)
    }
  } finally {
    busy.value = false
  }
}

async function markAll() {
  if (busy.value) return
  busy.value = true
  try {
    unwrap(await NotifyMarkAllRead())
    items.value = items.value.map((n) => ({ ...n, read: true }))
    unread.value = 0
  } catch (e) {
    reportError(e, 'notify.markAll')
  } finally {
    busy.value = false
  }
}

// 清空不可逆：走一次 toast.confirm，不再用「点两次」的组件内 armed 态。
async function clearAll() {
  if (busy.value) return
  if (!(await toast.confirm(t('ncClearConfirm')))) return
  busy.value = true
  try {
    unwrap(await NotifyClear())
    items.value = []
    unread.value = 0
  } catch (e) {
    reportError(e, 'notify.clearAll')
  } finally {
    busy.value = false
  }
}

async function removeOne(n: NotifyItem) {
  if (busy.value) return
  busy.value = true
  try {
    unwrap(await NotifyDelete(n.id))
    items.value = items.value.filter((x) => x.id !== n.id)
    if (!n.read) unread.value = Math.max(0, unread.value - 1)
  } catch (e) {
    reportError(e, 'notify.removeOne')
  } finally {
    busy.value = false
  }
}

// 新通知到达：后端每次写入都会发 notify:new，这里就地插入，
// 不等下一次轮询——否则「刚发生的事」要等十几秒才出现在铃铛上。
let offNew: (() => void) | null = null
onMounted(() => {
  offNew = Events.On('notify:new', (ev) => {
    const n = (ev?.data ?? ev) as NotifyItem
    if (!n || !n.id) return
    if (items.value.some((x) => x.id === n.id)) return
    items.value = [n, ...items.value].slice(0, 200)
    if (!n.read) unread.value += 1
  })
  void load()
  window.addEventListener('resize', placePanel)
  document.addEventListener('mousedown', onDocDown, true)
})

onUnmounted(() => {
  if (offNew) { offNew(); offNew = null }
  window.removeEventListener('resize', placePanel)
  document.removeEventListener('mousedown', onDocDown, true)
})

// 面板打开时锁住滚动位置无意义（面板自身滚动），但窗口缩放要重新贴合按钮
watch(open, (v) => { if (v) void nextTick(placePanel) })
</script>

<template>
  <div class="nc-root">
    <button
      ref="btnEl"
      class="nc-bell"
      :class="{ active: open }"
      :title="hasUnread ? t('ncBadgeTitle', { n: unread }) : t('ncTitle')"
      @click="toggle"
    >
      <Bell :size="16" />
      <span v-if="hasUnread" class="nc-badge">{{ unread > 99 ? '99+' : unread }}</span>
    </button>

    <Teleport to="body">
      <div
        v-if="open"
        ref="panelEl"
        class="nc-panel"
        :style="{ left: pos.left + 'px', bottom: pos.bottom + 'px' }"
      >
        <div class="nc-head">
          <span class="nc-head-title">{{ t('ncTitle') }}</span>
          <span v-if="hasUnread" class="nc-head-count">{{ unread }}</span>
          <div class="nc-head-actions">
            <button
              class="nc-icon-btn qd-icon-btn"
              :disabled="!hasUnread || busy"
              :title="t('ncMarkAll')"
              @click="markAll"
            >
              <CheckCheck :size="14" />
            </button>
            <button
              class="nc-icon-btn qd-icon-btn"
              :disabled="busy"
              :title="t('ncClear')"
              @click="clearAll"
            >
              <Trash2 :size="14" />
            </button>
            <button class="nc-icon-btn qd-icon-btn" :title="t('close')" @click="close">
              <X :size="14" />
            </button>
          </div>
        </div>

        <div class="nc-filters">
          <button
            v-for="k in kindOptions"
            :key="k"
            class="nc-chip"
            :class="{ on: kindFilter === k }"
            @click="kindFilter = k"
          >{{ k === 'all' ? t('ncAll') : kindLabel(k) }}<span v-if="kindCount(k)" class="nc-chip-count">{{ kindCount(k) }}</span></button>
          <!-- 未读是独立维度，与类型/搜索叠加，而不是与「全部 + 各类型」互斥 -->
          <span class="nc-sep" />
          <button
            class="nc-chip"
            :class="{ on: unreadOnly }"
            @click="unreadOnly = !unreadOnly"
          >{{ t('ncUnread') }}<span v-if="unread" class="nc-chip-count">{{ unread }}</span></button>
        </div>

        <QdSearchBox
          v-model="search"
          class="nc-searchbar"
          :clear-title="t('ncSearchClear')"
          :placeholder="t('ncSearch')"
        />

        <div class="nc-list">
          <!-- 拉取失败但还有旧数据时给个就地提示；列表整体为空时由下面的空态承载错误 + 重试。 -->
          <div v-if="loadFailed && shown.length" class="nc-load-error">
            <span>{{ t('loadFailed') }}</span>
            <button class="qd-btn qd-btn-sm" type="button" @click="load()">{{ t('retry') }}</button>
          </div>
          <!-- 行本身若也是 <button>，里面再放删除按钮就是嵌套交互元素（语义非法）。
               因此行改成 role=button 的 div，保留键盘激活；删除改成真正的 button，Tab 可达。 -->
          <div
            v-for="n in shown"
            :key="n.id"
            class="nc-item"
            :class="[`lv-${n.level}`, { unread: !n.read, busy }]"
            role="button"
            tabindex="0"
            @click="activate(n)"
            @keydown.enter.self="activate(n)"
            @keydown.space.self.prevent="activate(n)"
          >
            <span class="nc-item-bar" />
            <span class="nc-item-main">
              <span class="nc-item-top">
                <span class="nc-kind">{{ kindLabel(n.kind) }}</span>
                <span class="nc-time">{{ relTime(n.createdTs) }}</span>
                <span v-if="!n.read" class="nc-dot" />
              </span>
              <span class="nc-item-title">{{ notifyTitle(n) }}</span>
              <span v-if="notifyBody(n)" class="nc-item-body">{{ notifyBody(n) }}</span>
            </span>
            <button
              class="nc-del"
              type="button"
              :title="t('ncDelete')"
              :aria-label="t('ncDelete')"
              @click.stop="removeOne(n)"
            ><X :size="12" /></button>
          </div>

          <div v-if="!shown.length" class="nc-empty qd-empty">
            <BellOff :size="22" />
            <span>{{ loadFailed ? t('loadFailed') : emptyText }}</span>
            <button v-if="loadFailed" class="qd-btn qd-btn-sm" type="button" @click="load()">{{ t('retry') }}</button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
/* 铃铛按钮与侧栏的「设置」按钮同构：同样的高度与字形，
   两个入口并排时不至于一个粗一个细。 */
.nc-root { position: relative; flex: 0 0 auto; }
/* 只给图标、不放文字：footer 里已有「设置」与「收起」两个占位，
   再塞第三个带文字的按钮，210px 宽会被压成一排看不清的小字。
   未读数做角标压在图标右上角——这是各平台通知入口的通用形态，无需解释。 */
.nc-bell {
  position: relative;
  display: flex; align-items: center; justify-content: center;
  width: 28px; height: 28px; padding: 0;
  border: none; border-radius: var(--radius-md);
  background: transparent; color: var(--color-text-secondary);
  cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast);
}
.nc-bell:hover, .nc-bell.active { background: var(--color-bg-hover); color: var(--color-text-primary); }
.nc-bell:focus-visible { outline: 2px solid var(--color-border-focus); outline-offset: 1px; }

.nc-badge {
  position: absolute; top: -1px; right: -3px;
  min-width: 14px; height: 14px; padding: 0 3px;
  display: inline-flex; align-items: center; justify-content: center;
  border-radius: var(--radius-sm);
  /* 用主色而不是红色：红色留给真正的故障（监控宕机）。
     通知里大部分是「完成任务」，全用红色会和角标的语义脱节。 */
  background: var(--color-accent-fill);
  color: var(--color-accent-text);
  font-size: var(--text-2xs); font-weight: 600; line-height: 1;
  font-variant-numeric: tabular-nums;
  box-shadow: 0 0 0 1.5px var(--color-bg-secondary);
}

/* Teleport 到 body，scoped 的 data 属性会跟着走（Vue 会把 scope id 打在
   编译出的节点上），所以这里不需要 :deep 或全局类。 */
.nc-panel {
  position: fixed; z-index: var(--z-modal);
  width: 360px; max-height: 460px;
  display: flex; flex-direction: column;
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-md);
  overflow: hidden;
}

.nc-head {
  display: flex; align-items: center; gap: var(--space-3);
  padding: 10px 10px var(--space-4) 14px;
  border-bottom: 1px solid var(--color-border);
}
.nc-head-title { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); }
.nc-head-actions { display: flex; align-items: center; gap: var(--space-3); margin-left: auto; }
.nc-head-count {
  min-width: 17px; height: 17px; padding: 0 5px;
  display: inline-flex; align-items: center; justify-content: center;
  border-radius: var(--radius-md); background: var(--color-danger-bg); color: var(--color-danger-text);
  font-size: var(--text-2xs); font-weight: 600; font-variant-numeric: tabular-nums;
}
.nc-icon-btn {
  display: inline-flex; align-items: center; justify-content: center;
  width: 24px; height: 24px; padding: 0;
  border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-muted); cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast);
}
.nc-icon-btn:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.nc-icon-btn:disabled { color: var(--color-text-disabled); cursor: default; }

.nc-filters { display: flex; gap: var(--space-2); padding: var(--space-4) var(--space-5); flex-wrap: wrap; }
.nc-chip {
  height: 22px; padding: 0 9px;
  border: 1px solid var(--color-border); border-radius: var(--radius-lg);
  background: transparent; color: var(--color-text-muted);
  font-family: inherit; font-size: var(--text-xs); cursor: pointer;
  transition: all var(--transition-fast);
}
.nc-chip:hover { color: var(--color-text-primary); border-color: var(--color-accent-border); }
.nc-chip.on {
  background: var(--color-accent-bg); border-color: var(--color-accent-border);
  color: var(--color-accent-ink);
}
.nc-chip-count {
  margin-left: var(--space-2); font-size: var(--text-2xs); opacity: 0.72;
  font-variant-numeric: tabular-nums;
}
/* 未读与类型是两个独立维度，用竖线隔开，避免被读成同一组互斥单选项 */
.nc-sep { width: 1px; align-self: stretch; margin: var(--space-1) 3px; background: var(--color-border); }

/* 皮肤由 QdSearchBox 统一提供，这里只留外侧留白。 */
.nc-searchbar {
  margin: 0 var(--space-5) var(--space-4);
}

.nc-list { flex: 1; overflow-y: auto; padding: 0 var(--space-4) var(--space-4); }

.nc-item {
  position: relative;
  display: flex; align-items: stretch; gap: 0;
  width: 100%; padding: 9px var(--space-4) 9px var(--space-5); margin-bottom: var(--space-1);
  border: none; border-radius: var(--radius-sm);
  background: transparent; color: inherit; text-align: left; cursor: pointer;
  transition: background var(--transition-fast);
}
.nc-item:hover { background: var(--color-bg-hover); }
.nc-item:focus-visible { background: var(--color-bg-hover); outline: 1px solid var(--color-border-focus); outline-offset: -1px; }
.nc-item.busy { cursor: default; }
/* 未读用「左侧竖条 + 标题加重」，不用整行底色：
   整行变色时一屏 8 条全是未读，看着像全是错误。 */
.nc-item-bar {
  position: absolute; left: 3px; top: 10px; bottom: 10px;
  width: 2px; border-radius: var(--radius-xs); background: transparent;
}
.nc-item.unread .nc-item-bar { background: var(--color-accent); }
.nc-item.lv-error .nc-item-bar { background: var(--color-danger); }
.nc-item.lv-warn .nc-item-bar { background: var(--color-warning); }
.nc-item.lv-success .nc-item-bar { background: var(--color-success); }

.nc-item-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--space-1); }
.nc-item-top { display: flex; align-items: center; gap: var(--space-3); }
.nc-kind {
  font-size: var(--text-caption); padding: 0 5px; height: 15px; line-height: 15px;
  border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary); color: var(--color-text-caption);
}
.nc-time { font-size: var(--text-caption); color: var(--color-text-caption); font-variant-numeric: tabular-nums; }
.nc-dot {
  margin-left: auto; width: 6px; height: 6px; border-radius: 50%;
  background: var(--color-accent);
}
.nc-item-title {
  font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.45;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.nc-item.unread .nc-item-title { color: var(--color-text-primary); font-weight: 500; }
.nc-item-body {
  font-size: var(--text-caption); color: var(--color-text-caption); line-height: 1.5;
  display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical;
  overflow: hidden; white-space: pre-wrap;
}

.nc-del {
  flex-shrink: 0; align-self: center;
  display: inline-flex; align-items: center; justify-content: center;
  width: 20px; height: 20px; padding: 0; border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-muted); font-family: inherit;
  opacity: 0; cursor: pointer;
  transition: opacity var(--transition-fast), color var(--transition-fast);
}
/* 键盘可达：hover 才显示会让 Tab 聚焦到一个看不见的按钮。 */
.nc-item:hover .nc-del,
.nc-del:focus-visible { opacity: 1; }
.nc-del:hover,
.nc-del:focus-visible { color: var(--color-danger-text); background: var(--color-danger-bg); }

.nc-load-error {
  display: flex; align-items: center; justify-content: space-between; gap: var(--space-3);
  margin-bottom: var(--space-2); padding: var(--space-2) var(--space-3);
  border: 1px solid var(--color-danger-border); border-radius: var(--radius-sm);
  background: var(--color-danger-bg); color: var(--color-danger-ink);
  font-size: var(--text-xs);
}

.nc-empty {
  display: flex; flex-direction: column; align-items: center; gap: var(--space-4);
  padding: 44px 0; color: var(--color-text-muted); font-size: var(--text-sm);
}
</style>
