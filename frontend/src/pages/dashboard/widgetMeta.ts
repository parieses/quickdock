// widgetMeta.ts — 总览「小组件」元数据唯一表（纯数据，不 import 组件）
//
// 网格是 9 列 × 64px 行高（间距 12px）：普通卡默认 3×3（占 1/3 行，一行 3 张），
// 宽卡 6 格占 2/3 行，整行卡 9 格（网址导航 / 最近使用）。sizes 里列出该卡开放给
// 用户在卡片设置里选择的档位（首项为默认）；只列一项即固定尺寸。
// defaultHidden 的卡首次使用时不摆到总览上，只在组件中心出现，点「添加」才上墙；
// 老用户已保存的显隐与顺序保持不变（仅新上架且默认隐藏的卡自动收起）。
// 数组顺序就是默认顺序。新增小组件 = 在 WIDGET_META 加一项 + 在 DashboardPage 模板里
// 加一张卡 + 图标在 DashboardWidgetCenter 的 ICONS 表里登记。

/** 组件中心分类（chips 过滤用） */
export type WidgetCategory = 'efficiency' | 'info' | 'dev' | 'life'

/** 卡片图标名（组件中心里映射到具体 lucide 组件，元数据本身保持纯字符串） */
export type WidgetIcon =
  | 'CloudSun' | 'ListTodo' | 'Activity' | 'Clock' | 'Globe' | 'History' | 'Layers'
  | 'SquareCheckBig' | 'Terminal' | 'Mail' | 'Plug' | 'Server' | 'FolderGit2' | 'Sparkles'
  | 'TrendingUp' | 'NotebookPen' | 'CalendarDays' | 'Flag' | 'Utensils' | 'Calculator'
  | 'Heart' | 'Target' | 'CircleDot' | 'Quote' | 'Feather' | 'Flame'

/** 卡片可选尺寸（宽, 高），单位是 9 列网格的格子数 */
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
  /** 卡片设置里是否附带专属说明（占位用；实际文案在卡片设置弹框里按 id 判断） */
  hasSettings?: boolean
}

