<script setup lang="ts">
import PageHeader from './PageHeader.vue'
import QdModal from './QdModal.vue'
import { ref, computed, onMounted, onActivated } from 'vue'
import { useI18n } from 'vue-i18n'
import { Browser } from '@wailsio/runtime'
import { Rss, RefreshCw, Plus, Check, CheckCheck, Star, ExternalLink, Pencil, Trash2 } from '@lucide/vue'
import {
  ListFeedSources, ListFeedEntries, CreateFeedSource, UpdateFeedSource, DeleteFeedSource,
  SetFeedSourceEnabled, MarkFeedEntryRead, MarkFeedEntryStarred, RefreshFeed, FeedCounts,
} from '../../bindings/quickdock/services/feed/feedservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { useToast } from '../composables/useToast'
import ConfirmDialog from './ConfirmDialog.vue'

const { t } = useI18n()
const toast = useToast()

interface FeedSource {
  id: string; name: string; url: string; kind: string; enabled: boolean
  intervalMin: number; keywords: string; lastFetchAt: string; lastFetchTs: number
  lastError: string
}
interface FeedEntry {
  id: string; sourceId: string; title: string; url: string; summary: string
  publishedAt: string; fetchedAt: string; read: boolean; starred: boolean
}

const sources = ref<FeedSource[]>([])
const entries = ref<FeedEntry[]>([])
const counts = ref({ sources: 0, unread: 0 })
const selected = ref('')
const onlyUnread = ref(false)
const loading = ref(false)
const error = ref('')
const showModal = ref(false)
const editing = ref<FeedSource | null>(null)
const confirmDelete = ref<FeedSource | null>(null)

const fName = ref('')
const fURL = ref('')
const fKind = ref('auto')
const fInterval = ref(60)
const fKeywords = ref('')
const saving = ref(false)
// 顶部「全部刷新」进行中：与 saving 分开，避免加源时按钮状态串味。
const refreshing = ref(false)

const sourceName = computed(() => sources.value.find(s => s.id === selected.value)?.name || t('feedAll'))

async function load() {
  loading.value = true
  error.value = ''
  try {
    const s = await ListFeedSources()
    sources.value = (unwrap<{ sources: FeedSource[] }>(s)?.sources || []) as FeedSource[]
    if (!sources.value.some(x => x.id === selected.value)) selected.value = ''
    // 计数交给 loadEntries 一并刷（它内部会拉 FeedCounts），这里不再单独请求一遍。
    await loadEntries()
  } catch (e) {
    error.value = getErrorMessage(e)
    logErr('feed:load', e)
  } finally {
    loading.value = false
  }
}

async function loadEntries() {
  try {
    const res = await ListFeedEntries(selected.value, onlyUnread.value, 200)
    entries.value = (unwrap<{ entries: FeedEntry[] }>(res)?.entries || []) as FeedEntry[]
  } catch (e) {
    logErr('feed:entries', e)
  }
  // 「未读 N」挂在源面板上，但它的变化来自条目的读写。把刷新放在这里而不是
  // 每个调用点各写一遍：切换筛选、标已读、标收藏、切源都会经过这儿，
  // 漏掉一处就会出现「勾了但上面数字不动」——那正是之前的表现。
  await refreshCounts()
}

function selectSource(id: string) {
  selected.value = id
  void loadEntries()
}

function openCreate() {
  editing.value = null
  fName.value = ''; fURL.value = ''; fKind.value = 'auto'
  fInterval.value = 60; fKeywords.value = ''
  showModal.value = true
}

function openEdit(s: FeedSource) {
  editing.value = s
  fName.value = s.name; fURL.value = s.url; fKind.value = s.kind
  fInterval.value = s.intervalMin || 60; fKeywords.value = s.keywords
  showModal.value = true
}

async function save() {
  if (!fName.value.trim() || !fURL.value.trim()) {
    toast.error(t('feedNameUrlRequired'))
    return
  }
  saving.value = true
  try {
    if (editing.value) {
      await unwrap(await UpdateFeedSource(editing.value.id, fName.value, fURL.value, fKind.value, fKeywords.value, fInterval.value, editing.value.enabled))
      showModal.value = false
      await load()
    } else {
      const created = unwrap<FeedSource>(await CreateFeedSource(fName.value, fURL.value, fKind.value, fKeywords.value, fInterval.value))
      showModal.value = false
      // 新建源的 lastFetchTs 是 0，后台调度器要等下一轮扫描（最长 60 秒）才会抓。
      // 刚点完「确定」就看到一个空列表，用户的判断只会是「加了没反应」，
      // 所以这里立刻抓一次。失败由 refreshOne 自己 toast，不影响源已入库。
      if (created?.id) await refreshOne(created)
      else await load()
    }
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('feed:save', e)
  } finally {
    saving.value = false
  }
}

