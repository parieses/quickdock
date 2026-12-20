<script setup lang="ts">
/**
 * 环境页 · WebDAV 共享面板（连接地址、账号、共享目录、各平台挂载命令）。
 *
 * 逻辑在 useWebDAVPanel：自带 selectedId 监听（切到 webdav 时拉状态）。
 * 与页面唯一残留耦合是「运行中」状态——它来自本页 3s 轮询维护的 ui[] 缓存，
 * 由父组件算好作为 running prop 传入，避免子组件重复轮询。打开浏览器用 emit
 * 上抛给父组件的 openConsole（它依赖本页的 openExternal 错误处理约定）。
 * 从 EnvironmentPage.vue 拆出，父组件用 v-if="selected.id === 'webdav'" 控制挂载。
 */
import { toRef, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useWebDAVPanel } from '../composables/useWebDAVPanel'

const { t } = useI18n()

const props = defineProps<{
  selectedId: string
  /** 本页轮询维护的 builtin 服务运行状态 */
  running: boolean
}>()
const emit = defineEmits<{ openConsole: [port: number] }>()

const { webdavInfo, webdavURL, webdavExposed, webdavCmds, copyWebDAV, loadWebDAV } =
  useWebDAVPanel(toRef(props, 'selectedId'))

// useWebDAVPanel 的 watch(selectedId) 无 immediate：v-if 挂载时 id 已是 'webdav'、
// 不会再变，watch 不会触发。手动补一次首载。
onMounted(() => { void loadWebDAV() })
</script>

<template>
  <section class="detail-block mcp-panel">
    <div class="block-head">
      <span class="block-title">{{ t('webdavPanelTitle') }}</span>
      <span class="block-count">{{ running ? t('svcRunning') : t('svcNotStarted') }}</span>
      <button class="link-btn import-btn" @click="loadWebDAV">{{ t('refresh') }}</button>
    </div>

    <div class="mcp-url-row">
      <code class="mcp-url">{{ webdavURL }}</code>
      <button class="op-btn small" @click="copyWebDAV(webdavURL)">{{ t('copyAddr') }}</button>
      <button class="op-btn small" :disabled="!running" @click="emit('openConsole', webdavInfo.port)">{{ t('webdavOpenBrowser') }}</button>
    </div>

    <div class="mcp-level-row">
      <span class="mcp-label">{{ t('webdavAccount') }}</span>
      <code class="mcp-url">{{ webdavInfo.username }} / {{ webdavInfo.password }}</code>
      <button class="op-btn small" @click="copyWebDAV(webdavInfo.username + ' / ' + webdavInfo.password)">{{ t('webdavCopyAccount') }}</button>
    </div>

    <div class="mcp-level-row">
      <span class="mcp-label">{{ t('webdavRoot') }}</span>
      <code class="mcp-url">{{ webdavInfo.root || '—' }}</code>
      <button class="op-btn small" @click="copyWebDAV(webdavInfo.root)">{{ t('webdavCopyPath') }}</button>
    </div>

    <div class="mcp-level-row">
      <span class="mcp-label">{{ t('webdavMode') }}</span>
      <span class="mcp-hint">{{ webdavInfo.readOnly ? t('webdavModeReadOnly') : t('webdavModeReadWrite') }}</span>
    </div>

    <div v-if="!running" class="env-msg">
      {{ t('webdavNotRunning') }}
    </div>

    <template v-if="webdavExposed">
      <div class="mcp-cfg-head">
        <span>{{ t('webdavListenAll') }}</span>
      </div>
      <div class="env-msg error">
        {{ t('webdavExposedWarn') }}
      </div>
    </template>

    <div class="mcp-cfg-head">
      <span>{{ t('webdavClientAccess') }}</span>
    </div>
    <template v-for="c in webdavCmds" :key="c.label">
      <div class="mcp-cfg-head">
        <span>{{ c.label }}</span>
        <button class="op-btn small" @click="copyWebDAV(c.cmd)">{{ t('copy') }}</button>
      </div>
      <pre class="mcp-code">{{ c.cmd }}</pre>
    </template>

    <div class="mcp-cfg-head">
      <span>{{ t('webdavConfigFile') }}</span>
      <button class="op-btn small" @click="copyWebDAV(webdavInfo.path)">{{ t('copy') }}</button>
    </div>
    <pre class="mcp-code">{{ webdavInfo.path || '—' }}</pre>
  </section>
</template>
