<script setup lang="ts">
/**
 * 「这个页面对应的后台模块被关掉了」提示条。
 *
 * 为什么必须有：用户在设置里关掉 RSS 抓取后，进入订阅页看到的还是旧条目，
 * 也没有任何报错——他会以为功能坏了，然后去提一个「订阅不更新」的 bug。
 * 一条能就地重新打开的提示，比设置页里的开关状态更早被他看到。
 *
 * 只在页面切换时取一次状态，不订阅事件：用户不会在同一页里关掉当前页的
 * 模块（那要跨到设置里去），切页时重读已经覆盖全部真实路径。
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { List as ListModules, SetEnabled } from '../../bindings/quickdock/services/moduleservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { useToast } from '../composables/useToast'

const props = defineProps<{ page: string }>()

const { t } = useI18n()
const toast = useToast()

interface ModuleState {
  id: string
  enabled: boolean
  running: boolean
  network: boolean
  pages: string[]
}

const modules = ref<ModuleState[]>([])
const enabling = ref(false)

const hit = computed(() =>
  modules.value.find((m) => !m.enabled && (m.pages ?? []).includes(props.page)),
)

async function load() {
  try {
    modules.value = unwrap<ModuleState[]>(await ListModules()) ?? []
  } catch (e) {
    // 提示条拉不到状态就不显示：它是解释性 UI，不能把自己变成新的错误源。
    logErr('ModuleOffNotice', e)
  }
}

watch(() => props.page, () => { void load() }, { immediate: true })

async function enable() {
  const m = hit.value
  if (!m || enabling.value) return
  enabling.value = true
  try {
    unwrap(await SetEnabled(m.id, true))
    await load()
    toast.success(t('modEnabledToast', { name: t(`mod_${m.id}`) }))
  } catch (e) {
    toast.error(getErrorMessage(e))
    logErr('ModuleOffNotice:enable', e)
  } finally {
    enabling.value = false
  }
}
</script>

<template>
  <div v-if="hit" class="mod-off">
    <span class="mod-off-text">{{ t('modOffNotice', { name: t(`mod_${hit.id}`) }) }}</span>
    <button class="mod-off-btn" :disabled="enabling" @click="enable">{{ t('modOffEnable') }}</button>
  </div>
</template>

<style scoped>
.mod-off {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-6);
  background: var(--color-bg-tertiary);
  border-bottom: 1px solid var(--color-border);
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
}
.mod-off-text { flex: 1; min-width: 0; }
.mod-off-btn {
  flex-shrink: 0;
  border: none;
  background: transparent;
  color: var(--color-accent-ink);
  font-family: inherit;
  font-size: var(--text-sm);
  cursor: pointer;
  padding: 0;
}
</style>
