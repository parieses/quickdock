<script setup lang="ts">
/**
 * 环境页 · 离线语音转文字面板（sherpa-onnx + SenseVoice-Small-int8）。
 *
 * 逻辑全部在 useEnvAsr（自带 selectedId 监听、quickdock:env:progress 订阅与卸载清理），
 * 这里只负责渲染。父组件用 v-if="selected.id === 'asr'" 控制挂载。
 */
import { toRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { useEnvAsr } from '../composables/useEnvAsr'
import type { ASRBatchJob } from '../composables/useEnvAsr'
import { formatBytes } from '../utils/bytes'
import QdSwitch from './QdSwitch.vue'

const { t } = useI18n()
const props = defineProps<{ selectedId: string }>()

const {
  asrStatus, asrBusy, testText, testMsg, testErr, progress,
  voiceRecording, voiceTranscribing, voiceSeconds, voiceLiveText,
  voiceLivePartial, voiceStreaming,
  voiceStreamMode, voiceStreamReady, voiceFinalizeMode, setStreamPref,
  loadStatus, prepare, prepareStream, deleteRuntime, deleteModels, deleteStreamModel, openDir,
  toggleTestRecord, cancelTestRecord,
  batchJobs, batchOutDir, batchPicking, ffmpegReady,
  pickBatchFiles, pickBatchOutDir, clearBatchOutDir,
  cancelBatchJob, removeBatchJob, clearBatch, openBatchTarget,
} = useEnvAsr({ selectedId: toRef(props, 'selectedId') })

const BATCH_STATUS_KEY: Record<ASRBatchJob['status'], string> = {
  pending: 'asrBatchPending',
  running: 'asrBatchRunning',
  done: 'asrBatchDone',
  failed: 'asrBatchFailed',
  cancelled: 'asrBatchCancelled',
}
function batchStatusText(status: ASRBatchJob['status']) { return t(BATCH_STATUS_KEY[status]) }
function batchDot(status: ASRBatchJob['status']) { return status === 'done' ? 'ok' : status === 'failed' ? 'fail' : '' }
function batchActive(status: ASRBatchJob['status']) { return status === 'pending' || status === 'running' }

const downloading = () => progress.value.stage === 'download' || progress.value.stage === 'extract'
function onStreamModeChange(v: boolean) {
  void setStreamPref(v, voiceFinalizeMode.value)
}
function onFinalizeChange(ev: Event) {
  void setStreamPref(voiceStreamMode.value, (ev.target as HTMLSelectElement).value === 'stream' ? 'stream' : 'sensevoice')
}
</script>

<template>
  <section class="detail-block">
    <div class="block-head">
      <span class="block-title">{{ t('asrPanel') }}</span>
      <span class="block-count">{{ asrStatus?.modelName || 'SenseVoice-Small-int8' }}</span>
      <button class="link-btn" :disabled="asrBusy" @click="loadStatus">{{ t('evRedetect') }}</button>
    </div>

    <p v-if="asrStatus && !asrStatus.supported" class="env-msg error">{{ t('asrUnsupported') }}</p>

    <div class="git-table">
      <div class="git-row git-row--4 git-head">
        <span class="g-item">{{ t('item') }}</span>
        <span class="g-status">{{ t('status') }}</span>
        <span class="g-path">{{ t('path') }}</span>
        <span class="g-result">{{ t('result') }}</span>
      </div>
      <div class="git-row git-row--4">
        <span class="g-item">{{ t('asrRuntime') }}</span>
        <span class="g-status"><span class="status-dot" :class="asrStatus?.runtimeReady ? 'ok' : 'fail'"></span>{{ asrStatus?.runtimeReady ? t('evOk') : t('evMissing') }}</span>
        <span class="g-path clickable" :title="t('openInExplorer')" @click="openDir">{{ asrStatus?.runtimeDir || '—' }}</span>
        <span class="g-result">sherpa-onnx v{{ asrStatus?.version || '2.0.3' }}</span>
      </div>
      <div class="git-row git-row--4">
        <span class="g-item">{{ t('asrModels') }}</span>
        <span class="g-status"><span class="status-dot" :class="asrStatus?.modelReady ? 'ok' : 'fail'"></span>{{ asrStatus?.modelReady ? t('evOk') : t('evMissing') }}</span>
        <span class="g-path clickable" :title="t('openInExplorer')" @click="openDir">{{ asrStatus?.modelDir || '—' }}</span>
        <span class="g-result">{{ asrStatus?.modelReady ? t('asrModelsReady') : t('asrModelsMissing') }}</span>
      </div>
      <div class="git-row git-row--4">
        <span class="g-item">{{ t('asrStreamModel') }}</span>
        <span class="g-status"><span class="status-dot" :class="asrStatus?.streamModelReady ? 'ok' : 'fail'"></span>{{ asrStatus?.streamModelReady ? t('evOk') : t('evMissing') }}</span>
        <span class="g-path clickable" :title="t('openInExplorer')" @click="openDir">{{ asrStatus?.streamModelDir || '—' }}</span>
        <span class="g-result">{{ asrStatus?.streamModelReady ? t('asrStreamModelReady') : t('asrStreamModelMissing') }}</span>
      </div>
      <div class="git-row git-row--4">
        <span class="g-item">{{ t('asrOfflineReady') }}</span>
        <span class="g-status"><span class="status-dot" :class="asrStatus?.ready ? 'ok' : 'fail'"></span>{{ asrStatus?.ready ? t('ocrReady') : t('ocrUnavailable') }}</span>
        <span class="g-path">—</span>
        <span class="g-result">{{ asrStatus?.ready ? t('asrOfflineHint') : t('asrNeedPrepare') }}</span>
      </div>
    </div>

    <div class="block-head block-head--spaced">
      <span class="block-title">{{ t('asrAssetActions') }}</span>
    </div>
    <div class="ev-actions">
      <button class="env-install-btn" :disabled="asrBusy || !asrStatus?.supported || downloading()" @click="prepare">
        {{ asrStatus?.ready ? t('asrRecheckAssets') : t('asrPrepare') }}
      </button>
      <button class="op-btn danger" :disabled="asrBusy || !asrStatus?.runtimeReady" @click="deleteRuntime">
        {{ t('asrDeleteRuntime') }}
      </button>
      <button class="op-btn danger" :disabled="asrBusy || !asrStatus?.modelReady" @click="deleteModels">
        {{ t('asrDeleteModels') }}
      </button>
      <button class="env-install-btn" :disabled="asrBusy || !asrStatus?.supported || !asrStatus?.runtimeReady || downloading()" @click="prepareStream">
        {{ asrStatus?.streamModelReady ? t('asrStreamRecheck') : t('asrStreamPrepare') }}
      </button>
      <button class="op-btn danger" :disabled="asrBusy || !asrStatus?.streamModelReady" @click="deleteStreamModel">
        {{ t('asrStreamDelete') }}
      </button>
      <button class="link-btn" @click="openDir">{{ t('ocrOpenDir') }}</button>
    </div>
    <p class="ev-hint">{{ t('asrHint') }}</p>
    <p class="ev-hint">{{ t('asrStreamHint') }}</p>
    <p v-if="downloading()" class="ev-hint">
      {{ progress.stage === 'extract' ? t('asrExtracting') : t('asrDownloading') }}
      {{ formatBytes(progress.written) }} / {{ formatBytes(progress.total) }}
    </p>
    <p v-if="asrStatus?.download.errMsg" class="env-msg error">{{ asrStatus.download.errMsg }}</p>

    <div class="block-head block-head--spaced">
      <span class="block-title">{{ t('asrModeTitle') }}</span>
    </div>
    <div class="ev-test">
      <div class="ev-test-row">
        <QdSwitch :model-value="voiceStreamMode" :disabled="!voiceStreamReady" :label="t('asrStreamMode')"
                  @update:model-value="(v: boolean) => onStreamModeChange(v)" />
      </div>
      <label v-if="voiceStreamMode" class="ev-finalize">
        <span>{{ t('asrFinalize') }}</span>
        <select class="field-input" :value="voiceFinalizeMode" @change="onFinalizeChange">
          <option value="sensevoice">{{ t('asrFinalizeSenseVoice') }}</option>
          <option value="stream">{{ t('asrFinalizeStream') }}</option>
        </select>
      </label>
    </div>

    <div class="block-head block-head--spaced">
      <span class="block-title">{{ t('asrTest') }}</span>
    </div>
    <div class="ev-test">
      <div class="ev-test-row">
        <button
          class="env-install-btn rec-btn"
          :class="{ 'is-recording': voiceRecording }"
          :disabled="asrBusy || !asrStatus?.ready || voiceTranscribing"
          @click="toggleTestRecord"
        >
          <span v-if="voiceRecording" class="rec-dot"></span>
          {{ voiceRecording ? t('asrRecordStop') : t('asrRecordStart') }}
          <span v-if="voiceRecording">{{ voiceSeconds }}s</span>
        </button>
        <button v-if="voiceRecording || voiceTranscribing" class="op-btn danger" @click="cancelTestRecord">
          {{ t('asrRecordCancel') }}
        </button>
      </div>
      <p class="ev-hint">{{ voiceTranscribing ? t('asrTranscribing') : voiceRecording ? (voiceStreaming && voiceLivePartial ? t('asrLiveStreamHint') : t('asrLiveHint')) : t('asrTestHint') }}</p>
      <p v-if="testMsg" class="env-msg" :class="{ error: testErr }">{{ testMsg }}</p>
      <p v-if="voiceRecording && voiceLiveText" class="ev-hint test-result">{{ voiceLiveText }}</p>
      <p v-if="testText" class="ev-hint test-result">{{ testText }}</p>
    </div>

    <div class="block-head block-head--spaced">
      <span class="block-title">{{ t('asrBatchTitle') }}</span>
      <span class="block-count">{{ batchJobs.length }}</span>
    </div>
    <div class="ev-test">
      <div class="ev-test-row">
        <button class="env-install-btn" :disabled="batchPicking || !asrStatus?.ready" @click="pickBatchFiles">
          {{ t('asrBatchPickFiles') }}
        </button>
        <button class="link-btn" :disabled="batchPicking" @click="pickBatchOutDir">{{ t('asrBatchPickOutDir') }}</button>
        <button v-if="batchOutDir" class="link-btn" @click="clearBatchOutDir">{{ t('asrBatchUseSourceDir') }}</button>
        <button v-if="batchJobs.some((j) => !batchActive(j.status))" class="link-btn" @click="clearBatch">{{ t('asrBatchClear') }}</button>
      </div>
      <p v-if="batchOutDir" class="ev-hint">{{ t('asrBatchOutDirLabel') }} {{ batchOutDir }}</p>
      <p class="ev-hint">{{ ffmpegReady ? t('asrBatchHint') : t('asrBatchWavOnlyHint') }}</p>
      <div v-if="batchJobs.length" class="batch-list">
        <div v-for="job in batchJobs" :key="job.id" class="batch-row" :class="'is-' + job.status">
          <div class="batch-main">
            <span class="batch-name" :title="job.source">{{ job.name }}</span>
            <span class="batch-status"><span class="status-dot" :class="batchDot(job.status)"></span>{{ batchStatusText(job.status) }}</span>
            <span v-if="job.error" class="batch-error" :title="job.error">{{ job.error }}</span>
            <span v-else class="batch-target clickable" :title="job.target" @click="openBatchTarget(job.id)">{{ job.target }}</span>
          </div>
          <div class="batch-actions">
            <button v-if="batchActive(job.status)" class="link-btn" @click="cancelBatchJob(job.id)">{{ t('asrRecordCancel') }}</button>
            <button v-else class="link-btn" @click="removeBatchJob(job.id)">{{ t('asrBatchRemove') }}</button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
/* 与 EnvOcrPanel 同构：从 EnvironmentPage.vue 拆出时样式留在父组件对子组件无效，故各自持有一份。 */
.detail-block {
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  padding: 14px var(--space-6);
  box-shadow: var(--shadow-card);
}

.block-head { display: flex; align-items: center; gap: var(--space-4); margin-bottom: var(--space-5); }
.block-head--spaced { margin-top: var(--space-6); }
.block-title { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); }
.block-count {
  min-width: 20px; text-align: center; font-size: var(--text-xs); padding: 1px 7px; border-radius: var(--radius-md);
  background: var(--color-bg-tertiary); color: var(--color-text-secondary);
}

