<script setup lang="ts">
/**
 * 环境页 · OCR 双引擎面板（系统原生 / PaddleOCR ONNX）。
 *
 * 逻辑全部在 useEnvOCR：它自带 selectedId 监听（immediate）、quickdock:env:progress
 * 事件订阅与卸载清理，与页面唯一耦合是 selectedId。这里只负责渲染。
 * 从 EnvironmentPage.vue 拆出，父组件用 v-if="selected.id === 'ocr'" 控制挂载。
 */
import { toRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useEnvOCR } from '../composables/useEnvOCR'
import { formatBytes } from '../utils/bytes'

// 模板文案走本组件自己的 i18n（composable 内的 t 不暴露给模板）
const { t } = useI18n()

const props = defineProps<{ selectedId: string }>()

const {
  ocrStatus, ocrBusy, ocrTestPath, ocrTestResult, ocrTestMsg, ocrTestErr, ocrProgress,
  loadOCRStatus: loadOCR, setEngine: ocrSetEngine, prepare: ocrPrepare,
  deleteModels: ocrDeleteModels, testRecognize: ocrTest, openModelDir: ocrOpenModelDir,
} = useEnvOCR({ selectedId: toRef(props, 'selectedId') })
</script>

<template>
  <section class="detail-block">
    <div class="block-head">
      <span class="block-title">{{ t('ocrPanel') }}</span>
      <span class="block-count">{{ ocrStatus?.current === 'paddle' ? t('ocrPaddle') : t('ocrNative') }}</span>
      <button class="link-btn" :disabled="ocrBusy" @click="loadOCR">{{ t('evRedetect') }}</button>
    </div>

    <div class="git-table">
      <div class="git-row git-row--4 git-head">
        <span class="g-item">{{ t('item') }}</span>
        <span class="g-status">{{ t('status') }}</span>
        <span class="g-path">{{ t('path') }}</span>
        <span class="g-result">{{ t('result') }}</span>
      </div>
      <div class="git-row git-row--4">
        <span class="g-item">{{ t('ocrCurrent') }}</span>
        <span class="g-status">{{ ocrStatus?.current === 'paddle' ? t('ocrPaddle') : t('ocrNative') }}</span>
        <span class="g-path">—</span>
        <span class="g-result">{{ ocrStatus?.currentReady ? t('ocrReady') : t('ocrUnavailable') }}</span>
      </div>
      <div class="git-row git-row--4">
        <span class="g-item">{{ t('ocrModels') }}</span>
        <span class="g-status"><span class="status-dot" :class="ocrStatus?.modelsReady ? 'ok' : 'fail'"></span>{{ ocrStatus?.modelsReady ? t('evOk') : t('evMissing') }}</span>
        <span v-key-click class="g-path clickable" :title="t('openInExplorer')" @click="ocrOpenModelDir">{{ ocrStatus?.modelDir || '—' }}</span>
        <span class="g-result">{{ ocrStatus?.modelsReady ? t('ocrModelsReady') : t('ocrModelsMissing') }}</span>
      </div>
    </div>

    <div class="block-head block-head--spaced">
      <span class="block-title">{{ t('ocrEngineSelect') }}</span>
    </div>
    <div class="ev-actions">
      <button
        v-for="eng in (ocrStatus?.engines || [])"
        :key="eng.id"
        class="op-btn"
        :disabled="ocrBusy || !eng.available"
        @click="ocrSetEngine(eng.id)"
      >
        {{ eng.name }}{{ ocrStatus?.current === eng.id ? ' · ' + t('ocrSelected') : '' }}
      </button>
    </div>
    <p v-for="eng in (ocrStatus?.engines || [])" :key="'ocr-detail-' + eng.id" class="ev-hint">
      {{ eng.name }}：{{ eng.detail }}
    </p>
    <p class="ev-hint">{{ t('ocrEngineHint') }}</p>

    <div class="block-head block-head--spaced">
      <span class="block-title">{{ t('ocrModelActions') }}</span>
    </div>
    <div class="ev-actions">
      <button class="env-install-btn" :disabled="ocrBusy || ocrProgress.stage === 'download'" @click="ocrPrepare">
        {{ t('ocrPrepare') }}
      </button>
      <button class="op-btn danger" :disabled="ocrBusy || !ocrStatus?.modelsReady" @click="ocrDeleteModels">
        {{ t('ocrDeleteModels') }}
      </button>
      <button class="link-btn" @click="ocrOpenModelDir">{{ t('ocrOpenDir') }}</button>
    </div>
    <p v-if="ocrProgress.stage === 'download'" class="ev-hint">
      {{ t('ocrDownloading') }} {{ formatBytes(ocrProgress.written) }} / {{ formatBytes(ocrProgress.total) }}
    </p>
    <p v-if="ocrStatus?.download.errMsg" class="env-msg error">{{ ocrStatus.download.errMsg }}</p>

    <div class="block-head block-head--spaced">
      <span class="block-title">{{ t('ocrTest') }}</span>
    </div>
    <div class="ev-test">
      <div class="ev-test-row">
        <input v-model="ocrTestPath" class="env-input" :placeholder="t('ocrTestPathPh')" @keyup.enter="ocrTest" />
        <button class="op-btn" :disabled="ocrBusy || !ocrTestPath.trim()" @click="ocrTest">
          {{ t('ocrTestRun') }}
        </button>
      </div>
      <p class="ev-hint">{{ t('ocrTestHint') }}</p>
      <p v-if="ocrTestMsg" class="env-msg" :class="{ error: ocrTestErr }">{{ ocrTestMsg }}</p>
      <pre v-if="ocrTestResult" class="ev-hint">{{ ocrTestResult.text }}</pre>
    </div>
  </section>
</template>
