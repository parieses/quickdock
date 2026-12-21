<script setup lang="ts">
/**
 * 诊断页「内存」读数条：挂在日志页底部（日志占用上方），默认收起成一行摘要，
 * 展开显示分组明细。
 *
 * 宿主侧读数来自 Go 的 GetMemorySnapshot（进程内存 / Go 堆 / OCR 加载状态 / 窗口数）；
 * WebView 渲染进程的 JS 堆与 AI 页面缓存由前端探针提供（见 utils/memoryDiag）。
 * 每 2 秒轮询一次，页面不可见时由 usePollScheduler 自动暂停。
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronUp, Cpu, RefreshCw } from '@lucide/vue'
import { GetMemorySnapshot } from '../../bindings/quickdock/services/diag/diagservice'
import { unwrap } from '../utils/api'
import { formatBytes } from '../utils/bytes'
import { logErr } from '../utils/logger'
import { usePollScheduler } from '../composables/usePollScheduler'
import {
  collectAiCacheStats, readWebViewMemory,
  type AiCacheStats, type WebViewMemory,
} from '../utils/memoryDiag'

interface ProcessMemory {
  workingSet: number
  peakWorkingSet: number
  privateBytes: number
  pagedPool: number
  nonPagedPool: number
}
interface GoMemory {
  heapAlloc: number
  heapInuse: number
  heapReleased: number
  heapSys: number
  stackInuse: number
  heapObjects: number
  sys: number
  nextGC: number
  numGC: number
}
interface OCRMemory {
  engine: string
  loaded: boolean
  modelsReady: boolean
  downloading: boolean
}
interface WindowStats {
  visible: number
  created: number
}
/** 一个会创建独立 WebView 窗口的模块；每个已创建窗口 = 1 个 WebView2 渲染进程 */
interface WindowModule {
  id: string
  created: boolean
  visible: boolean
  /** 聚合行（插件独立窗口）的数量，其余行为 0/缺省 */
  count?: number
}
interface MemorySnapshot {
  collectedAt: string
  process: ProcessMemory
  go: GoMemory
  ocr: OCRMemory
  windows: WindowStats
  modules?: WindowModule[]
}

const { t } = useI18n()
const snap = ref<MemorySnapshot | null>(null)
const webview = ref<WebViewMemory>(readWebViewMemory())
const aiCache = ref<AiCacheStats>(collectAiCacheStats())
const expanded = ref(false)
const errorMsg = ref('')

const POLL_MS = 2000
const poll = usePollScheduler(async () => {
  try {
    const res = unwrap<MemorySnapshot>(await GetMemorySnapshot())
    if (res) snap.value = res
    errorMsg.value = ''
  } catch (e) {
    // 轮询失败不弹 toast（每 2 秒一次会刷屏）：保留上一次读数，只记日志并在条上提示。
    errorMsg.value = t('diagMemReadFailed')
    logErr('MemoryDiagPanel:snapshot', e)
  }
  // 前端读数与 IPC 无关，失败那次也照常刷新（它们只读内存状态，不会失败）。
  webview.value = readWebViewMemory()
  aiCache.value = collectAiCacheStats()
}, { interval: POLL_MS })

// 折叠态只取一次摘要，不轮询：面板挂在日志页底部，日志页数据读出来后 DOM 很大
// （最多 5000 行），2 秒一轮的 IPC + 重渲染会和关设置/切页的卸载抢主线程，
// 表现为「从日志页关闭/切换卡一下」。展开后才持续刷新（看明细才需要实时），收起即停。
watch(expanded, (v) => {
  if (v) {
    poll.start()
    void poll.runNow()
  } else {
    poll.stop()
  }
})
onMounted(() => {
  // 折叠态也先拉一次：摘要行（工作集 / Go 堆 / JS 堆 / OCR / 窗口数 / AI 缓存）要有初始值
  void poll.runNow()
})
onUnmounted(() => { poll.stop() })

const proc = computed(() => snap.value?.process ?? null)
const goMem = computed(() => snap.value?.go ?? null)
const ocr = computed(() => snap.value?.ocr ?? null)
const windows = computed(() => snap.value?.windows ?? null)

