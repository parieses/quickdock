<script setup lang="ts">
/**
 * 引导型空态：基础空态 + 一组可点卡片。
 *
 * 用在「用户不知道这里能干什么」的页面（工作空间、脚本任务、文件搜索）。
 * 卡片由调用方通过 cards 插槽给出——每页的卡片交互不同（建脚本 / 填一条
 * 预设查询），组件只统一排版与可点样式（.qd-empty-card）。
 *
 * 与 EmptyGuide 的分工：EmptyGuide 是工作空间专用的业务引导（自己持有
 * 新建对话框、写 store）；本组件只负责长相，不碰业务。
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
    class="qd-empty-rich"
    :icon="icon"
    :title="title"
    :desc="desc"
    :cta="cta"
    :cta-icon="ctaIcon"
    :cta-disabled="ctaDisabled"
    @action="emit('action')"
  >
    <div v-if="$slots.cards" class="qd-empty-cards">
      <slot name="cards" />
    </div>
    <template v-if="$slots.actions" #actions>
      <slot name="actions" />
    </template>
  </EmptyState>
</template>
