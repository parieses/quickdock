<script setup lang="ts">
/**
 * 一行/一个标签前面的文件类型图标。
 *
 * 抽成组件而不是在每个调用点写 <img :src="fileIconFor(name).url">：
 * 尺寸、禁用拖拽、alt 这些细节只写一遍；查表结果在 utils/fileIcon 里缓存，
 * 组件本身不做任何计算。
 */
import { computed } from 'vue'
import { fileIconFor } from '../../utils/fileIcon'

const props = withDefaults(defineProps<{
  name: string
  size?: number
}>(), { size: 15 })

const icon = computed(() => fileIconFor(props.name))
</script>

<template>
  <img
    class="fi"
    :src="icon.url"
    :width="size"
    :height="size"
    alt=""
    draggable="false"
    aria-hidden="true"
  />
</template>

<style scoped>
.fi {
  display: block;
  flex: none;
  object-fit: contain;
  /* 图标自带配色，不跟文字色；opacity 压一点，让它比文件名弱一档 */
  opacity: 0.95;
}
</style>
