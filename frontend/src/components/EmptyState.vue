<script setup lang="ts">
/**
 * 基础空态：44px 图标 + 标题 + 说明 + 主按钮。
 *
 * 为什么要有这个组件：空态原先各页手写，同样是「一页没内容」长出了
 * 七八种样子——裸图标配一行小字、圆角方块配陈述句、插画配情感句。
 * 更实际的问题是**很多页根本没有按钮**，只写「点右上角新建」，
 * 等于把用户推回页头再找一次。
 *
 * 所以约束是：只要传了 cta，就必须给一个真能在当前屏完成的操作。
 * 三档档位：
 *   - base（默认）整页/整块内容区的空态
 *   - side        双栏页左栏/右栏的局部空态，尺寸收小，通常不带按钮
 * 带卡片的引导型另见 EmptyStateRich。
 *
 * 样式在 styles/panels.css 的 .qd-empty 体系里，不在这里写 scoped，
 * 否则又是「一个空态一套实现」。
 */
import type { Component } from 'vue'

withDefaults(defineProps<{
  /** lucide 图标组件（不是组件名字符串） */
  icon?: Component
  title: string
  desc?: string
  /** 主按钮文案。空态的主操作必须就地可执行 */
  cta?: string
  ctaIcon?: Component
  ctaDisabled?: boolean
  size?: 'base' | 'side'
  /** 整页空态：上下留白从 36 拉到 72。栏内空态别用 */
  tall?: boolean
}>(), { size: 'base', ctaDisabled: false, tall: false })

const emit = defineEmits<{ (e: 'action'): void }>()
</script>

<template>
  <div class="qd-empty" :class="[`qd-empty--${size}`, { 'qd-empty--tall': tall }]">
    <div v-if="icon" class="qd-empty-icon">
      <component :is="icon" :size="size === 'side' ? 16 : 20" />
    </div>
    <p class="qd-empty-title">{{ title }}</p>
    <p v-if="desc" class="qd-empty-hint">{{ desc }}</p>

    <button
      v-if="cta"
      class="qd-empty-cta"
      :disabled="ctaDisabled"
      @click="emit('action')"
    >
      <component :is="ctaIcon" v-if="ctaIcon" :size="14" />
      {{ cta }}
    </button>

    <!-- 默认插槽：补在主按钮之后的内容（示例卡片、最近搜索、拖拽提示）。
         放在按钮之前会抢走主操作的注意力——用户先看到一堆卡片就不知道该点哪个。 -->
    <slot />

    <!-- 次要操作（导入、去市场、看教程）走这里：不跟主按钮争视觉权重 -->
    <div v-if="$slots.actions" class="qd-empty-actions">
      <slot name="actions" />
    </div>
  </div>
</template>
