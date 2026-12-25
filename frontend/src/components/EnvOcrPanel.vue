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
  deleteModels: ocrDeleteModels, unloadEngine: ocrUnloadEngine, testRecognize: ocrTest, openModelDir: ocrOpenModelDir,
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
      <button v-if="ocrStatus?.engineLoaded" class="op-btn" :disabled="ocrBusy" @click="ocrUnloadEngine">
        {{ t('ocrUnloadEngine') }}
      </button>
      <button class="link-btn" @click="ocrOpenModelDir">{{ t('ocrOpenDir') }}</button>
    </div>
    <p v-if="ocrStatus?.current === 'paddle' && ocrStatus?.modelsReady" class="ev-hint">{{ t('ocrUnloadHint') }}</p>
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

<style scoped>
/* 原属 EnvironmentPage.vue 的 <style scoped>，拆组件时只搬了 template 与
   composable，样式留在父组件：scoped 属性只匹配父组件 DOM，子组件内部全部
   失效。这里按原文补齐（父组件同类样式仍被它自己的面板使用，故两边各留一份）。 */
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

.link-btn {display: inline-flex; align-items: center; justify-content: center; gap: var(--space-2); 
  flex-shrink: 0; font-size: var(--text-xs); height: 24px; padding: 0 var(--space-4); border-radius: var(--radius-sm); cursor: pointer;
  border: 1px solid var(--color-border); background: transparent; color: var(--color-accent-ink);
  font-family: inherit; transition: background var(--transition-fast);
}
.link-btn:hover { background: var(--color-accent-bg); }
.link-btn:disabled { color: var(--color-text-disabled); border-color: var(--color-border); cursor: default; }


.env-input, .env-select {
  width: 100%; min-width: 0;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  color: var(--color-text-primary); border-radius: var(--radius-sm); padding: 7px 9px; font-size: var(--text-sm);
  font-family: inherit; outline: none;
}



.env-install-btn {
  flex-shrink: 0; padding: var(--space-4) var(--space-6); border-radius: var(--radius-sm); border: none;
  background: var(--color-accent-fill); color: var(--color-accent-text); font-size: var(--text-md); font-weight: 500;
  cursor: pointer; font-family: inherit; transition: opacity var(--transition-fast);
}
.env-install-btn:hover { opacity: 0.9; }
.env-install-btn.busy { opacity: 0.7; cursor: default; }
.env-install-btn:disabled { color: var(--color-text-disabled); cursor: default; }

.git-table { display: flex; flex-direction: column; gap: var(--space-3); }
.git-row {
  display: grid;
  grid-template-columns: 0.8fr 0.9fr 1.6fr 1.6fr 1.6fr;
  align-items: center; gap: 10px;
  padding: 10px var(--space-5);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-left: 3px solid var(--color-accent);
  border-radius: var(--radius-sm);
}
/* 四列变体：OCR 表没有「命令」列，硬套五列会多出一格只放破折号的空洞 */
.git-row--4 { grid-template-columns: 0.8fr 0.9fr 1.6fr 1.6fr; }
.git-row.git-head {
  background: transparent; border: none; border-left: none;
  padding: 0 var(--space-5) var(--space-1); font-size: var(--text-caption); color: var(--color-text-caption);
  letter-spacing: 0.4px;
}
.git-row:not(.git-head) .g-item { font-weight: 600; color: var(--color-text-primary); }
.g-status { display: inline-flex; align-items: center; gap: var(--space-3); font-size: var(--text-sm); text-transform: capitalize; }
.g-status.ok { color: var(--color-success-ink); }
.g-status.warn { color: var(--color-warning-ink); }
.g-status.fail { color: var(--color-danger-ink); }
.g-status.missing { color: var(--color-text-muted); }
.g-path, .g-result {
  font-size: var(--text-caption); color: var(--color-text-caption);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-family: var(--font-mono);
}
.g-result { font-family: inherit; }
.g-path.clickable {
  cursor: pointer; color: var(--color-text-secondary);
}
.g-path.clickable:hover {
  color: var(--color-accent-ink); text-decoration: underline;
}

.status-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--color-text-disabled); }

.status-dot.ok { background: var(--color-success); }
.status-dot.warn { background: var(--color-warning); }
.status-dot.fail { background: var(--color-danger); }
.status-dot.missing { background: var(--color-text-muted); }

.ev-test { display: flex; flex-direction: column; gap: var(--space-3); }
.ev-test-row { display: flex; gap: var(--space-4); }
.ev-test-row .env-input { flex: 1; }

.ev-actions { display: flex; flex-wrap: wrap; gap: var(--space-4); margin-top: 14px; }

.ev-hint { display: block; margin: var(--space-3) 0 14px; font-size: var(--text-sm); color: var(--color-text-secondary); line-height: 1.5; }
</style>
