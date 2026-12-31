<script setup lang="ts">
/** 环境页 · AI 手机访问面板：开关、访问密码与手机连接地址。 */
import { reactive, ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { unwrap } from '../utils/api'
import { reportError } from '../utils/reportError'
import { copyToClipboard } from '../utils/clipboard'
import {
  AILanStatus,
  AILanSetEnabled,
  AILanSetPassword,
} from '../../bindings/quickdock/services/ai/aiservice'

const { t } = useI18n()
const status = reactive({ enabled: false, running: false, port: 9231, hasPassword: false, lanIP: '', url: '' })
const password = ref('')
const busy = ref(false)

async function load() {
  try {
    const d = unwrap(await AILanStatus()) as typeof status
    Object.assign(status, d)
  } catch (e) {
    reportError(e, 'EnvAiMobilePanel.load')
  }
}
async function setEnabled(on: boolean) {
  busy.value = true
  try {
    unwrap(await AILanSetEnabled(on))
    await load()
  } catch (e) {
    reportError(e, 'EnvAiMobilePanel.setEnabled')
    await load()
  } finally {
    busy.value = false
  }
}
async function savePassword() {
  busy.value = true
  try {
    unwrap(await AILanSetPassword(password.value))
    password.value = ''
    await load()
  } catch (e) {
    reportError(e, 'EnvAiMobilePanel.savePassword')
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>

<template>
  <section class="detail-block mcp-panel">
    <div class="block-head">
      <span class="block-title">{{ t('aiMobilePanelTitle') }}</span>
      <span class="block-count">{{ status.running ? t('svcRunning') : t('svcNotStarted') }}</span>
      <button class="link-btn import-btn" :disabled="busy" @click="load">{{ t('refresh') }}</button>
    </div>

    <label class="mcp-token-require">
      <input
        type="checkbox"
        :checked="status.enabled"
        :disabled="busy"
        @change="setEnabled(($event.target as HTMLInputElement).checked)"
      />
      <span>{{ t('aiMobileEnable') }}</span>
    </label>
    <p class="mcp-hint">{{ t('aiMobileEnableHint') }}</p>

    <div class="mcp-cfg-head"><span>{{ t('aiMobilePassword') }}</span></div>
    <div class="mcp-url-row">
      <input
        v-model="password"
        type="password"
        class="env-input"
        :placeholder="status.hasPassword ? t('aiMobilePasswordChange') : t('aiMobilePasswordSet')"
        autocomplete="new-password"
      />
      <button class="op-btn small" :disabled="busy || !password.trim()" @click="savePassword">{{ t('save') }}</button>
    </div>
    <p class="mcp-hint">{{ t('aiMobilePasswordHint') }}</p>

    <template v-if="status.running && status.url">
      <div class="mcp-cfg-head"><span>{{ t('aiMobileUrl') }}</span></div>
      <div class="mcp-url-row">
        <code class="mcp-url">{{ status.url }}</code>
        <button class="op-btn small" @click="copyToClipboard(status.url)">{{ t('copyAddr') }}</button>
      </div>
    </template>
    <div v-else-if="status.enabled" class="env-msg">{{ t('aiMobileNotRunning') }}</div>

    <div class="mcp-cfg-head"><span>{{ t('aiMobileRiskTitle') }}</span></div>
    <div class="env-msg error">{{ t('aiMobileRisk') }}</div>
  </section>
</template>

<style scoped>
/* 与 EnvWebdavPanel.vue 同款：EnvironmentPage.vue 的样式是 scoped，
   子组件必须自带一份，否则标题/输入框/按钮全退回浏览器默认外观。 */
.detail-block {
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  padding: 14px var(--space-6);
  box-shadow: var(--shadow-card);
}
.block-head { display: flex; align-items: center; gap: var(--space-4); margin-bottom: var(--space-5); }
.block-title { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); }
.block-count {
  font-size: var(--text-xs); padding: 1px 7px; border-radius: var(--radius-md);
  background: var(--color-bg-tertiary); color: var(--color-text-secondary);
}
.link-btn {
  display: inline-flex; align-items: center; justify-content: center; gap: var(--space-2);
  flex-shrink: 0; font-size: var(--text-xs); height: 24px; padding: 0 var(--space-4);
  border-radius: var(--radius-sm); cursor: pointer; border: 1px solid var(--color-border);
  background: transparent; color: var(--color-accent-ink); font-family: inherit;
}
.link-btn:hover { background: var(--color-accent-bg); }
.link-btn:disabled { color: var(--color-text-disabled); cursor: default; }
.import-btn { margin-left: auto; }

.mcp-token-require {
  display: flex; align-items: center; gap: var(--space-3);
  margin: var(--space-1) 0 var(--space-2);
  font-size: var(--text-sm); color: var(--color-text-secondary); cursor: pointer;
}
.mcp-hint { font-size: var(--text-caption); color: var(--color-text-caption); margin: 0 0 var(--space-4); }
.mcp-cfg-head {
  display: flex; align-items: center; justify-content: space-between;
  margin: var(--space-6) 0 var(--space-3);
  font-size: var(--text-md); color: var(--color-text-secondary);
}
.mcp-url-row { display: flex; align-items: center; gap: var(--space-3); margin: var(--space-2) 0; }
.mcp-url-row .env-input {
  flex: 1; min-width: 0;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  color: var(--color-text-primary); border-radius: var(--radius-sm);
  padding: 7px 9px; font-size: var(--text-sm); font-family: inherit; outline: none;
}
.mcp-url {
  flex: 1; min-width: 0; padding: var(--space-3) 10px; border-radius: var(--radius-sm);
  font-size: var(--text-sm); background: var(--color-bg-secondary); color: var(--color-text-primary);
  border: 1px solid var(--color-border); overflow-x: auto; white-space: nowrap;
}
</style>
