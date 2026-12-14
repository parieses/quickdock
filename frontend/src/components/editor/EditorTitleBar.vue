<script setup lang="ts">
/**
 * 编辑器窗口的自绘标题栏：一级菜单 + 窗口按钮。
 *
 * 为什么需要它：编辑器窗口改成了无边框（见 windows.go 的 initEditorWindow），
 * 系统标题栏没了，拖动、最小化 / 最大化 / 关闭都得自己画。菜单顺手并进这一行
 * ——「原生标题栏 + 菜单行」两条 32px 的横条压在一起纯属浪费，桌面编辑器
 * （VS Code / Sublime）也都是把菜单放进标题栏。系统菜单里的「移动 / 大小 / 关闭」
 * 仍然可用（没摘 WS_SYSMENU，Alt+F4 照常工作）。
 *
 * 整行只负责「窗口那点事」，菜单从插槽进来、动作在 EditorPage：菜单项禁不禁用
 * 取决于标签与视图状态，放这里会变成第二份真值（同 EditorMenuBar 的分工）。
 *
 * 拖拽走 Wails v3 的 --wails-draggable，不是 -webkit-app-region（本项目没开）。
 * 自定义属性会沿 DOM 向下继承，所以整行写 drag、菜单与按钮各自写 no-drag 就够了：
 * 点在菜单上是点菜单，点在空白处才是拖窗口。
 */
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Copy, Minus, Square, X } from '@lucide/vue'
import { Window } from '@wailsio/runtime'

const { t } = useI18n()

/** 是否最大化：只决定中间那颗按钮画「方框」还是「叠框」 */
const max = ref(false)
let resizeTimer = 0

async function refreshMax() {
  try {
    max.value = await Window.IsMaximised()
  } catch {
    // 纯 vite 调试（没有 Wails 宿主）时这个调用会 reject，按钮就当装饰。
    // 不往外抛：标题栏渲染失败不该连坐整个编辑器页。
  }
}

/**
 * 最大化 / 还原也会触发 resize，所以不用单独订窗口事件；
 * 手动拖边框时只是白查一次，120ms 防抖足够。
 */
function onResize() {
  window.clearTimeout(resizeTimer)
  resizeTimer = window.setTimeout(() => void refreshMax(), 120)
}

async function minimise() {
  try { await Window.Minimise() } catch { /* 同上 */ }
}

async function toggleMax() {
  try {
    await Window.ToggleMaximise()
    await refreshMax()
  } catch { /* 同上 */ }
}

async function closeWindow() {
  // 走宿主注册的 WindowClosing：那里把它改成「保存位置 + 隐藏复用」，
  // 不是真销毁（见 windows.go）。所以这里不需要先存会话。
  try { await Window.Close() } catch { /* 同上 */ }
}

onMounted(() => {
  void refreshMax()
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  window.clearTimeout(resizeTimer)
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <div class="wtb">
    <!-- 菜单：整块 no-drag，否则按住「文件」会变成拖窗口 -->
    <div class="wtb-menu">
      <slot />
    </div>

    <!-- 剩下的空白既是拖拽区，也是双击最大化（Windows 上那一行的肌肉记忆） -->
    <div class="wtb-drag" @dblclick="toggleMax"></div>

    <div class="wtb-ctrl">
      <button type="button" class="wtb-btn" :title="t('editorWinMinimise')" @click="minimise">
        <Minus :size="14" />
      </button>
      <button
        type="button"
        class="wtb-btn"
        :title="max ? t('editorWinRestore') : t('editorWinMaximise')"
        @click="toggleMax"
      >
        <Copy v-if="max" :size="12" />
        <Square v-else :size="12" />
      </button>
      <button type="button" class="wtb-btn is-close" :title="t('editorWinClose')" @click="closeWindow">
        <X :size="14" />
      </button>
    </div>
  </div>
</template>

<style scoped>
/* 高度与侧栏头部 / 工作区标签条同一档，接缝看起来是一条线 */
.wtb {
  flex: none;
  display: flex;
  align-items: center;
  height: 32px;
  background: var(--color-bg-secondary);
  border-bottom: 1px solid var(--color-border-light);
  /* Wails 的拖拽标记（可继承）；菜单与按钮用 no-drag 豁免 */
  --wails-draggable: drag;
  user-select: none;
}

.wtb-menu {
  flex: none;
  display: flex;
  align-items: center;
  height: 100%;
  --wails-draggable: no-drag;
}

.wtb-drag {
  flex: 1 1 auto;
  height: 100%;
  min-width: 16px;
}

.wtb-ctrl {
  flex: none;
  display: flex;
  align-items: stretch;
  height: 100%;
  --wails-draggable: no-drag;
}

/* 44×32：Windows 自绘标题栏的通用尺寸，比 icon 按钮大一圈才好点 */
.wtb-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  height: 100%;
  border: none;
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
}
.wtb-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.wtb-btn:active { background: var(--color-bg-active); }

/* 关闭按钮 hover 用系统红：这一处红是肌肉记忆，换成主题色反而更晚认出来。
   用 token 而不是写死 #c42b1c —— 浅色主题另有一档（见 style.css）。 */
.wtb-btn.is-close:hover {
  background: var(--color-danger-hover);
  color: var(--color-danger-text);
}
</style>
