import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { eventData } from '../utils/eventData'
import { GetValue, SetValue } from '../../bindings/quickdock/services/appservice'
import {
  AIVoiceCapabilities,
  AIVoiceRecordCancel,
  AIVoiceRecordStart,
  AIVoiceRecordStop,
} from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import { useToast } from '../composables/useToast'

export interface VoiceCapabilities {
  stt: boolean
  tts: boolean
  voices: { name: string; culture: string; gender: string }[]
  hasChineseVoice: boolean
  maxSeconds: number
  recording: boolean
  streamModelReady: boolean
  streamMode: boolean
}

export type VoiceFinalizeMode = 'sensevoice' | 'stream'

// 麦克风是独占设备：笔记管理页、快捷笔记浮窗、环境管理测试区共享同一份状态。
const capabilities = ref<VoiceCapabilities | null>(null)
const recording = ref(false)
const transcribing = ref(false)
const seconds = ref(0)
const liveText = ref('')
const livePartial = ref(false)
const liveStream = ref(false)
const streamPref = ref(true)
const finalizeMode = ref<VoiceFinalizeMode>('sensevoice')
let timer: ReturnType<typeof setInterval> | null = null
let initialized = false
let liveBound = false

function onLiveTranscript(payload: unknown) {
  const p = eventData<{ text?: string; done?: boolean; partial?: boolean; stream?: boolean }>(payload)
  liveText.value = typeof p?.text === 'string' ? p.text : ''
  livePartial.value = !!p?.partial && !p?.done
  liveStream.value = !!p?.stream && !p?.done
}

function clearTimer() {
  if (timer) {
    clearInterval(timer)
    timer = null
  }
}

/** 笔记等处的本地语音输入：录音、逐字流式预览、SenseVoice 定稿、插入光标。 */
export function useVoiceInput() {
  const { t } = useI18n()
  const toast = useToast()

  const sttReady = computed(() => !!capabilities.value?.stt)
  const streamReady = computed(() => !!capabilities.value?.streamModelReady)
  const streamMode = computed(() => streamReady.value && streamPref.value)
  const sessionStream = ref(false)

  async function loadCapabilities() {
    try {
      capabilities.value = unwrap<VoiceCapabilities>(await AIVoiceCapabilities())
    } catch (e) {
      logErr('useVoiceInput.loadCapabilities', e)
    }
  }

  async function initVoiceInput() {
    if (initialized) return
    initialized = true
    if (!liveBound) {
      liveBound = true
      Events.On('quickdock:voice:live', onLiveTranscript)
    }
    try {
      const [stream, finalize] = await Promise.all([
        unwrap<string>(await GetValue('qd_ai_voice_stream_mode')),
        unwrap<string>(await GetValue('qd_ai_voice_finalize')),
      ])
      streamPref.value = stream !== '0'
      finalizeMode.value = finalize === 'stream' ? 'stream' : 'sensevoice'
    } catch (e) {
      logErr('useVoiceInput.initVoiceInput', e)
    }
    await loadCapabilities()
  }

  async function setStreamPref(on: boolean, finalize: VoiceFinalizeMode) {
    streamPref.value = on
    finalizeMode.value = finalize
    try {
      await SetValue('qd_ai_voice_stream_mode', on ? '1' : '0')
      await SetValue('qd_ai_voice_finalize', finalize)
    } catch (e) {
      toast.error(getErrorMessage(e))
      logErr('useVoiceInput.setStreamPref', e)
    }
  }

  function startTimer() {
    clearTimer()
    seconds.value = 0
    const max = capabilities.value?.maxSeconds ?? 60
    timer = setInterval(() => {
      seconds.value++
      if (seconds.value >= max) clearTimer()
    }, 1000)
  }

  async function stopRecord(insert: (text: string) => void, onError?: (msg: string) => void) {
    clearTimer()
    transcribing.value = true
    recording.value = false
    try {
      const text = unwrap<string>(await AIVoiceRecordStop())?.trim() || liveText.value.trim()
      if (text) insert(text)
      else {
        toast.error(t('aiVoiceEmpty'))
        onError?.(t('aiVoiceEmpty'))
      }
      await loadCapabilities()
    } catch (e) {
      const msg = getErrorMessage(e)
      reportError(e, 'useVoiceInput.stopRecord', { fallback: t('aiVoiceFailed') })
      onError?.(msg || t('aiVoiceFailed'))
    } finally {
      transcribing.value = false
      seconds.value = 0
      liveText.value = ''
      livePartial.value = false
      liveStream.value = false
      sessionStream.value = false
    }
  }

  async function toggleRecord(insert: (text: string) => void, onError?: (msg: string) => void) {
    if (transcribing.value) return
    if (recording.value) {
      await stopRecord(insert, onError)
      return
    }
    liveText.value = ''
    livePartial.value = false
    liveStream.value = false
    sessionStream.value = streamMode.value
    try {
      unwrap(await AIVoiceRecordStart())
      recording.value = true
      startTimer()
    } catch (e) {
      const msg = getErrorMessage(e)
      reportError(e, 'useVoiceInput.toggleRecord', { fallback: t('aiVoiceStartFailed') })
      onError?.(msg || t('aiVoiceStartFailed'))
    }
  }

  async function cancelRecord() {
    if (!recording.value && !transcribing.value) return
    clearTimer()
    recording.value = false
    transcribing.value = false
    seconds.value = 0
    liveText.value = ''
    livePartial.value = false
    liveStream.value = false
    sessionStream.value = false
    try {
      unwrap(await AIVoiceRecordCancel())
    } catch (e) {
      logErr('useVoiceInput.cancelRecord', e)
    }
  }

  return {
    capabilities,
    recording,
    transcribing,
    seconds,
    liveText,
    livePartial,
    liveStream,
    sessionStream,
    streamPref,
    finalizeMode,
    sttReady,
    streamReady,
    streamMode,
    initVoiceInput,
    loadCapabilities,
    setStreamPref,
    toggleRecord,
    cancelRecord,
  }
}