async function remove() {
  const s = confirmDelete.value
  confirmDelete.value = null
  if (!s) return
  try {
    await unwrap(await DeleteFeedSource(s.id))
    if (selected.value === s.id) selected.value = ''
    await load()
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('feed:delete', e)
  }
}

async function toggle(s: FeedSource) {
  try {
    await unwrap(await SetFeedSourceEnabled(s.id, !s.enabled))
    await load()
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('feed:toggle', e)
  }
}

// 抓单个源。新建源之后也会直接调它——见 save()。
async function refreshOne(s: FeedSource) {
  try {
    const n = unwrap<number>(await RefreshFeed(s.id))
    await load()
    toast.success(t('feedRefreshed', { n: n || 0 }))
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('feed:refresh', e)
  }
}

// 顶部「刷新」= 对那些启用的源真的联网抓一遍。
//
// 以前这里调的是 refreshOne() 的无参分支，那分支只有一句 load()，
// 也就是重新读一遍数据库——按钮写着「刷新」却从不发起请求，纯误导。
//
// 并发限 3：SQLite 连接池是 4 条、WAL 只允许单写，同时打太多源会让写锁
// 排到 busy_timeout(5s) 上；串行又会被一个超时源（20s）拖住整轮，
// 5 个源最坏要等 100 秒。3 路并行是这两者之间的平衡点。
async function refreshAll() {
  const list = sources.value.filter(s => s.enabled)
  if (list.length === 0) {
    await load()
    return
  }
  refreshing.value = true
  const queue = [...list]
  let total = 0
  let ok = 0
  let failed = 0
  const worker = async () => {
    for (;;) {
      const s = queue.shift()
      if (!s) return
      try {
        total += unwrap<number>(await RefreshFeed(s.id)) || 0
        ok++
      } catch (e) {
        // 单个源失败不该中断整轮：记日志、计数，最后汇总报给用户。
        failed++
        logErr('feed:refreshAll', e)
      }
    }
  }
  try {
    await Promise.all(Array.from({ length: Math.min(3, queue.length) }, worker))
    await load()
    if (failed > 0) toast.error(t('feedRefreshAllPartial', { ok, failed }))
    else toast.success(t('feedRefreshAllDone', { ok, n: total }))
  } finally {
    refreshing.value = false
  }
}

// 拉一次计数（源数 + 全局未读数）。loadEntries 末尾会调它，
// 所以任何「重载条目」的路径都自带计数同步，调用方不必各自记得刷。
async function refreshCounts() {
  try {
    const c = unwrap<{ sources: number; unread: number }>(await FeedCounts())
    if (c) counts.value = c as typeof counts.value
  } catch (e) {
    logErr('feed:counts', e)
  }
}

async function setRead(x: FeedEntry, read: boolean) {
  try {
    await unwrap(await MarkFeedEntryRead(x.id, read))
    x.read = read
    await loadEntries()
  } catch (e) {
    // 失败必须让人看见。以前这里只有一句 logErr，界面纹丝不动，
    // 用户唯一的判断就是「这个开关是坏的」。
    toast.error(getErrorMessage(e))
    logErr('feed:read', e)
  }
}

async function setStar(x: FeedEntry, starred: boolean) {
  try {
    await unwrap(await MarkFeedEntryStarred(x.id, starred))
    x.starred = starred
    await loadEntries()
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('feed:star', e)
  }
}

// 点开条目 → 跳浏览器 + 顺手标已读。
//
// 这是阅读器的通行语义，也是用户唯一的直觉：看过的东西就是已读。
// 之前这里只 OpenURL，已读必须再点一次小勾，于是「我明明打开了，怎么还是未读」。
//
// 标记用「就地把这一条改成已读」而不是 setRead(x,true)：setRead 会 loadEntries()
// 重载列表，在「仅未读」筛选下那一条会当场消失，列表跳动、用户会以为点丢了。
// 就地改只影响这一行，等下次重新加载时它才按筛选规则退出列表。
function openEntry(x: FeedEntry) {
  if (!x.url) return
  void Browser.OpenURL(x.url)
  if (!x.read) void markReadOnOpen(x)
}

async function markReadOnOpen(x: FeedEntry) {
  try {
    await unwrap(await MarkFeedEntryRead(x.id, true))
    x.read = true
    void refreshCounts()
  } catch (e) {
    // 用户此刻的主动作是去看网页，不该被一条统计失败的红条打断。
    logErr('feed:readOnOpen', e)
  }
}

onMounted(load)
onActivated(() => { void load() })
</script>

