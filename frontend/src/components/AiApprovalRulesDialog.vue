<script setup lang="ts">
/**
 * 拦截规则速查：审批卡上的「查看拦截规则」就地弹出来，不再跳设置页。
 *
 * 原来这个入口直接 `emit('open-settings', 'ai:permission:approval')`：点一下就把人从
 * 正在跑的对话里扔到全屏设置页。可这一刻用户想知道的只有两件事——「为什么拦我」和
 * 「怎么放行」。一次跳转等于把对话、审批卡、那句上下文全藏起来，回来看还得再找一遍。
 *
 * 数据与设置页同一套：AIListApprovalRules / AIListApprovalGrants，改策略也走
 * AISetApprovalRule。所以这里改完，设置页那张表是一致的；底部仍留「完整权限设置」
 * 出口——工具开关、只读工具说明那些只有设置页有。
 *
 * 注意：调策略只影响**之后**发起的调用。已经在等你答复的这条仍要在审批卡上单独点，
 * 后端不会因为策略变成「直接执行」就自己放行（否则改一条默认值等于悄悄批准一次执行）。
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import QdModal from './QdModal.vue'
import {
  AIDeleteApprovalGrant,
  AIListApprovalGrants,
  AIListApprovalRules,
  AISetApprovalRule,
} from '../../bindings/quickdock/services/ai/aiservice'
import { GetValue, SetValue } from '../../bindings/quickdock/services/appservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { reportError } from '../utils/reportError'
import type { AIApprovalRuleView, AIGrantView, AIToolCall } from '../types/ai'

const props = defineProps<{
  open: boolean
  /** 正在等答复的那条调用：在表里标出来，省得用户自己一行行找。 */
  call?: AIToolCall | null
}>()

const emit = defineEmits<{
  (e: 'update:open', v: boolean): void
  (e: 'open-settings'): void
}>()

const { t } = useI18n()

const rules = ref<AIApprovalRuleView[]>([])
const grants = ref<AIGrantView[]>([])
/** 额外可信读取根目录：命中这些目录的只读工具不再弹越界确认卡。 */
const trustedDirs = ref<string[]>([])
const newDir = ref('')
const dirSaving = ref(false)
const TRUSTED_DIRS_KEY = 'qd_ai_trusted_read_dirs'
const loading = ref(false)
const error = ref('')
/** 正在保存的那一行：只锁这一行的下拉，改别的工具不必等它。 */
const saving = ref('')
const q = ref('')
const showReadOnly = ref(false)

const currentTool = computed(() => props.call?.name || '')

/** 当前命令 / 目标：与审批卡同口径，先让人对上「说的是哪一条」。 */
const currentTarget = computed(() => {
  const c = props.call
  if (!c) return ''
  try {
    const a = JSON.parse(c.args || '{}') as Record<string, unknown>
    const cmd = typeof a.command === 'string' ? a.command.trim() : ''
    if (cmd) return cmd
    for (const k of ['path', 'file_path', 'cwd', 'url', 'query', 'name']) {
      const v = a[k]
      if (typeof v === 'string' && v.trim()) return v.trim()
    }
    return ''
  } catch {
    return ''
  }
})

const currentMode = computed(() => rules.value.find((r) => r.tool === currentTool.value)?.mode || '')

const keyword = computed(() => q.value.trim().toLowerCase())
function hit(r: AIApprovalRuleView): boolean {
  const k = keyword.value
  if (!k) return true
  return r.tool.toLowerCase().includes(k) || (r.desc || '').toLowerCase().includes(k)
}

const editableRules = computed(() => rules.value.filter((r) => r.editable && hit(r)))
const readOnlyRules = computed(() => rules.value.filter((r) => !r.editable && hit(r)))

async function load() {
  loading.value = true
  error.value = ''
  try {
    // 三条查询并发：策略、放行记录与可信目录互不依赖，串行只是白等一倍。
    const [r, g, d] = await Promise.all([
      AIListApprovalRules(),
      AIListApprovalGrants(),
      GetValue(TRUSTED_DIRS_KEY),
    ])
    rules.value = unwrap<AIApprovalRuleView[]>(r) ?? []
    grants.value = unwrap<AIGrantView[]>(g) ?? []
    const raw = unwrap<string>(d) || ''
    try {
      const parsed = JSON.parse(raw) as unknown
      trustedDirs.value = Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
    } catch {
      trustedDirs.value = []
    }
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'AiApprovalRulesDialog.load')
  } finally {
    loading.value = false
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) return
    q.value = ''
    void load()
  },
  { immediate: true },
)

