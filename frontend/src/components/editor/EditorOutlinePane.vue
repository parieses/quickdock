<script setup lang="ts">
/**
 * 大纲面板：当前标签的符号列表（标题 / 类 / 函数 / 方法）。
 *
 * 数据是页面从编辑器内核的整篇语法树里抽的（OutlineEntry，见 aiCodeEditor）：
 * 面板自己不解析，只在「点符号 → 跳行」时上报。为什么不做输入过滤：大纲是
 * 「这个文件长什么样」的地图，条目本来就该按行号排，过滤是搜索的事。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Box, FunctionSquare, Heading1, ListTree, Square } from '@lucide/vue'
import type { OutlineEntry } from '../../utils/aiCodeEditor'

const props = defineProps<{
  items: OutlineEntry[]
  /** 当前光标行：给「光标落在哪个符号里」一个弱高亮 */
  caretLine: number
}>()

const emit = defineEmits<{
  (e: 'go', line: number): void
}>()

const { t } = useI18n()

/** 光标所在符号：行号不大于 caretLine 的最后一条。没有语法/没有光标时是 -1 */
const activeIdx = computed(() => {
  let idx = -1
  for (let i = 0; i < props.items.length; i++) {
    if (props.items[i].line <= props.caretLine) idx = i
    else break
  }
  return idx
})

const icons = { heading: Heading1, class: Box, function: FunctionSquare, method: Square } as const
</script>

<template>
  <div class="ol">
    <div class="ol-head">
      <ListTree :size="13" class="ol-ic" />
      <span class="ol-title">{{ t('editorOutlineTitle') }}</span>
    </div>
    <div class="ol-body">
      <div v-if="!items.length" class="ol-empty">{{ t('editorOutlineEmpty') }}</div>
      <button
        v-for="(it, i) in items"
        :key="it.line + it.name"
        type="button"
        class="ol-row"
        :class="{ 'is-cur': i === activeIdx }"
        :title="it.name + ' · :' + it.line"
        @click="emit('go', it.line)"
      >
        <component :is="icons[it.kind]" :size="12" class="ol-kind" :data-kind="it.kind" />
        <span class="ol-name">{{ it.name }}</span>
        <span class="ol-line">{{ it.line }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.ol {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.ol-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 10px;
  border-bottom: 1px solid var(--color-border-light);
  color: var(--color-text-muted);
  font-size: var(--text-xs);
}

.ol-ic { flex: none; }

.ol-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 4px 0 8px;
}

.ol-empty {
  padding: 18px 12px;
  color: var(--color-text-muted);
  font-size: var(--text-xs);
  text-align: center;
  line-height: 1.7;
}

.ol-row {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  height: 26px;
  padding: 0 10px;
  border: none;
  background: none;
  color: var(--color-text-secondary);
  font-family: inherit;
  font-size: var(--text-sm);
  text-align: left;
  cursor: pointer;
}
.ol-row:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.ol-row.is-cur { background: var(--color-accent-bg); color: var(--color-accent-ink); }

.ol-kind { flex: none; color: var(--color-text-muted); }
.ol-row.is-cur .ol-kind { color: inherit; }

.ol-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ol-line {
  flex: none;
  color: var(--color-text-muted);
  font-family: var(--font-mono);
  font-size: var(--text-xs);
}
</style>
