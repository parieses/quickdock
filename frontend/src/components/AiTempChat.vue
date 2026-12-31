<script setup lang="ts">
// 右侧面板「临时对话」标签页：独立对话，继承主对话历史上文，
// 关闭标签即硬删内容（ai_usage 花费照常保留）。
// 不复用 AiMessageList / AiComposer：它们各有 20+ 个由 AIPage 编排的 props，
// 这里只承接「空态 + 问答 + 流式渲染」，视觉口径与对话页一致即可。
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowUp, Square } from '@lucide/vue'
import { Marked } from 'marked'
import DOMPurify from 'dompurify'
import {
  AICreateConversation,
  AIForkConversation,
  AIGetMessages,
  AIStreamInfo,
} from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { readAiSse } from '../utils/aiSse'
import { MARKED_OPTIONS } from '../utils/markdownConfig'
import { reportError } from '../utils/reportError'
import type { AIMessage } from '../types/ai'

const props = defineProps<{ parentConvId: string; active: boolean }>()
const emit = defineEmits<{ (e: 'ready', convId: string): void }>()
const { t, locale } = useI18n()

const marked = new Marked(MARKED_OPTIONS)
const convId = ref('')
const messages = ref<AIMessage[]>([])
const draft = ref('')
const streaming = ref(false)
const streamText = ref('')
const reasonText = ref('')
const tools = ref<{ name: string; form: string; running: boolean }[]>([])
const errMsg = ref('')
let ctrl: AbortController | null = null

function mdHtml(text: string): string {
  return DOMPurify.sanitize(marked.parse(text, { async: false }) as string)
}

const hasContent = computed(() => messages.value.length > 0 || !!streamText.value || !!reasonText.value)

async function init() {
  if (convId.value) return
  if (props.parentConvId) {
    try {
      const list = unwrap<AIMessage[]>(await AIGetMessages(props.parentConvId)) || []
      const last = list[list.length - 1]
      if (last?.id) {
        const r = unwrap<{ convId: string }>(await AIForkConversation(props.parentConvId, last.id))
        convId.value = r?.convId || ''
      }
    } catch (e) {
      reportError(e, 'AiTempChat.initFork')
    }
  }
  if (!convId.value) {
    try {
      const c = unwrap<{ id: string }>(await AICreateConversation(t('aiSideNewTempConv'), 'chat', ''))
      convId.value = c?.id || ''
    } catch (e) {
      reportError(e, 'AiTempChat.initCreate')
    }
  }
  if (convId.value) emit('ready', convId.value)
}

// 切到标签与点击发送共用一次初始化；避免异步 fork 还没回来时按钮一直是禁用态。
let initPromise: Promise<void> | null = null
function ensureConv(): Promise<void> {
  if (convId.value) return Promise.resolve()
  if (!initPromise) initPromise = init().finally(() => { initPromise = null })
  return initPromise
}

async function reloadMessages() {
  if (!convId.value) return
  try {
    messages.value = unwrap<AIMessage[]>(await AIGetMessages(convId.value)) || []
  } catch (e) {
    reportError(e, 'AiTempChat.reloadMessages')
  }
}

async function send() {
  const text = draft.value.trim()
  if (!text || streaming.value) return
  await ensureConv()
  if (!convId.value) {
    errMsg.value = t('aiStreamUnavailableHint')
    return
  }
  draft.value = ''
  errMsg.value = ''
  streamText.value = ''
  reasonText.value = ''
  tools.value = []
  streaming.value = true
  messages.value.push({
    id: `tmp-u-${Date.now()}`, conv_id: convId.value, role: 'user', content: text,
    created_at: new Date().toISOString(),
  } as AIMessage)
  ctrl = new AbortController()
  try {
    const info = unwrap<{ port: number; token: string }>(await AIStreamInfo())
    if (!info?.port || !info?.token) throw new Error(t('aiStreamUnavailableHint'))
    const resp = await fetch(`http://127.0.0.1:${info.port}/ai/stream`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Stream-Token': info.token },
      body: JSON.stringify({ convId: convId.value, message: text, mode: 'chat', permission: 'default' }),
      signal: ctrl.signal,
    })
    if (!resp.ok || !resp.body) throw new Error(`HTTP ${resp.status}`)
    await readAiSse(resp.body, ({ event, data }) => {
      switch (event) {
        case 'token':
          if (data.text) streamText.value += String(data.text)
          break
        case 'reasoning':
          if (data.text) reasonText.value += String(data.text)
          break
        case 'tool':
          tools.value.push({
            name: String(data.form || data.name || ''),
            form: String(data.form || ''),
            running: true,
          })
          break
        case 'tool_result':
        case 'tool_output': {
          const t = tools.value[tools.value.length - 1]
          if (t) t.running = false
          break
        }
        case 'error':
          errMsg.value = String(data.error || data.message || '')
          break
      }
    })
    await reloadMessages()
  } catch (e) {
    if (!(e instanceof DOMException && e.name === 'AbortError')) {
      reportError(e, 'AiTempChat.send')
      errMsg.value = String((e as Error)?.message || e)
    }
    await reloadMessages()
  } finally {
    streaming.value = false
    streamText.value = ''
    reasonText.value = ''
    tools.value = []
    ctrl = null
  }
}

async function stop() {
  ctrl?.abort()
  try {
    const info = unwrap<{ port: number; token: string }>(await AIStreamInfo())
    if (info?.port && info?.token) {
      await fetch(`http://127.0.0.1:${info.port}/ai/stop`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Stream-Token': info.token },
        body: JSON.stringify({ convId: convId.value }),
      })
    }
  } catch (e) {
    reportError(e, 'AiTempChat.stop')
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
    e.preventDefault()
    void send()
  }
}

