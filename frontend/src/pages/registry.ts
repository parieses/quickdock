// pages/registry.ts — 页面注册表（导航项 + 内容页的单一数据源）
//
// 这是「引入页面注册机制」债务项的落地：把主窗口可导航内容页 + 侧边栏导航项收敛为
// 单一数据源。新增一个页面只需在此加一条 NavEntry，App 内容区（<component :is>）与
// Sidebar 导航（v-for）都从这里驱动，彻底消灭「改四处漏一处」的脆弱性。
//
// 为什么不直接引 vue-router：本应用是 Wails 单窗口桌面程序，页面只是原地切换的面板，
// 没有真实 URL / 前进后退需求，vue-router 属杀鸡用牛刀。故用轻量自研注册表 + 动态组件。
//
// 每条 NavEntry 只声明「它是什么」，行为差异由**正交字段**表达，不再有 kind 分派：
//   component     有就进内容区渲染（workspace 也是内容页，复合布局在组件自己内部）
//   activate      非内容页入口（ssh / dsh）：点击时执行它，不切 currentPage、不置 active
//   hintKey       悬停说明（告诉用户点下去会发生什么）
//   busyLabelKey  启动中态的文案（App 用 busyPage 报告哪个 id 正在启动）
//   dot           「后台仍在跑」指示点来源（provider 表在 Sidebar —— 那里才有响应式数据）
//
// 为什么不用 kind：「kind 决定行为」意味着每加一个 kind 都要同时改 registry 类型、
// Sidebar 模板、App 的分发分支，而三处各自只看到 kind 的一小部分语义。现在改成
// 「条目自己声明行为」，App 的分发只有一句 `if (entry.activate)`，不需要认识 dsh/ssh。

import { defineAsyncComponent, type AsyncComponentLoader, type Component, type Ref } from 'vue'
import {
  FolderKanban, FileText, ListTodo, AlarmClock, Activity,
	Clipboard, Server, SquareTerminal, Bot, BrainCircuit, Puzzle, LayoutDashboard, GitBranch, Search, BookOpen, Download,
	KeyRound, Cloud, FileCode2, Bookmark, Network, Mail,
} from '@lucide/vue'
// 保活白名单从零依赖模块引（名字常量与组件里 defineOptions 共用同一份）
import { KEEP_ALIVE_PAGES } from './keepAlive'
// 工作空间复合页是首屏默认页，静态引（异步会让启动时内容区先空一拍）
import WorkspacePage from '../components/WorkspacePage.vue'
import PageLoading from '../components/PageLoading.vue'
import PageLoadError from '../components/PageLoadError.vue'

/**
 * 内容页懒加载的统一入口。
 *
 * 原来每页是裸的 defineAsyncComponent(loader)：chunk 没回来之前 Vue 渲染一个
 * 注释节点，内容区就是纯空白；而 loadingComponent 默认的 delay 是 200ms，
 * 就算配了占位，短于 200ms 的加载也照样一路空白。这里统一 delay: 0。
 *
 * 只有「首次进入某页」会看到骨架：defineAsyncComponent 内部缓存 resolvedComp，
 * 之后再创建同名包装器会同步拿到组件，不再经过 loading 分支。也就是说这个
 * 占位专治 chunk 加载，不管数据等待——切回非保活页时的数据空白见 KEEP_ALIVE_PAGES。
 *
 * errorComponent 是同一件事的另一半：chunk 真的拉不到时（dev 期 Vite 换 ?v= 哈希、
 * 或 SFC 正在编译返回 5xx），不配它就是一块永久空白，用户除了重启应用没有别的出路。
 * 现在换成「加载失败 + 重试」面板，见 PageLoadError.vue。
 *
 * 退避阈值按预构建的实测耗时定（本机 46 个依赖约 4 秒），不再用「几百毫秒就好」的假设：
 * 只给 1.8 秒时，明明再等两秒就能加载成功的场景会被判死刑。
 */
export const PAGE_LOAD_RETRY = 6

/** chunk 加载失败的退避重试：400ms 起逐次递增，6 次共约 8 秒，覆盖整个预构建窗口。
 *  App.vue 的 SshPage 复用同一份，避免两处阈值各调各的。 */
export function retryChunkLoad(
  _err: unknown,
  retry: () => void,
  fail: () => void,
  attempts: number,
) {
  if (attempts <= PAGE_LOAD_RETRY) {
    setTimeout(retry, 400 * attempts)
  } else {
    fail()
  }
}

