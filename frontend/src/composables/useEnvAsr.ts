// useEnvAsr — 环境管理页的离线语音转文字面板（sherpa-onnx + SenseVoice-Small-int8）
//
// 与页面唯一耦合是 selectedId 监听；准备进度自己订阅 quickdock:env:progress 中
// runtime === 'asr' 的事件，不进页面给「运行时安装」用的 ui[] 速度估算。
import { eventData } from '../utils/eventData'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { useToast } from './useToast'
import { useVoiceInput } from './useVoiceInput'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import {
  EnvASRStatus,
  EnvASRPrepare,
  EnvASRPrepareStream,
  EnvASRDeleteRuntime,
  EnvASRDeleteModels,
  EnvASRDeleteStreamModel,
  EnvASROpenDir,
  EnvASRBatchAdd,
  EnvASRBatchList,
  EnvASRBatchCancel,
  EnvASRBatchRemove,
  EnvASRBatchClear,
  EnvASRBatchOpen,
  EnvASRFFmpegReady,
} from '../../bindings/quickdock/services/env/environmentservice'
import { SelectLocalFiles, SelectLocalDirectory } from '../../bindings/quickdock/services/appservice'

export interface ASRDownloadProgress {
  active: boolean
  stage: string
  message: string
  written: number
  total: number
  errMsg: string
}

export interface ASRStatus {
  version: string
  modelName: string
  streamModelName: string
  runtimeReady: boolean
  modelReady: boolean
  streamModelReady: boolean
  ready: boolean
  supported: boolean
  baseDir: string
  runtimeDir: string
  modelDir: string
  streamModelDir: string
  exePath: string
  download: ASRDownloadProgress
}

export interface ASRBatchJob {
  id: string
  name: string
  source: string
  target: string
  status: 'pending' | 'running' | 'done' | 'failed' | 'cancelled'
  error: string
  startedAt: number
  endedAt: number
  durationMs: number
}

export interface EnvASRDeps {
  selectedId: Ref<string>
}

