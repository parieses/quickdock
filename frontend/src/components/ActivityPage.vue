<script setup lang="ts">
import PageHeader from './PageHeader.vue'
import { ref, computed, onMounted, inject, type Component } from 'vue'
import { usePollScheduler } from '../composables/usePollScheduler'
import { useI18n } from 'vue-i18n'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import {
  ListActivity, ClearActivity, ClearActivityWhere, GetActivityDistribution, GetDormantItems,
} from '../../bindings/quickdock/services/appservice'
import { GetTopUsage, ClearUsage } from '../../bindings/quickdock/services/frecency/frecencyservice'
import {
  Activity, FolderKanban, Server, Puzzle, AlarmClock, ListChecks, RefreshCw, Trash2, RotateCcw,
} from '@lucide/vue'
import type { ToastAPI } from '../types'

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')

// embedded：嵌在设置面板里（唯一用法）。
//
// 这个页面原本是侧边栏的一级导航，后来判断「不常用」移入设置 —— 页内大标题
// 与设置左侧菜单项重复，整页背景与设置内容区也不一致。embedded 只做两件事：
// 收掉重复标题、把内边距与背景让给外层容器，数据逻辑一行不动。
// 留这个 prop 而不是把样式写死在设置里：组件样式是 scoped 的，
// 让外层用 :deep 覆盖比在这里声明一次意图更难维护。
const props = withDefaults(defineProps<{ embedded?: boolean }>(), { embedded: false })

// FrecencyEntry 与后端 db.FrecencyEntry 同形（小写 tag，别按 PascalCase 写，
// JS 大小写敏感，字段名错一个就是整列空白）。
interface FrecencyEntry {
  key: string
  type: string
  label: string
  description: string
  input: string
  count: number
  lastUsed: number // Unix 毫秒
}

// ActivityRow 与后端 db.Activity 同形。
interface ActivityRow {
  id: string
  kind: string
  refId: string
  text: string
  // source：这条动作是谁触发的。ui=用户自己点（含快捷键），mcp=AI 通过 MCP 工具调用。
  // 老库升级上来的历史记录统一是 ui（当时没有来源信息）。
  source: string
  createdAt: string
  createdTs: number // Unix 毫秒
}

// 活跃分布：后端用相邻事件间隔估算，不是真实停留时长。
interface ActivityBucketRow {
  kind: string
  ms: number
  events: number
}
interface DistributionRow {
  days: number
  buckets: ActivityBucketRow[]
  totalMs: number
  events: number
  enough: boolean
}
// 沉寂条目：与书签页「从未打开」的 stale 互斥，这里是「用过但久未用」。
interface DormantRow {
  id: string
  name: string
  value: string
  lastUsedTs: number
  usageCount: number
}

const topUsed = ref<FrecencyEntry[]>([])
const timeline = ref<ActivityRow[]>([])
const distribution = ref<DistributionRow | null>(null)
const dormant = ref<DormantRow[]>([])
const loading = ref(false)
const error = ref('')

// 洞察口径固定：分布看近 7 天（活动表只留最近 800 条，再长没意义），
// 沉寂看 90 天没再打开的网页条目（与书签页 stale 的 30 天口径错开，互不重复）。
const DISTRIBUTION_DAYS = 7
const DORMANT_DAYS = 90

// ---- 筛选：来源（kind）+ 时间范围 ----
// 两条都只作用于「已加载的最近 500 条」：activity 有自动裁剪上限，
// 全量拉取没有意义，500 条足够覆盖任何人工筛选场景。
const ACTIVITY_LOAD_LIMIT = 500

const KIND_FILTERS: { value: string; labelKey: string }[] = [
  { value: '', labelKey: 'activityFilterAll' },
  { value: 'item', labelKey: 'activityFilterItem' },
  { value: 'ssh', labelKey: 'activityFilterSsh' },
  { value: 'ssh_batch', labelKey: 'activityFilterSshBatch' },
  { value: 'plugin', labelKey: 'activityFilterPlugin' },
  { value: 'schedule', labelKey: 'activityFilterSchedule' },
]
const kindFilter = ref('')

const TIME_FILTERS = [
  { value: 'today', labelKey: 'activityTimeToday', ms: 0 },
  { value: '7d', labelKey: 'activityTime7d', ms: 7 * 86400_000 },
  { value: 'all', labelKey: 'activityTimeAll', ms: 0 },
]
const timeFilter = ref('all')