function lazy(loader: AsyncComponentLoader) {
  return defineAsyncComponent({
    loader,
    loadingComponent: PageLoading,
    errorComponent: PageLoadError,
    delay: 0,
    onError: retryChunkLoad,
  })
}

// 主窗口内容页的异步组件集中在此定义（替代此前散落在 App.vue 的 defineAsyncComponent）。
const NoteManagerPage = lazy(() => import('../components/NoteManagerPage.vue'))
const DashboardPage = lazy(() => import('../components/DashboardPage.vue'))
// 今日视图（12-09 起）：不再单占侧栏导航，改为总览「接下来」卡片里的弹框
// （components/TodayDialog.vue）。旧 id 由 PAGE_REDIRECTS 承接，落到总览。
const GitPage = lazy(() => import('../components/GitPage.vue'))
const PluginManagerPage = lazy(() => import('../components/PluginManagerPage.vue'))
const TodoPage = lazy(() => import('../components/TodoPage.vue'))
const SchedulePage = lazy(() => import('../components/SchedulePage.vue'))
// 脚本任务：与定时任务相邻（同一件事的两半——「跑什么」与「什么时候跑」）。
const ScriptPage = lazy(() => import('../components/ScriptPage.vue'))
const MonitorPage = lazy(() => import('../components/MonitorPage.vue'))
const NetworkPage = lazy(() => import('../components/NetworkPage.vue'))
const AIPage = lazy(() => import('../components/AIPage.vue'))
// 注意：不能在这里给 AIPage 赋 name 来对齐白名单。KeepAlive 判断异步组件时读的是
// `vnode.type.__asyncResolved`（内层 SFC 定义）的名字，外层包装器上的 name 无人问津。
// 所以名字写在 AIPage.vue 的 defineOptions 里（值来自 pages/keepAlive.ts 的常量）。
const EnvironmentPage = lazy(() => import('../components/EnvironmentPage.vue'))
// 剪贴板历史页需要 .clipboard-page 容器撑满，故单独引用组件 + wrapperClass
const ClipboardPanel = lazy(() => import('../components/ClipboardPanel.vue'))
// 文件检索页：检索接口与 Everything 状态门都是现成的，这里只补展示层与批量动作
const FileSearchPage = lazy(() => import('../components/FileSearchPage.vue'))
// 知识库：本地文档（Word/Excel/PDF/Markdown）解析 + 切片 + 关键词/向量混合检索，
// 自带问答与分段预览。与「文件搜索」是两件事：那边按文件名找文件、不建索引，
// 这边打开文件内容建索引、能问问题。
const KnowledgePage = lazy(() => import('../components/KnowledgePage.vue'))
// 书签：浏览器导出文件导入 + 死链检查 / 重复合并 / 策展洞察。导入结果就是
// 「网页」类型项目（落在「书签」工作空间），不另建实体，故与资源树共用打开链路。
// 12-08 起它还兼任 RSS 订阅的宿主（见 ReadingPage），两个入口合成一个：
// 它们回答的是同一个问题——「我关注的阅读源里有什么」。
const ReadingPage = lazy(() => import('../components/ReadingPage.vue'))
// 下载器：aria2 daemon 由环境管理托管，页面只调 DownloadService 绑定方法。
const DownloadPage = lazy(() => import('../components/DownloadPage.vue'))
// 网盘：入口是本机 OpenList 网关的 WebDAV（网关本身同样由环境管理托管）。
const NetdiskPage = lazy(() => import('../components/NetdiskPage.vue'))
// 密码库：条目管理 + 浏览器扩展配对入口。与「设置 → 安全」的启动密码是两件事——
// 那边锁的是整个应用，这边存的是各种场景的账号密码。
const CredentialsPage = lazy(() => import('../components/CredentialsPage.vue'))

/** 「行尾活动指示点」的来源标识。闭集（union）：新增一种必须同时在 Sidebar 的
 *  DOT_PROVIDERS 里加 provider，否则 TS 报缺项 —— 这是把 stringly-typed 的
 *  `{ source, condition }` 换成编译期可查的写法，运行时不需要解释器。 */
export type NavDotKind = 'ai'

// App 注入的运行期上下文：内容页拿它算动态 props/事件，非内容页入口拿它执行 activate。
// 注册表本身不依赖 App 状态，只依赖这个接口 —— 保证「加一条数据」不会牵扯 App 内部。
export interface PageContext {
  envInitialSection: Ref<string | undefined>
  /** 阅读页要落在哪个 tab：'feed' = 订阅，其余/空 = 书签。由 setPage 按重定向表写入。 */
  readingTab: Ref<string | undefined>
  openSettings: (page?: string) => void
  /** 打开 DSH 原生窗口（含 node/dsh 环境探测与自动安装） */
  openDsh: () => void | Promise<void>
  /** 唤起 SSH 独立终端窗口（已存在则前置复用） */
  openSsh: () => void | Promise<void>
}