// 模块 id → i18n 键（后端只给稳定 id，文案走双字典；未知 id 原样兜底显示）
const MODULE_LABEL: Record<string, string> = {
  main: 'diagModMain',
  clipboard: 'diagModClipboard',
  palette: 'diagModPalette',
  note: 'diagModNote',
  ssh: 'diagModSsh',
  editor: 'diagModEditor',
  winmgr: 'diagModWinmgr',
  plugin: 'diagModPlugin',
}

const modules = computed(() => (snap.value?.modules ?? []).map((m) => {
  const state = m.visible ? 'visible' : m.created ? 'hidden' : 'off'
  const stateText = state === 'visible'
    ? t('diagModStateVisible')
    : state === 'hidden'
      ? t('diagModStateHidden')
      : t('diagModStateOff')
  return {
    id: m.id,
    label: t(MODULE_LABEL[m.id] ?? m.id),
    count: m.count ?? 0,
    state,
    stateText,
  }
}))

const ocrSummary = computed(() => {
  const o = ocr.value
  if (!o) return '—'
  if (o.downloading) return t('diagMemOcrDownloading')
  return o.loaded ? t('diagMemOcrLoaded') : t('diagMemOcrUnloaded')
})

const ocrEngine = computed(() => {
  const id = (ocr.value?.engine || '').toLowerCase()
  if (!id) return '—'
  if (id === 'native') return t('diagMemEngineNative')
  if (id === 'paddle') return t('diagMemEnginePaddle')
  return id
})

const showBytes = (n: number) => formatBytes(n, '—')
function itemLabel(key: string): string {
  return t(key)
}
</script>