.link-btn {
  display: inline-flex; align-items: center; justify-content: center; gap: var(--space-2);
  flex-shrink: 0; font-size: var(--text-xs); height: 24px; padding: 0 var(--space-4); border-radius: var(--radius-sm); cursor: pointer;
  border: 1px solid var(--color-border); background: transparent; color: var(--color-accent-ink);
  font-family: inherit; transition: background var(--transition-fast);
}
.link-btn:hover { background: var(--color-accent-bg); }
.link-btn:disabled { color: var(--color-text-disabled); border-color: var(--color-border); cursor: default; }

.env-install-btn {
  flex-shrink: 0; padding: var(--space-4) var(--space-6); border-radius: var(--radius-sm); border: none;
  background: var(--color-accent-fill); color: var(--color-accent-text); font-size: var(--text-md); font-weight: 500;
  cursor: pointer; font-family: inherit; transition: opacity var(--transition-fast);
}
.env-install-btn:hover { opacity: 0.9; }
.env-install-btn:disabled { color: var(--color-text-disabled); cursor: default; }

.git-table { display: flex; flex-direction: column; gap: var(--space-3); }
.git-row {
  display: grid;
  grid-template-columns: 0.8fr 0.9fr 1.6fr 1.6fr;
  align-items: center; gap: 10px;
  padding: 10px var(--space-5);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-left: 3px solid var(--color-accent);
  border-radius: var(--radius-sm);
}
.git-row.git-head {
  background: transparent; border: none; border-left: none;
  padding: 0 var(--space-5) var(--space-1); font-size: var(--text-caption); color: var(--color-text-caption);
  letter-spacing: 0.4px;
}
.git-row:not(.git-head) .g-item { font-weight: 600; color: var(--color-text-primary); }
.g-status { display: inline-flex; align-items: center; gap: var(--space-3); font-size: var(--text-sm); text-transform: capitalize; }
.g-path, .g-result {
  font-size: var(--text-caption); color: var(--color-text-caption);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-family: var(--font-mono);
}
.g-result { font-family: inherit; }
.g-path.clickable { cursor: pointer; color: var(--color-text-secondary); }
.g-path.clickable:hover { color: var(--color-accent-ink); text-decoration: underline; }

