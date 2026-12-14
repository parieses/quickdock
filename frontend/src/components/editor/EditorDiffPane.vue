<script setup lang="ts">
/**
 * 编辑器内的单文件差异视图：左右两栏分别是「更改前 / 更改后」。
 *
 * 数据来源是 services/git.GitFileDiff（只读），前端只解析 unified 文本。
 * 之所以不做成第二个 GitPage：那个页面围绕「仓库 + 提交列表 + 暂存提交」设计，
 * 编辑器里只想要「这一个文件改之前长什么样、现在长什么样」，塞整套进来会把
 * 侧栏的日常查看变成一次上下文切换。
 *
 * 三种对比维度：
 *   head      HEAD ↔ 工作区（默认：SCM 列表里看到的就是这个）
 *   cached    HEAD ↔ 索引区（已暂存的部分）
 *   unstaged  索引区 ↔ 工作区（还没暂存的部分）
 * 四种呈现：并排 / 统一 / 完整旧版 / 完整新版。后两种直接展示后端带回来的全文，
 * 让「我要看改之前整份文件」不必在 hunk 之间拼。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Columns2, ExternalLink, FileText, Loader, RefreshCw, Rows3 } from '@lucide/vue'
import { GitFileDiff, GitStage, GitUnstage } from '../../../bindings/quickdock/services/git/gitservice'
import { unwrap } from '../../utils/api'
import { getErrorMessage } from '../../utils/error'
import { diffSideRows, diffUnifiedLines } from '../../utils/editorDiff'

interface DiffData {
  path: string
  mode: Mode
  diff: string
  old: string
  new: string
  binary: boolean
  truncated: boolean
  empty: boolean
}

type Mode = 'head' | 'cached' | 'unstaged'
type View = 'side' | 'unified' | 'old' | 'new'

const props = defineProps<{
  /** 仓库顶层：git 命令的 -C 参数 */
  repoRoot: string
  /** 仓库相对路径（git status 给出的那个） */
  file: string
  /** 工作区里的绝对路径，用于「打开源文件」 */
  absPath: string
  /** porcelain 两位状态码，第一位非空格表示已暂存 */
  status: string
}>()

const emit = defineEmits<{
  (e: 'open-source'): void
  /** 暂存状态变了：页面据此刷新 SCM 清单与角标 */
  (e: 'changed'): void
}>()

const { t } = useI18n()
const MODES: Mode[] = ['head', 'cached', 'unstaged']
/** 不用模板里拼 i18n key：静态检查看不到拼出来的 key，漏文案不会报错 */
function modeLabel(m: Mode): string {
  if (m === 'head') return t('editorScmDiffModeHead')
  if (m === 'cached') return t('editorScmDiffModeCached')
  return t('editorScmDiffModeUnstaged')
}

const mode = ref<Mode>('head')
const view = ref<View>('side')
const data = ref<DiffData | null>(null)
const loading = ref(false)
const error = ref('')
const busy = ref(false)

const staged = computed(() => {
  const c = (props.status || '').charAt(0)
  return c !== ' ' && c !== '?' && c !== '!'
})

const side = computed(() => diffSideRows(data.value?.diff ?? ''))
const unified = computed(() => diffUnifiedLines(data.value?.diff ?? ''))

async function load() {
  loading.value = true
  error.value = ''
  try {
    const r = unwrap<DiffData>(await GitFileDiff(props.repoRoot, props.file, mode.value))
    data.value = r
  } catch (e) {
    error.value = getErrorMessage(e)
  } finally {
    loading.value = false
  }
}

async function stage() {
  if (busy.value) return
  busy.value = true
  try {
    unwrap(await GitStage(props.repoRoot, [props.file]))
    emit('changed')
    await load()
  } catch (e) {
    error.value = getErrorMessage(e)
  } finally {
    busy.value = false
  }
}

async function unstage() {
  if (busy.value) return
  busy.value = true
  try {
    unwrap(await GitUnstage(props.repoRoot, [props.file]))
    emit('changed')
    await load()
  } catch (e) {
    error.value = getErrorMessage(e)
  } finally {
    busy.value = false
  }
}

function setMode(m: Mode) {
  if (m === mode.value) return
  mode.value = m
  void load()
}

onMounted(() => void load())
watch(() => [props.repoRoot, props.file], () => void load())
</script>

