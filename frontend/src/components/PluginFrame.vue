<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GetPluginFrontendPage } from '../../bindings/quickdock/services/plugin/pluginservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { injectPluginBridge } from '../utils/pluginBridge'
import { usePluginHost } from '../composables/usePluginHost'

const props = defineProps<{
  pluginId: string
  /** 直接传入 init（inline 同窗口场景；避免走全局 pending init 单例） */
  getInit?: () => { text: string; command: string }
  /** 改用全局 pending init（独立窗口 / 分离场景） */
  usePendingInit?: boolean
}>()

const emit = defineEmits<{ (e: 'title', title: string): void }>()

const { t, locale } = useI18n()
const loading = ref(true)
const error = ref('')
const iframeSrc = ref('')
let blobUrl: string | null = null

const { onLoad } = usePluginHost({
  pluginId: () => props.pluginId,
  getInit: props.getInit,
  usePendingInit: props.usePendingInit,
})

// 模块级缓存：同一插件 + 主题 + 语言的前端页 HTML 只让后端构建一次，
// 之后 remount / reload 直接复用，避免每次都打 GetPluginFrontendPage（插件前端构建偏重）。
const pluginFrontendCache = new Map<string, string>()
function frontendCacheKey(id: string, theme: string, loc: string): string {
  return `${id}:${theme}:${loc}`
}

function currentThemeName(): string {
  return document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark'
}

async function buildHtml(): Promise<string | null> {
  const theme = currentThemeName()
  const loc = locale.value
  const key = frontendCacheKey(props.pluginId, theme, loc)
  const cached = pluginFrontendCache.get(key)
  if (cached) return cached
  const html = unwrap<string>(await GetPluginFrontendPage(props.pluginId, theme, loc))
  if (html) pluginFrontendCache.set(key, html)
  return html
}

async function loadFrontend() {
  loading.value = true
  error.value = ''
  // 重置前先释放旧 blob URL，避免内存泄漏（旧 iframe 即将被替换）
  if (blobUrl) {
    URL.revokeObjectURL(blobUrl)
    blobUrl = null
  }
  try {
    const html = await buildHtml()
    if (!html) {
      error.value = t('pluginNoFrontend')
      loading.value = false
      return
    }
    const titleMatch = html.match(/<title>([^<]*)<\/title>/)
    if (titleMatch) emit('title', titleMatch[1])
    const blob = new Blob([injectPluginBridge(html)], { type: 'text/html;charset=utf-8' })
    blobUrl = URL.createObjectURL(blob)
    iframeSrc.value = blobUrl
    loading.value = false
  } catch (e: any) {
    error.value = t('pluginLoadFailed') + ': ' + (e?.message || String(e))
    loading.value = false
  }
}

// 刷新/重置：重新拉取前端页并重建 iframe，使插件页回到初始状态
// （窗口与后端进程保持复用，符合隐藏-复用设计）。
function reload() {
  loadFrontend()
}

onMounted(loadFrontend)

onUnmounted(() => {
  if (blobUrl) URL.revokeObjectURL(blobUrl)
  blobUrl = null
})

defineExpose({ reload })
</script>

<template>
  <div class="pf-root">
    <div v-if="loading" class="pf-status">{{ t('loading') }}</div>
    <div v-else-if="error" class="pf-status pf-error">{{ error }}</div>
    <iframe
      v-else
      :src="iframeSrc"
      class="pf-iframe"
      sandbox="allow-scripts allow-modals allow-downloads"
      frameborder="0"
      @load="onLoad"
    />
  </div>
</template>

<style scoped>
.pf-root {
  flex: 1;
  display: flex;
  overflow: hidden;
  min-height: 0;
}
.pf-status {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--color-text-muted);
  font-size: var(--text-md);
  user-select: none;
}
.pf-error {
  color: var(--color-danger-ink);
  padding: 0 var(--space-8);
  text-align: center;
  line-height: 1.6;
}
/* iframe 自己不铺底：底色应当由**外壳**（独立窗口的 .plugin-window / 内联时的父容器）
   提供唯一一层，否则「.plugin-standalone + .plugin-window + iframe」三层半透明一叠，
   材质透过率只剩 12%，看着就是「窗口有材质、页面没有」。
   插件页自身若把 body 铺成实色（默认行为），这里透明与否都一样；
   插件改成 html[data-backdrop] body { background: transparent } 之后，材质就从这一层透出来。 */
.pf-iframe {
  flex: 1;
  width: 100%;
  border: none;
  background: transparent;
  /* 必须重置为 normal：iframe 文档的画布底色由「继承来的 color-scheme」决定，
     宿主根节点是 color-scheme:dark 时，透明文档的插件页会被 Chromium 整帧刷成
     白色（材质模式 html.qd-backdrop 下插件页 body 是透明的，表现为深色主题
     插件大面积白底）。显式 normal 让画布保持透明、透出外壳的深色层；
     插件页自身的原生控件配色由 qd-theme.css 里的显式 color-scheme 接管。 */
  color-scheme: normal;
}
</style>
