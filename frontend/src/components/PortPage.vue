<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { Network, RefreshCw, Trash2 } from '@lucide/vue'
import { ListListeningPorts, KillProcess } from '../../bindings/quickdock/services/port/portservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import ConfirmDialog from './ConfirmDialog.vue'
import QdSearchBox from './QdSearchBox.vue'

const { t } = useI18n()

interface PortInfo { port: number; protocol: string; pid: number; process: string; path?: string; self?: boolean }

const props = withDefaults(defineProps<{ focus?: string }>(), { focus: '' })

const ports = ref<PortInfo[]>([])
// focus 由环境页的「点端口跳到谁占着」传入：直接当搜索词，加载后只剩那一行。
// 只做初值不回填 watcher——端口页是按 selectedId 条件渲染的，每次跳转都是新实例，
// 初值已经够用；再监听 prop 反而会在同一页内切换时把用户手打的搜索词冲掉。
const kw = ref(props.focus || '')
const loading = ref(true)
const error = ref('')
const killPid = ref<number | null>(null)
// 命中 QuickDock 自身依赖的服务时，确认框改用更强的警示文案。
const killSelf = ref(false)
const showKillConfirm = ref(false)
const killing = ref(false)
let refreshTimer: ReturnType<typeof setInterval> | null = null

const filtered = computed(() => {
  const q = kw.value.trim().toLowerCase()
  if (!q) return ports.value
  return ports.value.filter(p =>
    String(p.port).includes(q) ||
    String(p.pid).includes(q) ||
    (p.process || '').toLowerCase().includes(q) ||
    (p.path || '').toLowerCase().includes(q),
  )
})

// silent：轮询/事后刷新不碰 loading。每 5 秒把刷新按钮置灰并闪一下「刷新中」，
// 用户正好在这瞬间点刷新会被直接丢弃（按钮是 disabled 的）。
async function load(silent = false) {
  if (!silent) loading.value = true
  error.value = ''
  try {
    const r = unwrap<PortInfo[]>(await ListListeningPorts()) || []
    ports.value = r
  } catch (e: any) {
    error.value = getErrorMessage(e)
  } finally {
    if (!silent) loading.value = false
  }
}

function askKill(p: PortInfo) {
  killPid.value = p.pid
  killSelf.value = !!p.self
  showKillConfirm.value = true
}
async function confirmKill() {
  const pid = killPid.value
  showKillConfirm.value = false
  killPid.value = null
  killSelf.value = false
  if (pid == null || killing.value) return
  killing.value = true
  try {
    await unwrap(await KillProcess(pid))
    await load()
  } catch (e: any) {
    error.value = getErrorMessage(e)
  } finally {
    killing.value = false
  }
}

onMounted(() => {
  load()
  // 轮询加可见性门控：本页每次刷新都要后端枚举一次系统进程表，
  // 窗口最小化/被遮挡时照跑是白烧 CPU（对齐 MonitorPage 的既有范式）。
  refreshTimer = setInterval(() => {
    if (document.hidden) return
    load(true)
  }, 5000)
  document.addEventListener('visibilitychange', onVisibility)
})
// 回前台立刻补一次，避免后台期间积压的 5s 间隔造成数据过期感
function onVisibility() {
  if (!document.hidden) load(true)
}
onUnmounted(() => {
  if (refreshTimer) clearInterval(refreshTimer)
  document.removeEventListener('visibilitychange', onVisibility)
})
</script>