/** mode 传空串表示恢复默认（后端删掉这条覆盖）。 */
async function saveRule(rule: AIApprovalRuleView, mode: string) {
  saving.value = rule.tool
  error.value = ''
  try {
    unwrap(await AISetApprovalRule(rule.tool, mode))
    // 重拉而不是本地改：生效值可能被后端规整（读类直接回绝），
    // 本地改出来的「看起来成功了」比多一次请求贵得多。
    await load()
  } catch (e) {
    // 失败也要重拉：只回改本地 ref 拨不动已经被用户改过的 <select> DOM。
    await load().catch(() => {})
    error.value = getErrorMessage(e)
  } finally {
    saving.value = ''
  }
}

async function revoke(g: AIGrantView) {
  try {
    unwrap(await AIDeleteApprovalGrant(g.tool, g.kind, g.value, g.scope, g.workspace))
    grants.value = unwrap<AIGrantView[]>(await AIListApprovalGrants()) ?? []
  } catch (e) {
    reportError(e, 'AiApprovalRulesDialog.revoke')
  }
}

async function saveTrustedDirs(dirs: string[]) {
  dirSaving.value = true
  error.value = ''
  try {
    unwrap(await SetValue(TRUSTED_DIRS_KEY, JSON.stringify(dirs)))
    trustedDirs.value = dirs
  } catch (e) {
    error.value = getErrorMessage(e)
    reportError(e, 'AiApprovalRulesDialog.saveTrustedDirs')
  } finally {
    dirSaving.value = false
  }
}

function addDir() {
  const dir = newDir.value.trim()
  if (!dir || dirSaving.value || trustedDirs.value.includes(dir)) return
  newDir.value = ''
  void saveTrustedDirs([...trustedDirs.value, dir])
}

function removeDir(dir: string) {
  if (dirSaving.value) return
  void saveTrustedDirs(trustedDirs.value.filter((d) => d !== dir))
}

function scopeText(g: AIGrantView): string {
  return g.scope === 'global' ? t('aiGrantScopeGlobal') : t('aiGrantScopeWorkspace', { dir: g.workspace })
}

function modeText(mode: string): string {
  if (mode === 'ask') return t('aiApprovalModeAsk')
  if (mode === 'deny') return t('aiApprovalModeDeny')
  return t('aiApprovalModeAuto')
}

function close() {
  emit('update:open', false)
}

function openSettings() {
  close()
  emit('open-settings')
}
</script>

