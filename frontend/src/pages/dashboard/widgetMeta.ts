// widgetMeta.ts — 总览「小组件」元数据唯一表（纯数据，不 import 组件）
//
// 画布是响应式列数的正方形格（目标格宽 80px，间距 12px）：列数随画布宽度增减，
// 行高 = 实际格宽（稳定在 80~92px），卡片按 (宽,高) 档跨列跨行并 dense 回填行尾空位。
// 像素换算（格宽 g）：w×h = (w*g + (w-1)*12) × (h*g + (h-1)*12)，g≈80~92。
//   以 g=85 为例：1×1=85×85 / 3×2=279×182 / 4×2=376×182 / 4×3=376×279 /
//   5×2=473×182 / 5×3=473×279 / 6×2=570×182 / 6×3=570×279。
// 尺寸档统一收敛为：1×1 快捷方式；3×2 最小信息卡；4×2 紧凑；4×3 标准默认；
// 5/6 宽为舒展可选。移除 7×3、9×2、9×3、9×4、14×1、14×2、14×3、5×4 等过大档。
// sizes 里列出该卡开放给用户在卡片设置里选择的档位（首项必须等于默认 (w,h)）；只列一项即固定尺寸。
// 选档原则：按内容定档，不每张都摆满所有组合；内容高度固定的单一主体卡不加 6×3 空档。

// defaultHidden 的卡首次使用时不摆到总览上，只在组件中心出现，点「添加」才上墙；
// 老用户已保存的显隐与顺序保持不变（仅新上架且默认隐藏的卡自动收起）。
// 默认只摆 5 张：今日 / 系统概览 / 接下来 / 端口占用 / 邮件验证码（全是软件自己对接的数据）；
// 其余（含需要用户自己添数据的木鱼 / 纪念日 / 导航 / 吃什么等）默认收起，从组件中心添加。
// 数组顺序就是默认顺序。
// 新增小组件 = 在 WIDGET_META 加一项 + 在 DashboardPage 模板里
// 加一张卡 + 图标在 DashboardWidgetCenter 的 ICONS 表里登记。

/** 组件中心分类（chips 过滤用） */
export type WidgetCategory = 'efficiency' | 'info' | 'dev' | 'life'

/** 卡片图标名（组件中心里映射到具体 lucide 组件，元数据本身保持纯字符串） */
export type WidgetIcon =
  | 'CloudSun' | 'ListTodo' | 'Activity' | 'Clock' | 'Globe' | 'History' | 'Layers'
  | 'SquareCheckBig' | 'Terminal' | 'Mail' | 'Plug' | 'Server' | 'FolderGit2' | 'Sparkles'
  | 'TrendingUp' | 'NotebookPen' | 'CalendarDays' | 'Flag' | 'Utensils' | 'Calculator'
  | 'Heart' | 'Target' | 'CircleDot' | 'Quote' | 'Feather' | 'Flame' | 'Sun' | 'Gauge'
  | 'AlarmClock' | 'Network' | 'Cpu' | 'Bookmark' | 'Zap' | 'Timer' | 'Languages'

/** 卡片可选尺寸（宽, 高），单位是正方形格数 */
export type WidgetSize = readonly [number, number]

export interface WidgetMeta {
  id: string
  titleKey: string
  descKey: string
  icon: WidgetIcon
  category: WidgetCategory
  /** 默认占格（宽, 高） */
  w: number
  h: number
  /** 可选的尺寸档；首项必须等于默认 (w, h)。只有一档表示尺寸固定。 */
  sizes: readonly WidgetSize[]
  /** 首次使用时是否默认隐藏（只在组件中心可见） */
  defaultHidden?: boolean
}