export function useEnvAsr(deps: EnvASRDeps) {
  const { t } = useI18n()
  const toast = useToast()

  // 与笔记语音输入共享同一份录音状态机：麦克风是独占设备，不该各自维护状态。
  const voice = useVoiceInput()
  const asrStatus = ref<ASRStatus | null>(null)
  const asrBusy = ref(false)
  const testText = ref('')
  const testMsg = ref('')
  const testErr = ref(false)
  const progress = ref<{ written: number; total: number; stage: string; message: string }>({
    written: 0, total: 0, stage: '', message: '',
  })
  const batchJobs = ref<ASRBatchJob[]>([])
  const batchOutDir = ref('')
  const batchPicking = ref(false)
  const ffmpegReady = ref(false)

  let offProgress: (() => void) | null = null
  let offBatch: (() => void) | null = null
  let startedHere = false

  async function loadStatus() {
    try {
      asrStatus.value = unwrap<ASRStatus>(await EnvASRStatus()) ?? null
    } catch (e) {
      logErr('useEnvAsr.loadStatus', e)
      testMsg.value = getErrorMessage(e)
      testErr.value = true
    }
  }

  async function prepare() {
    asrBusy.value = true
    try {
      unwrap(await EnvASRPrepare())
      toast.success(t('asrPrepareStarted'))
      await loadStatus()
    } catch (e) {
      logErr('useEnvAsr.prepare', e)
      toast.error(getErrorMessage(e))
    } finally {
      asrBusy.value = false
    }
  }

  async function prepareStream() {
    asrBusy.value = true
    try {
      unwrap(await EnvASRPrepareStream())
      toast.success(t('asrStreamPrepareStarted'))
      await loadStatus()
    } catch (e) {
      logErr('useEnvAsr.prepareStream', e)
      toast.error(getErrorMessage(e))
    } finally {
      asrBusy.value = false
    }
  }

  async function deleteStreamModel() {
    asrBusy.value = true
    try {
      asrStatus.value = unwrap<ASRStatus>(await EnvASRDeleteStreamModel()) ?? asrStatus.value
      toast.success(t('asrStreamModelDeleted'))
      void voice.loadCapabilities()
    } catch (e) {
      logErr('useEnvAsr.deleteStreamModel', e)
      toast.error(getErrorMessage(e))
    } finally {
      asrBusy.value = false
    }
  }

  async function deleteRuntime() {
    asrBusy.value = true
    try {
      asrStatus.value = unwrap<ASRStatus>(await EnvASRDeleteRuntime()) ?? asrStatus.value
      testText.value = ''
      toast.success(t('asrRuntimeDeleted'))
      void voice.loadCapabilities()
    } catch (e) {
      logErr('useEnvAsr.deleteRuntime', e)
      toast.error(getErrorMessage(e))
    } finally {
      asrBusy.value = false
    }
  }

  async function deleteModels() {
    asrBusy.value = true
    try {
      asrStatus.value = unwrap<ASRStatus>(await EnvASRDeleteModels()) ?? asrStatus.value
      testText.value = ''
      toast.success(t('asrModelsDeleted'))
      void voice.loadCapabilities()
    } catch (e) {
      logErr('useEnvAsr.deleteModels', e)
      toast.error(getErrorMessage(e))
    } finally {
      asrBusy.value = false
    }
  }

  async function openDir() {
    try {
      unwrap(await EnvASROpenDir())
    } catch (e) {
      logErr('useEnvAsr.openDir', e)
      toast.error(getErrorMessage(e))
    }
  }

  /** 点一下开始录音，再点一下停止并本机转写；错误就地显示在测试区。 */
  async function toggleTestRecord() {
    testMsg.value = ''
    testErr.value = false
    testText.value = ''
    const willStart = !voice.recording.value
    await voice.toggleRecord(
      (text) => {
        testText.value = text
        testErr.value = false
        testMsg.value = t('asrTestDone')
      },
      (msg) => {
        testErr.value = true
        testMsg.value = msg
      },
    )
    startedHere = willStart && voice.recording.value
  }

  function cancelTestRecord() {
    startedHere = false
    testMsg.value = ''
    testErr.value = false
    void voice.cancelRecord()
  }

  // ---- 后台批量转写（语音文件 → 同名 txt） ----

  async function loadBatch() {
    try {
      const list = unwrap<ASRBatchJob[]>(await EnvASRBatchList())
      batchJobs.value = Array.isArray(list) ? list : []
    } catch (e) {
      logErr('useEnvAsr.loadBatch', e)
    }
  }

  async function loadFFmpegReady() {
    try {
      ffmpegReady.value = unwrap<boolean>(await EnvASRFFmpegReady()) === true
    } catch (e) {
      logErr('useEnvAsr.loadFFmpegReady', e)
    }
  }

  async function pickBatchFiles() {
    batchPicking.value = true
    try {
      const paths = unwrap<string[]>(await SelectLocalFiles(
        t('asrBatchPickFiles'),
        t('asrAudioFilter'),
        '*.wav;*.mp3;*.m4a;*.aac;*.flac;*.ogg;*.opus;*.wma;*.webm;*.mp4;*.mkv',
      ))
      if (!Array.isArray(paths) || paths.length === 0) return
      const list = unwrap<ASRBatchJob[]>(await EnvASRBatchAdd(JSON.stringify(paths), batchOutDir.value))
      batchJobs.value = Array.isArray(list) ? list : batchJobs.value
      toast.success(t('asrBatchAdded'))
    } catch (e) {
      logErr('useEnvAsr.pickBatchFiles', e)
      toast.error(getErrorMessage(e))
    } finally {
      batchPicking.value = false
    }
  }

  async function pickBatchOutDir() {
    try {
      const dir = unwrap<string>(await SelectLocalDirectory(t('asrBatchPickOutDir')))
      if (typeof dir === 'string' && dir) batchOutDir.value = dir
    } catch (e) {
      logErr('useEnvAsr.pickBatchOutDir', e)
      toast.error(getErrorMessage(e))
    }
  }

  async function cancelBatchJob(id: string) {
    try {
      const list = unwrap<ASRBatchJob[]>(await EnvASRBatchCancel(JSON.stringify([id])))
      if (Array.isArray(list)) batchJobs.value = list
    } catch (e) {
      logErr('useEnvAsr.cancelBatchJob', e)
      toast.error(getErrorMessage(e))
    }
  }

  async function removeBatchJob(id: string) {
    try {
      const list = unwrap<ASRBatchJob[]>(await EnvASRBatchRemove(JSON.stringify([id])))
      if (Array.isArray(list)) batchJobs.value = list
    } catch (e) {
      logErr('useEnvAsr.removeBatchJob', e)
      toast.error(getErrorMessage(e))
    }
  }

  async function clearBatch() {
    try {
      const list = unwrap<ASRBatchJob[]>(await EnvASRBatchClear())
      batchJobs.value = Array.isArray(list) ? list : []
      toast.success(t('asrBatchCleared'))
    } catch (e) {
      logErr('useEnvAsr.clearBatch', e)
      toast.error(getErrorMessage(e))
    }
  }

  async function openBatchTarget(id: string) {
    try {
      unwrap(await EnvASRBatchOpen(id))
    } catch (e) {
      logErr('useEnvAsr.openBatchTarget', e)
      toast.error(getErrorMessage(e))
    }
  }

  function onBatch(payload: unknown) {
    const raw = payload && typeof payload === 'object' && 'data' in payload
      ? (payload as { data: unknown }).data
      : payload
    if (Array.isArray(raw)) batchJobs.value = raw as ASRBatchJob[]
  }

  function onProgress(payload: unknown) {
    const p = eventData<{ runtime?: string; written?: number; total?: number; stage?: string; message?: string }>(payload)
    if (p?.runtime !== 'asr') return
    progress.value = {
      written: typeof p.written === 'number' ? p.written : 0,
      total: typeof p.total === 'number' ? p.total : 0,
      stage: p.stage || '',
      message: p.message || '',
    }
    if (p.stage === 'done' || p.stage === 'error') {
      void loadStatus()
      // 模型准备好后立刻刷新笔记语音输入能力，无需重开设置页。
      void voice.loadCapabilities()
    }
  }

  watch(deps.selectedId, (id) => { if (id === 'asr') void loadStatus() }, { immediate: true })
  onMounted(() => {
    offProgress = Events.On('quickdock:env:progress', onProgress)
    offBatch = Events.On('quickdock:asr:batch', onBatch)
    void voice.initVoiceInput()
    void loadBatch()
    void loadFFmpegReady()
  })
  onBeforeUnmount(() => {
    offProgress?.()
    offBatch?.()
    // 从本面板发起的录音，切走页面时释放麦克风；若是笔记在录，不越权打断。
    if (startedHere && voice.recording.value) void voice.cancelRecord()
  })

  return {
    asrStatus, asrBusy, testText, testMsg, testErr, progress,
    voiceRecording: voice.recording,
    voiceTranscribing: voice.transcribing,
    voiceSeconds: voice.seconds,
    voiceLiveText: voice.liveText,
    voiceLivePartial: voice.livePartial,
    voiceStreaming: voice.sessionStream,
    voiceStreamMode: voice.streamMode,
    voiceStreamReady: voice.streamReady,
    voiceFinalizeMode: voice.finalizeMode,
    setStreamPref: voice.setStreamPref,
    loadStatus, prepare, prepareStream, deleteRuntime, deleteModels, deleteStreamModel, openDir,
    toggleTestRecord, cancelTestRecord,
    batchJobs, batchOutDir, batchPicking, ffmpegReady,
    pickBatchFiles, pickBatchOutDir, clearBatchOutDir: () => { batchOutDir.value = '' },
    cancelBatchJob, removeBatchJob, clearBatch, openBatchTarget, loadBatch,
  }
}