<template>
  <div class="port-page">
    <div class="qd-page-header port-head">
      <div class="qd-page-titles port-title-wrap">
        <h2 class="qd-page-title port-title">{{ t('portsTitle') }}</h2>
        <span class="qd-page-sub port-sub">{{ t('portsDesc') }}</span>
      </div>
      <div class="qd-page-actions port-tools">
        <QdSearchBox v-model="kw" class="port-search" :placeholder="t('portsSearch')" />
        <button class="port-btn qd-btn" :class="{ 'is-loading': loading }" :disabled="loading" @click="load()">
          <RefreshCw :size="13" class="port-btn-icon qd-icon-btn" />
          <span v-if="loading && ports.length">{{ t('portsRefreshing') }}</span>
          <span v-else>{{ t('portsRefresh') }}</span>
        </button>
      </div>
    </div>

    <div v-if="error" class="port-error">{{ error }}</div>

    <div class="port-list">
      <div v-if="loading && ports.length === 0" class="port-loading">
        <span class="port-spinner" />
        <p>{{ t('portsLoading') }}</p>
      </div>
      <div v-else-if="!filtered.length" class="port-empty qd-empty">
        <Network :size="20" class="empty-icon" />
        <p>{{ error ? t('portsLoadFail') : t('portsEmpty') }}</p>
      </div>
      <div
        v-for="p in filtered" :key="p.protocol + ':' + p.port + ':' + p.pid"
        class="port-row" :class="{ 'is-self': p.self }"
      >
        <span class="port-num" :title="t('portsPort')">{{ p.port }}</span>
        <span class="port-proto" :class="'proto-' + (p.protocol || 'tcp')">{{ (p.protocol || 'tcp').toUpperCase() }}</span>
        <span class="port-pid" :title="t('portsPid')">PID {{ p.pid }}</span>
        <span class="port-name" :title="t('portsProcess')">
          {{ p.process || '—' }}
          <span v-if="p.self" class="port-self-badge">{{ t('portsSelf') }}</span>
        </span>
        <span class="port-path" :title="t('portsPath') + '：' + (p.path || t('portsPathUnknown'))">{{ p.path || '—' }}</span>
        <button
          class="port-kill"
          :class="{ 'is-self': p.self }"
          :disabled="killing"
          @click="askKill(p)"
          :title="p.self ? t('portsKillSelfConfirm') : t('portsKill')"
        >
          <Trash2 :size="13" /> {{ killing ? t('portsKilling') : t('portsKill') }}
        </button>
      </div>
    </div>

    <ConfirmDialog
      :visible="showKillConfirm"
      :message="killSelf ? t('portsKillSelfConfirm') : t('portsKillConfirm', { pid: killPid ?? '' })"
      @confirm="confirmKill"
      @cancel="showKillConfirm = false"
    />
  </div>
</template>

<style scoped>
/* 本组件嵌在 EnvironmentPage 的 .env-detail 里，外层已给了内边距与滚动容器。
   这里再自带一层 padding 会让顶部双重缩进（比其它分类低一截）；
   height:100% + overflow:hidden 更糟——父容器是 auto 高度的 flex 列，
   内层 .port-list 拿不到确定高度，会把列表压扁或整个裁掉。
   页头沿用全站 .qd-page-header 骨架，但像 StatusPage 的 embedded 态那样降级成
   一行轻量标题——父区块自己有标题上下文，不能再来一层 46px 通栏底色/下缘线。 */
.port-page { display: flex; flex-direction: column; padding: 0; }
.qd-page-header.port-head {
  min-height: 0;
  margin-bottom: var(--space-5);
  padding: 0;
  background: none;
  border-bottom: none;
  flex-shrink: 0;
  gap: var(--space-4);
}
/* 标题字号由 .qd-page-title 统一给出（--text-lg），不再用 --text-xl 另起一档 */
.port-title-wrap { display: flex; align-items: baseline; gap: var(--space-3); }
.port-tools { display: flex; align-items: center; gap: var(--space-3); margin-left: auto; }
/* 盒子皮肤由 QdSearchBox 统一提供；这里只保底宽，避免在页头动作区被压成一条。 */
.port-search { min-width: 200px; }
.port-btn { display: flex; align-items: center; gap: var(--space-2); font-size: var(--text-sm); height: 28px; padding: 0 11px; border-radius: var(--radius-sm); cursor: pointer; border: 1px solid var(--color-border); background: var(--color-bg-secondary); color: var(--color-text-primary); }
.port-btn:disabled { color: var(--color-text-disabled); cursor: default; }
.port-btn.is-loading .port-btn-icon { animation: port-spin 0.8s linear infinite; }
@keyframes port-spin { to { transform: rotate(360deg); } }

