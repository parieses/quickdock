<script setup lang="ts">
/**
 * 一级页面统一页头 —— docs/conventions/ui.md §3.1 / §4 的组件化落地。
 *
 * 固定三段结构（缺省即省略，不占位）：
 *   ① 标题块   title / subtitle，或 #titles（带图标、计数、问号按钮）
 *   ② 中间填充 #default（搜索框、标签条、引擎状态；没有就让右侧操作区贴右）
 *   ③ 右侧操作 #actions（最多 1 主 + 2 次，超出的收进 ⋯ 菜单）
 *
 * 页头里不放视图切换（列表/日历、活动/状态这类）。视图 tab 属于内容区，
 * 走页头正下方的 .qd-viewtabs 独立一行：它跟的是「这份内容怎么看」，
 * 不是「这一页是什么」，塞进 46px 的标题行会把页头变成两层工具栏。
 *
 * 为什么 fill / actions 仍由调用方透传、组件不强制包装：
 * 每页的中间控件（搜索框、标签条、月份导航、引擎状态）和右侧动作（含
 * v-if、title、事件、scoped 样式）全都不同，强行包一层只会让 scoped 选择器
 * 和条件渲染变得难以推理。组件保证「外壳 + 标题区」这两块全应用一致。
 *
 * 注意：本组件模板必须直接写 .qd-page-header 这个 div，不能引用自己。
 */
withDefaults(defineProps<{
  /** 纯文本标题；带图标/badge 时用 #titles 插槽 */
  title?: string
  /** 纯文本副标题；带条件渲染时用 #titles 插槽 */
  subtitle?: string
}>(), {
  title: '',
  subtitle: '',
})
</script>

<template>
  <div class="qd-page-header">
    <div class="qd-page-titles">
      <slot name="titles">
        <h2 v-if="title" class="qd-page-title">{{ title }}</h2>
        <span v-if="subtitle" class="qd-page-sub">{{ subtitle }}</span>
      </slot>
    </div>
    <slot />
    <div v-if="$slots.actions" class="qd-page-actions">
      <slot name="actions" />
    </div>
  </div>
</template>