<template>
  <div class="feed-page">
    <PageHeader>
      <template #titles>
        <h2 class="qd-page-title">{{ t('navFeed') }}</h2>
        <span class="qd-page-sub">{{ t('feedSubtitle') }}</span>
      </template>
      <div class="qd-page-actions">
        <button class="qd-btn" :disabled="loading || refreshing" @click="refreshAll()"><RefreshCw :size="13" :class="{ spinning: refreshing }" />{{ t('refresh') }}</button>
        <button class="qd-btn qd-btn-primary" @click="openCreate"><Plus :size="13" />{{ t('feedAdd') }}</button>
      </div>
    </PageHeader>

    <!-- 宿主阅读页的「书签 / RSS 订阅」切换插在页头正下方；单独打开本页时为空 -->
    <slot name="viewtabs" />

    <p v-if="error" class="feed-error">{{ error }}</p>

    <div class="feed-body">
      <section class="pane source-pane">
        <div class="pane-head">
          <span>{{ t('feedSources') }}</span>
          <span class="pane-count">{{ counts.sources }}</span>
          <span class="pane-total">{{ t('feedUnreadCount', { n: counts.unread }) }}</span>
        </div>
        <div class="pane-body">
          <button :class="['source-row', { active: selected === '' }]" @click="selectSource('')">
            <span class="source-name">{{ t('feedAll') }}</span>
          </button>
          <p v-if="!sources.length" class="pane-empty">{{ t('feedNoSources') }}</p>
          <div v-for="s in sources" :key="s.id" :class="['source-row', { active: s.id === selected, disabled: !s.enabled }]"
            role="button" tabindex="0" @click="selectSource(s.id)" @keydown.enter.prevent="selectSource(s.id)">
            <button class="src-toggle" :title="t('feedEnabled')" @click.stop="toggle(s)">
              <Check v-if="s.enabled" :size="12" />
            </button>
            <span class="source-main">
              <span class="source-name">{{ s.name }}</span>
              <span class="source-meta">{{ s.lastFetchAt || t('feedNeverFetched') }}<template v-if="s.lastError"> · {{ s.lastError }}</template></span>
            </span>
            <button class="row-icon" :title="t('feedRefreshOne')" @click.stop="refreshOne(s)"><RefreshCw :size="12" /></button>
            <button class="row-icon" :title="t('feedEdit')" @click.stop="openEdit(s)"><Pencil :size="12" /></button>
            <button class="row-icon danger" :title="t('feedDelete')" @click.stop="confirmDelete = s"><Trash2 :size="12" /></button>
          </div>
        </div>
      </section>

      <section class="pane entry-pane">
        <div class="pane-head">
          <span>{{ sourceName }}</span>
          <span class="pane-count">{{ entries.length }}</span>
          <button :class="['qd-btn', { 'is-on': onlyUnread }]" @click="onlyUnread = !onlyUnread; void loadEntries()">{{ t('feedOnlyUnread') }}</button>
        </div>
        <div class="pane-body">
          <p v-if="!entries.length" class="pane-empty">{{ t('feedNoEntries') }}</p>
          <div v-for="x in entries" :key="x.id" :class="['entry-row', { read: x.read }]">
            <button class="entry-title" @click="openEntry(x)">
              <ExternalLink v-if="x.url" :size="12" />
              <span>{{ x.title }}</span>
            </button>
            <p v-if="x.summary" class="entry-summary">{{ x.summary }}</p>
            <div class="entry-meta">
              <span>{{ x.publishedAt || x.fetchedAt }}</span>
              <button :class="['row-icon', { on: x.read }]" :title="x.read ? t('feedMarkUnread') : t('feedMarkRead')" @click="setRead(x, !x.read)">
                <CheckCheck v-if="x.read" :size="12" />
                <Check v-else :size="12" />
              </button>
              <button :class="['row-icon', { starred: x.starred }]" :title="x.starred ? t('feedUnstar') : t('feedStar')" @click="setStar(x, !x.starred)"><Star :size="12" /></button>
            </div>
          </div>
        </div>
      </section>
    </div>

    <QdModal v-model="showModal" :title="editing ? t('feedEdit') : t('feedAdd')" width="460px">
      <label>{{ t('feedName') }}</label>
      <input v-model="fName" class="modal-input" />
      <label>{{ t('feedURL') }}</label>
      <input v-model="fURL" class="modal-input" placeholder="https://example.com/feed.xml" />
      <label>{{ t('feedKind') }}</label>
      <select v-model="fKind" class="modal-input">
        <option value="auto">{{ t('feedKindAuto') }}</option>
        <option value="rss">RSS</option>
        <option value="atom">Atom</option>
      </select>
      <label>{{ t('feedInterval') }}</label>
      <input v-model.number="fInterval" type="number" min="5" class="modal-input" />
      <label>{{ t('feedKeywords') }}</label>
      <input v-model="fKeywords" class="modal-input" />
      <p class="field-hint">{{ t('feedKeywordsHint') }}</p>
      <div class="action-row">
        <button class="qd-btn" @click="showModal = false">{{ t('cancel') }}</button>
        <button class="qd-btn qd-btn-primary" :disabled="saving" @click="save">{{ t('save') }}</button>
      </div>
    </QdModal>

    <ConfirmDialog :visible="!!confirmDelete"
      :message="t('feedConfirmDelete', { name: confirmDelete?.name || '' })" @confirm="remove" @cancel="confirmDelete = null" />
  </div>
