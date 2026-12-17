<script setup lang="ts">
/**
 * AI 工作区面板（活动栏第 5 个视图）：接主窗口同一套 AI 会话体系。
 *
 * 与主窗口 AI 页的关系：**同一批绑定、同一个本地流式服务、同一份 DB**。
 * - 工作空间：面板打开时确保当前根目录有一个 AI 空间（AICreateSpace 对同一目录
 *   幂等返回已有），发消息时新会话归属到它——主窗口侧栏里就能按空间看到这个项目。
 * - 历史：全量会话列表都列出来（本项目空间的在前），点任意一条切换，
 *   消息从 AIGetMessages 读——在主窗口问的、在编辑器问的，是同一份历史。
 * - 发送：POST 本地 /ai/stream（端口+令牌来自 AIStreamInfo），SSE 收流。
 *   流里带 approval 事件时显示内联审批条（allow/deny），不然写文件类工具
 *   会一直挂着等确认直到超时。
 *
 * 窄版不做：模型/技能/图片选择、@ 提及、后台多会话并行流（同时只跑一条）。
 * 这些在主窗口 AI 页有完整 UI。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import {
  Bot, ChevronsUpDown, FileText, Loader, MessageSquarePlus, Paperclip, Send, Square, X,
} from '@lucide/vue'
import {
  AIApproveToolCall, AICreateSpace, AIGetMessages, AIListConversations, AIListSpaces, AIStreamInfo,
} from '../../../bindings/quickdock/services/ai/aiservice'
import { readAiSse } from '../../utils/aiSse'
import { aiEventText } from '../../utils/aiNotice'
import { baseName, samePath } from '../../utils/editorPath'
import { unwrap } from '../../utils/api'
import { useToast } from '../../composables/useToast'

export interface AiChatFile {
  path: string
  name: string
}

const props = defineProps<{
  /** 当前树根：AI 空间绑它，新会话的 cwd 也是它 */
  root: string
  /** 当前激活的文本标签；null = 没有可附带的文件 */
  activeFile: AiChatFile | null
}>()

const { t } = useI18n()
const toast = useToast()

// ---- 后端返回结构（字段与 json tag 一致）----
interface AiSpace { id: string; name: string; cwd: string }
interface AiConv { id: string; title: string; space_id: string }
interface AiMsg {
  id: string
  role: string
  content: string
  stopped: boolean
}
interface AiToolItem {
  id: string
  name: string
  form: string
  running: boolean
}
interface AiApproval {
  convId: string
  callId: string
  name: string
  riskNote: string
  argsFull: string
}

// ---- 状态 ----
const space = ref<AiSpace | null>(null)
const spaceErr = ref('')
const convs = ref<AiConv[]>([])
const listOpen = ref(false)
const listLoading = ref(false)
const activeId = ref('')
const msgs = ref<AiMsg[]>([])
const msgLoading = ref(false)
const notConfigured = ref(false)
const attach = ref<AiChatFile | null>(null)
const input = ref('')

/** 本轮流式（同时只跑一条） */
const run = ref<{
  text: string
  reasoning: string
  tools: AiToolItem[]
  approval: AiApproval | null
  error: string
} | null>(null)
let ctrl: AbortController | null = null

const port = ref(0)
const token = ref('')
const chatEl = ref<HTMLElement | null>(null)

const spaceConvs = computed(() => convs.value.filter((c) => c.space_id && space.value && c.space_id === space.value.id))
const otherConvs = computed(() => convs.value.filter((c) => !space.value || c.space_id !== space.value.id))
const streaming = computed(() => !!run.value)