<template>
  <QdModal
    :model-value="open"
    :title="t('aiRulesDialogTitle')"
    width="min(880px, 94vw)"
    @update:model-value="emit('update:open', $event)"
  >
    <div class="ar-body">
      <p class="ar-desc">{{ t('aiRulesDialogDesc') }}</p>

      <!-- 当前这条：审批卡标题说的是「命中询问规则」，这里就得能一眼对上命中的是哪条 -->
      <div v-if="call" class="ar-current">
        <span class="ar-current-tag">{{ t('aiRulesDialogCurrent') }}</span>
        <code class="ar-tool">{{ call.name }}</code>
        <span v-if="currentTarget" class="ar-current-cmd">{{ currentTarget }}</span>
        <span v-if="currentMode" class="ar-current-mode">{{ modeText(currentMode) }}</span>
      </div>

      <input
        v-model="q"
        class="field-input ar-filter"
        :placeholder="t('aiRulesDialogFilter')"
        spellcheck="false"
      />

      <p v-if="error" class="ar-error">{{ error }}</p>
      <p v-else-if="loading && !rules.length" class="ar-hint">{{ t('aiUsageLoading') }}</p>

      <template v-else>
        <div class="ar-head">
          <span>{{ t('aiApprovalRuleTool') }}</span>
          <span class="ar-head-mode">{{ t('aiApprovalRulePolicy') }}</span>
        </div>

        <div
          v-for="r in editableRules"
          :key="r.tool"
          class="ar-row"
          :class="{ 'is-current': r.tool === currentTool, 'is-custom': r.custom }"
        >
          <div class="ar-tool-cell">
            <div class="ar-tool-line">
              <code class="ar-tool">{{ r.tool }}</code>
              <span v-if="r.level >= 2" class="ar-tag is-risk">{{ t('aiApprovalRuleRisk') }}</span>
              <span v-if="r.agentOnly" class="ar-tag">{{ t('aiApprovalRuleAgentOnly') }}</span>
            </div>
            <p v-if="r.desc" class="ar-tool-desc">{{ r.desc }}</p>
          </div>
          <div class="ar-mode-cell">
            <select
              class="field-input ar-select"
              :value="r.mode"
              :disabled="saving === r.tool"
              @change="saveRule(r, ($event.target as HTMLSelectElement).value)"
            >
              <option value="auto">{{ t('aiApprovalModeAuto') }}</option>
              <option value="ask">{{ t('aiApprovalModeAsk') }}</option>
              <option value="deny">{{ t('aiApprovalModeDeny') }}</option>
            </select>
            <button v-if="r.custom" class="ar-reset" @click="saveRule(r, '')">
              {{ t('aiApprovalRuleReset') }}
            </button>
          </div>
        </div>

        <p v-if="!editableRules.length" class="ar-hint">{{ t('aiRulesDialogEmpty') }}</p>

        <!-- 只读工具恒放行，默认收起：这一段是「查得到」，不是「要改」 -->
        <details v-if="readOnlyRules.length" class="ar-ro">
          <summary>{{ t('aiApprovalRuleReadOnly', { n: readOnlyRules.length }) }}</summary>
          <div
            v-for="r in readOnlyRules"
            :key="r.tool"
            class="ar-row is-ro"
            :class="{ 'is-current': r.tool === currentTool }"
          >
            <div class="ar-tool-cell">
              <div class="ar-tool-line">
                <code class="ar-tool">{{ r.tool }}</code>
                <span v-if="r.agentOnly" class="ar-tag">{{ t('aiApprovalRuleAgentOnly') }}</span>
              </div>
              <p v-if="r.desc" class="ar-tool-desc">{{ r.desc }}</p>
            </div>
            <div class="ar-mode-cell">
              <span class="ar-ro-mode">{{ t('aiApprovalModeAuto') }}</span>
            </div>
          </div>
          <p class="ar-hint">{{ t('aiApprovalRuleReadOnlyHint') }}</p>
        </details>

        <h4 class="ar-subtitle">{{ t('aiGrantTitle', { n: grants.length }) }}</h4>
        <p v-if="!grants.length" class="ar-hint">{{ t('aiGrantEmpty') }}</p>
        <div
          v-for="g in grants"
          :key="g.tool + '|' + g.kind + '|' + g.value + '|' + g.scope + '|' + g.workspace"
          class="ar-row is-grant"
        >
          <div class="ar-tool-cell">
            <div class="ar-tool-line">
              <code class="ar-tool">{{ g.tool }}</code>
            </div>
            <p v-if="g.note" class="ar-tool-desc">{{ g.note }}</p>
            <p class="ar-tool-desc">{{ scopeText(g) }}</p>
          </div>
          <div class="ar-mode-cell">
            <button class="ar-revoke" @click="revoke(g)">{{ t('aiGrantRevoke') }}</button>
          </div>
        </div>
        <p v-if="grants.length" class="ar-hint">{{ t('aiGrantHint') }}</p>

        <h4 class="ar-subtitle">{{ t('aiTrustedDirsTitle') }}</h4>
        <p class="ar-hint">{{ t('aiTrustedDirsHint') }}</p>
        <div v-for="dir in trustedDirs" :key="dir" class="ar-row is-grant">
          <div class="ar-tool-cell"><code class="ar-tool">{{ dir }}</code></div>
          <div class="ar-mode-cell">
            <button class="ar-revoke" :disabled="dirSaving" @click="removeDir(dir)">
              {{ t('aiTrustedDirsRemove') }}
            </button>
          </div>
        </div>
        <div class="ar-dir-add">
          <input
            v-model="newDir"
            class="field-input"
            :placeholder="t('aiTrustedDirsPlaceholder')"
            spellcheck="false"
            @keydown.enter="addDir"
          />
          <button class="btn btn-secondary" :disabled="dirSaving || !newDir.trim()" @click="addDir">
            {{ t('aiTrustedDirsAdd') }}
          </button>
        </div>
      </template>
    </div>

    <template #footer>
      <button class="btn btn-secondary" @click="openSettings">{{ t('aiRulesDialogOpenSettings') }}</button>
      <button class="btn btn-primary" @click="close">{{ t('close') }}</button>
    </template>
  </QdModal>