.status-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--color-text-disabled); }
.status-dot.ok { background: var(--color-success); }
.status-dot.fail { background: var(--color-danger); }

.ev-test { display: flex; flex-direction: column; gap: var(--space-3); }
.ev-test-row { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-4); }
.ev-finalize { display: flex; align-items: center; gap: var(--space-3); margin-top: var(--space-3); font-size: var(--text-sm); color: var(--color-text-secondary); }
.ev-finalize .field-input { width: auto; }
.rec-btn { display: inline-flex; align-items: center; gap: var(--space-3); }
.rec-btn.is-recording { background: var(--color-danger); color: var(--color-danger-text); }
.rec-btn.is-recording:hover { opacity: 0.9; }
.rec-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--color-danger-text); animation: asr-pulse 1.2s ease-in-out infinite; }
@keyframes asr-pulse { 50% { opacity: 0.35; } }
.test-result {
  padding: var(--space-4) var(--space-5); border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  color: var(--color-text-primary); user-select: text; -webkit-user-select: text;
  white-space: pre-wrap; word-break: break-word;
}
.ev-actions { display: flex; flex-wrap: wrap; gap: var(--space-4); margin-top: 14px; }
.ev-hint { display: block; margin: var(--space-3) 0 14px; font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.5; }

.batch-list { display: flex; flex-direction: column; gap: var(--space-3); }
.batch-row {
  display: flex; align-items: center; justify-content: space-between; gap: var(--space-4);
  padding: var(--space-3) var(--space-5);
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
}
.batch-row.is-running { border-left: 3px solid var(--color-accent); }
.batch-row.is-done { border-left: 3px solid var(--color-success); }
.batch-row.is-failed { border-left: 3px solid var(--color-danger); }
.batch-main { display: flex; align-items: center; gap: var(--space-4); min-width: 0; flex: 1; }
.batch-name { font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary); white-space: nowrap; }
.batch-status { display: inline-flex; align-items: center; gap: var(--space-3); flex-shrink: 0; font-size: var(--text-caption); color: var(--color-text-secondary); }
.batch-target, .batch-error {
  font-size: var(--text-caption); color: var(--color-text-caption);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0;
}
.batch-error { color: var(--color-danger); }
.batch-target.clickable { cursor: pointer; }
.batch-target.clickable:hover { color: var(--color-accent-ink); text-decoration: underline; }
.batch-actions { display: flex; gap: var(--space-3); flex-shrink: 0; }
</style>