export interface NavEntry {
  id: string
  labelKey: string
  icon: Component
  /** 内容区渲染的组件：有 component 即被渲染（与「是不是导航页」无关）。
   *  无 component 的是独立窗口入口（ssh/dsh），它们靠 activate 响应点击。
   *
   *  ⚠ 该组件的模板必须是**单根**：App 的内容区是 `<Transition mode="out-in">`，
   *  它只能动画单元素根。多挂一个同级节点（例如把一个 Teleport 自己的弹窗放在
   *  根 div 外面）就成了 fragment，Vue 只给一句 "renders non-element root node
   *   that cannot be animated" 的警告，接着 out-in 切页时旧节点撤掉、新节点进不来，
   *  整块内容区变空白 —— 看起来像「所有页面都没内容」。要挂弹窗就放进根元素内部
   *  （弹窗自己 Teleport 到 body，不影响布局）。 */
  component?: Component
  /** 包裹容器 class（如 clipboard 需要 .clipboard-page 撑满） */
  wrapperClass?: string
  /** 动态 props（如 environments 的 initial-section） */
  props?: (ctx: PageContext) => Record<string, unknown>
  /** 动态事件监听（如 ai 的 open-settings） */
  listeners?: (ctx: PageContext) => Record<string, (...args: never[]) => void>
  /** 点击时唤起独立窗口而不是切页：有它就不置 active，也不参与内容区渲染 */
  activate?: (ctx: PageContext) => void | Promise<void>
  /** 悬停提示（说明点击后果，如 ssh 会跳到独立窗口） */
  hintKey?: string
  /** 启动中态文案：配合 App 的 busyPage（Sidebar 据此换 spinner / 禁用 / 换文案） */
  busyLabelKey?: string
  /** 行尾「后台活动」指示点来源 */
  dot?: NavDotKind
  /**
   * 首启不进侧栏，但仍留在注册表里。
   *
   * 用来安置「该有，但多数人不需要天天看见」的页面——诊断类、观察类。
   * 三条不变量，缺一个这个字段就变成「功能失踪」：
   *   · Ctrl+K 仍能搜到（useCommandSearch 直接读 navEntries，不看显隐）；
   *   · 侧栏底部「已隐藏」组里能一键恢复（useNavPrefs 把它并入 hiddenIds）；
   *   · 设置 → 导航 的开关里是关着的，用户能看见「它存在，只是默认关」。
   * 只在**用户没有过显隐偏好**时生效：一旦用户动过（哪怕是把所有项都打开），
   * 本地存的列表就是唯一真相，不能每次启动又把它按回隐藏。
   */
  defaultHidden?: boolean
  /**
   * 只从设置进入的页面：不参与任何「导航」界面。
   *
   * 与 defaultHidden 的区别：defaultHidden 是「默认关、但仍留在导航里可被翻出来」，
   * settingsOnly 是「压根不是导航项」——不进侧栏可见项、不进侧栏「已隐藏」折叠组、
   * 不进设置 → 导航的显隐列表、不进 Ctrl+K 的快速导航候选。用户反馈过：网络活动
   * 已经在设置里有正式入口，再在导航里露一面（哪怕标成隐藏）仍然显得多余。
   *
   * 三条不变量仍成立：注册项保留是为了内容区能渲染（深链 quickdock://open/network
   * 走 findContentPage）、设置页搜索能找到它、旧围栏不会因 registry 缺项变空白。
   */
  settingsOnly?: boolean
}

