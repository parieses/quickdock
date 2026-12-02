<script setup lang="ts">
/**
 * 栏内空态：双栏页左栏/右栏的局部空位（笔记「还没有笔记」、知识库
 * 「文档 0」这类）。
 *
 * 单独一个组件只为把尺寸钉死：栏内空间窄，整页档的 44px 图标 + 16px
 * 标题会把一列 200px 宽的侧栏塞满、看起来像报错。这里固定 32px / 13px，
 * 并且默认不带按钮——栏内空态通常有栏头的新建入口，再摆一个会重复。
 */
import type { Component } from 'vue'
import EmptyState from './EmptyState.vue'

withDefaults(defineProps<{
  icon?: Component
  title: string
  desc?: string
  cta?: string
  ctaIcon?: Component
  ctaDisabled?: boolean
}>(), { ctaDisabled: false })

const emit = defineEmits<{ (e: 'action'): void }>()
</script>

<template>
  <EmptyState
    size="side"
    :icon="icon"
    :title="title"
    :desc="desc"
    :cta="cta"
    :cta-icon="ctaIcon"
    :cta-disabled="ctaDisabled"
    @action="emit('action')"
  >
    <slot />
    <template v-if="$slots.actions" #actions>
      <slot name="actions" />
    </template>
  </EmptyState>
</template>