// ---- 渲染 ----
function escapeHtml(s: string): string {
  return String(s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
}

/** 回复正文 marked + DOMPurify：与主窗口同一白名单口径 */
function mdHtml(src: string): string {
  try {
    return DOMPurify.sanitize(marked.parse(src, { async: false }) as string)
  } catch {
    return escapeHtml(src)
  }
}

let scrollTick = 0
function scrollToBottom() {
  if (scrollTick) return
  scrollTick = requestAnimationFrame(() => {
    scrollTick = 0
    const el = chatEl.value
    if (el) el.scrollTop = el.scrollHeight
  })
}

// ---- 初始化：空间 + 会话列表 ----
async function ensureSpace() {
  space.value = null
  spaceErr.value = ''
  if (!props.root) return
  try {
    const list = unwrap<AiSpace[]>(await AIListSpaces())
    const hit = (list || []).find((s) => s.cwd && samePath(s.cwd, props.root))
    if (hit) {
      space.value = hit
      return
    }
    // AICreateSpace 对同一目录幂等（返回已有空间），这里放心直接建
    space.value = unwrap<AiSpace>(await AICreateSpace(baseName(props.root) || props.root, props.root))
  } catch (e) {
    spaceErr.value = getErrorMessage(e)
  }
}

function getErrorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e)
}

async function loadConvs() {
  try {
    convs.value = unwrap<AiConv[]>(await AIListConversations()) || []
  } catch {
    convs.value = []
  }
}

async function toggleList() {
  listOpen.value = !listOpen.value
  if (listOpen.value) {
    listLoading.value = true
    await loadConvs()
    listLoading.value = false
  }
}

async function selectConv(id: string) {
  if (streaming.value) return
  listOpen.value = false
  if (id === activeId.value) return
  activeId.value = id
  msgs.value = []
  msgLoading.value = true
  try {
    msgs.value = unwrap<AiMsg[]>(await AIGetMessages(id)) || []
    scrollToBottom()
  } catch (e) {
    toast.error(t('editorAiLoadFail') + '：' + getErrorMessage(e))
  } finally {
    msgLoading.value = false
  }
}

function newChat() {
  if (streaming.value) return
  listOpen.value = false
  activeId.value = ''
  msgs.value = []
}

// 面板每次挂载 / 换根：重建空间归属，会话清回「新对话」
watch(
  () => props.root,
  () => {
    activeId.value = ''
    msgs.value = []
    run.value = null
    listOpen.value = false
    void ensureSpace().then(loadConvs)
  },
  { immediate: true },
)

onBeforeUnmount(() => ctrl?.abort())

// ---- 发送 ----
async function ensureStreamInfo(force = false): Promise<boolean> {
  if (port.value && token.value && !force) return true
  try {
    const r = unwrap<{ port: number; token: string }>(await AIStreamInfo())
    if (!r || !r.port || !r.token) throw new Error('empty stream info')
    port.value = r.port
    token.value = r.token
    notConfigured.value = false
    return true
  } catch {
    port.value = 0
    token.value = ''
    notConfigured.value = true
    return false
  }
}

/**
 * 调本地流式端点：自动确保已取到端口+令牌，403（服务重启导致令牌失效）
 * 时刷新一次连接信息再重试。本机 SSE 服务重启后端口与令牌都会变。
 */
