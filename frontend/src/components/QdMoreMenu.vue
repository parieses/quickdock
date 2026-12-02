<script setup lang="ts">
/**
 * 页头「更多」菜单 —— 页头操作区的溢出出口。
 *
 * 规则（ui.md §3.1）：右侧最多 1 个主按钮 + 2 个次要动作，超出的低频动作
 * 一律收进这里。低分辨率下把 5~7 个同级按钮平铺会让「这一页该做什么」失去落点，
 * 窗口一窄还会整排换行；收进菜单后每个动作还能带文字标签，比图标更好认。
 *
 * 键盘可达由 v-menu 提供（方向键 / Home / End / roving focus），Esc 在这里补一道：
 * v-menu 的 Esc 是靠「向父级派发一次 click」间接关闭的，父级不是遮罩时不生效。
 *
 * 菜单项由调用方写，用 .qd-more-item（可配 .danger 表示不可逆动作）。
 * 点击任一项后自动收起，调用方不用自己写 close。
 */
import { ref, watch, onBeforeUnmount } from 'vue'
import { MoreHorizontal } from '@lucide/vue'

withDefaults(defineProps<{
  /** 触发按钮的悬停提示（无障碍名） */
  title?: string
  disabled?: boolean
}>(), {
  title: '',
  disabled: false,
})

const open = ref(false)
const root = ref<HTMLElement | null>(null)

function close() {
  open.value = false
}

// 点菜单项后立即收起；点在菜单空白处不关（防止手抖）。
function onMenuClick(e: MouseEvent) {
  if ((e.target as HTMLElement).closest('.qd-more-item')) close()
}

// 外部点击关闭。用 contains 判断而不是 document 冒泡 + @click.stop：
// 后者在菜单里点按钮时会把事件掐在菜单内，父页面自己挂的「点空白关闭」逻辑就失效了。
function onDocClick(e: MouseEvent) {
  if (!root.value?.contains(e.target as Node)) close()
}

watch(open, (v) => {
  if (v) document.addEventListener('click', onDocClick)
  else document.removeEventListener('click', onDocClick)
})
onBeforeUnmount(() => document.removeEventListener('click', onDocClick))
</script>

<template>
  <div ref="root" class="qd-more">
    <button
      type="button"
      class="qd-icon-btn"
      :class="{ active: open }"
      :disabled="disabled"
      :title="title"
      :aria-label="title"
      :aria-expanded="open"
      aria-haspopup="menu"
      @click.stop="open = !open"
    >
      <MoreHorizontal :size="15" />
    </button>
    <div
      v-if="open"
      v-menu
      class="qd-more-menu"
      aria-label="more"
      @click="onMenuClick"
      @keydown.esc="close"
    >
      <slot />
    </div>
  </div>
</template>