export const WIDGET_META: readonly WidgetMeta[] = [
  {
    id: 'weather', titleKey: 'dashWeatherTitle', descKey: 'dashWeatherDesc', icon: 'CloudSun',
    category: 'info', w: 3, h: 3, sizes: [[3, 3], [6, 3]],
  },
  {
    id: 'todo', titleKey: 'dash_today_todo', descKey: 'widgetDescTodo', icon: 'SquareCheckBig',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3], [3, 4], [6, 3]],
  },
  {
    id: 'monitor', titleKey: 'dash_health', descKey: 'widgetDescHealth', icon: 'Activity',
    category: 'dev', w: 3, h: 3, sizes: [[3, 3], [6, 3]],
  },
  {
    id: 'countdown', titleKey: 'dashCountdownTitle', descKey: 'dashCountdownDesc', icon: 'Clock',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3]], hasSettings: true,
  },
  {
    id: 'launchpad', titleKey: 'dashLaunchpadTitle', descKey: 'dashLaunchpadDesc', icon: 'Globe',
    category: 'info', w: 9, h: 3, sizes: [[9, 3]],
  },
  {
    id: 'recent', titleKey: 'dash_recent_global', descKey: 'widgetDescRecent', icon: 'History',
    category: 'info', w: 9, h: 2, sizes: [[9, 2]],
  },
  {
    id: 'next', titleKey: 'dashNextTitle', descKey: 'widgetDescNext', icon: 'ListTodo',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3], [6, 3]],
  },
  {
    id: 'shelf', titleKey: 'shelfTitle', descKey: 'widgetDescShelf', icon: 'Layers',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3], [3, 4], [6, 3]], defaultHidden: true,
  },
  {
    id: 'scripts', titleKey: 'dash_scripts', descKey: 'widgetDescScripts', icon: 'Terminal',
    category: 'dev', w: 3, h: 3, sizes: [[3, 3], [6, 3]], defaultHidden: true,
  },
  {
    id: 'mail', titleKey: 'mailTitle', descKey: 'widgetDescMail', icon: 'Mail',
    category: 'info', w: 3, h: 3, sizes: [[3, 3], [6, 3]], defaultHidden: true,
  },
  {
    id: 'ports', titleKey: 'dash_ports', descKey: 'widgetDescPorts', icon: 'Plug',
    category: 'dev', w: 3, h: 3, sizes: [[3, 3], [6, 3]], defaultHidden: true,
  },
  {
    id: 'resident', titleKey: 'dash_env_resident', descKey: 'widgetDescResident', icon: 'Server',
    category: 'dev', w: 3, h: 3, sizes: [[3, 3], [3, 4], [6, 3]], defaultHidden: true,
  },
  {
    id: 'git', titleKey: 'dash_git', descKey: 'widgetDescGit', icon: 'FolderGit2',
    category: 'dev', w: 3, h: 3, sizes: [[3, 3], [6, 3]], defaultHidden: true,
  },
  {
    id: 'ai', titleKey: 'dash_ai_usage', descKey: 'widgetDescAiUsage', icon: 'Sparkles',
    category: 'dev', w: 3, h: 3, sizes: [[3, 3], [6, 3]], defaultHidden: true,
  },
  {
    id: 'review', titleKey: 'dash_review_title', descKey: 'widgetDescReview', icon: 'TrendingUp',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3], [6, 3]], defaultHidden: true,
  },
  {
    id: 'notes', titleKey: 'dashNotesTitle', descKey: 'dashNotesDesc', icon: 'NotebookPen',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3], [3, 4], [6, 3]], defaultHidden: true,
  },
  {
    id: 'calendar', titleKey: 'dashCalendarTitle', descKey: 'dashCalendarDesc', icon: 'CalendarDays',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3]],
  },
  {
    id: 'holiday', titleKey: 'dashHolidayTitle', descKey: 'dashHolidayDesc', icon: 'Flag',
    category: 'info', w: 3, h: 3, sizes: [[3, 3]],
  },
  {
    id: 'eats', titleKey: 'dashEatsTitle', descKey: 'dashEatsDesc', icon: 'Utensils',
    category: 'life', w: 3, h: 3, sizes: [[3, 3]],
  },
  {
    id: 'conv', titleKey: 'dashConvTitle', descKey: 'dashConvDesc', icon: 'Calculator',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3]], defaultHidden: true,
  },
  {
    id: 'anniv', titleKey: 'dashAnnivTitle', descKey: 'dashAnnivDesc', icon: 'Heart',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3], [3, 4]], defaultHidden: true,
  },
  {
    id: 'habit', titleKey: 'dashHabitTitle', descKey: 'dashHabitDesc', icon: 'Target',
    category: 'efficiency', w: 3, h: 3, sizes: [[3, 3], [3, 4], [6, 3]], defaultHidden: true,
  },
  {
    id: 'muyu', titleKey: 'dashMuyuTitle', descKey: 'dashMuyuDesc', icon: 'CircleDot',
    category: 'life', w: 3, h: 3, sizes: [[3, 3]], defaultHidden: true,
  },
  {
    id: 'quote', titleKey: 'dashQuoteTitle', descKey: 'dashQuoteDesc', icon: 'Quote',
    category: 'info', w: 3, h: 3, sizes: [[3, 3]], defaultHidden: true,
  },
  {
    id: 'poem', titleKey: 'dashPoemTitle', descKey: 'dashPoemDesc', icon: 'Feather',
    category: 'info', w: 3, h: 3, sizes: [[3, 3]], defaultHidden: true,
  },
  {
    id: 'hot', titleKey: 'dashHotTitle', descKey: 'dashHotDesc', icon: 'Flame',
    category: 'info', w: 3, h: 3, sizes: [[3, 3], [3, 4], [6, 3]], defaultHidden: true,
  },
]

/** 总览卡片 id 联合类型（新增组件追加在这里） */
export type DashCardId =
  | 'weather' | 'todo' | 'monitor' | 'countdown' | 'launchpad' | 'recent' | 'next'
  | 'shelf' | 'scripts' | 'mail' | 'ports' | 'resident' | 'git' | 'ai' | 'review'
  | 'notes' | 'calendar' | 'holiday' | 'eats' | 'conv' | 'anniv' | 'habit'
  | 'muyu' | 'quote' | 'poem' | 'hot'

export const WIDGET_META_BY_ID: Record<string, WidgetMeta> = Object.fromEntries(
  WIDGET_META.map((m) => [m.id, m]),
)

export function widgetMeta(id: string): WidgetMeta | undefined {
  return WIDGET_META_BY_ID[id]
}

/** 某张卡的尺寸档（非法 id 回退到 3×3） */
export function widgetSizesOf(id: string): readonly WidgetSize[] {
  const meta = WIDGET_META_BY_ID[id]
  return meta ? meta.sizes : [[3, 3]]
}
