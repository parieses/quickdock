<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { X } from '@lucide/vue'

/**
 * 全应用唯一的模态容器。
 *
 * 11-16 已把存量弹窗全部收编到本组件：原来的 .modal-overlay / .modal-mask /
 * .dl-modal / .qd-modal / .tool-modal / .ai-modal / .cfg-modal 七套外壳（各自的
 * 圆角、内边距、遮罩色、关闭按钮与尺寸档）连同 CSS 一起删干净了，页面里不再有
 * 第二套遮罩。写新弹窗请直接用本组件，不要复制外壳。
 *
 * 用法约定：
 * - 打开条件是「某对象非空」时用 `v-if` 而非 `:model-value`：`<QdModal v-if="editing"
 *   :model-value="true">`。模板里的 `editing.xxx` 只有在 v-if 分支内才被 TS 认作非空，
 *   用 `:model-value="!!editing"` 会让全内容类型报错。
 * - 底部按钮进 `#footer`，头部要图标 / 副标题 / 额外按钮时进 `#header`：
 *   插槽内容由父组件渲染，父组件的 scoped 样式仍然生效。
 * - 内容自带的 padding 与滚动要去掉：body 的 padding 与 overflow 由本组件提供。
 * - `inline` 用于「只盖住自己那块区域」的二次确认（SSH 终端里的粘贴确认 / 密码问答）：
 *   不 Teleport、absolute 铺满最近的定位父容器。这类遮罩**不该**改成全局模态——
 *   终端页是 keep-alive 的，切走之后全局遮罩会飘到别的页面上。
 *
 * 无障碍：v-dialog 指令（utils/a11y.ts）负责 role/aria-modal、打开聚焦首个
 * 输入控件、Tab 循环与关闭恢复焦点；这里只补 Esc 与点遮罩关闭。
 */
const props = withDefaults(defineProps<{
  modelValue: boolean
  title?: string
  closeOnMask?: boolean
  width?: string
  /** 局部遮罩（不 Teleport、absolute 定位），详见文件头。 */
  inline?: boolean
}>(), {
  closeOnMask: true,
  width: 'var(--qd-modal-width, 460px)',
  inline: false,
})

const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()
const { t } = useI18n()

function close() {
  emit('update:modelValue', false)
}
function onMask() {
  if (props.closeOnMask) close()
}
</script>

<template>
  <Teleport to="body" :disabled="inline">
    <div
      v-if="modelValue"
      v-dialog
      class="qd-modal-mask"
      :class="{ 'is-inline': inline }"
      @click.self="onMask"
      @keydown.esc="close"
    >
      <!-- width 是调用方按内容密度传的运行时值，属 R7 允许的例外（就近说明）。 -->
      <div class="qd-modal-card" :style="{ width }">
        <header v-if="title || $slots.header" class="qd-modal-head">
          <slot name="header">
            <h3 class="qd-modal-title">{{ title }}</h3>
          </slot>
          <button
            type="button"
            class="qd-modal-close"
            :aria-label="t('close')"
            :title="t('close')"
            @click="close"
          ><X :size="16" /></button>
        </header>
        <div class="qd-modal-body"><slot /></div>
        <footer v-if="$slots.footer" class="qd-modal-foot"><slot name="footer" /></footer>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.qd-modal-mask {
  position: fixed;
  inset: 0;
  /* 走 --z-modal（12000）而不是裸数字：设置面板是 10000/10001 的全屏外壳，
     这里原来写 3000，于是「设置里点编辑」弹出来的东西全被设置页盖住，
     表现就是点了没反应。层级梯子见 style.css 的 --z-* 定义处。 */
  z-index: var(--z-modal);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-6);
  background: var(--color-bg-overlay);
}
.qd-modal-mask.is-inline {
  /* 终端内的局部遮罩：absolute 铺满最近定位父容器，层级只需压住终端本体。
     不进 --z-* 梯子——它永远不该盖过设置面板或 toast。 */
  position: absolute;
  z-index: 40;
}
/* 局部遮罩的可用空间是父容器而不是视口，百分比尺寸要相对遮罩自身算。 */
.qd-modal-mask.is-inline .qd-modal-card {
  max-width: 100%;
  max-height: 100%;
}
.qd-modal-card {
  max-width: 94vw;
  max-height: 88vh;
  display: flex;
  flex-direction: column;
  /* 模态单独一档（比浮层亮）：详见 style.css 里 --color-modal-bg 的注释。 */
  background: var(--color-modal-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-pop);
  overflow: hidden;
}
.qd-modal-head {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-5) var(--space-6);
  border-bottom: 1px solid var(--color-border);
}
.qd-modal-title {
  flex: 1;
  min-width: 0;
  margin: 0;
  font-size: var(--text-base);
  font-weight: 600;
  color: var(--color-text-primary);
}
.qd-modal-close {
  flex: none;
  width: 24px;
  height: 24px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-muted);
  font-size: var(--text-sm);
  cursor: pointer;
}
.qd-modal-close:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.qd-modal-body { flex: 1; min-height: 0; overflow: auto; padding: var(--space-6); }
.qd-modal-foot {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-6);
  border-top: 1px solid var(--color-border);
}
</style>
