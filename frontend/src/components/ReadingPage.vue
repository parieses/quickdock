<script setup lang="ts">
/**
 * 阅读页 —— 「书签」与「RSS 订阅」共用一个入口。
 *
 * 为什么合并：侧栏已有 20+ 项，而这两件事回答的是同一个问题——「我关注的阅读源里
 * 有什么」。原来各占一格，一个在 knowledge 后、一个又单独跟在后面，扫过去像两个
 * 互不相干的孤立功能；合成一页之后，「收藏的网址」和「订阅的更新」变成同一件事的
 * 两种来源，位置也省下来一格。
 *
 * 为什么是**外挂一层**而不是改造 BookmarkPage 加 tab：BookmarkPage 1800 多行，
 * 页头动作（死链检查 / 去重 / 洞察 / 导入导出）全揉在里面，为了一行 tab 去改它的
 * 模板与布局不划算，出问题是整页级。这层容器只做两件事：画 tab、决定渲染谁。
 *
 * 布局：tab 行通过子页的 #viewtabs 插槽插在 PageHeader 正下方，与定时任务 /
 * 网站监控的 .qd-viewtabs 同一位置（页头 → 视图切换 → 内容），子页页头与动作
 * 按钮仍各自保留，不动 BookmarkPage 的业务模板。
 */
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { KEEP_ALIVE } from '../pages/keepAlive'
import BookmarkPage from './BookmarkPage.vue'
import FeedPage from './FeedPage.vue'

// 保活挂在宿主上：KeepAlive 只认内容区直接渲染的那个组件（见 pages/keepAlive.ts）。
// 书签页的死链检查在后台跑、进度靠轮询，宿主被销毁等于进度条从头再来。
defineOptions({ name: KEEP_ALIVE.reading })

const props = withDefaults(defineProps<{
  /** 由注册表经 setPage 的重定向表写入：'feed' 表示直接落在订阅 tab */
  initialTab?: string
}>(), {
  initialTab: '',
})

const { t } = useI18n()
type Tab = 'bookmarks' | 'feed'

function resolve(raw?: string): Tab {
  return raw === 'feed' ? 'feed' : 'bookmarks'
}

const tab = ref<Tab>(resolve(props.initialTab))

// 页内切走再切回来时组件会重建（本页不在 KeepAlive 白名单：两个子页都是列表，
// 重建能拿到最新数据），所以初始值就够了；watch 只为「已在阅读页时又被要求跳到订阅」
// 这一种情况准备——比如从通知里点进某条 RSS。
watch(() => props.initialTab, (v) => {
  if (v) tab.value = resolve(v)
})
</script>

<template>
  <div class="reading-page">
    <div class="reading-body">
      <!-- 两个子页都静态引入：本页本身就是懒加载的 chunk，进来之后再按 tab 拆一次
           只会多一次白屏，省不下多少体积。 -->
      <component :is="tab === 'bookmarks' ? BookmarkPage : FeedPage">
        <template #viewtabs>
          <div class="qd-viewtabs">
            <button
              :class="['qt-btn', { active: tab === 'bookmarks' }]"
              @click="tab = 'bookmarks'"
            >{{ t('navBookmarks') }}</button>
            <button
              :class="['qt-btn', { active: tab === 'feed' }]"
              @click="tab = 'feed'"
            >{{ t('navFeed') }}</button>
          </div>
        </template>
      </component>
    </div>
  </div>
</template>

<style scoped>
/* min-height:0 是关键：子页内部都是 height:100% + overflow:hidden 的双栏布局，
   少了这一句它们会被内容撑高，整页滚不动。 */
.reading-page { display: flex; flex-direction: column; height: 100%; min-height: 0; }
.reading-body { flex: 1; min-height: 0; display: flex; flex-direction: column; }
</style>