<template>
  <div class="ediff">
    <div class="ediff-bar">
      <span class="ediff-path" :title="absPath">{{ file }}</span>
      <span class="ediff-grow"></span>
      <!-- 对比维度：三个并排的小按钮，当前项淡底。head 是默认，另两个只在
           已暂存 / 还有未暂存改动时有意义，但都常显——用户点开才知道哪边有内容 -->
      <div class="ediff-modes" role="group" :aria-label="t('editorScmDiffMode')">
        <button
          v-for="m in MODES"
          :key="m"
          type="button"
          class="ediff-mode"
          :class="{ 'is-on': mode === m }"
          :title="modeLabel(m)"
          @click="setMode(m)"
        >{{ modeLabel(m) }}</button>
      </div>
      <span class="ediff-div"></span>
      <button
        type="button" class="ediff-ic" :class="{ 'is-on': view === 'side' }"
        :title="t('editorScmDiffSide')" @click="view = 'side'"
      ><Columns2 :size="13" /></button>
      <button
        type="button" class="ediff-ic" :class="{ 'is-on': view === 'unified' }"
        :title="t('editorScmDiffUnified')" @click="view = 'unified'"
      ><Rows3 :size="13" /></button>
      <button
        type="button" class="ediff-ic" :class="{ 'is-on': view === 'old' }"
        :title="t('editorScmDiffOld')" @click="view = 'old'"
      >{{ t('editorScmDiffOldShort') }}</button>
      <button
        type="button" class="ediff-ic" :class="{ 'is-on': view === 'new' }"
        :title="t('editorScmDiffNew')" @click="view = 'new'"
      >{{ t('editorScmDiffNewShort') }}</button>
      <span class="ediff-div"></span>
      <button
        v-if="staged" type="button" class="ediff-ic" :disabled="busy"
        :title="t('editorScmUnstage')" @click="unstage"
      >{{ t('editorScmUnstageShort') }}</button>
      <button
        v-else type="button" class="ediff-ic" :disabled="busy"
        :title="t('editorScmStage')" @click="stage"
      >{{ t('editorScmStageShort') }}</button>
      <button type="button" class="ediff-ic" :title="t('editorScmDiffRefresh')" @click="load">
        <RefreshCw :size="13" :class="{ 'ediff-spin': loading }" />
      </button>
      <button type="button" class="ediff-ic" :title="t('editorScmDiffOpenSource')" @click="emit('open-source')">
        <ExternalLink :size="13" />
      </button>
    </div>

    <div class="ediff-body">
      <div v-if="loading && !data" class="ediff-state"><Loader :size="15" class="ediff-spin" /></div>
      <div v-else-if="error" class="ediff-state ediff-err"><AlertTriangle :size="14" />{{ error }}</div>
      <div v-else-if="!data" class="ediff-state">{{ t('editorScmHint') }}</div>
      <div v-else-if="data.binary" class="ediff-state">{{ t('editorScmDiffBinary') }}</div>

      <!-- 并排：左旧右新，各自带行号与底色。表格列宽必须由 colgroup 定死：
           首行是 colspan=4 的 hunk 头，靠 td 宽度会被浏览器均分成四列 -->
      <div v-else-if="view === 'side'" class="ediff-side">
        <div class="ediff-side-head">
          <span>{{ t('editorScmDiffBefore') }}</span>
          <span>{{ t('editorScmDiffAfter') }}</span>
        </div>
        <table v-if="side.rows.length" class="ediff-table">
          <colgroup>
            <col class="ed-ln" /><col /><col class="ed-ln" /><col />
          </colgroup>
          <tbody>
            <tr v-for="(r, i) in side.rows" :key="i" class="ediff-row" :class="r.cls">
              <template v-if="r.cls === 'hunk'">
                <td colspan="4" class="ed-full hunk">{{ r.text }}</td>
              </template>
              <template v-else>
                <td class="ed-ln-cell">{{ r.ln ?? '' }}</td>
                <td :class="['ed-code', r.cls]">{{ r.text }}</td>
                <td class="ed-ln-cell">{{ r.rn ?? '' }}</td>
                <td :class="['ed-code', r.rcls]">{{ r.rtext }}</td>
              </template>
            </tr>
          </tbody>
        </table>
        <p v-else class="ediff-state">{{ t('editorScmDiffEmpty') }}</p>
        <p v-if="side.truncated || data.truncated" class="ediff-trunc">… {{ t('editorScmDiffTruncated') }}</p>
      </div>

      <pre v-else-if="view === 'unified'" class="ediff-pre"><span
        v-for="(l, i) in unified.lines" :key="i" :class="l.startsWith('@@') ? 'hunk' : l.startsWith('+') ? 'add' : l.startsWith('-') ? 'del' : l.startsWith('diff ') || l.startsWith('index ') || l.startsWith('--- ') || l.startsWith('+++ ') ? 'meta' : ''"
      >{{ l }}</span><span v-if="unified.truncated" class="ediff-trunc">… {{ t('editorScmDiffTruncated') }}</span></pre>

      <pre v-else class="ediff-pre ediff-fulltext">{{ view === 'old' ? data.old : data.new }}</pre>
    </div>
  </div>