// 「今天」按本地天零点起算：Unix 毫秒直接减 86400000 会得到「24 小时前」，
// 下午打开页面时把昨天下午的记录也算成「今天」。
function todayStartMs(): number {
  const d = new Date()
  d.setHours(0, 0, 0, 0)
  return d.getTime()
}

const timeSinceMs = computed(() => {
  const f = TIME_FILTERS.find(x => x.value === timeFilter.value)
  if (!f || f.value === 'all') return 0
  if (f.value === 'today') return todayStartMs()
  return Date.now() - f.ms
})

const filterActive = computed(() => kindFilter.value !== '' || timeSinceMs.value > 0)

const visibleTimeline = computed(() => {
  const since = timeSinceMs.value
  return timeline.value.filter(a =>
    (!kindFilter.value || a.kind === kindFilter.value) &&
    (!since || a.createdTs >= since))
})

// now 每分钟推进一次：相对时间（「3 分钟前」）不靠定时器刷新的话，
// 页面开着不动，显示就会一直停在打开那一刻。
const now = ref(Date.now())
// 走统一调度器：窗口隐藏时暂停、切回前台立刻补一拍，卸载自动清理。
const nowTicker = usePollScheduler(() => { now.value = Date.now() }, { interval: 60_000 })

const KIND_ICON: Record<string, Component> = {
  item: FolderKanban,
  ssh: Server,
  plugin: Puzzle,
  schedule: AlarmClock,
  // 批量执行与单机连接用不同图标：同一台机器「连上去」和「往里推命令」
  // 在时间线上是两件事，图标一样会让人以为重复记了两条。
  ssh_batch: ListChecks,
}

const KIND_VERB: Record<string, string> = {
  item: 'activityKindItem',
  ssh: 'activityKindSsh',
  plugin: 'activityKindPlugin',
  schedule: 'activityKindSchedule',
  ssh_batch: 'activityKindSshBatch',
}

/** 超过一周直接给日期：「400 天前」没法读，摘要是哪天发生的才是用户要的信息。
 *  今年省略年份，跨年才带 YYYY。 */
