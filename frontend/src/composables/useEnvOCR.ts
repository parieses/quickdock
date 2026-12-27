// useEnvOCR — 环境管理页的内建 OCR 面板（双引擎：系统原生 / PaddleOCR ONNX）
//
// 与页面的唯一耦合是 selectedId 监听；下载进度自己订阅 quickdock:env:progress，
// 不复用页面里给「运行时安装」准备的那套 ui[] 状态（两者的阶段语义不同）。
import { eventData } from '../utils/eventData'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { useToast } from './useToast'
import { unwrap } from '../utils/api'
import { getErrorMessage } from '../utils/error'
import { logErr } from '../utils/logger'
import {
  EnvOCRStatus,
  EnvOCRSetEngine,
  EnvOCRPrepare,
  EnvOCRDeleteModels,
  EnvOCRUnload,
  EnvOCRRecognize,
  EnvOCROpenModelDir,
} from '../../bindings/quickdock/services/env/environmentservice'

export interface OCREngineStatus {
  id: string
  name: string
  available: boolean
  detail: string
}

export interface OCRDownloadProgress {
  active: boolean
  current: number
  total: number
  files: { name: string; size: number; done: number; ok: boolean }[]
  errMsg: string
}

export interface OCRStatus {
  version: string
  current: string
  engines: OCREngineStatus[]
  modelDir: string
  modelsReady: boolean
  currentReady: boolean
  engineLoaded: boolean
  download: OCRDownloadProgress
}

export interface OCRLine {
  text: string
  box: number[]
  score: number
}

export interface OCRResult {
  text: string
  lines: OCRLine[]
  engine: string
  width: number
  height: number
  lineCount: number
  elapsedMs: number
  note?: string
}

export interface EnvOCRDeps {
  selectedId: Ref<string>
}

export function useEnvOCR(deps: EnvOCRDeps) {
  const { t } = useI18n()
  const toast = useToast()

  const ocrStatus = ref<OCRStatus | null>(null)
  const ocrBusy = ref(false)
  const ocrTestPath = ref('')
  const ocrTestResult = ref<OCRResult | null>(null)
  const ocrTestMsg = ref('')
  const ocrTestErr = ref(false)
  const ocrProgress = ref<{ written: number; total: number; stage: string; message: string }>({
    written: 0, total: 0, stage: '', message: '',
  })

  let offProgress: (() => void) | null = null

  async function loadOCRStatus() {
    try {
      ocrStatus.value = unwrap<OCRStatus>(await EnvOCRStatus()) ?? null
    } catch (e) {
      logErr('useEnvOCR.loadOCRStatus', e)
      ocrTestMsg.value = getErrorMessage(e)
      ocrTestErr.value = true
    }
  }

  async function setEngine(id: string) {
    if (ocrBusy.value || ocrStatus.value?.current === id) return
    ocrBusy.value = true
    try {
      ocrStatus.value = unwrap<OCRStatus>(await EnvOCRSetEngine(id)) ?? ocrStatus.value
      ocrTestResult.value = null
      toast.success(t('ocrEngineSwitched'))
    } catch (e) {
      logErr('useEnvOCR.setEngine', e)
      toast.error(getErrorMessage(e))
    } finally {
      ocrBusy.value = false
    }
  }

  async function prepare() {
    ocrBusy.value = true
    try {
      unwrap(await EnvOCRPrepare())
      toast.success(t('ocrPrepareStarted'))
      await loadOCRStatus()
    } catch (e) {
      logErr('useEnvOCR.prepare', e)
      toast.error(getErrorMessage(e))
    } finally {
      ocrBusy.value = false
    }
  }

  async function deleteModels() {
    ocrBusy.value = true
    try {
      ocrStatus.value = unwrap<OCRStatus>(await EnvOCRDeleteModels()) ?? ocrStatus.value
      ocrTestResult.value = null
      toast.success(t('ocrModelsDeleted'))
    } catch (e) {
      logErr('useEnvOCR.deleteModels', e)
      toast.error(getErrorMessage(e))
    } finally {
      ocrBusy.value = false
    }
  }

  async function unloadEngine() {
    ocrBusy.value = true
    try {
      ocrStatus.value = unwrap<OCRStatus>(await EnvOCRUnload()) ?? ocrStatus.value
      toast.success(t('ocrUnloaded'))
    } catch (e) {
      logErr('useEnvOCR.unloadEngine', e)
      toast.error(getErrorMessage(e))
    } finally {
      ocrBusy.value = false
    }
  }

  async function testRecognize() {
    const path = ocrTestPath.value.trim()
    if (!path) {
      ocrTestMsg.value = t('ocrPickImageFirst')
      ocrTestErr.value = true
      return
    }
    ocrBusy.value = true
    ocrTestMsg.value = ''
    ocrTestResult.value = null
    try {
      ocrTestResult.value = unwrap<OCRResult>(await EnvOCRRecognize(path)) ?? null
      ocrTestErr.value = false
      ocrTestMsg.value = t('ocrTestDone')
    } catch (e) {
      logErr('useEnvOCR.testRecognize', e)
      ocrTestErr.value = true
      ocrTestMsg.value = getErrorMessage(e)
    } finally {
      ocrBusy.value = false
    }
  }

  async function openModelDir() {
    try {
      unwrap(await EnvOCROpenModelDir())
    } catch (e) {
      logErr('useEnvOCR.openModelDir', e)
      toast.error(getErrorMessage(e))
    }
  }

  function onProgress(payload: unknown) {
    const p = eventData<{ runtime?: string; written?: number; total?: number; stage?: string; message?: string }>(payload)
    if (p?.runtime !== 'ocr') return
    ocrProgress.value = {
      written: typeof p.written === 'number' ? p.written : 0,
      total: typeof p.total === 'number' ? p.total : 0,
      stage: p.stage || '',
      message: p.message || '',
    }
    if (p.stage === 'done' || p.stage === 'error') {
      void loadOCRStatus()
    }
  }

  watch(deps.selectedId, (id) => { if (id === 'ocr') void loadOCRStatus() }, { immediate: true })
  onMounted(() => { offProgress = Events.On('quickdock:env:progress', onProgress) })
  onBeforeUnmount(() => { offProgress?.() })

  return {
    ocrStatus, ocrBusy, ocrTestPath, ocrTestResult, ocrTestMsg, ocrTestErr, ocrProgress,
    loadOCRStatus, setEngine, prepare, deleteModels, unloadEngine, testRecognize, openModelDir,
  }
}