</template>

<style scoped>
.ediff {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--color-bg-primary);
}

.ediff-bar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 30px;
  padding: 0 8px;
  border-bottom: 1px solid var(--color-border-light);
  color: var(--color-text-muted);
}
.ediff-path {
  max-width: 40%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
}
.ediff-grow { flex: 1; }
.ediff-div { flex: none; width: 1px; height: 14px; margin: 0 3px; background: var(--color-border); }

.ediff-modes { display: inline-flex; gap: 1px; }
.ediff-mode {
  padding: 1px 6px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-muted);
  font-family: inherit;
  font-size: var(--text-caption);
  cursor: pointer;
}
.ediff-mode:hover { color: var(--color-text-primary); background: var(--color-bg-hover); }
.ediff-mode.is-on { color: var(--color-accent-ink); background: var(--color-accent-bg); }

.ediff-ic {
  flex: none;
  min-width: 24px;
  height: 22px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 1px;
  padding: 0 3px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--color-text-muted);
  font-family: inherit;
  font-size: var(--text-caption);
  cursor: pointer;
}
.ediff-ic:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ediff-ic.is-on { color: var(--color-accent-ink); background: var(--color-accent-bg); }
.ediff-ic:disabled { opacity: 0.45; cursor: default; }

.ediff-body { flex: 1; min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.ediff-state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: 80px;
  padding: 18px 12px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  text-align: center;
}
.ediff-err { color: var(--color-danger-ink); }

.ediff-side { flex: 1; min-height: 0; overflow: auto; font-family: var(--font-mono); font-size: var(--text-xs); }
/* 两栏表头：不写「左/右」而写「更改前/更改后」，用户不必猜哪边是旧版。
   sticky 让滚动长 diff 时表头还在——不然一屏之后就分不清两栏了。 */
.ediff-side-head {
  position: sticky;
  top: 0;
  z-index: 1;
  display: flex;
  background: var(--color-bg-secondary);
  border-bottom: 1px solid var(--color-border);
  color: var(--color-text-muted);
}
.ediff-side-head span { flex: 1; padding: 3px var(--space-4); }
.ediff-side-head span:first-child { border-right: 1px solid var(--color-border); }
.ediff-table { width: 100%; border-collapse: collapse; table-layout: fixed; }
.ediff-table .ed-ln { width: 48px; }
.ediff-row { line-height: 1.6; }
.ed-ln-cell {
  padding: 0 var(--space-3);
  text-align: right;
  vertical-align: top;
  color: var(--color-text-muted);
  background: var(--color-bg-secondary);
  border-right: 1px solid var(--color-border);
  user-select: none;
}
.ed-code { padding: 0 var(--space-4); white-space: pre-wrap; word-break: break-all; vertical-align: top; }
.ed-code.del { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.ed-code.add { color: var(--color-success-ink); background: var(--color-success-bg); }
.ed-code.blank { background: var(--color-bg-secondary); }
.ediff-table td:nth-of-type(2) { border-right: 1px solid var(--color-border); }
.ed-full { padding: 0 var(--space-4); white-space: pre-wrap; }
.ed-full.hunk { color: var(--color-accent-ink); background: var(--color-bg-tertiary); }

.ediff-pre {
  flex: 1;
  min-height: 0;
  margin: 0;
  padding: var(--space-3) 0;
  overflow: auto;
  font-family: var(--font-mono);
  font-size: var(--text-xs);
  line-height: 1.6;
  color: var(--color-text-secondary);
  white-space: pre;
}
.ediff-pre span { display: block; padding: 0 var(--space-4); }
.ediff-pre span.add { color: var(--color-success-ink); background: var(--color-success-bg); }
.ediff-pre span.del { color: var(--color-danger-ink); background: var(--color-danger-bg); }
.ediff-pre span.hunk { color: var(--color-accent-ink); background: var(--color-bg-tertiary); }
.ediff-pre span.meta { color: var(--color-text-muted); }
.ediff-fulltext { padding-left: var(--space-4); }
.ediff-trunc { color: var(--color-text-muted); }

.ediff-spin { animation: ediff-spin 0.9s linear infinite; }
@keyframes ediff-spin { to { transform: rotate(360deg); } }
</style>
