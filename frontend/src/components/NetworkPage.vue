<script setup lang="ts">
/**
 * 网络活动页。
 *
 * 两个 tab 刻意分开，因为它们回答的是两个不同的问题：
 *   「其他程序」= 这台机器上还有谁在联网（只有 IP，看不到 URL）
 *   「后台模块」= QuickDock 自己连了哪些域名（域名准确，因为是它自己发起的）
 *
 * 前者是快照，点开才扫；后者是进程内记录，不落盘。两件事都不常驻采集，
 * 这是定位问题而不是功能问题——一个效率工具不该变成流量监控软件。
 */
import { ref, computed, onMounted, onActivated } from 'vue'
import { useI18n } from 'vue-i18n'
import { RefreshCw } from '@lucide/vue'
import PageHeader from './PageHeader.vue'
import QdSwitch from './QdSwitch.vue'
import { Snapshot, Connections, Clear } from '../../bindings/quickdock/services/netactivity/netactivityservice'
import { List as ListModules, SetEnabled as SetModuleEnabled } from '../../bindings/quickdock/services/moduleservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { useToast } from '../composables/useToast'

const { t } = useI18n()
const toast = useToast()

const props = withDefaults(defineProps<{
  /**
   * 嵌进设置里渲染。
   *
   * 两个差别，都是因为「宿主已经有自己的标题和滚动条」：
   *   · 不画 PageHeader——设置左侧菜单已经写明这是哪一页，再顶一个 46px 标题行
   *     等于同一句话说两遍；
   *   · 不自己撑满高度、不内嵌滚动——设置内容区统一滚动，套两层滚动条后
   *     鼠标滚到表格底部就没法继续滚页面了。
   * 页头消失后「刷新 / 清空」没有落脚处，改挂到 tab 行右侧。
   */
  embedded?: boolean
}>(), { embedded: false })

interface Conn {
  proto: string
  local: string
  remote: string
  state: string
  pid: number
  process: string
}

interface Agg {
  domain: string
  host: string
  count: number
  lastAt: string
  lastStatus: number
  lastError: string
  bytes: number
}

interface ModuleState {
  id: string
  enabled: boolean
  running: boolean
  network: boolean
  pages: string[]
}

const tab = ref<'apps' | 'self'>('apps')
const busy = ref(false)

const conns = ref<Conn[]>([])
const connTotal = ref(0)
const unsupported = ref(false)
const includeSystem = ref(false)
const onlyExternal = ref(true)
const hideListening = ref(true)

const entries = ref<Agg[]>([])
const modules = ref<ModuleState[]>([])

/** 后台模块清单：只有这四类会自主外发，与 netlog 的埋点一一对应。 */
const SELF_DOMAINS = ['feed', 'bookmarkHealth', 'monitor', 'update']

const shownConns = computed(() => {
  let list = conns.value
  if (onlyExternal.value) {
    // 排除明显的本机地址段：用户问「谁在联网」时，10.x/192.168.x 往往不是他要找的
    list = list.filter((c) => !isPrivate(c.remote))
  }
  if (hideListening.value) {
    list = list.filter((c) => c.state !== 'LISTEN')
  }
  return list
})

const groups = computed(() =>
  SELF_DOMAINS.map((d) => ({
    domain: d,
    rows: entries.value.filter((e) => e.domain === d),
  })),
)

function isPrivate(addr: string): boolean {
  if (!addr) return false
  // IPv6 是 [::1]:port 形式，直接 lastIndexOf(':') 会把地址本身切断。
  let host = addr
  if (addr.startsWith('[')) {
    const end = addr.indexOf(']')
    host = end > 0 ? addr.slice(1, end) : addr
  } else if (addr.includes(':')) {
    host = addr.slice(0, addr.lastIndexOf(':'))
  }
  return host.startsWith('10.')
    || host.startsWith('192.168.')
    || /^172\.(1[6-9]|2\d|3[01])\./.test(host)
    || host === '127.0.0.1'
    || host === '::1'
}

async function loadConns() {
  try {
    const res = unwrap<{ connections: Conn[]; total: number; unsupported: boolean }>(
      await Connections(includeSystem.value),
    )
    conns.value = res?.connections ?? []
    connTotal.value = res?.total ?? 0
    unsupported.value = !!res?.unsupported
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('NetworkPage:conns', e)
  }
}

async function loadSelf() {
  try {
    const res = unwrap<{ entries: Agg[] }>(await Snapshot())
    entries.value = res?.entries ?? []
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('NetworkPage:self', e)
  }
}

async function loadModules() {
  try {
    modules.value = unwrap<ModuleState[]>(await ListModules()) ?? []
  } catch (e) {
    logErr('NetworkPage:modules', e)
  }
}

