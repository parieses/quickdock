import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { i18n } from '../i18n'
import { eventData } from '../utils/eventData'
import { GetValue, SetValue } from '../../bindings/quickdock/services/appservice'
import {
  AIVoiceCapabilities,
  AIVoiceSpeak,
  AIVoiceStopSpeaking,
} from '../../bindings/quickdock/services/ai/aiservice'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import { reportError } from '../utils/reportError'
import { useToast } from '../composables/useToast'

export interface VoiceInfo {
  name: string
  culture: string
  gender: string
}

export interface VoiceCapabilities {
  tts: boolean
  voices: VoiceInfo[]
  hasChineseVoice: boolean
}

// 朗读全局只出一段声音，消息操作栏与设置页共享同一份状态。
const enabled = ref(false)
const capabilities = ref<VoiceCapabilities | null>(null)
const speakingId = ref('')
const voiceName = ref('')
const voiceRate = ref(0)
let initialized = false
const voiceDoneToast = useToast()
let voiceDoneOff: (() => void) | null = null

// 朗读结束事件模块级只订阅一次：切页、关闭设置弹框都不影响状态同步。
function ensureVoiceDoneListener() {
  if (voiceDoneOff) return
  voiceDoneOff = Events.On('quickdock:ai:voice:done', (ev) => {
    const data = eventData<{ ok?: boolean; error?: string }>(ev)
    if (!data) return
    speakingId.value = ''
    if (!data.ok) voiceDoneToast.error(data.error || i18n.global.t('aiVoiceSpeakFailed'))
  }) as (() => void) | null
}

/**
 * AI 助手朗读（系统 TTS）状态机；语音输入已迁至笔记，见 useVoiceInput.ts。
 * 默认关闭，设置页开启前界面零变化。
 */
export function useAiVoice() {
  const { t } = useI18n()
  const toast = useToast()

  const ttsReady = computed(() => !!capabilities.value?.tts)

  async function loadCapabilities() {
    try {
      capabilities.value = unwrap<VoiceCapabilities>(await AIVoiceCapabilities())
    } catch (e) {
      logErr('useAiVoice.loadCapabilities', e)
    }
  }

  async function initVoice() {
    ensureVoiceDoneListener()
    if (initialized) return
    initialized = true
    try {
      const [on, name, rate] = await Promise.all([
        unwrap<string>(await GetValue('qd_ai_voice_enabled')),
        unwrap<string>(await GetValue('qd_ai_voice_name')),
        unwrap<string>(await GetValue('qd_ai_voice_rate')),
      ])
      voiceName.value = name ?? ''
      const n = Number(rate)
      voiceRate.value = Number.isFinite(n) ? Math.max(-10, Math.min(10, n)) : 0
      // 朗读开关只控制 TTS；笔记语音输入不依赖它。
      enabled.value = on === '1'
    } catch (e) {
      logErr('useAiVoice.initVoice', e)
    }
    await loadCapabilities()
  }

  async function setVoiceEnabled(on: boolean) {
    enabled.value = on
    try {
      await SetValue('qd_ai_voice_enabled', on ? '1' : '0')
      if (on) await loadCapabilities()
      else await stopSpeaking()
    } catch (e) {
      toast.error(getErrorMessage(e))
      logErr('useAiVoice.setVoiceEnabled', e)
    }
  }

  async function setVoicePref(name: string, rate: number) {
    voiceName.value = name
    voiceRate.value = Math.max(-10, Math.min(10, Math.round(rate)))
    try {
      await SetValue('qd_ai_voice_name', voiceName.value)
      await SetValue('qd_ai_voice_rate', String(voiceRate.value))
    } catch (e) {
      toast.error(getErrorMessage(e))
      logErr('useAiVoice.setVoicePref', e)
    }
  }

  async function stopSpeaking() {
    if (!speakingId.value) return
    speakingId.value = ''
    try {
      unwrap(await AIVoiceStopSpeaking())
    } catch (e) {
      logErr('useAiVoice.stopSpeaking', e)
    }
  }

  async function speak(id: string, text: string) {
    ensureVoiceDoneListener()
    if (speakingId.value === id) {
      await stopSpeaking()
      return
    }
    const clean = text.trim()
    if (!clean) return
    speakingId.value = id
    try {
      unwrap(await AIVoiceSpeak(clean, voiceName.value, voiceRate.value))
    } catch (e) {
      speakingId.value = ''
      reportError(e, 'useAiVoice.speak', { fallback: t('aiVoiceSpeakFailed') })
    }
  }

  return {
    enabled,
    capabilities,
    speakingId,
    voiceName,
    voiceRate,
    ttsReady,
    initVoice,
    loadCapabilities,
    setVoiceEnabled,
    setVoicePref,
    stopSpeaking,
    speak,
  }
}