function absDate(ts: number): string {
  const d = new Date(ts)
  const pad = (n: number) => String(n).padStart(2, '0')
  const md = `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
  return d.getFullYear() === new Date(now.value).getFullYear() ? md : `${d.getFullYear()}-${md}`
}

function ago(ts: number): string {
  if (!ts) return ''
  const diff = now.value - ts
  if (diff < 60_000) return t('activityJustNow')
  if (diff < 3_600_000) return t('activityMinAgo', { n: Math.floor(diff / 60_000) })
  if (diff < 86_400_000) return t('activityHourAgo', { n: Math.floor(diff / 3_600_000) })
  const day = Math.floor(diff / 86_400_000)
  if (day <= 7) return t('activityDayAgo', { n: day })
  return absDate(ts)
}

function verb(kind: string): string {
  const key = KIND_VERB[kind]
  return key ? t(key) : kind
}

// 毫秒 → 分钟/小时文案。分布段的时长是估算值，取整到分钟避免假精度。
function duration(ms: number): string {
  const min = Math.round(ms / 60_000)
  if (min < 1) return t('activityDurLtMin')
  if (min < 60) return t('activityDurMin', { n: min })
  return t('activityDurHour', { n: Math.round(min / 6) / 10 })
}

// 单类占比（0-100）。总时长为 0 时后端不会给桶，这里仍兜底防除零。
function pct(ms: number): number {
  const total = distribution.value?.totalMs || 0
  return total > 0 ? Math.round((ms / total) * 100) : 0
}

// 来源标签：两种都标出来，不靠「有没有标签」暗示。
// AI 的动作与自己的动作写在同一张表、同一种措辞里，只给 AI 打标时，
// 用户看到没标的行会默认是自己点的——恰恰可能是刚才让 AI 干的那件。
function sourceLabel(source: string): string {
  return source === 'mcp' ? t('activitySourceMcp') : t('activitySourceUi')
}

function sourceTip(source: string): string {
  return source === 'mcp' ? t('activitySourceMcpTip') : t('activitySourceUiTip')
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [top, acts] = await Promise.all([
      GetTopUsage(20),
      ListActivity(ACTIVITY_LOAD_LIMIT),
    ])
    topUsed.value = (unwrap<FrecencyEntry[]>(top) || []) as FrecencyEntry[]
    timeline.value = (unwrap<ActivityRow[]>(acts) || []) as ActivityRow[]
    now.value = Date.now()
    // 两项洞察是旁路：失败只留空，不连带把时间线和排行一起打回错误态。
    // 分别 catch + logErr，避免一个 500 让整页「加载失败」。
    try {
      distribution.value = unwrap<DistributionRow>(await GetActivityDistribution(DISTRIBUTION_DAYS))
    } catch (e) {
      distribution.value = null
      logErr('ActivityPage.distribution', e)
    }
    try {
      dormant.value = (unwrap<DormantRow[]>(await GetDormantItems(DORMANT_DAYS)) || []) as DormantRow[]
    } catch (e) {
      dormant.value = []
      logErr('ActivityPage.dormant', e)
    }
  } catch (e: any) {
    error.value = getErrorMessage(e)
  } finally {
    loading.value = false
  }
}

// 批量清除 = 清除「当前筛选结果」：筛选是用户自己划的范围，
// 清这个范围比只有「全清」一个档位有用，也比逐条勾选轻。
async function clearTimeline() {
  const scope = filterActive.value ? t('activityClearFiltered') : t('activityClearAll')
  if (toast?.confirm) {
    const ok = await toast.confirm(t('activityClearConfirm', { scope }))
    if (!ok) return
  }
  try {
    if (filterActive.value) {
      unwrap(await ClearActivityWhere(kindFilter.value, timeSinceMs.value))
    } else {
      unwrap(await ClearActivity())
    }
    // 本地同步移除被清掉的行，不必整页重拉（重闪一下也没意义）。
    // 删除条件与后端 ClearActivityWhere 一致：kind 与时间是 AND 关系。
    const since = timeSinceMs.value
    const matchesFilter = (a: ActivityRow) =>
      (!kindFilter.value || a.kind === kindFilter.value) &&
      (!since || a.createdTs >= since)
    timeline.value = timeline.value.filter(a => !matchesFilter(a))
  } catch (e: any) {
    toast?.error?.(getErrorMessage(e))
  }
}

// 重置最常用排行：清的是使用频率统计，不是任何业务数据
async function resetTopUsed() {
  if (toast?.confirm) {
    const ok = await toast.confirm(t('activityResetTopConfirm'))
    if (!ok) return
  }
  try {
    unwrap(await ClearUsage())
    topUsed.value = []
  } catch (e: any) {
    toast?.error?.(getErrorMessage(e))
  }
}

// 只读的排行榜不做到「点一下重新执行」：条目有 8 种打开策略、插件命令还要
// 额外参数（input），从一条历史记录里重建执行上下文并不可靠 —— 那属于
// 命令面板的活，这里专心做「看得见的回顾」。
const topCount = computed(() => topUsed.value.length)

onMounted(() => {
  load()
  nowTicker.start()
})
</script>

<template>
  <div class="activity-page" :class="{ embedded: props.embedded }">
    <PageHeader>
      <!-- titles 插槽：嵌进设置的「历史」页时，由外层把「最近动态 / 回收站」分段控件
           放进标题位，避免再加一层工具条（两层 40px 会白吃 80px 高度） -->
      <template #titles>
        <slot name="titles">
          <h2 v-if="!props.embedded" class="qd-page-title">{{ t('navActivity') }}</h2>
          <!-- 副标题挂在标题块第二行（所有页面同一位置）；嵌进设置时外层已替换
               titles 插槽，这里也不该重复副标题。 -->
          <span v-if="!props.embedded" class="qd-page-sub">{{ t('activitySubtitle') }}</span>
        </slot>
      </template>
      <div class="qd-page-actions">
        <button class="qd-btn" :disabled="loading" @click="load">
          <RefreshCw :size="13" /> {{ t('logRefresh') }}
        </button>
        <button class="qd-btn" :disabled="loading || !visibleTimeline.length" @click="clearTimeline">
          <Trash2 :size="13" /> {{ filterActive ? t('activityClearFilteredBtn') : t('activityClear') }}
        </button>
      </div>
    </PageHeader>

    <div v-if="error" class="activity-error">{{ error }}</div>

    <div class="activity-body">
      <!-- 最常用：来自 usage_frecency，和命令面板排序同一份数据 -->
      <section class="pane">
        <div class="pane-head">
          <span>{{ t('activityTopUsed') }}</span>
          <span v-if="topCount" class="pane-count">{{ topCount }}</span>
          <button v-if="topCount" class="pane-head-btn" :title="t('activityResetTop')" @click="resetTopUsed">
            <RotateCcw :size="12" />
          </button>
        </div>
        <div class="pane-body">
          <ol v-if="topUsed.length" class="used-list">
            <li v-for="(e, i) in topUsed" :key="e.key" class="used-row" :title="e.key + ' · ' + ago(e.lastUsed)">
              <span class="used-rank" :class="{ top: i < 3 }">{{ i + 1 }}</span>
              <span class="used-label">{{ e.label || e.description || e.key }}</span>
              <span class="used-count">{{ t('activityTimes', { n: e.count }) }}</span>
            </li>
          </ol>
          <p v-else class="pane-empty">{{ t('activityTopEmpty') }}</p>
        </div>
      </section>

      <!-- 活跃分布：相邻操作间隔的估算，不是真实停留时长（口径写进副标题） -->
      <section class="pane">
        <div class="pane-head">
          <span>{{ t('activityDistTitle') }}</span>
        </div>
        <div class="pane-body">
          <p class="dist-hint">{{ t('activityDistHint', { n: DISTRIBUTION_DAYS }) }}</p>
          <template v-if="distribution?.enough && distribution.buckets.length">
            <div v-for="b in distribution.buckets" :key="b.kind" class="dist-row">
              <div class="dist-line">
                <span class="dist-kind">{{ verb(b.kind) }}</span>
                <span class="dist-time">{{ duration(b.ms) }}</span>
              </div>
              <!-- R7 例外：进度条宽度是运行时计算值，无法写成静态类 -->
              <div class="dist-track">
                <div class="dist-fill" :style="{ width: pct(b.ms) + '%' }"></div>
              </div>
            </div>
            <p class="dist-foot">{{ t('activityDistFoot') }}</p>
          </template>
          <p v-else class="pane-empty">{{ t('activityDistTooFew') }}</p>
        </div>
      </section>

      <!-- 操作时间线：activity 表，由打开项目 / 连主机 / 跑插件命令 / 触发任务写入 -->
      <section class="pane">
        <div class="pane-head">
          <span>{{ t('activityTimeline') }}</span>
          <span v-if="visibleTimeline.length" class="pane-count">{{ visibleTimeline.length }}</span>
        </div>
        <!-- 沉寂书签：用过但 90 天没再打开；与书签页「从未打开」的 stale 互斥 -->
        <div v-if="dormant.length" class="dormant-card">
          <div class="dormant-head">
            <span>{{ t('activityDormantTitle') }}</span>
            <span class="dormant-count">{{ dormant.length }}</span>
          </div>
          <p class="dormant-desc">{{ t('activityDormantDesc', { n: DORMANT_DAYS }) }}</p>
          <div class="dormant-list">
            <div v-for="d in dormant.slice(0, 5)" :key="d.id" class="dormant-row">
              <span class="dormant-name" :title="d.value">{{ d.name }}</span>
              <span class="dormant-time">{{ ago(d.lastUsedTs) }}</span>
            </div>
          </div>
          <p v-if="dormant.length > 5" class="dormant-more">
            {{ t('activityDormantMore', { n: dormant.length - 5 }) }}
          </p>
        </div>

        <!-- 筛选：来源 + 时间范围。都作用于本地已加载行，即时无请求 -->
        <div class="tl-filters">
          <div class="tl-filter-row">
            <button
              v-for="f in KIND_FILTERS"
              :key="f.value"
              :class="['tl-chip', { active: kindFilter === f.value }]"
              @click="kindFilter = f.value"
            >{{ t(f.labelKey) }}</button>
          </div>
          <div class="tl-filter-row">
            <button
              v-for="f in TIME_FILTERS"
              :key="f.value"
              :class="['tl-chip', { active: timeFilter === f.value }]"
              @click="timeFilter = f.value"
            >{{ t(f.labelKey) }}</button>
          </div>
        </div>
        <div class="pane-body">
          <div v-if="visibleTimeline.length" class="tl-list">
            <div v-for="a in visibleTimeline" :key="a.id" class="tl-item">
              <span class="tl-dot" :data-kind="a.kind">
                <component :is="KIND_ICON[a.kind] || Activity" :size="13" />
              </span>
              <div class="tl-body">
                <div class="tl-line">
                  <span class="tl-verb">{{ verb(a.kind) }}</span>
                  <span class="tl-name">{{ a.text || t('activityUnknown') }}</span>
                  <!-- 操作来源：AI 的动作用强调色，自己的用弱色小字 -->
                  <span
                    :class="['tl-src', { 'is-mcp': a.source === 'mcp' }]"
                    :title="sourceTip(a.source)"
                  >{{ sourceLabel(a.source) }}</span>
                </div>
                <div class="tl-time">{{ ago(a.createdTs) }}</div>
              </div>
            </div>
          </div>
          <p v-else-if="timeline.length" class="pane-empty">{{ t('activityFilterEmpty') }}</p>
          <p v-else class="pane-empty">{{ t('activityEmpty') }}</p>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.activity-page {
  display: flex; flex-direction: column; height: 100%; overflow: hidden;
  background: var(--color-bg-primary);
}
/* 嵌入设置面板：背景交给外层，内边距收紧一档 */
.activity-page.embedded { background: transparent; }
.activity-page.embedded .qd-page-header { padding: 0 14px; min-height: 40px; box-shadow: none; }
.activity-page.embedded .activity-body { padding: var(--space-5) var(--space-6) var(--space-6); }
.activity-page.embedded .activity-error { margin: var(--space-4) var(--space-6) 0; }
.activity-error {
  margin: 10px var(--space-7) 0; padding: var(--space-4) var(--space-5); border-radius: var(--radius-sm); font-size: var(--text-sm);
  color: var(--color-danger-text); background: var(--color-danger-bg); border: 1px solid var(--color-danger-border);
}

.activity-body {
  flex: 1; display: grid;
  grid-template-columns: minmax(200px, 280px) minmax(200px, 280px) minmax(300px, 1fr);
  gap: 14px; padding: 14px var(--space-7) var(--space-7); overflow: hidden;
}
@media (max-width: 1100px) {
  .activity-body { grid-template-columns: minmax(180px, 1fr) minmax(260px, 1.4fr); }
  .activity-body > .pane:nth-child(2) { display: none; }
}
.pane {
  display: flex; flex-direction: column; overflow: hidden;
  border: 1px solid var(--card-border-color); border-radius: var(--radius-md);
  background: var(--color-card-bg);
}
.pane-head {
  display: flex; align-items: center; gap: var(--space-3); padding: 9px var(--space-5); flex-shrink: 0;
  font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary);
  border-bottom: 1px solid var(--color-border);
}
.pane-count {
  margin-left: auto; font-weight: 400; font-size: var(--text-xs); padding: 0 var(--space-3);
  border-radius: var(--radius-md); background: var(--color-bg-tertiary); color: var(--color-text-secondary);
}
.pane-head-btn {
  display: flex; align-items: center; justify-content: center;
  width: 22px; height: 22px; margin-left: var(--space-1);
  border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-muted); cursor: pointer;
}
.pane-head-btn:hover { color: var(--color-accent-ink); background: var(--color-bg-active); }
/* ---- 时间线筛选（来源 + 时间）---- */
.tl-filters {
  display: flex; flex-direction: column; gap: var(--space-2);
  padding: var(--space-4) 10px; flex-shrink: 0;
  border-bottom: 1px solid var(--color-border);
}
.tl-filter-row { display: flex; gap: var(--space-2); flex-wrap: wrap; }
.tl-chip {
  padding: var(--space-1) 9px; border-radius: var(--radius-md);
  border: 1px solid var(--color-border); background: transparent;
  color: var(--color-text-secondary); font-size: var(--text-xs); font-family: inherit;
  cursor: pointer; white-space: nowrap;
  transition: background-color 0.1s, color 0.1s, border-color 0.1s;
}
.tl-chip:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.tl-chip.active {
  background: var(--color-accent-bg); border-color: var(--color-accent); color: var(--color-accent-ink);
}
.pane-body { flex: 1; overflow-y: auto; padding: var(--space-3); }
.pane-empty { margin: 0; padding: var(--space-8) var(--space-5); font-size: var(--text-sm); line-height: 1.6; color: var(--color-text-muted); }

.used-list { list-style: none; margin: 0; padding: 0; }
.used-row {
  display: flex; align-items: center; gap: var(--space-4); padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm); font-size: var(--text-sm); color: var(--color-text-primary);
}
.used-row:hover { background: var(--color-bg-hover); }
.used-rank {
  width: 18px; flex-shrink: 0; text-align: center; font-size: var(--text-xs);
  color: var(--color-text-muted); font-variant-numeric: tabular-nums;
}
.used-rank.top { color: var(--color-accent-ink); font-weight: 600; }
.used-label {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.used-count {
  flex-shrink: 0; font-size: var(--text-xs); color: var(--color-text-secondary);
  font-variant-numeric: tabular-nums;
}

/* ---- 活跃分布 ---- */
.dist-hint {
  margin: 0 0 var(--space-4); font-size: var(--text-caption);
  line-height: 1.5; color: var(--color-text-caption);
}
.dist-row { padding: var(--space-3) 0; }
.dist-line {
  display: flex; align-items: baseline; gap: var(--space-3);
  margin-bottom: var(--space-2); font-size: var(--text-sm);
}
.dist-kind { color: var(--color-text-primary); }
.dist-time {
  margin-left: auto; flex-shrink: 0; font-size: var(--text-xs);
  font-variant-numeric: tabular-nums; color: var(--color-text-secondary);
}
.dist-track {
  height: 6px; border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary); overflow: hidden;
}
.dist-fill { height: 100%; border-radius: var(--radius-xs); background: var(--color-accent); }
.dist-foot {
  margin: var(--space-5) 0 0; font-size: var(--text-caption);
  color: var(--color-text-caption); line-height: 1.5;
}

/* ---- 沉寂书签提示卡 ---- */
.dormant-card {
  flex-shrink: 0; margin: var(--space-3); padding: var(--space-4);
  border: 1px solid var(--color-warning-border); border-radius: var(--radius-sm);
  background: var(--color-warning-bg);
}
.dormant-head {
  display: flex; align-items: center; gap: var(--space-3);
  font-size: var(--text-sm); color: var(--color-warning-ink);
}
.dormant-count {
  padding: 0 var(--space-2); border-radius: var(--radius-xs);
  font-size: var(--text-caption); background: var(--color-bg-tertiary);
}
.dormant-desc {
  margin: var(--space-2) 0 var(--space-3); font-size: var(--text-caption);
  line-height: 1.5; color: var(--color-text-secondary);
}
.dormant-list { display: flex; flex-direction: column; gap: 2px; }
.dormant-row { display: flex; align-items: baseline; gap: var(--space-3); font-size: var(--text-caption); }
.dormant-name {
  flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis;
  white-space: nowrap; color: var(--color-text-primary);
}
.dormant-time { flex-shrink: 0; color: var(--color-text-caption); }
.dormant-more {
  margin: var(--space-2) 0 0; font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.tl-list { display: flex; flex-direction: column; }
.tl-item { display: flex; gap: 10px; padding: var(--space-3) var(--space-4); border-radius: var(--radius-sm); }
.tl-item:hover { background: var(--color-bg-hover); }
.tl-dot {
  width: 26px; height: 26px; flex-shrink: 0; border-radius: 50%;
  display: flex; align-items: center; justify-content: center;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  color: var(--color-text-secondary);
}
.tl-dot[data-kind='item'] { color: var(--color-accent-ink); border-color: var(--color-accent-border); }
.tl-dot[data-kind='ssh'] { color: var(--color-success-ink); border-color: var(--color-success-border); }
.tl-dot[data-kind='plugin'] { color: var(--color-warning-ink); }
.tl-dot[data-kind='schedule'] { color: var(--color-log-info); }
.tl-dot[data-kind='ssh_batch'] { color: var(--color-danger-ink); border-color: var(--color-danger-border); }
.tl-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 1px; }
.tl-line { font-size: var(--text-sm); color: var(--color-text-primary); display: flex; gap: var(--space-2); align-items: baseline; }
.tl-verb { color: var(--color-text-secondary); flex-shrink: 0; }
.tl-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
/* 来源标签：靠右固定，不参与名字的收缩（名字再长也只截名字） */
.tl-src {
  flex-shrink: 0;
  margin-left: auto;
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  font-size: var(--text-caption);
  line-height: 1.5;
  color: var(--color-text-caption);
  background: var(--color-bg-tertiary);
}
/* AI 触发的动作用强调色：一眼能扫出「哪些不是我干的」 */
.tl-src.is-mcp { color: var(--color-accent-ink); background: var(--color-accent-bg); }
.tl-time { font-size: var(--text-caption); color: var(--color-text-caption); }
</style>