// 顺序即侧边栏导航顺序（dashboard → workspace → notes → todo → schedule → script →
// monitor → clipboard → filesearch → knowledge → bookmarks → environments → download →
// netdisk → git → credentials → ssh → ai → dsh → plugins）。dashboard 放第一位：
// 它是「今天要处理什么」的入口，而工作空间回答的是「打开哪个项目」，先看全局再看具体。
// network 虽然排在这串里，但带 settingsOnly，任何「导航」界面都不显示（原因见该条的注释）。
// 今日视图 12-09 起不在这串里：它的内容改由总览「接下来」卡片的弹框承载。
export const navEntries: NavEntry[] = [
  // 总览：待办/服务健康/常驻环境/端口占用四块聚合。进 KeepAlive 白名单：
  // 它聚合了九路 IPC，每次切回来全部重拉是「先空白再刷出内容」最明显的一页。
  // onActivated 走 refreshAll(true) 静默补数据，不清空现有卡片。
  { id: 'dashboard', labelKey: 'navDashboard', icon: LayoutDashboard, component: DashboardPage,
    // 日志卡与 AI 用量卡的「全部」都指向设置里的对应面板（logs / ai），
    // 与 workspace / ai 页同一套 open-settings 约定。
    listeners: (ctx) => ({ 'open-settings': ctx.openSettings }) },
  // workspace 是复合页（引导 / 空态 / 三栏），布局细节在 WorkspacePage 内部，
  // 注册表这边与其它内容页没有区别。
  { id: 'workspace', labelKey: 'navWorkspace', icon: FolderKanban, component: WorkspacePage,
    listeners: (ctx) => ({ 'open-settings': ctx.openSettings }) },
  { id: 'notes', labelKey: 'navNotes', icon: FileText, component: NoteManagerPage },
  { id: 'todo', labelKey: 'navTodo', icon: ListTodo, component: TodoPage },
  { id: 'schedule', labelKey: 'navSchedule', icon: AlarmClock, component: SchedulePage },
  { id: 'script', labelKey: 'navScript', icon: FileCode2, component: ScriptPage },
  { id: 'monitor', labelKey: 'navMonitor', icon: Activity, component: MonitorPage },
  // 网络活动：正式入口只有「设置 → 网络活动」。它跟「日志中心 / 诊断包」是同一类东西——
  // 打开看一张表、判断出了问题在哪，不是每天要用的功能。给它占一格一级入口，和旁边 22 个
  // 「点进去做事」的项混排，用户第一眼就会觉得突兀（12-08 的反馈）。
  // 改为 settingsOnly 后，侧栏可见项/「已隐藏」组、设置 → 导航的开关列表、Ctrl+K 的
  // 「快速导航」候选都不再出现它；想看就用设置里的搜索，深链仍可直达。
  { id: 'network', labelKey: 'navNetwork', icon: Network, component: NetworkPage, settingsOnly: true },
  { id: 'clipboard', labelKey: 'navClipboard', icon: Clipboard, component: ClipboardPanel, wrapperClass: 'clipboard-page' },
  // filesearch：与笔记/剪贴板同属「找东西」，故紧跟其后；Everything 不可用由页面内的
  // EverythingGate 自己兜底，注册表不需要关心运行态。
  { id: 'filesearch', labelKey: 'navFileSearch', icon: Search, component: FileSearchPage },
  // knowledge：按内容找（打开文档建索引），与 filesearch 的「按名字找」互补，故相邻。
  //   open-settings：知识库设置里语义检索要沿用 AI 档案的 BaseURL/Key，
  //   缺档案时由页面直接把人送到 AI 设置，否则只有一句「尚未配置」没人知道去哪配。
  { id: 'knowledge', labelKey: 'navKnowledge', icon: BookOpen, component: KnowledgePage,
    listeners: (ctx) => ({ 'open-settings': ctx.openSettings }) },
  // mail：复用验证码邮箱账号的只读邮件中心，与 Dashboard 验证码卡片双轨隔离。
  { id: 'mail', labelKey: 'navMail', icon: Mail, component: lazy(() => import('../components/MailCenterPage.vue')) },
  // bookmarks：与 knowledge 相邻——同属「存下来的东西怎么再找回来」，
  // 一个管文档问答、一个管网址收藏。
  //
  // 页内是两个 tab（书签 / 订阅），所以 id 仍是 bookmarks：它是最早的那个叫法，
  // 改 id 要同时动深链白名单、模块归属、命令面板——收益只有名字好听。
  // 旧的 feed id 见 PAGE_REDIRECTS。
  { id: 'bookmarks', labelKey: 'navBookmarks', icon: Bookmark, component: ReadingPage,
    props: (ctx) => ({ initialTab: ctx.readingTab.value }) },
  { id: 'environments', labelKey: 'navEnvironments', icon: Server, component: EnvironmentPage,
    props: (ctx) => ({ initialSection: ctx.envInitialSection.value }) },
  // download：引擎（aria2）是环境管理里注册的一个运行时，这里是任务面板；
  // 不进 KeepAlive 白名单——引擎状态与进度都是易失的，切走时停掉轮询更省电。
  { id: 'download', labelKey: 'navDownload', icon: Download, component: DownloadPage },
  // netdisk：紧跟下载器——同属「取文件」，一个管本机下载任务、一个管网盘目录。
  // 网关（OpenList）由环境管理托管，页面内的安装/启动按钮复用同一条 Env 链路。
  { id: 'netdisk', labelKey: 'navNetdisk', icon: Cloud, component: NetdiskPage },
  // git：仓库视角（分支树 / 提交历史 / 改动预览），放在环境与 SSH 之间——同属「开发现场」
  { id: 'git', labelKey: 'navGit', icon: GitBranch, component: GitPage },
  // 密码库：放在「开发现场」那组（git → 密码库 → ssh）之后。
  // 不进 KeepAlive：密码明文只在选中时短暂存在，切走就该卸载。
  { id: 'credentials', labelKey: 'navCredentials', icon: KeyRound, component: CredentialsPage },
  // ssh：唤起独立终端窗口，主窗口内容不动
  // 首启懒创建窗口有可见延迟，故挂 busyLabelKey：唤起中侧栏项转圈 + 文案变「正在打开…」（App 以 busyPage='ssh' 报告）
  { id: 'ssh', labelKey: 'navSsh', icon: SquareTerminal,
    activate: (ctx) => ctx.openSsh(), hintKey: 'navSshHint', busyLabelKey: 'sshOpening' },
  // ai：被 KeepAlive 保活，回答会在别的页面继续生成 → 行尾挂活动指示点
  { id: 'ai', labelKey: 'navAi', icon: Bot, component: AIPage, dot: 'ai',
    listeners: (ctx) => ({ openSettings: ctx.openSettings }) },
  // dsh：唤起 DeepSeek Harness 原生窗口，启动中显示 loading（App 以 busyPage='dsh' 报告）。
  // 不用 Terminal：Lucide 的 terminal 就是一个「>」加下划线，14px 下看成一个尖括号前缀，
  // 与旁边 19 个图形图标不是一套语言。BrainCircuit 表明它是 AI Agent 宿主。
  { id: 'dsh', labelKey: 'navDsh', icon: BrainCircuit,
    activate: (ctx) => ctx.openDsh(), busyLabelKey: 'dshLaunching' },
  { id: 'plugins', labelKey: 'navPlugins', icon: Puzzle, component: PluginManagerPage },
]

