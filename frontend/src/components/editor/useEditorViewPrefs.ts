// 编辑器窗口的视图偏好（小地图 / 软换行 / 缩进 / 改动标记 / blame / 主题 /
// 自动保存 / 滚动超过末行）。
//
// 只存本机 localStorage：这些是「这台机器上顺手」的选择，跟着会话跨机器同步
// 反而会让人换台电脑就发现布局变了。同一 WebView2 数据目录下的所有窗口同源
// 共享，不需要走后端设置表。
import { ref, watch } from 'vue'

const PREF_KEY = 'qd_editor_view'
const THEMES = ['default', 'nord', 'dracula', 'solarized']
const theme = (s: unknown) => (typeof s === 'string' && THEMES.includes(s) ? s : 'default')

function defaults(): EditorViewPrefs {
  return {
    minimap: true,
    wrap: false,
    indentSize: 4,
    indentTabs: false,
    changes: true,
    blame: false,
    theme: 'default',
    autoSave: false,
    autoSaveDelay: 1000,
    scrollPastEnd: false,
  }
}

export interface EditorViewPrefs {
  minimap: boolean
  wrap: boolean
  indentSize: number
  indentTabs: boolean
  changes: boolean
  blame: boolean
  theme: string
  autoSave: boolean
  autoSaveDelay: number
  scrollPastEnd: boolean
}

function loadPrefs(): EditorViewPrefs {
  try {
    const raw = localStorage.getItem(PREF_KEY)
    if (!raw) return defaults()
    const o = JSON.parse(raw)
    return {
      minimap: o?.minimap !== false,
      wrap: o?.wrap === true,
      // 旧版本没有缩进偏好：补默认值，不能让 localStorage 里的老对象把状态栏显示成 undefined
      indentSize: o?.indentSize === 2 || o?.indentSize === 8 ? o.indentSize : 4,
      indentTabs: o?.indentTabs === true,
      // 改动标记默认开：与 VS Code 的 git gutter 一致，非 git 文件静默不画
      changes: o?.changes !== false,
      // blame 默认关：行尾多一列字是显性视觉开销，要看的用户自己开
      blame: o?.blame === true,
      theme: theme(o?.theme),
      // 自动保存默认关：写盘频率不可控，部分用户会反感
      autoSave: o?.autoSave === true,
      autoSaveDelay: o?.autoSaveDelay >= 500 ? Math.min(o.autoSaveDelay, 10000) : 1000,
      // 滚动超过末行默认关：保持原有滚动手感，想要的人自己开
      scrollPastEnd: o?.scrollPastEnd === true,
    }
  } catch {
    return defaults()
  }
}

export function useEditorViewPrefs() {
  const prefs = loadPrefs()
  const showMinimap = ref(prefs.minimap)
  const lineWrap = ref(prefs.wrap)
  const indentSize = ref(prefs.indentSize)
  const indentTabs = ref(prefs.indentTabs)
  const showChangeMarks = ref(prefs.changes)
  const showBlame = ref(prefs.blame)
  /** 编辑器配色预设：只覆盖编辑器窗口的 token（data-edtheme 作用域），不动 App 主题 */
  const edTheme = ref(prefs.theme)
  /** 自动保存：debounce 后自动写盘 */
  const autoSave = ref(prefs.autoSave)
  const autoSaveDelay = ref(prefs.autoSaveDelay)
  /** 滚动超过末行：最后一行可滚到视口中间 */
  const scrollPastEnd = ref(prefs.scrollPastEnd)

  watch(
    [showMinimap, lineWrap, indentSize, indentTabs, showChangeMarks, showBlame, edTheme, autoSave, autoSaveDelay, scrollPastEnd],
    () => {
      try {
        localStorage.setItem(PREF_KEY, JSON.stringify({
          minimap: showMinimap.value,
          wrap: lineWrap.value,
          indentSize: indentSize.value,
          indentTabs: indentTabs.value,
          changes: showChangeMarks.value,
          blame: showBlame.value,
          theme: edTheme.value,
          autoSave: autoSave.value,
          autoSaveDelay: autoSaveDelay.value,
          scrollPastEnd: scrollPastEnd.value,
        }))
      } catch {
        // 隐私模式下写不进去：偏好失效不值得打断使用
      }
    },
  )

  return {
    showMinimap, lineWrap, indentSize, indentTabs, showChangeMarks, showBlame,
    edTheme, autoSave, autoSaveDelay, scrollPastEnd,
  }
}