async function refresh() {
  if (busy.value) return
  busy.value = true
  try {
    if (tab.value === 'apps') await loadConns()
    else {
      await loadSelf()
      await loadModules()
    }
  } finally {
    busy.value = false
  }
}

/** 切 tab 时按需加载：不打开「后台模块」就不去读记录，省一次 IPC。 */
async function switchTab(next: 'apps' | 'self') {
  tab.value = next
  await refresh()
}

function moduleEnabled(domain: string): boolean {
  return modules.value.find((m) => m.id === domain)?.enabled ?? true
}

/** 这里的开关与「设置 → 导航 → 后台模块」是同一个开关，不是第二套。 */
async function toggleModule(domain: string, enabled: boolean) {
  try {
    unwrap(await SetModuleEnabled(domain, enabled))
    await loadModules()
    toast.success(enabled ? t('modEnabledToast', { name: t(`mod_${domain}`) }) : t('modDisabledToast', { name: t(`mod_${domain}`) }))
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('NetworkPage:toggle', e)
    await loadModules()
  }
}

async function clearLog() {
  try {
    unwrap(await Clear())
    await loadSelf()
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('NetworkPage:clear', e)
  }
}

onMounted(() => { void refresh() })
onActivated(() => { void refresh() })
</script>

<template>
  <div class="net-page" :class="{ 'net-embedded': props.embedded }">
    <PageHeader v-if="!props.embedded">
      <template #titles>
        <h2 class="qd-page-title">{{ t('navNetwork') }}</h2>
        <span class="qd-page-sub">{{ t('netPageDesc') }}</span>
      </template>
      <template #actions>
        <button class="btn btn-secondary" :disabled="busy" @click="refresh">
          <RefreshCw :size="13" />{{ t('netRefresh') }}
        </button>
        <button v-if="tab === 'self'" class="btn btn-secondary" @click="clearLog">{{ t('netClearLog') }}</button>
      </template>
    </PageHeader>

    <!-- tab 行：嵌入时右侧带动作按钮（见 embedded 的注释），因此两者共处一行。 -->
    <div class="net-head-row">
      <div class="qd-viewtabs">
        <button :class="['qt-btn', { active: tab === 'apps' }]" @click="switchTab('apps')">{{ t('netTabApps') }}</button>
        <button :class="['qt-btn', { active: tab === 'self' }]" @click="switchTab('self')">{{ t('netTabSelf') }}</button>
      </div>
      <div v-if="props.embedded" class="net-head-actions">
        <button class="btn btn-secondary" :disabled="busy" @click="refresh">
          <RefreshCw :size="13" />{{ t('netRefresh') }}
        </button>
        <button v-if="tab === 'self'" class="btn btn-secondary" @click="clearLog">{{ t('netClearLog') }}</button>
      </div>
    </div>

    <!-- 其他程序 -->
    <section v-if="tab === 'apps'" class="net-panel">
      <p class="net-hint">{{ t('netAppsHint') }}</p>
      <div class="net-toolbar">
        <label class="net-check">
          <input v-model="onlyExternal" type="checkbox" />{{ t('netOnlyExternal') }}
        </label>
        <label class="net-check">
          <input v-model="hideListening" type="checkbox" />{{ t('netHideListening') }}
        </label>
        <label class="net-check">
          <input v-model="includeSystem" type="checkbox" @change="loadConns" />{{ t('netIncludeSystem') }}
        </label>
        <span class="net-count">{{ t('netConnCount', { n: shownConns.length, total: connTotal }) }}</span>
      </div>

      <p v-if="unsupported" class="net-empty">{{ t('netUnsupported') }}</p>
      <table v-else class="net-table">
        <thead>
          <tr>
            <th>{{ t('netColProcess') }}</th>
            <th class="net-col-pid">PID</th>
            <th class="net-col-proto">{{ t('netColProto') }}</th>
            <th>{{ t('netColRemote') }}</th>
            <th class="net-col-state">{{ t('netColState') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(c, i) in shownConns" :key="`${c.proto}-${c.local}-${c.remote}-${i}`">
            <td>{{ c.pid === 0 ? t('netKernelOwned') : c.process || t('netUnknownProcess') }}</td>
            <td class="net-col-pid mono">{{ c.pid }}</td>
            <td class="net-col-proto">{{ c.proto }}</td>
            <td class="mono">
              <template v-if="c.remote">{{ c.remote }}</template>
              <span v-else class="net-muted">{{ t('netUdpNoPeer') }}</span>
            </td>
            <td class="net-col-state">{{ c.state }}</td>
          </tr>
          <tr v-if="!shownConns.length">
            <td colspan="5" class="net-empty">{{ t('netNoConns') }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <!-- 后台模块 -->
    <section v-else class="net-panel">
      <p class="net-hint">{{ t('netSelfHint') }}</p>
      <div v-for="g in groups" :key="g.domain" class="net-group">
        <div class="net-group-head">
          <span class="net-group-name">{{ t(`mod_${g.domain}`) }}</span>
          <span v-if="!moduleEnabled(g.domain)" class="net-off">{{ t('netModuleOff') }}</span>
          <QdSwitch
            :model-value="moduleEnabled(g.domain)"
            :label="t(`mod_${g.domain}`)"
            @update:model-value="(v: boolean) => toggleModule(g.domain, v)"
          />
        </div>
        <table v-if="g.rows.length" class="net-table">
          <thead>
            <tr>
              <th>{{ t('netColHost') }}</th>
              <th class="net-col-count">{{ t('netColCount') }}</th>
              <th class="net-col-time">{{ t('netColLastAt') }}</th>
              <th class="net-col-state">{{ t('netColStatus') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in g.rows" :key="r.host">
              <td class="mono">{{ r.host }}</td>
              <td class="net-col-count">{{ r.count }}</td>
              <td class="net-col-time">{{ r.lastAt }}</td>
              <td class="net-col-state">
                <span v-if="r.lastError" class="net-err" :title="r.lastError">{{ t('netStatusError') }}</span>
                <template v-else>{{ r.lastStatus }}</template>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-else class="net-empty">{{ moduleEnabled(g.domain) ? t('netNoActivity') : t('netModuleOffDesc') }}</p>
      </div>
      <p class="net-foot">{{ t('netSelfFoot') }}</p>
    </section>
  </div>
</template>

<style scoped>
.net-page { display: flex; flex-direction: column; height: 100%; min-height: 0; padding: var(--space-5) var(--space-6); gap: var(--space-4); overflow: hidden; }
/* tab 行与右侧动作共处一行：嵌入时没有页头，动作按钮只能跟着 tab 走。 */
.net-head-row { display: flex; align-items: stretch; flex-shrink: 0; }
.net-head-row .qd-viewtabs { flex: 1; }
.net-head-actions { display: flex; align-items: center; gap: var(--space-2); }
/* 嵌进设置：宿主已有标题与滚动条，这里不再二次占满、不再二次滚动，
   但左右留白要自己给——宿主用 content-flush，外层不带内边距。 */
.net-embedded { padding: var(--space-5) var(--space-7) var(--space-6); height: auto; min-height: 0; overflow: visible; }
.net-embedded .net-panel { flex: none; overflow: visible; }
.net-panel { flex: 1; min-height: 0; display: flex; flex-direction: column; gap: var(--space-3); overflow: auto; }
.net-hint { margin: 0; font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.6; }
.net-toolbar { display: flex; align-items: center; gap: var(--space-5); flex-wrap: wrap; }
.net-check { display: inline-flex; align-items: center; gap: var(--space-2); font-size: var(--text-sm); color: var(--color-text-secondary); cursor: pointer; }
.net-count { margin-left: auto; font-size: var(--text-caption); color: var(--color-text-caption); }

.net-table { width: 100%; border-collapse: collapse; font-size: var(--text-sm); }
.net-table th { text-align: left; font-weight: 500; font-size: var(--text-caption); color: var(--color-text-caption); padding: var(--space-2) var(--space-3); border-bottom: 1px solid var(--color-border); position: sticky; top: 0; background: var(--color-bg-primary); }
.net-table td { padding: var(--space-2) var(--space-3); border-bottom: 1px solid var(--color-border); color: var(--color-text-secondary); }
.net-col-pid, .net-col-proto, .net-col-state, .net-col-count { width: 84px; }
.net-col-time { width: 150px; }
.mono { font-family: var(--font-mono, ui-monospace, monospace); }
.net-muted { color: var(--color-text-muted); }
.net-empty { padding: var(--space-5); text-align: center; font-size: var(--text-sm); color: var(--color-text-muted); margin: 0; }
.net-err { color: var(--color-danger, var(--color-text-secondary)); }

.net-group { display: flex; flex-direction: column; gap: var(--space-2); padding-bottom: var(--space-4); }
.net-group-head { display: flex; align-items: center; gap: var(--space-3); padding-bottom: var(--space-2); border-bottom: 1px solid var(--color-border); }
.net-group-name { font-size: var(--text-md); color: var(--color-text-primary); }
.net-off { font-size: var(--text-caption); color: var(--color-text-caption); }
.net-group-head > :last-child { margin-left: auto; }
.net-foot { margin: var(--space-4) 0 0; font-size: var(--text-caption); color: var(--color-text-muted); line-height: 1.6; }
</style>