.port-loading { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: var(--space-3); padding: var(--space-9) var(--space-4); color: var(--color-text-muted); }
.port-spinner { width: 26px; height: 26px; border-radius: 50%; border: 2.5px solid var(--color-border); border-top-color: var(--color-accent); animation: port-spin 0.8s linear infinite; }

.port-error { margin-bottom: var(--space-4); padding: var(--space-4) var(--space-5); font-size: var(--text-sm); color: var(--color-danger-ink); background: var(--color-danger-bg); border: 1px solid var(--color-danger-border); border-radius: var(--radius-md); flex-shrink: 0; }

.port-list { display: flex; flex-direction: column; gap: var(--space-2); }
.port-empty { text-align: center; padding: var(--space-9) var(--space-4); color: var(--color-text-muted); }
/* 空状态图标：一根细线图标直接浮在深底上，容易被读成「没加载出来」。
   给一层方底 + 细边，它才是一个完整的标识。
   盒子固定 44（= .qd-empty-icon），图标一律 20：早先靠 padding + content-box
   "适配任意尺寸"，结果 28/30/36/48 各自撑成 48~68，同屏不同页的图标底托大小不一。 */
.empty-icon {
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
  margin-bottom: var(--space-5);
}
.port-row { display: flex; align-items: center; gap: var(--space-3); padding: 9px var(--space-5); background: var(--color-card-bg); border: 1px solid var(--card-border-color); border-radius: var(--radius-md); transition: background var(--transition-fast); }
.port-row:hover { background: var(--color-bg-hover); }
/* QuickDock 自身监听的端口（内置 HTTP 静态服务等）：描边高亮，避免混在系统进程里认不出 */
.port-row.is-self { border: 1px solid var(--color-accent); background: var(--color-accent-bg); }
.port-row.is-self:hover { background: var(--color-accent-bg); }
.port-self-badge { margin-left: var(--space-3); font-size: var(--text-2xs); font-weight: 600; padding: 1px 5px; border-radius: var(--radius-xs); background: var(--color-accent); color: var(--color-accent-text); white-space: nowrap; }
.port-num { font-size: var(--text-base); font-weight: 600; color: var(--color-text-primary); font-variant-numeric: tabular-nums; min-width: 64px; }
.port-proto { font-size: var(--text-caption); font-weight: 600; padding: 1px var(--space-3); border-radius: var(--radius-xs); background: var(--color-bg-tertiary); color: var(--color-text-caption); min-width: 38px; text-align: center; }
.port-proto.proto-udp { color: var(--color-warning-ink); }
.port-pid { font-size: var(--text-caption); color: var(--color-text-caption); font-variant-numeric: tabular-nums; }
.port-name { flex: 1; min-width: 0; font-size: var(--text-md); color: var(--color-text-secondary); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.port-path { flex: 1.6; min-width: 0; font-size: var(--text-sm); color: var(--color-text-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-variant-numeric: tabular-nums; }
.port-kill { display: flex; align-items: center; gap: var(--space-2); font-size: var(--text-sm); padding: var(--space-2) 9px; border-radius: var(--radius-sm); cursor: pointer; border: 1px solid var(--color-border); background: transparent; color: var(--color-danger-ink); transition: background var(--transition-fast), color var(--transition-fast), border-color var(--transition-fast); }
.port-kill:hover { background: var(--color-danger-bg); border-color: var(--color-danger-border); }
.port-kill:disabled { color: var(--color-text-disabled); border-color: var(--color-border); cursor: default; }
/* 自身服务的结束按钮要一眼看出「比普通结束更危险」 */
.port-kill.is-self { border-color: var(--color-danger-border); background: var(--color-danger-bg); }
</style>