// 只有真正切到「临时对话」标签才 fork：面板刚打开时别平白建一条会话。
// 没建出来时发送会再试一次，不靠 initialized 一次性门把按钮锁死。
watch(() => props.active, (v) => {
  if (v) void ensureConv()
}, { immediate: true })
onUnmounted(() => { ctrl?.abort() })
</script>

<template>
  <div class="ai-temp-chat">
    <div class="ai-temp-scroll">
      <div v-if="!hasContent" class="ai-temp-empty">
        <div class="ai-temp-empty-icon">◎</div>
        <div class="ai-temp-empty-title">{{ t('aiSideNewTempConv') }}</div>
        <div class="ai-temp-empty-desc">{{ t('aiTempConvEmptyDesc') }}</div>
      </div>
      <div v-else class="ai-temp-msgs">
        <div v-for="m in messages" :key="m.id" :class="['ai-temp-msg', m.role]">
          <div v-if="m.role === 'user'" class="ai-temp-user">{{ m.content }}</div>
          <template v-else>
            <div v-if="m.reasoning_content" class="ai-temp-reason">{{ t('aiTempConvReason') }}</div>
            <div class="ai-md" v-html="mdHtml(m.content || '')"></div>
          </template>
        </div>
        <div v-if="streaming" class="ai-temp-msg assistant">
          <div v-if="reasonText" class="ai-temp-reason">{{ t('aiTempConvReason') }}</div>
          <div v-for="(tl, i) in tools" :key="i" class="ai-temp-tool">
            {{ tl.name || t('aiTempConvTool') }}{{ tl.running ? ' …' : '' }}
          </div>
          <div v-if="streamText" class="ai-md" v-html="mdHtml(streamText)"></div>
        </div>
        <div v-if="errMsg" class="ai-temp-error">{{ errMsg }}</div>
      </div>
    </div>
    <div class="ai-temp-composer">
      <textarea
        v-model="draft"
        class="ai-temp-input"
        :placeholder="t('aiTempConvPlaceholder')"
        rows="2"
        @keydown="onKeydown"
      ></textarea>
      <div class="ai-temp-bar">
        <span class="ai-temp-bar-hint">{{ t('aiTempConvHint') }}</span>
        <button
          v-if="streaming"
          class="ai-temp-send is-stop"
          :title="t('aiTempConvStop')"
          @click="stop"
        >
          <Square :size="12" fill="currentColor" />
        </button>
        <button
          v-else
          class="ai-temp-send"
          :disabled="!draft.trim() || streaming"
          :title="t('aiTempConvSend')"
          @click="send"
        >
          <ArrowUp :size="14" />
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ai-temp-chat { flex: 1; min-height: 0; display: flex; flex-direction: column; }
.ai-temp-scroll { flex: 1; min-height: 0; overflow-y: auto; padding: var(--space-6); }
.ai-temp-empty {
  height: 100%; display: flex; flex-direction: column;
  align-items: center; justify-content: center; gap: var(--space-3); text-align: center;
}
.ai-temp-empty-icon { font-size: var(--text-2xl); color: var(--color-text-secondary); }
.ai-temp-empty-title { font-size: var(--text-md); color: var(--color-text-primary); font-weight: 600; }
.ai-temp-empty-desc { font-size: var(--text-sm); color: var(--color-text-secondary); }
.ai-temp-msgs { display: flex; flex-direction: column; gap: var(--space-6); }
.ai-temp-msg { font-size: var(--text-sm); line-height: 1.7; color: var(--color-text-primary); }
.ai-temp-user {
  align-self: flex-end; max-width: 86%; padding: var(--space-3) var(--space-4);
  background: var(--color-bg-tertiary); border-radius: var(--radius-md);
}
.ai-temp-reason {
  font-size: var(--text-caption); color: var(--color-text-secondary);
  margin-bottom: var(--space-2);
}
.ai-temp-tool {
  font-size: var(--text-caption); color: var(--color-text-secondary);
  padding: var(--space-2) var(--space-3); margin-bottom: var(--space-2);
  background: var(--color-bg-tertiary); border-radius: var(--radius-xs);
}
.ai-temp-error { font-size: var(--text-caption); color: var(--color-danger-ink); }
.ai-temp-composer {
  flex-shrink: 0; margin: var(--space-4); padding: var(--space-3) var(--space-4);
  background: var(--color-bg-secondary); border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
}
.ai-temp-input {
  width: 100%; border: 0; outline: none; resize: none;
  background: transparent; color: var(--color-text-primary);
  font-family: inherit; font-size: var(--text-sm); line-height: 1.6;
}
.ai-temp-input::placeholder { color: var(--color-text-caption); }
.ai-temp-bar { display: flex; align-items: center; justify-content: space-between; margin-top: var(--space-2); }
.ai-temp-bar-hint { font-size: var(--text-caption); color: var(--color-text-caption); }
.ai-temp-send {
  display: flex; align-items: center; justify-content: center;
  width: 26px; height: 26px; border: 0; border-radius: var(--radius-sm);
  background: var(--color-accent); color: var(--color-accent-ink); cursor: pointer;
}
.ai-temp-send:disabled { opacity: var(--opacity-disabled); cursor: not-allowed; }
.ai-temp-send.is-stop { background: var(--color-bg-tertiary); color: var(--color-text-primary); }
</style>