</template>

<style scoped>
/* body 的 padding / 滚动由 QdModal 提供，这里只管纵向节奏 */
.ar-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.ar-desc {
  margin: 0;
  font-size: var(--text-sm);
  line-height: 1.6;
  color: var(--color-text-muted);
}

/* 当前待审那条：整行底色 + 左侧强调边，和下面表格里的高亮行是同一套语义 */
.ar-current {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-left: 2px solid var(--color-accent);
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  font-size: var(--text-sm);
}

.ar-current-tag {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--radius-full);
  background: var(--color-bg-tertiary);
  color: var(--color-text-muted);
  font-size: var(--text-caption);
}

.ar-current-cmd {
  min-width: 0;
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  color: var(--color-text-secondary);
}

.ar-current-mode {
  flex: none;
  color: var(--color-warning-ink);
}

.ar-filter {
  width: 100%;
}

/* 表头与数据行共用一套列宽：两列用同一个 grid 模板才不会错位 */
.ar-head,
.ar-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 168px;
  gap: var(--space-4);
  align-items: center;
}

.ar-head {
  padding: 0 var(--space-3);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}

.ar-head-mode { text-align: right; }

.ar-row {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  border-left: 2px solid transparent;
}

.ar-row + .ar-row { border-top: 1px solid var(--color-border-light); }

/* 用户覆盖过的行给一点底色：默认值与「我改过的」要能分开 */
.ar-row.is-custom { background: var(--color-bg-secondary); }

.ar-row.is-current {
  border-left-color: var(--color-accent);
  background: var(--color-bg-hover);
}

.ar-row.is-ro {
  border-top: 1px solid var(--color-border-light);
  opacity: 0.9;
}

.ar-tool-cell { min-width: 0; }

.ar-tool-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.ar-tool {
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  color: var(--color-text-primary);
  word-break: break-all;
}

.ar-tag {
  flex: none;
  padding: 0 5px;
  border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary);
  color: var(--color-text-muted);
  font-size: var(--text-caption);
  line-height: 1.6;
}

.ar-tag.is-risk {
  background: var(--color-danger);
  color: var(--color-bg-primary);
}

.ar-tool-desc {
  margin: 2px 0 0;
  font-size: var(--text-caption);
  line-height: 1.5;
  color: var(--color-text-muted);
  word-break: break-word;
}

.ar-mode-cell {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2);
  min-width: 0;
}

.ar-select { flex: 1; min-width: 0; }

.ar-reset {
  flex: none;
  padding: 0;
  border: none;
  background: none;
  color: var(--color-accent-ink);
  font-size: var(--text-caption);
  cursor: pointer;
  white-space: nowrap;
}

.ar-reset:hover { text-decoration: underline; }

.ar-ro-mode {
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}

.ar-ro {
  border-radius: var(--radius-sm);
  background: var(--color-bg-secondary);
  padding: var(--space-1) var(--space-3);
}

.ar-ro > summary {
  padding: var(--space-2) 0;
  font-size: var(--text-sm);
  color: var(--color-text-secondary);
  cursor: pointer;
}

.ar-ro .ar-row { padding-left: 0; padding-right: 0; }

.ar-subtitle {
  margin: var(--space-2) 0 0;
  font-size: var(--text-md);
  font-weight: 600;
  color: var(--color-text-primary);
}

.ar-revoke {
  padding: 2px 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
  cursor: pointer;
}

.ar-revoke:hover {
  border-color: var(--color-danger);
  color: var(--color-danger-ink);
}

.ar-hint {
  margin: 0;
  font-size: var(--text-caption);
  line-height: 1.6;
  color: var(--color-text-muted);
}

.ar-error {
  margin: 0;
  font-size: var(--text-sm);
  color: var(--color-danger-ink);
}

.ar-dir-add {
  display: flex;
  gap: var(--space-2);
}
.ar-dir-add .field-input { flex: 1; min-width: 0; }
</style>