</template>

<style scoped>
.feed-page { display: flex; flex-direction: column; height: 100%; overflow: hidden; background: var(--color-bg-primary); }
.feed-error { margin: 10px var(--space-7) 0; padding: var(--space-4); border-radius: var(--radius-sm); font-size: var(--text-sm); color: var(--color-danger-text); background: var(--color-danger-bg); border: 1px solid var(--color-danger-border); }
.feed-body { flex: 1; display: grid; grid-template-columns: minmax(240px, 320px) 1fr; gap: 14px; padding: 14px var(--space-7) var(--space-7); overflow: hidden; }
.pane { display: flex; flex-direction: column; overflow: hidden; border: 1px solid var(--card-border-color); border-radius: var(--radius-md); background: var(--color-card-bg); }
.pane-head { display: flex; align-items: center; gap: var(--space-3); padding: 9px var(--space-5); flex-shrink: 0; font-size: var(--text-sm); color: var(--color-text-primary); border-bottom: 1px solid var(--color-border); }
.pane-count, .pane-total { font-size: var(--text-xs); color: var(--color-text-secondary); }
.pane-total { margin-left: auto; }
.pane-body { flex: 1; overflow-y: auto; padding: var(--space-2); }
.pane-empty { margin: 0; padding: var(--space-8) var(--space-5); font-size: var(--text-sm); color: var(--color-text-muted); }
.source-row { display: flex; align-items: center; gap: var(--space-2); width: 100%; padding: var(--space-3); border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-primary); font-family: inherit; font-size: var(--text-sm); text-align: left; cursor: pointer; }
.source-row:hover { background: var(--color-bg-hover); }
.source-row.active { background: var(--color-accent-bg); }
.source-row.disabled { color: var(--color-text-muted); }
.source-main { display: flex; flex-direction: column; flex: 1; min-width: 0; gap: 2px; }
.source-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.source-meta { font-size: var(--text-xs); color: var(--color-text-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.src-toggle { display: flex; align-items: center; justify-content: center; width: 16px; height: 16px; flex-shrink: 0; border: 1px solid var(--color-border); border-radius: var(--radius-xs); background: transparent; color: var(--color-accent-ink); cursor: pointer; }
.row-icon { display: flex; align-items: center; justify-content: center; width: 22px; height: 22px; flex-shrink: 0; border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-muted); cursor: pointer; }
.row-icon:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.row-icon.danger:hover { color: var(--color-danger-ink); }
.row-icon.starred { color: var(--color-warning-ink); }
/* 已读态要和未读拉开差距：只让标题变灰太弱，图标本身必须变（Check → CheckCheck + 着色）。 */
.row-icon.on { color: var(--color-accent-ink); }
.entry-row { padding: var(--space-3) var(--space-4); border-bottom: 1px solid var(--color-border); }
.entry-title { display: flex; align-items: center; gap: var(--space-2); max-width: 100%; padding: 0; border: none; background: transparent; color: var(--color-text-primary); font-family: inherit; font-size: var(--text-sm); text-align: left; cursor: pointer; }
.entry-title span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.entry-row.read .entry-title { color: var(--color-text-muted); }
.entry-summary { margin: var(--space-2) 0 0; font-size: var(--text-xs); line-height: 1.6; color: var(--color-text-secondary); display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.entry-meta { display: flex; align-items: center; gap: var(--space-2); margin-top: var(--space-2); font-size: var(--text-xs); color: var(--color-text-muted); }
/* 只有第一个按钮吃 auto margin，否则两个都 auto 会把它们推到两端、中间空一截。 */
.entry-meta .row-icon:first-of-type { margin-left: auto; }
.field-hint { margin: var(--space-2) 0 0; font-size: var(--text-caption); color: var(--color-text-caption); }
@media (max-width: 900px) { .feed-body { grid-template-columns: 1fr; } .source-pane { display: none; } }
</style>
