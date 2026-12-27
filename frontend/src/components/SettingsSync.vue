<script setup lang="ts">
import { ref, watch, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import { RotateCcw, Trash2 } from '@lucide/vue'
import { unwrap } from '../utils/api'
import { formatBytes } from '../utils/bytes'
import { getErrorMessage } from '../utils/error'
import {
  GetSyncConfig,
  SetSyncConfig,
  SyncListBackends,
  SyncTestConnection,
  SyncExportBackup,
  SyncListBackups,
  SyncDownloadAndRestore,
  SyncDeleteBackup,
} from '../../bindings/quickdock/services/appservice'
import type { ToastAPI } from '../types'
import { useWorkspaceStore } from '../stores/workspace'

import { reportError } from '../utils/reportError'
const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!
const store = useWorkspaceStore()

const emit = defineEmits<{ close: [] }>()
const props = defineProps<{ visible: boolean }>()

// 后端列表（来自后端的 AvailableBackends，新增后端会自动出现在下拉框）
const backends = ref<{ type: string; name: string; desc: string }[]>([])
const syncType = ref('webdav')

// WebDAV 表单（作为同步后端的一种实现）
const webdavURL = ref('')
const webdavUser = ref('')
const webdavPass = ref('')

const msg = ref('')
const timer = ref<ReturnType<typeof setTimeout> | null>(null)
const backups = ref<{ name: string; size: number; time: string }[]>([])
const listError = ref('')
const loading = ref(false)

function showMsg(m: string, duration = 4000) {
  if (timer.value !== null) clearTimeout(timer.value)
  msg.value = m
  timer.value = setTimeout(() => { msg.value = ''; timer.value = null }, duration)
}

async function loadBackends() {
  try {
    const list = unwrap<{ type: string; name: string; desc: string }[]>(await SyncListBackends())
    backends.value = list ?? []
  } catch (e) {
    backends.value = []
    reportError(e, 'SettingsSync.loadBackends')
  }
}

async function loadConfig() {
  try {
    const data = unwrap<{
      type: string
      webdav: { url: string; username: string; password: string }
    }>(await GetSyncConfig())
    if (data) {
      syncType.value = data.type || 'webdav'
      webdavURL.value = data.webdav?.url || ''
      webdavUser.value = data.webdav?.username || ''
      webdavPass.value = data.webdav?.password || ''
    }
  } catch { /* 无配置时静默 */ }
}

/** 返回是否真的落盘：调用方（测试连接）必须据此判断，别再拿旧配置去测。 */
async function saveConfig(): Promise<boolean> {
  try {
    unwrap(await SetSyncConfig({
      type: syncType.value,
      webdav: { url: webdavURL.value, username: webdavUser.value, password: webdavPass.value },
    }))
    showMsg(t('saved'))
    return true
  } catch (e) {
    showMsg(t('saveFailed2') + ': ' + getErrorMessage(e))
    return false
  }
}

async function testConnection() {
  if (!webdavURL.value.trim()) {
    showMsg(t('webdavUrl') + ' ' + t('cannotBeEmpty'))
    return
  }
  loading.value = true
  try {
    // 保存失败就直接停：否则会拿库里的旧地址测出「成功」，与刚才的保存失败自相矛盾
    if (!await saveConfig()) return
    unwrap(await SyncTestConnection())
    showMsg(t('webdavTestSuccess'))
  } catch (e) { showMsg(t('webdavTestFailed') + ': ' + getErrorMessage(e)) }
  finally { loading.value = false }
}

async function createBackup() {
  loading.value = true
  try {
    unwrap(await SyncExportBackup())
    showMsg(t('backupCreated'))
    await listBackups()
  } catch (e) { showMsg(getErrorMessage(e)) }
  finally { loading.value = false }
}

async function listBackups() {
  listError.value = ''
  try {
    const list = unwrap<{ name: string; size: number; time: string }[]>(await SyncListBackups())
    backups.value = list ?? []
  } catch (e) {
    backups.value = []
    listError.value = getErrorMessage(e)
  }
}

async function restoreBackup(name: string) {
  if (!(await toast.confirm(t('confirmRestore')))) return
  loading.value = true
  try {
    unwrap(await SyncDownloadAndRestore(name))
    // 桌面端没有「刷新页面」入口：恢复后 emit close 关掉设置、store.initialize()
    // 重拉数据即可生效，提示文案不能再让用户去找不存在的刷新按钮。
    showMsg(t('restoreSuccessDesktop'))
    setTimeout(async () => { emit('close'); await store.initialize() }, 800)
  } catch (e) { showMsg(t('snapshotRestoreFailed') + ': ' + getErrorMessage(e)) }
  finally { loading.value = false }
}

async function deleteBackup(name: string) {
  if (!(await toast.confirm(t('confirmDelete')))) return
  try {
    unwrap(await SyncDeleteBackup(name))
    showMsg(t('deleted'))
    await listBackups()
  } catch (e) { showMsg(getErrorMessage(e)) }
}

watch(() => props.visible, (v) => {
  if (v) { loadBackends(); loadConfig(); listBackups() }
}, { immediate: true })
</script>

<template>
  <div class="section">
    <!-- 标题由设置页的分段栏提供（三个 tab 之一），这里不再重复写一遍 -->
    <p class="section-desc">{{ t('syncDesc') }}</p>

    <!-- 后端选择器：当前只有 WebDAV，未来 Git / 对象存储只需在后端注册即出现 -->
    <div class="field">
      <span class="field-label">{{ t('syncBackend') }}</span>
      <select v-model="syncType" class="field-input" :disabled="loading">
        <option v-for="b in backends" :key="b.type" :value="b.type">{{ b.name }} — {{ b.desc }}</option>
      </select>
    </div>

    <!-- WebDAV 配置（同步后端的一种实现） -->
    <div v-if="syncType === 'webdav'" class="webdav-form">
      <label class="field">
        <span class="field-label">URL</span>
        <input v-model="webdavURL" type="text" class="field-input" placeholder="https://example.com/remote.php/dav/" />
      </label>
      <label class="field">
        <span class="field-label">{{ t('webdavUsername') }}</span>
        <input v-model="webdavUser" type="text" class="field-input" />
      </label>
      <label class="field">
        <span class="field-label">{{ t('webdavPassword') }}</span>
        <input v-model="webdavPass" type="password" class="field-input" />
      </label>
      <div class="webdav-actions">
        <button class="btn btn-primary" @click="saveConfig" :disabled="loading">{{ t('save') }}</button>
        <button class="btn btn-secondary" @click="testConnection" :disabled="loading">{{ t('webdavTest') }}</button>
        <button class="btn btn-secondary" @click="createBackup" :disabled="loading">{{ t('syncCreateBackup') }}</button>
      </div>
      <p class="section-desc">{{ t('syncEncryptedHint') }}</p>
    </div>

    <p v-if="msg" class="result-hint">{{ msg }}</p>

    <div v-if="syncType === 'webdav'" class="webdav-backup-list">
      <h4>{{ t('webdavBackups') }}</h4>
      <p v-if="listError" class="result-hint error">{{ listError }}</p>
      <p v-else-if="!backups.length" class="result-hint">{{ t('webdavNoBackups') }}</p>
      <template v-else>
      <div v-for="b in backups" :key="b.name" class="snapshot-item">
        <div class="snapshot-item-info">
          <span class="snapshot-item-label">{{ b.name }}</span>
          <span class="snapshot-item-meta">
            {{ formatBytes(b.size, '') }}
            <template v-if="b.time"> · {{ b.time }}</template>
          </span>
        </div>
        <div class="snapshot-item-actions">
          <button class="action-btn" @click="restoreBackup(b.name)" :disabled="loading" :title="t('restore')">
            <RotateCcw :size="14" />
          </button>
          <button class="action-btn danger" @click="deleteBackup(b.name)" :disabled="loading" :title="t('delete')">
            <Trash2 :size="14" />
          </button>
        </div>
      </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.result-hint.error {
  color: var(--color-danger-ink);
}
</style>