export const WIDGET_META: readonly WidgetMeta[] = [
  {
    id: 'daybar', titleKey: 'dashDaybarTitle', descKey: 'widgetDescDaybar', icon: 'Sun',
    category: 'info', w: 3, h: 2, sizes: [[3, 2], [4, 2]],
  },
  {
    id: 'overview', titleKey: 'dash_overview_title', descKey: 'dash_overview_hint', icon: 'Gauge',
    category: 'info', w: 4, h: 2, sizes: [[4, 2], [4, 3]],
  },
  {
    id: 'next', titleKey: 'dashNextTitle', descKey: 'widgetDescNext', icon: 'ListTodo',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]],
  },
  {
    id: 'ports', titleKey: 'dash_ports', descKey: 'widgetDescPorts', icon: 'Plug',
    category: 'dev', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]],
  },
  {
    id: 'mail', titleKey: 'mailTitle', descKey: 'widgetDescMail', icon: 'Mail',
    category: 'info', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]],
  },
  {
    id: 'countdown', titleKey: 'dashCountdownTitle', descKey: 'dashCountdownDesc', icon: 'Clock',
    category: 'efficiency', w: 4, h: 2, sizes: [[4, 2], [5, 2], [3, 2]], defaultHidden: true,
  },
  {
    id: 'monitor', titleKey: 'dash_health', descKey: 'widgetDescHealth', icon: 'Activity',
    category: 'dev', w: 4, h: 2, sizes: [[4, 2], [4, 3], [5, 2], [5, 3], [3, 2]], defaultHidden: true,
  },
  {
    id: 'quote', titleKey: 'dashQuoteTitle', descKey: 'dashQuoteDesc', icon: 'Quote',
    category: 'info', w: 3, h: 2, sizes: [[3, 2], [4, 2], [4, 3]], defaultHidden: true,
  },
  {
    id: 'weather', titleKey: 'dashWeatherTitle', descKey: 'dashWeatherDesc', icon: 'CloudSun',
    category: 'info', w: 4, h: 3, sizes: [[4, 3], [6, 3], [6, 2], [3, 2]], defaultHidden: true,
  },
  {
    id: 'holiday', titleKey: 'dashHolidayTitle', descKey: 'dashHolidayDesc', icon: 'Flag',
    category: 'info', w: 4, h: 3, sizes: [[4, 3], [3, 2]], defaultHidden: true,
  },
  {
    id: 'conv', titleKey: 'dashConvTitle', descKey: 'dashConvDesc', icon: 'Calculator',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [6, 3], [3, 2]], defaultHidden: true,
  },
  {
    id: 'launchpad', titleKey: 'dashLaunchpadTitle', descKey: 'dashLaunchpadDesc', icon: 'Bookmark',
    category: 'info', w: 4, h: 3, sizes: [[4, 3], [5, 3], [4, 2]], defaultHidden: true,
  },
  {
    id: 'recent', titleKey: 'dash_recent_global', descKey: 'widgetDescRecent', icon: 'History',
    category: 'info', w: 4, h: 3, sizes: [[4, 3], [5, 3], [4, 2]], defaultHidden: true,
  },
  {
    id: 'todo', titleKey: 'dash_today_todo', descKey: 'widgetDescTodo', icon: 'SquareCheckBig',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]], defaultHidden: true,
  },
  {
    id: 'calendar', titleKey: 'dashCalendarTitle', descKey: 'dashCalendarDesc', icon: 'CalendarDays',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [6, 3], [3, 2]], defaultHidden: true,
  },
  {
    id: 'eats', titleKey: 'dashEatsTitle', descKey: 'dashEatsDesc', icon: 'Utensils',
    category: 'life', w: 4, h: 3, sizes: [[4, 3], [5, 3], [6, 3], [3, 2]], defaultHidden: true,
  },
  {
    id: 'shelf', titleKey: 'shelfTitle', descKey: 'widgetDescShelf', icon: 'Layers',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'scripts', titleKey: 'dash_scripts', descKey: 'widgetDescScripts', icon: 'Terminal',
    category: 'dev', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'resident', titleKey: 'dash_env_resident', descKey: 'widgetDescResident', icon: 'Server',
    category: 'dev', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'git', titleKey: 'dash_git', descKey: 'widgetDescGit', icon: 'FolderGit2',
    category: 'dev', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'ai', titleKey: 'dash_ai_usage', descKey: 'widgetDescAiUsage', icon: 'Sparkles',
    category: 'dev', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'review', titleKey: 'dash_review_title', descKey: 'widgetDescReview', icon: 'TrendingUp',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'notes', titleKey: 'dashNotesTitle', descKey: 'widgetDescNotes', icon: 'NotebookPen',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'anniv', titleKey: 'dashAnnivTitle', descKey: 'dashAnnivDesc', icon: 'Heart',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]], defaultHidden: true,
  },
  {
    id: 'habit', titleKey: 'dashHabitTitle', descKey: 'dashHabitDesc', icon: 'Target',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'muyu', titleKey: 'dashMuyuTitle', descKey: 'dashMuyuDesc', icon: 'CircleDot',
    category: 'life', w: 3, h: 2, sizes: [[3, 2], [4, 2]], defaultHidden: true,
  },
  {
    id: 'poem', titleKey: 'dashPoemTitle', descKey: 'dashPoemDesc', icon: 'Feather',
    category: 'info', w: 4, h: 3, sizes: [[4, 3], [5, 3], [6, 3]], defaultHidden: true,
  },
  {
    id: 'pomodoro', titleKey: 'dashPomodoroTitle', descKey: 'widgetDescPomodoro', icon: 'Timer',
    category: 'efficiency', w: 3, h: 2, sizes: [[3, 2], [4, 2], [4, 3]], defaultHidden: true,
  },
  {
    id: 'worldclock', titleKey: 'dashWorldClockTitle', descKey: 'widgetDescWorldClock', icon: 'Globe',
    category: 'info', w: 4, h: 2, sizes: [[4, 2], [4, 3], [5, 2]], defaultHidden: true,
  },
  {
    id: 'english', titleKey: 'dashEnglishTitle', descKey: 'widgetDescEnglish', icon: 'Languages',
    category: 'info', w: 3, h: 2, sizes: [[3, 2], [4, 2], [4, 3]], defaultHidden: true,
  },
  {
    id: 'hot', titleKey: 'dashHotTitle', descKey: 'dashHotDesc', icon: 'Flame',
    category: 'info', w: 4, h: 3, sizes: [[4, 3], [5, 3]], defaultHidden: true,
  },
  {
    id: 'schedule', titleKey: 'navSchedule', descKey: 'widgetDescSchedule', icon: 'AlarmClock',
    category: 'efficiency', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]], defaultHidden: true,
  },
  {
    id: 'netact', titleKey: 'navNetwork', descKey: 'widgetDescNetAct', icon: 'Network',
    category: 'dev', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]], defaultHidden: true,
  },
  {
    id: 'sysres', titleKey: 'dashResTitle', descKey: 'widgetDescSysRes', icon: 'Cpu',
    category: 'dev', w: 4, h: 3, sizes: [[4, 3], [5, 3], [5, 2], [3, 2]], defaultHidden: true,
  },
  // 自定义快捷方式：组件中心每点一次「添加」生成一个 1×1 实例（shortcut:<id>），
  // 可反复添加，绑定网页 / 本地软件 / 书签，配置见 useDashPrefs.ShortcutConfig。
  {
    id: 'shortcut', titleKey: 'dashShortcutTitle', descKey: 'dashShortcutDesc', icon: 'Zap',
    category: 'efficiency', w: 1, h: 1, sizes: [[1, 1]], defaultHidden: true,
  },
]

/** 总览卡片 id 联合类型（新增组件追加在这里） */
export type DashCardId =
  | 'daybar' | 'overview'
  | 'weather' | 'todo' | 'monitor' | 'countdown' | 'launchpad' | 'recent' | 'next'
  | 'shelf' | 'scripts' | 'mail' | 'ports' | 'resident' | 'git' | 'ai' | 'review'
  | 'notes' | 'calendar' | 'holiday' | 'eats' | 'conv' | 'anniv' | 'habit'
  | 'muyu' | 'quote' | 'poem' | 'hot' | 'pomodoro' | 'worldclock' | 'english'
  | 'schedule' | 'netact' | 'sysres' | 'shortcut'

export const WIDGET_META_BY_ID: Record<string, WidgetMeta> = Object.fromEntries(
  WIDGET_META.map((m) => [m.id, m]),
)

export function widgetMeta(id: string): WidgetMeta | undefined {
  return WIDGET_META_BY_ID[id]
}

/** 某张卡的尺寸档（非法 id 回退到 4×3） */
export function widgetSizesOf(id: string): readonly WidgetSize[] {
  const meta = WIDGET_META_BY_ID[id]
  return meta ? meta.sizes : [[4, 3]]
}