export function findNavEntry(id: string): NavEntry | undefined {
  return navEntries.find((e) => e.id === id)
}

/**
 * 旧页面 id → 现在该去哪一页（+ 页内分段）。
 *
 * 存在的理由：页面被并进别的页面后，旧 id 仍会从三个地方冒出来——已发出去的深链
 * `quickdock://open/feed`、命令面板里记住的最近使用、以及用户自己的肌肉记忆。
 * 没有这张表，`setPage('feed')` 会走进 `currentPage = 'feed'`，而注册表里已经没有
 * 这个条目 → 内容区渲染 undefined → **整块空白**，看起来像应用坏了。
 *
 * 只在 setPage 这一个入口翻译：所有切页路径（侧栏、命令面板、深链、通知）都过它。
 */
export const PAGE_REDIRECTS: Record<string, { page: string; tab?: string }> = {
  // 订阅并进书签页后仍要能直达订阅 tab，否则旧深链会落到「书签」上，用户以为丢数据了。
  feed: { page: 'bookmarks', tab: 'feed' },
  // 今日视图 12-09 起收进总览弹框。旧深链 / Ctrl+K 历史项送来的 today 落到总览，
  // 不再渲染空白页；命令行面板 / 深链白名单因此仍保留这个 id（对账测试靠重定向放行）。
  today: { page: 'dashboard' },
}

/**
 * 内容区按 currentPage 取注册页：只要带 component 就渲染。
 * 注意「是否渲染」只看 component，与导航项行为（activate / dot / busy）无关 ——
 * 曾经因为没有这个区分，漏渲染过 kind='plugins' 的插件页。
 */
export function findContentPage(id: string): NavEntry | undefined {
  return navEntries.find((e) => e.id === id && e.component)
}

// KeepAlive 白名单：这些页离开后继续存活。第一批是有状态/有连接的（SSH 的 xterm 会话、
// Monitor 的轮询、Note 的编辑态、AI 的回答流），第二批是「切回来先空白」的聚合与列表页
// （总览/待办/日程/剪贴板/文件搜索）——它们靠 onActivated 静默刷新做 stale-while-revalidate。
// 仍未列入的（workspace / environments / git / knowledge）按常规卸载重载：要么本来就是
// 首屏常驻，要么持有大对象与复杂配置态，常驻不划算。
// 名字的唯一来源在 pages/keepAlive.ts（组件 defineOptions 与这里引同一个常量）。
export { KEEP_ALIVE_PAGES }
