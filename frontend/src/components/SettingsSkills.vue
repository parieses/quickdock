<script setup lang="ts">
/**
 * 设置 → AI → 技能。
 *
 * 技能是数据目录 `skills/<名字>/SKILL.md`，跟着文件走；提示词是 `ai_prompts` 表里的
 * 一段正文，跟着库走（见 SettingsPrompts.vue 文件头）。两者入口也不同：技能是输入框
 * 里的 `/名字` 胶囊，由模型自己去读全文；提示词是直接填进输入框的正文。
 *
 * 这里只管「默认启用」，即 skills.json。它不是技能总开关：
 *   - 没在会话里选过技能的新/老对话 → 回落到这里勾的默认清单；
 *   - 本次对话要换技能 → 在输入框打 /名字 单独挑，记在 ai_conversations.skills。
 * 口径来自 services/ai/skills.go 文件头与 AISetSkillEnabled 的注释，文案不能写反。
 *
 * 技能本体一律以磁盘为准：界面不写 SKILL.md，避免「列表里改了描述、磁盘上还是旧的」
 * 两份状态打架。新增走三条路：跳到对话让 AI 找/建，或在这里上传 zip（本地/网址）。
 */
import { computed, inject, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { FolderOpen, Plus, RefreshCw, Search, Sparkles, Trash2, Upload } from '@lucide/vue'
import QdModal from './QdModal.vue'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import { navigate, pendingAskText } from '../composables/bridge'
import type { ApiResult } from '../../bindings/quickdock/services/models'
import type { AISkill } from '../types/ai'
import type { ToastAPI } from '../types'
import {
  AIDeleteSkill,
  AIGetSkills,
  AIImportSkillFromURL,
  AIImportSkillZip,
  AISetSkillEnabled,
} from '../../bindings/quickdock/services/ai/aiservice'
import { SelectLocalFile } from '../../bindings/quickdock/services/appservice'
import { RevealInExplorer } from '../../bindings/quickdock/services/system/systemservice'

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')
const emit = defineEmits<{ close: [] }>()

// SettingsModal 常驻挂载、只切 visible；父组件还要叠加「切到本分段」，
// 所以这里不能在 onMounted 就拉（那一刻数据库可能还没开）。
const props = defineProps<{ visible: boolean }>()

type SkillsResult = { dir?: string; skills?: AISkill[] }

const list = ref<AISkill[]>([])
const dir = ref('')
const loading = ref(false)
// 正在提交的技能名。后端每次都是「读 skills.json → 改一项 → 整份写回」，
// 两个开关并发会互相覆盖，所以提交期间把所有开关一起锁住，串行执行。
const busy = ref('')

const enabledCount = computed(() => list.value.filter((s) => s.enabled && !s.error).length)

// AIGetSkills 与 AISetSkillEnabled 都返回全量清单；若刷新请求先发后回，
// 会把较新的开关结果盖掉。用序号只认「最后发出的那次」。
let seq = 0
let applied = 0
function apply(data: SkillsResult | null, n: number) {
  if (!data || n < applied) return
  applied = n
  dir.value = data.dir || dir.value
  list.value = data.skills || []
}

async function load() {
  if (loading.value) return
  const n = ++seq
  loading.value = true
  try {
    apply(unwrap(await AIGetSkills()) as SkillsResult | null, n)
  } catch (e) {
    toast?.error(getErrorMessage(e))
    logErr('SettingsSkills:load', e)
  } finally {
    loading.value = false
  }
}

async function toggle(s: AISkill) {
  if (busy.value || s.error) return
  const n = ++seq
  busy.value = s.name
  try {
    // 不本地翻转：以回执里的磁盘扫描结果为准，失败时界面保持原状。
    apply(unwrap(await AISetSkillEnabled(s.name, !s.enabled)) as SkillsResult | null, n)
  } catch (e) {
    toast?.error(getErrorMessage(e))
    logErr('SettingsSkills:toggle', e)
  } finally {
    busy.value = ''
  }
}

// 删除技能：目录整份移进回收站（能恢复），再清掉默认启用清单。
// 内置技能后端会拒绝，这里也不给入口，免得点了只得到一句报错。
async function remove(s: AISkill) {
  if (busy.value || s.builtin) return
  if (!(await toast?.confirm(t('aiSkillsDeleteConfirm', { name: s.name })))) return
  const n = ++seq
  busy.value = s.name
  try {
    apply(unwrap(await AIDeleteSkill(s.name)) as SkillsResult | null, n)
    toast?.success(t('aiSkillsDeleted'))
  } catch (e) {
    reportError(e, 'SettingsSkills.remove', { fallback: t('aiSkillsDeleteFailed') })
    void load()
  } finally {
    busy.value = ''
  }
}

// ---- 添加技能：查找 / 上传 / 创建 ----
const addWrap = ref<HTMLElement | null>(null)
const addOpen = ref(false)
const uploadOpen = ref(false)
const skillUrl = ref('')
const uploading = ref(false)
let askSeq = 0

function onDocClick(e: MouseEvent) {
  if (addWrap.value && e.target instanceof Node && !addWrap.value.contains(e.target)) addOpen.value = false
}
onMounted(() => document.addEventListener('click', onDocClick))
onUnmounted(() => document.removeEventListener('click', onDocClick))

// 查找/创建都交给对话：AI 有工具能搜、能写文件，这里只负责把话术送过去。
function jumpToAsk(text: string) {
  addOpen.value = false
  pendingAskText.value = { text, seq: ++askSeq }
  navigate('ai')
  emit('close')
}
function findSkill() {
  jumpToAsk(t('aiSkillsFindPrompt'))
}
function createWithAI() {
  jumpToAsk(t('aiSkillsCreatePrompt'))
}

async function importResult(p: Promise<ApiResult | null>) {
  uploading.value = true
  try {
    apply(unwrap(await p) as SkillsResult | null, ++seq)
    toast?.success(t('aiSkillsImported'))
    uploadOpen.value = false
    skillUrl.value = ''
  } catch (e) {
    reportError(e, 'SettingsSkills.importResult', { fallback: t('aiSkillsUploadFailed') })
  } finally {
    uploading.value = false
  }
}

async function pickZip() {
  try {
    const path = unwrap<string>(await SelectLocalFile(t('aiSkillsPickZip')))
    if (!path) return
    await importResult(AIImportSkillZip(path))
  } catch (e) {
    reportError(e, 'SettingsSkills.pickZip', { fallback: t('aiSkillsUploadFailed') })
  }
}

async function importFromUrl() {
  const url = skillUrl.value.trim()
  if (!url) {
    toast?.error(t('aiSkillsUrlRequired'))
    return
  }
  await importResult(AIImportSkillFromURL(url))
}

function tileColor(name: string) {
  let h = 0
  for (const ch of name) h = (h * 31 + (ch.codePointAt(0) || 0)) % 360
  return `hsl(${h} 42% 42%)`
}
function tileInitial(name: string) {
  return [...name][0]?.toUpperCase() || '?'
}

async function openDir() {
  try {
    if (!dir.value) await load()
    if (!dir.value) return
    unwrap(await RevealInExplorer(dir.value))
    toast?.success(t('aiInstallSkillHint'))
  } catch (e) {
    toast?.error(getErrorMessage(e))
    logErr('SettingsSkills:openDir', e)
  }
}

// 单个 SKILL.md：RevealInExplorer 对文件走 revealFile（资源管理器里选中），
// 文件不存在时会退回打开父目录，正好覆盖「缺 SKILL.md」的技能。
async function openFile(s: AISkill) {
  try {
    unwrap(await RevealInExplorer(s.path))
  } catch (e) {
    toast?.error(getErrorMessage(e))
    logErr('SettingsSkills:openFile', e)
  }
}

// 每次切进这一页都重拉：技能目录可能被用户在资源管理器里改过，缓存会看不到新拷进来的。
watch(() => props.visible, (v) => {
  if (v) void load()
}, { immediate: true })
</script>

<template>
  <div class="section">
    <h3 class="section-title">{{ t('aiSkillsTitle') }}</h3>
    <p class="section-desc">{{ t('aiSkillsDesc') }}</p>

    <div class="action-row skill-actions">
      <div ref="addWrap" class="skill-add-wrap">
        <button class="btn btn-primary" @click="addOpen = !addOpen">
          <Plus :size="13" /> {{ t('aiSkillsAdd') }}
        </button>
        <div v-if="addOpen" class="skill-add-menu">
          <button @click="findSkill"><Search :size="14" /> {{ t('aiSkillsFind') }}</button>
          <button @click="addOpen = false; uploadOpen = true"><Upload :size="14" /> {{ t('aiSkillsUpload') }}</button>
          <button @click="createWithAI"><Sparkles :size="14" /> {{ t('aiSkillsCreate') }}</button>
        </div>
      </div>
      <button class="btn btn-secondary" :disabled="loading" @click="load()">
        <RefreshCw :size="13" /> {{ t('refresh') }}
      </button>
      <button class="btn btn-secondary" @click="openDir">
        <FolderOpen :size="13" /> {{ t('aiSkillsSetOpenDir') }}
      </button>
      <span class="skill-count">{{ t('aiSkillsSetCount', { n: list.length, m: enabledCount }) }}</span>
    </div>

    <p class="skill-hint">{{ t('aiSkillsSetScopeHint') }}</p>
    <p class="skill-hint">{{ t('aiSkillsSetInstallHint') }}</p>

    <div v-if="loading" class="result-hint">{{ t('loading') }}</div>
    <div v-else-if="!list.length" class="result-hint">{{ t('aiSkillsEmpty') }}</div>

    <div v-else class="skill-grid">
      <div v-for="s in list" :key="s.path || s.name" class="skill-card" :class="{ 'is-broken': !!s.error }">
        <div class="skill-card-top">
          <img v-if="s.icon" :src="s.icon" class="skill-card-icon" :alt="s.name" @error="s.icon = ''" />
          <div v-else class="skill-card-icon is-placeholder" :style="{ background: tileColor(s.name) }">
            {{ tileInitial(s.name) }}
          </div>
          <label class="skill-toggle" :title="t('aiSkillsSetDefaultTip')">
            <input
              type="checkbox"
              class="skill-check"
              :checked="s.enabled"
              :disabled="!!busy || !!s.error"
              @change="toggle(s)"
            />
            <span>{{ t('aiSkillsSetDefault') }}</span>
          </label>
        </div>
        <div class="skill-name">{{ s.name }}</div>
        <div class="skill-desc">{{ s.description || '—' }}</div>
        <div v-if="s.error" class="skill-error">{{ s.error }}</div>
        <div class="skill-path" :title="s.path">{{ s.path }}</div>
        <div class="skill-card-actions">
          <button class="skill-card-file" :title="t('aiSkillsSetOpenFile')" @click="openFile(s)">
            <FolderOpen :size="13" /> {{ t('aiSkillsSetOpenFile') }}
          </button>
          <button
            v-if="!s.builtin"
            class="skill-card-delete"
            :disabled="!!busy"
            :title="t('aiSkillsDelete')"
            @click="remove(s)"
          >
            <Trash2 :size="13" /> {{ t('aiSkillsDelete') }}
          </button>
          <span v-else class="skill-builtin" :title="t('aiSkillsBuiltinTip')">{{ t('aiSkillsBuiltin') }}</span>
        </div>
      </div>
    </div>

    <QdModal v-model="uploadOpen" :title="t('aiSkillsUpload')" width="480px">
      <button class="btn btn-secondary" :disabled="uploading" @click="pickZip">
        <Upload :size="13" /> {{ t('aiSkillsPickZip') }}
      </button>
      <div class="skill-or">{{ t('or') }}</div>
      <label class="field">
        <span class="field-label">{{ t('aiSkillsUrlLabel') }}</span>
        <input v-model="skillUrl" class="field-input" :placeholder="t('aiSkillsUrlPh')" @keyup.enter="importFromUrl" />
      </label>
      <p class="skill-hint">{{ t('aiSkillsUploadHint') }}</p>
      <template #footer>
        <button class="btn btn-secondary" :disabled="uploading" @click="uploadOpen = false">{{ t('cancel') }}</button>
        <button class="btn btn-primary" :disabled="uploading" @click="importFromUrl">{{ t('aiSkillsUrlImport') }}</button>
      </template>
    </QdModal>
  </div>
</template>

<style scoped>
/* 按钮沿用 .btn / .action-row 公共类，这里只排布工具行 */
.skill-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-3);
}
.skill-add-wrap { position: relative; }
.skill-add-menu {
  position: absolute;
  top: calc(100% + var(--space-2));
  left: 0;
  z-index: 5;
  display: flex;
  flex-direction: column;
  min-width: 160px;
  padding: var(--space-2);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-card-bg);
  box-shadow: var(--shadow-md);
}
.skill-add-menu button {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-primary);
  font-size: var(--text-sm);
  text-align: left;
  cursor: pointer;
}
.skill-add-menu button:hover { background: var(--color-bg-hover); }
.skill-count {
  margin-left: auto;
  font-size: var(--text-sm);
  color: var(--color-text-muted);
}
.skill-hint {
  margin: var(--space-4) 0 0;
  font-size: var(--text-sm);
  line-height: 1.6;
  color: var(--color-text-muted);
}
.skill-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: var(--space-4);
  margin-top: var(--space-5);
}
.skill-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
  padding: var(--space-5);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  background: var(--color-bg-tertiary);
}
.skill-card.is-broken { border-color: var(--color-warning); }
.skill-card-top { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--space-3); }
.skill-card-icon {
  width: 34px;
  height: 34px;
  flex: none;
  border-radius: var(--radius-sm);
  object-fit: cover;
}
.skill-card-icon.is-placeholder {
  display: grid;
  place-items: center;
  /* 占位底色由脚本按技能名生成，字色用「强调底上的浅字」token */
  color: var(--color-accent-text);
  font-size: var(--text-md);
  font-weight: 600;
}
.skill-name {
  font-size: var(--text-md);
  font-weight: 500;
  color: var(--color-text-primary);
  word-break: break-all;
}
.skill-error {
  align-self: flex-start;
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--color-danger-bg);
  font-size: var(--text-2xs);
  color: var(--color-danger-ink);
}
.skill-desc {
  display: -webkit-box;
  overflow: hidden;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  font-size: var(--text-sm);
  line-height: 1.5;
  color: var(--color-text-secondary);
}
.skill-path {
  overflow: hidden;
  font-size: var(--text-caption);
  line-height: 1.4;
  color: var(--color-text-caption);
  white-space: nowrap;
  text-overflow: ellipsis;
}
.skill-card-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  margin-top: auto;
}
.skill-card-file,
.skill-card-delete {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0;
  border: none;
  background: transparent;
  color: var(--color-text-caption);
  font-size: var(--text-caption);
  cursor: pointer;
}
.skill-card-file:hover { color: var(--color-text-primary); }
.skill-card-delete:hover { color: var(--color-danger-ink); }
.skill-card-delete:disabled { opacity: var(--opacity-disabled); cursor: not-allowed; }
.skill-builtin {
  font-size: var(--text-caption);
  color: var(--color-text-caption);
}
.skill-toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--text-xs);
  white-space: nowrap;
  color: var(--color-text-secondary);
  cursor: pointer;
}
.skill-check { margin: 0; cursor: pointer; }
.skill-check:disabled { cursor: not-allowed; color: var(--color-text-disabled); }
.skill-or {
  margin: var(--space-4) 0;
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  text-align: center;
}
</style>