async function postStream(path: string, payload: unknown, signal?: AbortSignal): Promise<Response> {
  if (!(await ensureStreamInfo())) throw new Error(t('editorAiNotConfigured'))
  const body = JSON.stringify(payload)
  const send = () => fetch(`http://127.0.0.1:${port.value}${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Stream-Token': token.value },
    body,
    signal,
  })
  let resp = await send()
  if (resp.status === 403) {
    void resp.body?.cancel()
    if (!(await ensureStreamInfo(true))) throw new Error(t('editorAiNotConfigured'))
    resp = await send()
  }
  return resp
}

async function send() {
  const text = input.value.trim()
  if (!text || streaming.value) return
  if (!space.value) {
    await ensureSpace()
    if (!space.value) {
      toast.error(spaceErr.value || t('editorAiNoSpace'))
      return
    }
  }
  if (!(await ensureStreamInfo())) {
    toast.error(t('editorAiNotConfigured'))
    return
  }
  const file = attach.value
  input.value = ''
  attach.value = null
  // 本地先画用户气泡；assistant 流式区单独渲染
  msgs.value.push({ id: 'usr-' + Date.now(), role: 'user', content: text, stopped: false })
  scrollToBottom()
  run.value = { text: '', reasoning: '', tools: [], approval: null, error: '' }
  ctrl = new AbortController()
  try {
    const resp = await postStream('/ai/stream', {
      convId: activeId.value || undefined,
      mode: 'chat',
      // 归属只在新建时生效（后端忽略已有会话传来的 spaceId）
      spaceId: activeId.value ? undefined : space.value.id,
      message: text,
      cwd: activeId.value ? undefined : props.root,
      images: [],
      mentions: [],
      attachedFiles: file ? [{ path: file.path, name: file.name }] : [],
      skills: [],
      // 窄版固定默认权限档：敏感操作逐个确认（审批条内联处理）
      permission: 'default',
    }, ctrl.signal)
    if (!resp.ok) {
      let detail = ''
      try { detail = (await resp.text()).trim() } catch { detail = '' }
      throw new Error(`HTTP ${resp.status}${detail ? '：' + detail : ''}`)
    }
    if (!resp.body) throw new Error(t('editorAiStreamFail'))
    await readAiSse(resp.body, ({ event, data }) => {
      const r = run.value
      if (!r) return
      switch (event) {
        case 'conv': {
          // 新会话拿到了 id：锁进当前会话 + 塞进列表顶部
          const id = String(data.id || '')
          if (id && !activeId.value) {
            activeId.value = id
            convs.value.unshift({ id, title: String(data.title || text.slice(0, 30)), space_id: space.value?.id || '' })
          }
          break
        }
        case 'token':
          if (data.text) { r.text += data.text; scrollToBottom() }
          break
        case 'reasoning':
          if (data.text) { r.reasoning += data.text; scrollToBottom() }
          break
        case 'tool':
          if (String(data.name || '') === 'plan_update') break
          r.tools.push({
            id: String(data.id || ''),
            name: String(data.name || ''),
            form: String(data.form || ''),
            running: true,
          })
          scrollToBottom()
          break
        case 'tool_result': {
          const it = r.tools.find((x) => x.id === String(data.id || ''))
          if (it) it.running = false
          break
        }
        case 'approval':
          r.approval = {
            convId: String(data.convId || activeId.value || ''),
            callId: String(data.approvalKey || data.callId || ''),
            name: String(data.name || data.tool || ''),
            riskNote: String(data.riskNote || ''),
            argsFull: String(data.argsFull || data.args || ''),
          }
          break
        case 'error':
          // 与 AIPage 同一条流、同一套事件：有 code 就按当前语言渲染，
          // 否则用后端的中文兜底，最后才是通用文案。
          r.error = aiEventText(data, t) || t('editorAiStreamFail')
          break
        case 'done': {
          const id = String(data.convId || activeId.value || '')
          if (id) activeId.value = id
          finishRun()
          break
        }
      }
    })
    // 服务端没发 done 就断流（网络断）：也收尾，别让面板停在生成态
    finishRun()
  } catch (e) {
    if ((e as Error)?.name === 'AbortError') {
      finishRun(true)
      return
    }
    if (run.value) run.value.error = getErrorMessage(e)
    finishRun()
  } finally {
    ctrl = null
  }
}

/** 收尾：把已收到的文本固化成一条 assistant 消息（后端本就落库，这里只补本地视图） */
function finishRun(aborted = false) {
  const r = run.value
  if (!r) return
  if (r.text) {
    msgs.value.push({ id: 'as-' + Date.now(), role: 'assistant', content: r.text, stopped: aborted })
  } else if (r.error) {
    toast.error(r.error)
  } else if (!aborted) {
    // done 但没有正文（纯工具轮 / 空回复）：从库里补一条真实的历史
    void reloadCurrent()
  }
  run.value = null
  scrollToBottom()
  void loadConvs()
}

async function reloadCurrent() {
  if (!activeId.value) return
  try {
    msgs.value = unwrap<AiMsg[]>(await AIGetMessages(activeId.value)) || []
    scrollToBottom()
  } catch { /* 刷新失败保留现状 */ }
}

function stop() {
  ctrl?.abort()
}

// ---- 审批 ----
async function approve(decision: 'allow' | 'deny') {
  const ap = run.value?.approval
  if (!ap) return
  run.value!.approval = null
  try {
    unwrap(await AIApproveToolCall(ap.convId, ap.callId, decision, false, ''))
  } catch (e) {
    toast.error(getErrorMessage(e))
    if (run.value) run.value.approval = ap
  }
}

function onKey(ev: KeyboardEvent) {
  if ((ev.ctrlKey || ev.metaKey) && ev.key === 'Enter') {
    ev.preventDefault()
    void send()
  }
}

function attachActive() {
  if (props.activeFile) attach.value = props.activeFile
}
</script>

<template>
  <div class="aip">
    <!-- 顶条：空间名 + 历史列表开关 + 新对话 -->
    <div class="aip-top">
      <button type="button" class="aip-list-btn" :title="t('editorAiHistory')" @click="toggleList">
        <ChevronsUpDown :size="13" />
        <span class="aip-space" :title="space ? space.name : spaceErr">
          {{ space ? space.name : spaceErr || t('editorAiNoSpace') }}
        </span>
      </button>
      <span class="aip-spacer"></span>
      <button
        type="button" class="aip-icon" :disabled="streaming" :title="t('editorAiNewChat')"
        @click="newChat"
      >
        <MessageSquarePlus :size="14" />
      </button>
    </div>

    <!-- 历史会话列表：本项目空间的在前，其余会话也能看到、能切 -->
    <div v-if="listOpen" class="aip-convs">
      <div v-if="listLoading" class="aip-state"><Loader :size="14" class="aip-spin" /></div>
      <template v-else>
        <div v-if="spaceConvs.length" class="aip-cgroup">{{ t('editorAiSpaceGroup') }}</div>
        <button
          v-for="c in spaceConvs" :key="c.id" type="button"
          class="aip-crow" :class="{ 'is-cur': c.id === activeId }" :title="c.title"
          @click="selectConv(c.id)"
        >
          <span class="aip-cname">{{ c.title }}</span>
        </button>
        <div v-if="otherConvs.length" class="aip-cgroup">{{ t('editorAiOtherGroup') }}</div>
        <button
          v-for="c in otherConvs" :key="c.id" type="button"
          class="aip-crow" :class="{ 'is-cur': c.id === activeId }" :title="c.title"
          @click="selectConv(c.id)"
        >
          <span class="aip-cname">{{ c.title }}</span>
        </button>
        <div v-if="!convs.length" class="aip-state">{{ t('editorAiEmpty') }}</div>
      </template>
    </div>

    <!-- 消息区 -->
    <div ref="chatEl" class="aip-chat">
      <div v-if="!activeId && !msgs.length && !streaming" class="aip-hello">
        <Bot :size="18" />
        <p>{{ space ? t('editorAiHello', { name: space.name }) : t('editorAiNoSpace') }}</p>
        <p v-if="!root" class="aip-hello-sub">{{ t('editorAiNeedRoot') }}</p>
      </div>
      <div v-if="msgLoading" class="aip-state"><Loader :size="14" class="aip-spin" /></div>
      <template v-for="m in msgs" :key="m.id">
        <div v-if="m.role === 'user'" class="aip-bubble is-user">{{ m.content }}</div>
        <div v-else class="aip-bubble is-ai">
          <div class="aip-md" v-html="mdHtml(m.content)"></div>
          <div v-if="m.stopped" class="aip-stopped">{{ t('editorAiInterrupted') }}</div>
        </div>
      </template>

      <!-- 流式区：思考 + 工具 + 审批 + 正文 -->
      <div v-if="run" class="aip-live">
        <div v-if="run.reasoning" class="aip-think">{{ run.reasoning }}</div>
        <div v-for="tl in run.tools" :key="tl.id + tl.name" class="aip-tool" :class="{ 'is-run': tl.running }">
          <Loader v-if="tl.running" :size="12" class="aip-spin" />
          <span>{{ tl.form || tl.name }}</span>
        </div>
        <div v-if="run.approval" class="aip-approval">
          <div class="aip-ap-name">{{ run.approval.name || t('editorAiNeedApproval') }}</div>
          <div v-if="run.approval.riskNote" class="aip-ap-risk">{{ run.approval.riskNote }}</div>
          <pre v-if="run.approval.argsFull" class="aip-ap-args">{{ run.approval.argsFull.slice(0, 400) }}</pre>
          <div class="aip-ap-btns">
            <button type="button" class="aip-ap-btn is-allow" @click="approve('allow')">{{ t('editorAiApprove') }}</button>
            <button type="button" class="aip-ap-btn is-deny" @click="approve('deny')">{{ t('editorAiDeny') }}</button>
          </div>
        </div>
        <div v-if="run.text" class="aip-bubble is-ai is-streaming">
          <div class="aip-md" v-html="mdHtml(run.text)"></div>
        </div>
        <div v-if="run.error" class="aip-err">{{ run.error }}</div>
      </div>
    </div>

    <!-- 输入区 -->
    <div class="aip-dock">
      <div v-if="attach" class="aip-attach">
        <FileText :size="12" />
        <span class="aip-attach-name" :title="attach.path">{{ attach.name }}</span>
        <button type="button" class="aip-attach-x" :title="t('editorAiDetach')" @click="attach = null">
          <X :size="11" />
        </button>
      </div>
      <div class="aip-row">
        <!-- 附带文件全手动：平时只是个回形针，点了才带上当前文件，×随时移除。
             不做「默认帮你选好当前文件」——要不要给上下文由用户自己决定 -->
        <button
          v-if="!attach" type="button" class="aip-attach-btn"
          :disabled="!activeFile || !root"
          :title="activeFile ? t('editorAiAttach') + '：' + activeFile.path : t('editorAiNoFile')"
          @click="attachActive"
        >
          <Paperclip :size="13" />
        </button>
        <textarea
          v-model="input" class="aip-input" rows="2"
          :placeholder="t('editorAiPlaceholder')"
          :disabled="!root"
          @keydown="onKey"
        ></textarea>
        <button
          v-if="!streaming" type="button" class="aip-send"
          :disabled="!input.trim() || !root" :title="t('editorAiSendTip')"
          @click="send"
        >
          <Send :size="13" />
        </button>
        <button v-else type="button" class="aip-send is-stop" :title="t('editorAiStop')" @click="stop">
          <Square :size="13" />
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.aip {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.aip-spin { animation: aip-spin 0.9s linear infinite; }
@keyframes aip-spin {
  to { transform: rotate(360deg); }
}

/* —— 顶条 —— */
.aip-top {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 32px;
  padding: 0 6px;
  border-bottom: 1px solid var(--color-border-light);
}

.aip-list-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  max-width: 80%;
  height: 24px;
  padding: 0 4px 0 6px;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-sm);
  cursor: pointer;
}
.aip-list-btn:hover { background: var(--color-bg-hover); }

.aip-space {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.aip-spacer { flex: 1; }

.aip-icon {
  flex: none;
  width: 24px;
  height: 24px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.aip-icon:hover:not(:disabled) { background: var(--color-bg-hover); color: var(--color-text-primary); }
.aip-icon:disabled { opacity: 0.4; cursor: default; }

/* —— 历史列表 —— */
.aip-convs {
  flex: none;
  max-height: 40%;
  overflow: auto;
  padding: 4px 0;
  border-bottom: 1px solid var(--color-border-light);
}

.aip-cgroup {
  padding: 5px 10px 2px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.aip-crow {
  display: flex;
  align-items: center;
  width: 100%;
  height: 26px;
  padding: 0 10px;
  border: none;
  background: none;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  text-align: left;
  cursor: pointer;
}
.aip-crow:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.aip-crow.is-cur { color: var(--color-accent-ink); background: var(--color-accent-bg); }

.aip-cname {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.aip-state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 14px 12px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

/* —— 消息区 —— */
.aip-chat {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 8px 8px 4px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.aip-hello {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: var(--color-text-muted);
  font-size: var(--text-sm);
  text-align: center;
  line-height: 1.7;
  padding: 12px;
}

.aip-hello-sub { font-size: var(--text-xs); }

.aip-bubble {
  max-width: 96%;
  padding: 6px 9px;
  border-radius: var(--radius-sm);
  font-size: var(--text-sm);
  line-height: 1.6;
  word-break: break-word;
}

.aip-bubble.is-user {
  align-self: flex-end;
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  white-space: pre-wrap;
}

.aip-bubble.is-ai {
  align-self: stretch;
  max-width: 100%;
  background: var(--color-card-bg);
  color: var(--color-text-primary);
}

.aip-stopped {
  margin-top: 4px;
  color: var(--color-warning-ink);
  font-size: var(--text-xs);
}

/* —— 流式区 —— */
.aip-live {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.aip-think {
  padding: 6px 9px;
  border-left: 2px solid var(--color-border);
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  line-height: 1.6;
  white-space: pre-wrap;
  max-height: 140px;
  overflow: auto;
}

.aip-tool {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}
.aip-tool.is-run { color: var(--color-text-secondary); }

.aip-approval {
  padding: 8px;
  border: 1px solid var(--color-warning);
  border-radius: var(--radius-sm);
  background: var(--color-card-bg);
  font-size: var(--text-xs);
}

.aip-ap-name {
  color: var(--color-text-primary);
  font-weight: 600;
}

.aip-ap-risk {
  margin-top: 3px;
  color: var(--color-warning-ink);
}

.aip-ap-args {
  margin: 6px 0 0;
  padding: 6px;
  max-height: 120px;
  overflow: auto;
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-secondary);
  font-family: var(--font-mono);
  font-size: var(--text-2xs);
  white-space: pre-wrap;
  word-break: break-all;
}

.aip-ap-btns {
  display: flex;
  gap: 6px;
  margin-top: 8px;
}

.aip-ap-btn {
  flex: 1;
  height: 24px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
}

.aip-ap-btn.is-allow {
  border-color: var(--color-accent);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  font-weight: 600;
}

.aip-ap-btn.is-deny:hover { background: var(--color-danger-bg); color: var(--color-danger-ink); border-color: var(--color-danger-border); }

.aip-err {
  padding: 6px 9px;
  border-radius: var(--radius-sm);
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
  font-size: var(--text-xs);
  line-height: 1.6;
}

/* —— 输入区 —— */
.aip-dock {
  flex: none;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px;
  border-top: 1px solid var(--color-border-light);
}

.aip-attach {
  display: flex;
  align-items: center;
  min-width: 0;
  gap: 5px;
  color: var(--color-text-secondary);
  font-size: var(--text-xs);
}

.aip-attach-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.aip-attach-x {
  flex: none;
  display: inline-flex;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
  padding: 2px;
  border-radius: var(--radius-sm);
}
.aip-attach-x:hover { color: var(--color-danger-ink); }

/* 回形针：全手动的附带入口，与发送按钮同款尺寸对齐输入框底 */
.aip-attach-btn {
  flex: none;
  align-self: flex-end;
  width: 30px;
  height: 30px;
  margin-bottom: 1px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
}
.aip-attach-btn:hover:not(:disabled) { color: var(--color-text-primary); border-color: var(--color-accent); }
.aip-attach-btn:disabled { opacity: 0.4; cursor: default; }

.aip-row {
  display: flex;
  align-items: flex-end;
  gap: 6px;
}

.aip-input {
  flex: 1;
  min-width: 0;
  min-height: 44px;
  max-height: 140px;
  padding: 6px 8px;
  box-sizing: border-box;
  resize: vertical;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-sm);
  line-height: 1.5;
}
.aip-input:focus { outline: none; border-color: var(--color-accent); }
.aip-input::placeholder { color: var(--color-text-muted); }

.aip-send {
  flex: none;
  width: 30px;
  height: 30px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--color-accent);
  border-radius: var(--radius-sm);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  cursor: pointer;
}
.aip-send:hover:not(:disabled) { filter: brightness(1.1); }
.aip-send:disabled { opacity: 0.5; cursor: default; }
.aip-send.is-stop {
  border-color: var(--color-danger-border);
  background: var(--color-danger-bg);
  color: var(--color-danger-ink);
}
</style>