<template>
  <section class="mem-diag">
    <div class="mem-summary">
      <div class="mem-title">
        <Cpu :size="13" />
        <span>{{ t('diagMemTitle') }}</span>
      </div>
      <div class="mem-chips">
        <span class="mem-chip">
          <em>{{ t('diagMemWorkingSet') }}</em>
          <b>{{ proc ? showBytes(proc.workingSet) : '—' }}</b>
        </span>
        <span class="mem-chip">
          <em>{{ t('diagMemGoHeap') }}</em>
          <b>{{ goMem ? showBytes(goMem.heapAlloc) : '—' }}</b>
        </span>
        <span class="mem-chip">
          <em>{{ t('diagMemWebViewHeap') }}</em>
          <b>{{ webview.heapSupported ? showBytes(webview.usedJSHeapSize) : '—' }}</b>
        </span>
        <span class="mem-chip">
          <em>{{ t('diagMemOcr') }}</em>
          <b>{{ ocrSummary }}</b>
        </span>
        <span class="mem-chip">
          <em>{{ t('diagMemWindows') }}</em>
          <b>{{ windows ? `${windows.visible}/${windows.created}` : '—' }}</b>
        </span>
        <span class="mem-chip">
          <em>{{ t('diagMemAiCache') }}</em>
          <b>{{ t('diagMemEntries', { n: aiCache.entries }) }}</b>
        </span>
      </div>
      <div class="mem-actions">
        <button class="mem-btn" :title="t('diagMemRefresh')" @click="void poll.runNow()">
          <RefreshCw :size="12" />
        </button>
        <button class="mem-btn" :aria-expanded="expanded" @click="expanded = !expanded">
          <ChevronUp v-if="expanded" :size="12" />
          <ChevronDown v-else :size="12" />
          {{ expanded ? t('diagMemCollapse') : t('diagMemDetails') }}
        </button>
      </div>
    </div>
    <p v-if="errorMsg" class="mem-error">{{ errorMsg }}</p>

    <div v-if="expanded" class="mem-grid">
      <div class="mem-card">
        <h4>{{ t('diagMemSecProcess') }}</h4>
        <dl v-if="proc" class="mem-rows">
          <div><dt>{{ t('diagMemWorkingSet') }}</dt><dd>{{ showBytes(proc.workingSet) }}</dd></div>
          <div><dt>{{ t('diagMemPeakWorkingSet') }}</dt><dd>{{ showBytes(proc.peakWorkingSet) }}</dd></div>
          <div><dt>{{ t('diagMemPrivateBytes') }}</dt><dd>{{ showBytes(proc.privateBytes) }}</dd></div>
          <div><dt>{{ t('diagMemPagedPool') }}</dt><dd>{{ showBytes(proc.pagedPool) }}</dd></div>
          <div><dt>{{ t('diagMemNonPagedPool') }}</dt><dd>{{ showBytes(proc.nonPagedPool) }}</dd></div>
        </dl>
        <p v-else class="mem-none">—</p>
      </div>

      <div class="mem-card">
        <h4>{{ t('diagMemSecGo') }}</h4>
        <dl v-if="goMem" class="mem-rows">
          <div><dt>{{ t('diagMemGoHeapAlloc') }}</dt><dd>{{ showBytes(goMem.heapAlloc) }}</dd></div>
          <div><dt>{{ t('diagMemGoHeapInuse') }}</dt><dd>{{ showBytes(goMem.heapInuse) }}</dd></div>
          <div><dt>{{ t('diagMemGoHeapReleased') }}</dt><dd>{{ showBytes(goMem.heapReleased) }}</dd></div>
          <div><dt>{{ t('diagMemGoHeapSys') }}</dt><dd>{{ showBytes(goMem.heapSys) }}</dd></div>
          <div><dt>{{ t('diagMemGoStackInuse') }}</dt><dd>{{ showBytes(goMem.stackInuse) }}</dd></div>
          <div><dt>{{ t('diagMemGoHeapObjects') }}</dt><dd>{{ goMem.heapObjects }}</dd></div>
          <div><dt>{{ t('diagMemGoSys') }}</dt><dd>{{ showBytes(goMem.sys) }}</dd></div>
          <div><dt>{{ t('diagMemGoNextGC') }}</dt><dd>{{ showBytes(goMem.nextGC) }}</dd></div>
          <div><dt>{{ t('diagMemGoNumGC') }}</dt><dd>{{ goMem.numGC }}</dd></div>
        </dl>
        <p v-else class="mem-none">—</p>
      </div>

      <div class="mem-card">
        <h4>{{ t('diagMemSecWebView') }}</h4>
        <dl v-if="webview.heapSupported" class="mem-rows">
          <div><dt>{{ t('diagMemWvUsed') }}</dt><dd>{{ showBytes(webview.usedJSHeapSize) }}</dd></div>
          <div><dt>{{ t('diagMemWvTotal') }}</dt><dd>{{ showBytes(webview.totalJSHeapSize) }}</dd></div>
          <div><dt>{{ t('diagMemWvLimit') }}</dt><dd>{{ showBytes(webview.jsHeapSizeLimit) }}</dd></div>
          <div v-if="webview.deviceMemoryGB > 0">
            <dt>{{ t('diagMemWvDevice') }}</dt>
            <dd>{{ webview.deviceMemoryGB }} GB</dd>
          </div>
        </dl>
        <p v-else class="mem-none">{{ t('diagMemWvHeapUnsupported') }}</p>
        <div class="mem-subhead">
          <span>{{ t('diagMemAiCache') }}</span>
          <b>{{ t('diagMemEntries', { n: aiCache.entries }) }}</b>
          <span v-if="aiCache.bytes > 0" class="mem-dim">· {{ showBytes(aiCache.bytes) }}</span>
        </div>
        <ul v-if="aiCache.items.length" class="mem-cache-list">
          <li v-for="it in aiCache.items" :key="it.key">
            <span>{{ itemLabel(it.key) }}</span>
            <b>{{ t('diagMemEntries', { n: it.entries }) }}<template v-if="it.bytes"> · {{ showBytes(it.bytes) }}</template></b>
          </li>
        </ul>
        <p v-else class="mem-none">{{ t('diagMemAiCacheEmpty') }}</p>
      </div>

      <div class="mem-card">
        <h4>{{ t('diagMemSecOcr') }}</h4>
        <dl v-if="ocr" class="mem-rows">
          <div><dt>{{ t('diagMemOcrEngine') }}</dt><dd>{{ ocrEngine }}</dd></div>
          <div><dt>{{ t('diagMemOcrState') }}</dt><dd>{{ ocrSummary }}</dd></div>
          <div><dt>{{ t('diagMemOcrModels') }}</dt><dd>{{ ocr.modelsReady ? t('diagMemModelsReady') : t('diagMemModelsMissing') }}</dd></div>
        </dl>
        <p v-else class="mem-none">—</p>
        <h4 class="mem-second-title">{{ t('diagMemSecWindows') }}</h4>
        <dl v-if="windows" class="mem-rows">
          <div><dt>{{ t('diagMemWinVisible') }}</dt><dd>{{ windows.visible }}</dd></div>
          <div><dt>{{ t('diagMemWinCreated') }}</dt><dd>{{ windows.created }}</dd></div>
        </dl>
        <p v-else class="mem-none">—</p>
        <template v-if="modules.length">
          <div class="mem-subhead">
            <span>{{ t('diagMemSecModules') }}</span>
          </div>
          <ul class="mem-mod-list">
            <li v-for="m in modules" :key="m.id" :class="{ 'is-on': m.state !== 'off' }">
              <span class="mem-mod-name">{{ m.label }}<template v-if="m.count > 1"> ×{{ m.count }}</template></span>
              <b class="mem-mod-state" :class="'is-' + m.state">{{ m.stateText }}</b>
            </li>
          </ul>
          <p class="mem-hint">{{ t('diagModHint') }}</p>
        </template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.mem-diag {
  flex-shrink: 0;
  border-top: 1px solid var(--color-border);
  background: var(--color-bg-secondary);
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
}
.mem-summary {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-4);
  min-height: 34px;
  flex-wrap: wrap;
}
.mem-title {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  color: var(--color-text-primary);
  font-weight: 600;
  font-size: var(--text-caption);
}
.mem-chips {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex: 1;
  min-width: 0;
  flex-wrap: wrap;
}
.mem-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.mem-chip em {
  font-style: normal;
  color: var(--color-text-muted);
  font-size: var(--text-caption);
}
.mem-chip b { font-weight: 600; color: var(--color-text-primary); }
.mem-actions { display: inline-flex; align-items: center; gap: var(--space-1); flex-shrink: 0; }
.mem-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-caption);
  cursor: pointer;
}
.mem-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.mem-error {
  margin: 0;
  padding: 0 var(--space-4) var(--space-2);
  color: var(--color-danger);
  font-size: var(--text-caption);
}
.mem-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
  gap: var(--space-3);
  padding: 0 var(--space-4) var(--space-3);
  max-height: 42vh;
  overflow: auto;
}
.mem-card {
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  padding: var(--space-3);
  min-width: 0;
}
.mem-card h4 {
  margin: 0 0 var(--space-2);
  font-size: var(--text-caption);
  font-weight: 600;
  color: var(--color-text-primary);
}
.mem-second-title { margin-top: var(--space-3) !important; }
.mem-rows { margin: 0; display: flex; flex-direction: column; gap: 4px; }
.mem-rows > div { display: flex; justify-content: space-between; gap: var(--space-2); }
.mem-rows dt { color: var(--color-text-muted); }
.mem-rows dd { margin: 0; color: var(--color-text-primary); font-variant-numeric: tabular-nums; }
.mem-subhead {
  display: flex;
  align-items: baseline;
  gap: 6px;
  margin-top: var(--space-3);
  padding-top: var(--space-2);
  border-top: 1px dashed var(--color-border);
  font-size: var(--text-caption);
}
.mem-subhead b { color: var(--color-text-primary); }
.mem-dim { color: var(--color-text-muted); }
.mem-cache-list { list-style: none; margin: var(--space-2) 0 0; padding: 0; display: flex; flex-direction: column; gap: 4px; }
.mem-cache-list li { display: flex; justify-content: space-between; gap: var(--space-2); }
.mem-cache-list b { font-weight: 500; color: var(--color-text-primary); font-variant-numeric: tabular-nums; }
.mem-none { margin: var(--space-2) 0 0; color: var(--color-text-muted); font-size: var(--text-caption); }
.mem-mod-list { list-style: none; margin: var(--space-2) 0 0; padding: 0; display: flex; flex-direction: column; gap: 4px; }
.mem-mod-list li { display: flex; justify-content: space-between; gap: var(--space-2); color: var(--color-text-muted); }
.mem-mod-list li.is-on .mem-mod-name { color: var(--color-text-primary); }
.mem-mod-state { font-weight: 500; font-variant-numeric: tabular-nums; white-space: nowrap; }
.mem-mod-state.is-visible { color: var(--color-success); }
.mem-mod-state.is-hidden { color: var(--color-text-secondary); }
.mem-mod-state.is-off { color: var(--color-text-muted); font-weight: 400; }
.mem-hint { margin: var(--space-2) 0 0; color: var(--color-text-muted); font-size: var(--text-caption); line-height: 1.5; }
</style>
