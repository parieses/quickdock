<script setup lang="ts">
/**
 * 树里的内联输入框（新建 / 重命名共用）。
 *
 * 抽成组件而不是在 Tree 与 TreeNode 里各写一份：递归树里「新建」渲染在父目录
 * 节点内、「重命名」渲染在该行内，位置不同但输入行为（聚焦、选中主名、回车提交、
 * Esc 取消、失焦提交）必须完全一致，否则用户会遇到「新建能回车、改名却不行」。
 */
import { nextTick, onMounted, ref } from 'vue'
import { FileText, Folder } from '@lucide/vue'

const props = defineProps<{
  /** 输入框初值（重命名用原名，新建用空串） */
  seed: string
  /** 是不是在建目录：决定左侧图标，也让用户一眼确认自己在建什么 */
  isDir: boolean
  /** 缩进层级：与同层的 TreeNode 行对齐 */
  depth: number
  /**
   * 行内模式：只画输入框，不再画箭头与图标。
   *
   * 重命名是「顶替某一行的名字」，那一行的箭头和图标已经由 TreeNode 渲染过；
   * 再画一遍会得到两个文件图标并排，看起来像渲染坏了。
   */
  inline?: boolean
}>()

const emit = defineEmits<{
  (e: 'submit', name: string): void
  (e: 'cancel'): void
}>()

const value = ref(props.seed)
const inputEl = ref<HTMLInputElement | null>(null)
/**
 * 只提交一次的闸门。
 *
 * 提交后父组件会把输入框从 DOM 里摘掉，那会再触发一次 blur；没有这个标志，
 * 「回车提交 → 元素卸载 → blur → 又提交一次」就会把同一次改名做两遍
 * （第二次必然撞「目标已存在」，用户看到一条莫名其妙的错误）。
 */
let done = false

function finish(submit: boolean) {
  if (done) return
  done = true
  if (submit) emit('submit', value.value.trim())
  else emit('cancel')
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter') {
    e.preventDefault()
    finish(true)
  } else if (e.key === 'Escape') {
    e.preventDefault()
    finish(false)
  }
}

onMounted(async () => {
  await nextTick()
  const el = inputEl.value
  if (!el) return
  el.focus()
  // 选中「主名」不含扩展名：改名时最常见的是换名字保留后缀（a.txt → b.txt），
  // 全选会让用户每改一次都要重新敲一遍 .txt。
  const dot = el.value.lastIndexOf('.')
  if (dot > 0) el.setSelectionRange(0, dot)
  else el.select()
})
</script>

<template>
  <div
    class="ti"
    :class="{ 'ti-inline': props.inline }"
    :style="{ paddingLeft: props.inline ? '0px' : 6 + props.depth * 13 + 'px' }"
    @click.stop
    @contextmenu.stop.prevent
    @dragstart.stop
  >
    <template v-if="!props.inline">
      <span class="ti-twist"></span>
      <Folder v-if="props.isDir" :size="15" class="ti-icon dir" />
      <FileText v-else :size="15" class="ti-icon" />
    </template>
    <input
      ref="inputEl"
      v-model="value"
      class="ti-input"
      type="text"
      spellcheck="false"
      autocomplete="off"
      @keydown="onKeydown"
      @blur="finish(true)"
    />
  </div>
</template>

<style scoped>
.ti {
  display: flex;
  align-items: center;
  gap: 5px;
  height: 23px;
  padding-right: 8px;
}

/* 行内模式：缩进由所在行的 paddingLeft 决定，这里不再叠加 */
.ti-inline {
  height: 21px;
  gap: 0;
  padding-right: 0;
}

/* 占位宽度与 TreeNode 的展开箭头一致，让输入框里的图标和上下行的图标对齐 */
.ti-twist {
  flex: none;
  width: 14px;
  height: 14px;
}

.ti-icon {
  flex: none;
  opacity: 0.9;
}

.ti-icon.dir {
  color: var(--color-warning-ink);
}

.ti-input {
  flex: 1;
  min-width: 0;
  height: 19px;
  padding: 0 4px;
  border: 1px solid var(--color-accent);
  border-radius: var(--radius-sm);
  background: var(--color-card-bg);
  color: var(--color-text-primary);
  font-family: inherit;
  font-size: var(--text-sm);
  outline: none;
}
</style>
