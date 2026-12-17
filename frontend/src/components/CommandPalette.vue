<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, watch, nextTick, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Search, Hash, Command, ArrowRight, Lock, Power, Moon, Trash2, RotateCcw,
  Link, Clipboard, Folder, Globe, Terminal, FileText, AppWindow, CornerDownLeft, ChevronUp, ChevronDown, ChevronLeft, ChevronRight, X,
  MessageCircle, Code2, FolderOpen, Calculator, FileEdit, Server, Container, Palette, Music, Settings, Activity, Image, Camera, Puzzle, ExternalLink,
  Check, Bookmark, PanelLeft, PanelRight, Volume2, VolumeX, Volume1, Wifi, WifiOff, XCircle,
  Monitor, RefreshCw, Keyboard, ScrollText, Maximize2, ListChecks, BookOpen, Download, Database, Timer,
  ListOrdered, ShieldCheck, History, Wrench, Bell, Info, Bot
} from '@lucide/vue'
import { HidePaletteWindow, GetLastCopiedText, CaptureSelection, CaptureFullScreen, OpenNoteFromPalette, OpenTodoFromPalette, NavigateMainWindow, PaletteOpenSettings } from '../../bindings/quickdock/services/appservice'
import { CreateSnapshot } from '../../bindings/quickdock/services/snapshot/snapshotservice'
import { ExecuteSystemCommand } from '../../bindings/quickdock/services/system/systemservice'
import { OpenItemWithQuery } from '../../bindings/quickdock/services/collection/collectionservice'
import {
  EnvList,
  EnvStatus,
  EnvStart,
  EnvStop,
  EnvRabbitMQEnableMgmt,
  EnvRabbitMQDisableMgmt,
  EnvRabbitMQIsMgmtEnabled,
} from '../../bindings/quickdock/services/env/environmentservice'
import {
  SetPendingPluginInit,
  ShowPluginWindow,
  GetPluginNewFlags,
  MarkPluginSeen,
} from '../../bindings/quickdock/services/plugin/pluginservice'
import { Events } from '@wailsio/runtime'
import { unwrap } from '../utils/api'
import { isAppLocked } from '../utils/appLock'
import { copyToClipboard } from '../utils/clipboard'
import { getErrorMessage } from '../utils/error'
import { logErr, logWarn, logDebug } from '../utils/logger'
import type { CollectionItem, PluginInfo, EnvRuntimeInfo, EnvServiceStatus } from '../types'
import type { ToastAPI } from '../types'
import { getPluginLastResult } from '../utils/pluginLastResult'
import { pinyinMatch, pinyinOf, clearPinyinCache } from '../utils/pinyin'
import { useFrecency } from '../composables/useFrecency'
import { usePluginIndex } from '../composables/usePluginIndex'
import { useCommandSearch } from '../composables/useCommandSearch'
import { useEnvServiceControl } from '../composables/useEnvServiceControl'
import { usePaletteExecutor } from '../composables/usePaletteExecutor'
import { usePaletteActions, createNoteFromPalette, createTodoFromPalette } from '../composables/usePaletteActions'
import { usePaletteData } from '../composables/usePaletteData'
import { ITEM_TYPE } from '../constants/itemTypes'
import PluginFrame from './PluginFrame.vue'
import CheatSheetModal from './CheatSheetModal.vue'
import FilePreviewPane from './FilePreviewPane.vue'
// 结果类型以 useCommandSearch（commandSearch/types）为唯一定义：本文件曾自带一份
// 逐字重复的 SearchResult / ResultType，新增类型时两边不同步，于是每次加一种结果
// 类型都在编译期炸一次（本次加 nav 就这样炸的）。
import type {
  CmdNote, CmdTodo, CmdRepo, CmdSshHost, CmdScene, CmdCollection, InstalledApp, RecentEntry, ResultType, SearchResult, SystemCmd,
} from '../composables/useCommandSearch'

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')

// ---- 初始化 composables ----
const { frecencyTick, loadFrecency, recordUsage, frecencyScore } = useFrecency()
const { pluginCmdIndex, buildPluginIndex, calcPluginScore, matchTypeI18nKeys, detectContentFormat } = usePluginIndex()

// ---- 内联插件状态（统一走 PluginFrame 宿主；内联传参不走全局 pending init，避免跨消费竞态）----
const inlinePluginId = ref<string | null>(null)
const inlinePluginName = ref<string>('')
const inlinePluginInit = ref<{ text: string; command: string }>({ text: '', command: '' })

// PluginFrame 在 iframe 挂载时调用此 getter 获取 init（同窗口直接传参，不经 Go 全局槽位）
function inlinePluginInitGetter() {
  return inlinePluginInit.value
}

// 主动退出插件页（返回搜索 / 关闭），区别于「隐藏窗口再重开」的临时收起
function closeInlinePlugin() {
  inlinePluginId.value = null
  inlinePluginName.value = ''
  inlinePluginInit.value = { text: '', command: '' }
}

// 动作菜单版「分离为独立窗口」：选中列表中的前端插件命令，带最近输入/命令打开独立窗口。
// 与内联插件页头的 detach 同一机制（SetPendingPluginInit + ShowPluginWindow）。
async function detachPluginFor(r: SearchResult) {
  const pid = r.pluginId
  if (!pid) return
  markPluginSeen(pid)
  try {
    const last = r.pluginCommandId ? getPluginLastResult(pid, r.pluginCommandId) : null
    const input = r.inlineInput || last?.input || ''
    if (r.pluginCommandId) {
      try { await SetPendingPluginInit(pid, input, r.pluginCommandId) } catch (e) { logErr('CommandPalette', e) }
    }
    await closePalette()       // 先隐藏 AlwaysOnTop 面板，避免新窗口被压在后面
    await ShowPluginWindow(pid)
  } catch (e) {
    toast?.error?.(t('pluginOpFailed') + ': ' + getErrorMessage(e))
  }
}

// 分离为独立窗口：把当前插件的 init 交给独立窗口的全局 pending init 槽位后再打开
async function detachPlugin() {
  const id = inlinePluginId.value
  if (!id) return
  markPluginSeen(id)
  try {
    if (inlinePluginInit.value.text || inlinePluginInit.value.command) {
      try { await SetPendingPluginInit(id, inlinePluginInit.value.text, inlinePluginInit.value.command) } catch (e) { logErr('CommandPalette', e) }
    }
    await closePalette()       // 先隐藏 AlwaysOnTop 面板，再开独立窗口确保在最前
    await ShowPluginWindow(id)
  } catch (e) {
    toast?.error?.(t('pluginOpFailed') + ': ' + getErrorMessage(e))
  }
}

// ---- 关闭面板 ----
async function closePalette() {
  closeInlinePlugin()
  actionMenuOpen.value = false
  query.value = ''
  selectedIndex.value = 0
  selectedSet.value = new Set()
  lastAnchor.value = -1
  inlineQuicklink.value = null
  inlineQuery.value = ''
  inlineCreateKind.value = null
  inlineCreateTitle.value = ''
  clipboardUrlSource.value = ''
  try { await HidePaletteWindow() } catch (e) { console.error('[CmdPalette] HidePaletteWindow:', e) }
}

// 聚焦搜索输入框；仅在搜索模式（非内联插件 / 内联快速链接）下生效
function focusInput() {
  if (inlinePluginId.value || inlineQuicklink.value || inlineCreateKind.value) return
  const el = inputRef.value
  if (el) { el.focus(); el.select() }
}

// 写入系统剪贴板（唯一入口见 utils/clipboard：Go 侧 Win32 写入，不依赖 WebView2 焦点状态）。
// 只在失败时提示：成功文案由各调用点自己给（有的复制计算结果是「静默关闭面板」，
// 有的已经带了「结果已复制」提示，统一在这里加成功会重复弹两次）。
async function writeClipboard(text: string): Promise<boolean> {
  if (await copyToClipboard(text)) return true
  toast?.error?.(t('copyFailed'))
  return false
}

// ---- 应用图标映射 ----
const APP_ICON_MAP: [RegExp, any][] = [
  [/chrome|google/i, Globe],
  [/firefox|edge|brave|opera|safari|浏览器/i, Globe],
  [/微信|wechat|weixin/i, MessageCircle],
  [/qq|tencent/i, MessageCircle],
  [/terminal|cmd|powershell|wsl|命令提示符|windows terminal/i, Terminal],
  [/code|vs Code|visual studio|jetbrains|idea|goland|webstorm|pycharm|sublime|atom/i, Code2],
  [/文件资源管理器|explorer|文件管理/i, FolderOpen],
  [/计算器|calculator/i, Calculator],
  [/notepad|记事本|编辑/i, FileEdit],
  [/vscode|visual studio code/i, Code2],
  [/postman|apifox|curl/i, Server],
  [/docker/i, Container],
  [/figma|sketch|xd|ps|photoshop/i, Palette],
  [/spotify|音乐|网易云|qq音乐/i, Music],
  [/word|excel|powerpoint|office|wps|文档|表格|演示/i, FileText],
  [/设置|settings|control panel|控制面板/i, Settings],
  [/任务管理器|task manager/i, Activity],
  [/画图|paint|mspaint/i, Image],
  [/截图|snip|snipping tool/i, Camera],
]

// ---- 应用中文别名映射 ----
const APP_NAME_ALIASES: [RegExp, string[]][] = [
  [/notepad/i, ['记事本', 'jb']],
  [/calculator/i, ['计算器', 'jsq']],
  [/paint|mspaint/i, ['画图', 'ht']],
  [/snipping/i, ['截图工具', '截图', 'jttj']],
  [/explorer/i, ['文件资源管理器', '资源管理器', 'wjj']],
  [/task manager/i, ['任务管理器', 'rwglq']],
  [/control panel/i, ['控制面板', 'kzmb']],
  [/command prompt/i, ['命令提示符', 'cmd', 'mltsf']],
  [/registry editor|regedit/i, ['注册表编辑器', '注册表', 'zcb']],
  [/windows terminal/i, ['终端', 'zd']],
  [/word/i, ['文档', 'wd']],
  [/excel/i, ['表格', 'bg']],
  [/powerpoint|ppt/i, ['演示文稿', 'ppt']],
  [/visual studio code|vscode/i, ['代码编辑器', 'vscode']],
  [/steam/i, ['游戏平台']],
  [/wechat|weixin/i, ['微信', 'wx']],
  [/qq\b/i, ['腾讯qq']],
  [/discord/i, ['discord聊天']],
  [/spotify/i, ['音乐播放器']],
  [/docker/i, ['容器引擎']],
  [/postman/i, ['接口测试']],
  [/figma/i, ['设计工具']],
  [/photoshop|ps\b/i, ['图像编辑']],
  [/snipaste/i, ['截图工具']],
  [/everything/i, ['文件搜索']],
  [/7-zip|7zip|winrar/i, ['压缩软件']],
  [/vmware|virtualbox/i, ['虚拟机']],
  [/git/i, ['版本控制']],
  [/node/i, ['node运行时']],
  [/python/i, ['python运行时']],
]

// ---- 状态 ----
const query = ref('')
const inputRef = ref<HTMLInputElement | null>(null)
const items = ref<CollectionItem[]>([])
const installedApps = ref<InstalledApp[]>([])
const installedPlugins = ref<PluginInfo[]>([])
const pluginIcons = ref<Record<string, string>>({}) // pluginId → data URI（真实插件图标，来自 GetPluginIcon）

// 插件「新安装/更新」角标：首次运行/打开后清除
const newFlags = ref<Set<string>>(new Set())
async function loadPluginNewFlags() {
  try {
    const flags = await GetPluginNewFlags()
    if (Array.isArray(flags)) newFlags.value = new Set(flags as string[])
  } catch (e) { logErr('CommandPalette', e) }
}
function markPluginSeen(pid: string) {
  if (!pid || !newFlags.value.has(pid)) return
  newFlags.value.delete(pid)
  MarkPluginSeen(pid).catch(() => {})
}
const loading = ref(false)
const selectedIndex = ref(0)
const listRef = ref<HTMLElement | null>(null)
const selectedSet = ref<Set<number>>(new Set())
const lastAnchor = ref(-1)
const clipboardUrlSource = ref('')
const inlineQuicklink = ref<CollectionItem | null>(null)
const inlineQuery = ref('')
const inlineInputRef = ref<HTMLInputElement | null>(null)
const notes = ref<CmdNote[]>([])
// 场景 / 集合 / Git 仓库本地池（面板浮窗与主窗口不共享 Pinia，由 usePaletteData 单独拉）
const scenes = ref<CmdScene[]>([])
const collections = ref<CmdCollection[]>([])
const repos = ref<CmdRepo[]>([])
const sshHosts = ref<CmdSshHost[]>([])
// 新建动作的内联标题输入态：与 inlineQuicklink 同构，但提交时是「创建」而非「打开」
const inlineCreateKind = ref<'note' | 'todo' | null>(null)
const inlineCreateTitle = ref('')
const inlineCreateRef = ref<HTMLInputElement | null>(null)

// ---- 快捷键备忘单 ----
// 就地弹窗展示（不关面板）：命令面板跑在自己的独立窗口里，主窗口可能没显示，
// 若走「发事件让主窗口弹」的链路，事件到了也没人看得见。关掉备忘单后可以接着搜。
const showCheatSheet = ref(false)

// ---- 破坏性系统命令 ----
// 面板里回车即执行、没有回收余地，而删条目走 toast.confirm —— 同一软件里两种
// 安全级别会让人误判。这四条统一走确认，确认后仍按原链路执行。
// toast 在独立窗口里可能没注入（现有错误提示也都用可选链），缺失时维持原行为，
// 不能因为拿不到确认框就让命令彻底失效。
async function runRiskySystemCommand(id: string, label: string) {
  const ok = toast?.confirm ? await toast.confirm(t('cmdSystemConfirm', { name: label })) : true
  if (!ok) return
  try {
    unwrap(await ExecuteSystemCommand(id))
  } catch (e) {
    logErr('[CmdPalette] ExecuteSystemCommand:', e)
    toast?.error?.(getErrorMessage(e))
    return
  }
  closePalette()
}

// ---- 系统命令 ----
const systemCommands = computed<SystemCmd[]>(() => [
  { id: 'lock', label: t('cmdLock'), desc: t('cmdLockDesc'), keywords: ['lock', '锁屏', '锁定', 'suo ping', 'suo ding', '系统'], icon: Lock,
    action: async () => { await ExecuteSystemCommand('lock'); closePalette() } },
  { id: 'shutdown', label: t('cmdShutdown'), desc: t('cmdShutdownDesc'), keywords: ['shutdown', '关机', 'guan ji', '关闭', '系统'], icon: Power,
    action: async () => { await runRiskySystemCommand('shutdown', t('cmdShutdown')) } },
  { id: 'restart', label: t('cmdRestart'), desc: t('cmdRestartDesc'), keywords: ['restart', '重启', 'reboot', 'chong qi', '重新启动', '系统'], icon: RotateCcw,
    action: async () => { await runRiskySystemCommand('restart', t('cmdRestart')) } },
  { id: 'sleep', label: t('cmdsleep'), desc: t('cmdsleepDesc'), keywords: ['sleep', '休眠', '睡眠', 'shui mian', 'xiu mian', '系统'], icon: Moon,
    action: async () => { await ExecuteSystemCommand('sleep'); closePalette() } },
  { id: 'emptytrash', label: t('cmdEmptyTrash'), desc: t('cmdEmptyTrashDesc'), keywords: ['trash', '回收站', '清空', '垃圾', 'hui shou zhan', 'qing kong', '系统'], icon: Trash2,
    action: async () => { await runRiskySystemCommand('emptytrash', t('cmdEmptyTrash')) } },
  { id: 'window-left', label: t('cmdWindowLeft'), desc: t('cmdWindowLeftDesc'), keywords: ['window', 'left', '左半屏', '左半', '窗口', 'ban ping', 'zuo ban ping', '系统'], icon: PanelLeft,
    action: async () => { await ExecuteSystemCommand('window-left'); closePalette() } },
  { id: 'window-right', label: t('cmdWindowRight'), desc: t('cmdWindowRightDesc'), keywords: ['window', 'right', '右半屏', '右半', '窗口', 'ban ping', 'you ban ping', '系统'], icon: PanelRight,
    action: async () => { await ExecuteSystemCommand('window-right'); closePalette() } },
  { id: 'volume-up', label: t('cmdVolumeUp'), desc: t('cmdVolumeUpDesc'), keywords: ['volume', 'up', '音量', '增大', '声音', 'yin liang', 'sheng yin', '系统'], icon: Volume2,
    action: async () => { await ExecuteSystemCommand('volume-up'); closePalette() } },
  { id: 'volume-down', label: t('cmdVolumeDown'), desc: t('cmdVolumeDownDesc'), keywords: ['volume', 'down', '音量', '减小', '声音', 'yin liang', 'sheng yin', '系统'], icon: Volume1,
    action: async () => { await ExecuteSystemCommand('volume-down'); closePalette() } },
  { id: 'volume-mute', label: t('cmdVolumeMute'), desc: t('cmdVolumeMuteDesc'), keywords: ['volume', 'mute', '音量', '静音', '声音', 'jing yin', '系统'], icon: VolumeX,
    action: async () => { await ExecuteSystemCommand('volume-mute'); closePalette() } },
  { id: 'wifi-toggle', label: t('cmdWifiToggle'), desc: t('cmdWifiToggleDesc'), keywords: ['wifi', '无线', '网络', '开关', 'wang luo', 'kai guan', '系统'], icon: Wifi,
    action: async () => { await ExecuteSystemCommand('wifi-toggle'); closePalette() } },
  { id: 'kill-foreground', label: t('cmdKillForeground'), desc: t('cmdKillForegroundDesc'), keywords: ['kill', 'process', '结束', '进程', '终止', 'jin cheng', 'zhong zhi', '系统'], icon: XCircle,
    action: async () => { await runRiskySystemCommand('kill-foreground', t('cmdKillForeground')) } },
  // 区域截图：截图期间不再隐藏宿主窗口（见 services/screenshot.go 的 CaptureSelection），
  // 故无需先关面板；截完也不会弹回任何窗口。
  { id: 'screenshot', label: t('cmdScreenshot'), desc: t('cmdScreenshotDesc'), keywords: ['screenshot', 'capture', '截图', '截屏', '区域', 'jietu', 'jie tu', 'qu yu', '系统'], icon: Camera,
    action: async () => {
      await closePalette()
      try { unwrap(await CaptureSelection()) } catch (e) { logErr('[CmdPalette] CaptureSelection:', e) }
    } },
  // 全屏截图：与区域截图同一条覆盖层链路，只是抓完屏直接带着整屏选区出现工具条，
  // 省掉「拖一个框」。因此后续动作（复制/保存/贴图/标注）与区域截图完全一致。
  { id: 'screenshot-full', label: t('cmdScreenshotFull'), desc: t('cmdScreenshotFullDesc'), keywords: ['screenshot', 'full', 'capture', '全屏', '截图', '截屏', 'jietu', 'quan ping', '系统'], icon: Monitor,
    action: async () => {
      await closePalette()
      try { unwrap(await CaptureFullScreen()) } catch (e) { logErr('[CmdPalette] CaptureFullScreen:', e) }
    } },
  // 重建应用索引：后端缓存按「开始菜单目录 mtime 变化」自动失效，但覆盖不到
  // 所有安装方式（绿色版、自定义目录、便携软件），搜不到时给用户一条手动出路。
  { id: 'rebuild-app-index', label: t('cmdRebuildAppIndex'), desc: t('cmdRebuildAppIndexDesc'), keywords: ['app', 'index', 'rebuild', '应用', '索引', '重建', '扫描', 'sao miao', '系统'], icon: RefreshCw,
    action: async () => { await rebuildAppIndex() } },
  // 快捷键备忘单：就地弹窗展示（不关面板），关掉备忘单后可以接着搜。
  // 为什么不是发事件让主窗口弹：命令面板跑在自己的独立窗口里，主窗口可能没显示，
  // 事件到了也没人看得见 —— 就地渲染才可靠。
  { id: 'cheatsheet', label: t('cheatSheetCmd'), desc: t('cheatSheetCmdDesc'), keywords: ['cheatsheet', 'hotkey', 'shortcut', '快捷键', '备忘单', '键位', 'kuai jie jian', 'bei wang dan', '系统'], icon: Keyboard,
    action: async () => { showCheatSheet.value = true } },
  // 实时尾随入口：它住在设置的「日志」页里（和应用日志/崩溃记录同一个面板），
  // 搜「tail」能直达，否则这三个字在设置菜单里很难被翻到。
  { id: 'logtail', label: t('ltCmd'), desc: t('ltCmdDesc'), keywords: ['tail', 'log', 'follow', 'logtail', '日志', '尾随', '实时', 'rizhi', 'wei sui', 'shishi', '系统'], icon: ScrollText,
    action: async () => { openSettingsPage('logs') } },

  // ---- 业务写操作 / 直达 ----
  // AI 新会话：主窗口 AIPage 的 pendingTarget 消费 'new:' 前缀后清出空白任务；
  // 先发事件再切页，避免 HidePaletteWindow 之后 WebView 被节流丢事件。
  { id: 'ai-new', label: t('aiNewChat'), desc: t('cmdAiNewDesc'), keywords: ['ai', 'new', 'chat', '新会话', '新对话', '新建', 'xin hui hua', 'AI'], icon: MessageCircle,
    action: async () => {
      emitToMain('ai:open-conversation', 'new:blank')
      await gotoMainPage('ai')
    } },
  // 知识库搜索：导航到知识库页（内容检索入口在那里）。
  { id: 'kb-search', label: t('navKnowledge'), desc: t('cmdKbSearchDesc'), keywords: ['kb', 'knowledge', '知识库', '搜索', '检索', 'zhi shi ku', 'sou suo', '数据'], icon: BookOpen,
    action: async () => { await gotoMainPage('knowledge') } },
  // 整机备份：CreateSnapshot 只需 label/note 两个字符串，不依赖任何 UI 上下文，
  // 面板独立窗口里也能直接落库；成功后 toast 反馈，不关面板以外的任何东西。
  { id: 'backup', label: t('cmdBackup'), desc: t('cmdBackupDesc'), keywords: ['backup', 'snapshot', '备份', '快照', '整机', 'bei fen', 'kuai zhao', '系统'], icon: Database,
    action: async () => {
      try {
        const res = unwrap(await CreateSnapshot(t('cmdBackup'), ''))
        if (res) toast?.success?.(res.msg || t('backupCreated'))
        else toast?.error?.(t('cmdBackupFailed'))
      } catch (e) {
        logErr('[CmdPalette] CreateSnapshot:', e)
        toast?.error?.(getErrorMessage(e))
      }
      closePalette()
    } },
  // 专注统计：palette:locate 带 target='focus-stats'，TodoPage 的 pendingTarget watch
  // 识别后直接展开统计浮层（与 new-monitor 同一条深链机制）。
  { id: 'focus-stats', label: t('focusStatsTitle'), desc: t('cmdFocusStatsDesc'), keywords: ['focus', 'stats', '专注', '统计', '番茄', 'zhuan zhu', 'tong ji', '待办'], icon: Timer,
    action: async () => {
      emitToMain('palette:locate', { page: 'todo', target: 'focus-stats', kind: 'todo', id: 'focus-stats' })
      await gotoMainPage('todo')
    } },
  // 新建监控：palette:locate 带 target='new'，MonitorPage 的 consumePendingTarget 识别后开新建弹窗。
  { id: 'new-monitor', label: t('mon_add'), desc: t('cmdNewMonitorDesc'), keywords: ['monitor', 'new', '监控', '新建', '网站', 'jian kong', 'xin jian', '数据'], icon: Activity,
    action: async () => {
      emitToMain('palette:locate', { page: 'monitor', target: 'new', kind: 'monitor', id: 'new' })
      await gotoMainPage('monitor')
    } },
  // 添加下载：导航到下载器页（在那里填 URL / 种子）。
  { id: 'add-download', label: t('dlAdd'), desc: t('cmdAddDownloadDesc'), keywords: ['download', 'add', '下载', '添加', 'xiazai', 'tianjia', '数据'], icon: Download,
    action: async () => { await gotoMainPage('download') } },
  // 最近笔记：命令面板直达笔记页的「最近编辑」分组（palette:locate 深链）。
  { id: 'recent-notes', label: t('cmdRecentNotes'), desc: t('cmdRecentNotesDesc'), keywords: ['最近笔记', '最近编辑', 'recent notes', 'notes'], icon: FileText,
    action: async () => {
      emitToMain('palette:locate', { page: 'notes', target: 'recent-edited', kind: 'note', id: 'recent-edited' })
      await gotoMainPage('notes')
    } },

  // ---- 设置直达 ----
  // 设置里有十几个分区，「打开设置 → 在左栏里翻」要多花两步，而这一步是纯找路。
  // label 直接复用分区标题的 i18n key（不翻译第二遍，两处文案不会漂移）；
  // desc 统一一句——分区的详细说明已经在设置页里写着，面板里再写一遍只会过期。
  { id: 'set-preferences', label: t('preferences'), desc: t('cmdOpenSettingsDesc'), keywords: ['设置', '偏好', '外观', '主题', '语言', 'preferences', 'shezhi', 'pianhao', 'waiguan'], icon: Palette,
    action: async () => { openSettingsPage('preferences') } },
  { id: 'set-navigation', label: t('navSettings'), desc: t('cmdOpenSettingsDesc'), keywords: ['导航', '侧栏', '排序', '隐藏', 'navigation', 'daohang', 'cezhilan'], icon: ListOrdered,
    action: async () => { openSettingsPage('navigation') } },
  { id: 'set-hotkeys', label: t('hotkeySettings'), desc: t('cmdOpenSettingsDesc'), keywords: ['快捷键', '热键', 'hotkey', 'shortcut', 'kuaijiejian', 'rejian'], icon: Keyboard,
    action: async () => { openSettingsPage('hotkeys') } },
  { id: 'set-security', label: t('securityTitle'), desc: t('cmdOpenSettingsDesc'), keywords: ['安全', '启动密码', '锁', 'security', 'anquan', 'mima'], icon: ShieldCheck,
    action: async () => { openSettingsPage('security') } },
  { id: 'set-clipboard', label: t('clipboard'), desc: t('cmdOpenSettingsDesc'), keywords: ['剪贴板', '历史', '保留', 'clipboard', 'jiantieban', 'lishi'], icon: Clipboard,
    action: async () => { openSettingsPage('clipboard') } },
  { id: 'set-backup', label: t('setBackup'), desc: t('cmdOpenSettingsDesc'), keywords: ['备份', '快照', '同步', 'backup', 'beifen', 'kuaizhao'], icon: Database,
    action: async () => { openSettingsPage('backup') } },
  { id: 'set-history', label: t('setHistory'), desc: t('cmdOpenSettingsDesc'), keywords: ['历史', '动态', '回收站', 'history', 'lishi', 'huishouzhan'], icon: History,
    action: async () => { openSettingsPage('history') } },
  { id: 'set-tools', label: t('openTool'), desc: t('cmdOpenSettingsDesc'), keywords: ['工具', 'tools', 'gongju'], icon: Wrench,
    action: async () => { openSettingsPage('tools') } },
  { id: 'set-winmgr', label: t('winmgr'), desc: t('cmdOpenSettingsDesc'), keywords: ['窗口', '排版', '分屏', 'winmgr', 'window', 'chuangkou', 'paiban'], icon: Monitor,
    action: async () => { openSettingsPage('winmgr') } },
  { id: 'set-notify', label: t('mon_nf_title'), desc: t('cmdOpenSettingsDesc'), keywords: ['通知', '提醒', 'notify', 'notification', 'tongzhi', 'tixing'], icon: Bell,
    action: async () => { openSettingsPage('notify') } },
  { id: 'set-ai', label: t('navAi'), desc: t('cmdOpenSettingsDesc'), keywords: ['ai', '模型', '档案', '额度', 'moxing', 'dangan'], icon: Bot,
    action: async () => { openSettingsPage('ai') } },
  { id: 'set-logs', label: t('navLogs'), desc: t('cmdOpenSettingsDesc'), keywords: ['日志', 'logs', 'rizhi'], icon: ScrollText,
    action: async () => { openSettingsPage('logs') } },
  { id: 'set-about', label: t('aboutDesc'), desc: t('cmdOpenSettingsDesc'), keywords: ['关于', '版本', '许可', 'about', 'version', 'guanyu', 'banben'], icon: Info,
    action: async () => { openSettingsPage('about') } },
])

// 业务命令落到主窗口：面板是独立浮窗，不共享主窗口的 Pinia / bridge ref，
// 写操作一律走后端广播（NavigateMainWindow / Events.Emit）交主窗口执行。
async function gotoMainPage(page: string) {
  try { await NavigateMainWindow(page) } catch (e) { logErr('[CmdPalette] NavigateMainWindow:', e) }
  closePalette()
}

function emitToMain(event: string, payload: any) {
  try { Events.Emit(event, payload) } catch (e) { logErr('[CmdPalette] ' + event + ':', e) }
}

// 打开设置并落到指定页。名字不叫 openHotkeySettings 是因为它现在被两条命令共用
// （备忘单「去修改」→ hotkeys，实时尾随 → logs）。
async function openSettingsPage(page: string) {
  showCheatSheet.value = false
  closePalette()
  // 面板与主窗口是两个 WebView：必须经后端唤起主窗口再广播事件，与托盘「打开设置」同路。
  try {
    unwrap(await PaletteOpenSettings(page))
  } catch (e) {
    logErr('[CmdPalette] PaletteOpenSettings:', e)
  }
}

// ---- 拼音缓存预热 ----
// 匹配实现已收敛到 utils/pinyin.ts（原先只有命令面板能用，其余搜索框够不着）。
// 这里只保留预热：条目量大时若等到首次输入才逐条算拼音会有可感知卡顿，
// 索性在数据源变化时一次性算完塞进缓存。
function rebuildPinyinCache() {
  clearPinyinCache()
  for (const item of items.value) pinyinOf(item.name, 'i:' + item.id)
  for (const n of notes.value) pinyinOf(n.name || n.keyword || '', 'n:' + n.id)
  for (const app of installedApps.value) pinyinOf(app.name, 'a:' + app.name)
  for (const cmd of systemCommands.value) pinyinOf(cmd.label, 'sys:' + cmd.id)
  for (const s of scenes.value) pinyinOf(s.name, 'scene:' + s.id)
  for (const c of collections.value) pinyinOf(c.name, 'collection:' + c.id)
}
watch([items, notes, installedApps, scenes, collections], () => { rebuildPinyinCache() })
watch(systemCommands, () => { rebuildPinyinCache() })

// ---- 项目类型图标 ----
const ITEM_TYPE_ICONS: Record<string, any> = {
  [ITEM_TYPE.URL]: Globe, [ITEM_TYPE.CMD]: Terminal, [ITEM_TYPE.FILE]: FileText, [ITEM_TYPE.APP]: AppWindow, [ITEM_TYPE.LINK]: Link,
}
function itemIcon(item: CollectionItem): any { return ITEM_TYPE_ICONS[item.type] || Folder }
function appIcon(name: string): any {
  for (const [re, icon] of APP_ICON_MAP) { if (re.test(name)) return icon }
  return AppWindow
}
function getAppAliases(name: string): string[] {
  for (const [re, aliases] of APP_NAME_ALIASES) { if (re.test(name)) return aliases }
  return []
}

// ---- 环境运行时服务（状态 / 拉取 / 轮询 / 启停执行都在 useEnvServiceControl 里）----
// 搜索侧只消费它导出的三个 ref（见下方 useCommandSearch 的 deps）
const { envRuntimes, envStatuses, envMgmt, refreshEnv, executeEnvAction } = useEnvServiceControl()

// ---- 搜索结果（useCommandSearch）----
const {
  groupedResults, recentResults, displayGroups, displayFlat,
  previewResult, recentCache, flushSearch, RECENT_VISIBLE, recentExpanded, toggleRecentExpanded,
  GROUP_SHOWN, expandedGroups, toggleGroupExpand
} = useCommandSearch({
  items, installedApps, notes, scenes, collections, repos, sshHosts, systemCommands, query, selectedIndex,
  pluginCmdIndex, clipboardUrlSource,
  frecencyScore, frecencyTick, calcPluginScore,
  pinyinMatch, appIcon, getAppAliases, itemIcon, t, pluginIcons,
  envRuntimes, envStatuses, envMgmt,
})

// 组头展开按钮的双模分发：检索态走「每组查看全部」（按 group.type 记状态），
// 空输入的「最近使用」走全局开关（原有的 recentExpanded）。
const searchMode = computed(() => !!query.value.trim())
function groupExpanded(group: { type: string }): boolean {
  return searchMode.value ? expandedGroups.value.has(group.type) : recentExpanded.value
}
function toggleGroupExpanded(group: { type: string }): void {
  if (searchMode.value) toggleGroupExpand(group.type)
  else toggleRecentExpanded()
}

// ---- QuickLook 内容预览（选中即自动展示，无需按键）----
// 选中项是文件/目录时交给 FilePreviewPane 出真实内容（图片、代码、PDF…）；
// 其余类型（笔记 / 插件结果 / URL / 命令）继续走纯文本预览行。
//
// 这里刻意不再单独拉 GetPathQuickInfo：预览载荷本身已带大小 / 修改时间 / 尺寸，
// 再 stat 一次就是为同一份信息多发一次 IPC（切换选中项时还会两路并发）。
const selectedFilePath = computed(() => {
  const r = displayFlat.value[selectedIndex.value]
  if (!r) return ''
  if (r.type === 'item' && r.item) {
    if (r.item.type !== ITEM_TYPE.FILE && r.item.type !== ITEM_TYPE.DIR) return ''
    return r.item.value || ''
  }
  // Everything 全盘搜索命中的文件（type=file）：这是本功能最常用的入口，
  // 漏掉它等于预览区在最主要的路径上不生效。
  if (r.type === 'file' && r.filePath) return r.filePath
  return ''
})

// 预览区内的文本搜索是否打开。Esc 是文档级 capture 监听，子组件收不到也拦不住，
// 所以这个状态必须由面板持有：收起顺序是「先退搜索、再关面板」。
const previewSearching = ref(false)

// 预览区是否放大。放大时藏掉结果列表，把整块剩余高度都给预览 ——
// PDF 和大图在 262px 里基本等于只看得到一条边。
// 状态放在这里是因为「藏列表」改的是本组件的 DOM，子组件碰不到。
const previewExpanded = ref(false)

// 放大态只有文件/目录预览撑得起来。如果用户在放大时用方向键切到了笔记、命令
// 这类纯文本结果，预览体会退回 170px 而列表还藏着 —— 面板上会剩一片空白，
// 所以这里自动退出放大，让列表回来。
watch(selectedFilePath, (p) => {
  if (!p) previewExpanded.value = false
})

// 底部提示要分「目录」和「文件」两句：目录能点进去，其余能放大。
// 只看得到选中项的 type，Everything 搜出来的 file 结果没有目录信息，一律按文件算。
const previewIsDir = computed(() => {
  const r = displayFlat.value[selectedIndex.value]
  return !!r && r.type === 'item' && r.item?.type === ITEM_TYPE.DIR
})

// 预览正文：只服务非文件类结果（文件/目录已由 FilePreviewPane 渲染）
const previewLines = computed(() => {
  const base = previewResult.value?.lines || []
  const r = displayFlat.value[selectedIndex.value]
  if (r?.type !== 'item' || !r.item || r.item.type !== ITEM_TYPE.CMD) return base
  const extra: string[] = []
  if (r.item.workingDirectory) extra.push(t('previewWorkingDir') + ': ' + r.item.workingDirectory)
  if (r.item.tool) extra.push(t('previewTool') + ': ' + r.item.tool)
  return [...base, ...extra]
})

// ---- 键盘导航 ----
const GRID_COLUMNS = 3 // 结果区每行卡片数（网格列数）

/**
 * 视觉网格导航：结果区是 3 列 grid（每组带跨行 header），若用线性索引 ± GRID_COLUMNS 跳转，
 * 组与组衔接处会错位——某个短分组可能永远点不中（如"na"搜索时的笔记/系统命令）。
 * 这里按「组 header 占一行」重建每项的视觉行列坐标，↑↓ 走同列上下相邻，保证所见即所得。
 */
function moveVertical(dir: 1 | -1) {
  const flat = displayFlat.value
  const len = flat.length
  if (len <= 1) return
  const groups = displayGroups.value
  // 计算每个 flat 索引的视觉 (row, col)
  // 行语义：header 占据"当前光标行"，本组 items 从下一行开始；
  // 组内每 3 项换一行；下一组的 header 再从 items 结束行之后开始。
  const pos: { row: number; col: number }[] = []
  let row = 0
  for (const g of groups) {
    const itemsStart = row + 1 // header 占 row 行，items 从 row+1 起
    for (let i = 0; i < g.results.length; i++) {
      pos.push({ row: itemsStart + Math.floor(i / GRID_COLUMNS), col: i % GRID_COLUMNS })
    }
    row = itemsStart + Math.ceil(g.results.length / GRID_COLUMNS)
  }
  // 防御：displayGroups 与 displayFlat 时序不一致导致坐标缺失 → 回退线性导航
  if (pos.length !== len) {
    selectedIndex.value = dir === 1
      ? (selectedIndex.value + 1) % Math.max(len, 1)
      : (selectedIndex.value - 1 + len) % Math.max(len, 1)
    scrollToSelected()
    return
  }
  const cur = pos[selectedIndex.value]
  if (!cur) return
  // 语义：↓/↑ 走到"视觉下一行/上一行"（跳开组 header 行），在该行优先选同列项，
  // 同列不存在（短组没到该列）则选最近列——避免"贴着列越过大段空白跨到很远的分组"。
  let targetRow = -1
  for (let i = 0; i < len; i++) {
    if (dir === 1 && pos[i].row > cur.row && (targetRow === -1 || pos[i].row < targetRow)) targetRow = pos[i].row
    if (dir === -1 && pos[i].row < cur.row && pos[i].row > targetRow) targetRow = pos[i].row
  }
  if (targetRow === -1) return // 顶部/底部边界，停住
  let best = -1
  let minColDist = Infinity
  for (let i = 0; i < len; i++) {
    if (pos[i].row !== targetRow) continue
    const cd = Math.abs(pos[i].col - cur.col)
    if (cd < minColDist) { minColDist = cd; best = i } // 同列(0)优先，其次最近列
  }
  if (best >= 0 && best !== selectedIndex.value) {
    selectedIndex.value = best
    scrollToSelected()
  }
}

function moveResult(dir: 1 | -1) {
  const len = displayFlat.value.length
  if (len <= 0) return
  selectedIndex.value = (selectedIndex.value + dir + len) % len
  scrollToSelected()
}

function scrollToSelected() {
  nextTick(() => {
    const list = listRef.value
    if (!list) return
    const el = list.querySelector('.result-item.active') as HTMLElement | undefined
    el?.scrollIntoView({ block: 'nearest' })
  })
}

function onKeydown(e: KeyboardEvent) {
  // 中文输入法优先：选词、取消候选用的就是 Enter / Esc / 方向键。
  // 不在最前面挡掉，拼音选词按回车会直接执行当前选中项（项目内其它输入区
  // 统一用这两条判据，见 AIPage.vue 的 isComposing / keyCode 229）。
  if (e.isComposing || e.keyCode === 229) return
  // 二级动作菜单打开时独占键盘，避免与结果列表导航冲突
  if (actionMenuOpen.value) {
    const acts = contextActions.value
    const n = Math.max(acts.length, 1)
    // 数字 1-9 直达对应动作、Home/End 跳首尾——长菜单不用纯方向键遍历
    if (/^[1-9]$/.test(e.key) && !e.ctrlKey && !e.metaKey && !e.altKey) {
      const i = parseInt(e.key, 10) - 1
      if (i < acts.length) { e.preventDefault(); runAction(acts[i]) }
      return
    }
    if (e.key === 'Home') { e.preventDefault(); actionMenuIndex.value = 0; return }
    if (e.key === 'End') { e.preventDefault(); actionMenuIndex.value = n - 1; return }
    switch (e.key) {
      case 'ArrowDown': e.preventDefault(); actionMenuIndex.value = (actionMenuIndex.value + 1) % n; break
      case 'ArrowUp': e.preventDefault(); actionMenuIndex.value = (actionMenuIndex.value - 1 + n) % n; break
      case 'Enter':
        e.preventDefault()
        // Ctrl/Cmd+Enter：菜单开关（再次按下关闭菜单）；纯 Enter 运行选中动作
        if (e.ctrlKey || e.metaKey) { closeActionMenu(); break }
        { const a = acts[actionMenuIndex.value]; if (a) runAction(a) }
        break
      case 'Escape': e.preventDefault(); closeActionMenu(); break
      case 'k': case 'K': if (e.ctrlKey || e.metaKey) { e.preventDefault(); closeActionMenu() } break
      default:
        // 菜单期间输入框仍持有焦点：吞掉可打印字符，避免误改搜索词
        if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) e.preventDefault()
    }
    return
  }
  if (inlineQuicklink.value) {
    if (e.key === 'Enter') { e.preventDefault(); commitInlineQuicklink() }
    else if (e.key === 'Escape') { e.preventDefault(); cancelInlineQuicklink() }
    return
  }
  if (inlineCreateKind.value) {
    if (e.key === 'Enter') { e.preventDefault(); void commitInlineCreate() }
    else if (e.key === 'Escape') { e.preventDefault(); cancelInlineCreate() }
    return
  }
  const list = displayFlat.value
  if (list.length === 0 && e.key !== 'Escape') return
  switch (e.key) {
    case 'ArrowDown':
      e.preventDefault(); moveVertical(1); break
    case 'ArrowUp':
      e.preventDefault(); moveVertical(-1); break
    case 'Tab':
      // 输入框持有焦点，左右键必须留给光标（`=15*22` 改一位数字、选中一段文本）；
      // 网格结果还要能横向走位，改由 Tab / Shift+Tab 承担「下一个 / 上一个结果」，
      // 避免和文字编辑抢同一组键。焦点不在输入框时左右键仍保留横向导航。
      e.preventDefault()
      moveResult(e.shiftKey ? -1 : 1)
      break
    case 'ArrowRight':
    case 'ArrowLeft':
      // 输入框里左右键永远归光标，不再当成「切换结果」——`=15*22` 想改一位数字
      // 却被结果选择抢占，输入体验直接坏掉。焦点不在输入框时（如点过结果区后）
      // 保留左右键横向导航；输入态横向切换请用 Tab / Shift+Tab。
      if (navFocused()) break
      e.preventDefault(); moveResult(e.key === 'ArrowRight' ? 1 : -1); break
    case 'Enter':
      // Ctrl/Cmd+Enter 打开选中项的「动作菜单」；纯 Enter 执行选中项
      // 动作菜单锁定的是「此刻选中的那条」，同样要先把防抖里挂着的输入落成结果
      if (e.ctrlKey || e.metaKey) { e.preventDefault(); flushSearch(); openActionMenu() }
      else { e.preventDefault(); executeSelected() }
      break
    case 'Escape':
      if (inlinePluginId.value) closeInlinePlugin(); else closePalette()
      break
  }
}

// 插件 iframe 的 Esc：关内联插件页（回到输入框）；若已在非插件态则退化为关面板
function escFromPlugin() {
  if (inlinePluginId.value) closeInlinePlugin()
  else closePalette()
}

// 文档级 Esc 兜底：frameless 窗口激活竞态下输入框可能未获得键盘焦点，
// 仅 @keydown 绑在 <input> 上时 Esc 会丢失，故在 document 上再兜一层（capture 保证不被子组件吞掉）。
function onGlobalEsc(e: KeyboardEvent) {
  // 锁定期间面板被锁层盖着，这里的 Esc 必须让位：否则用户在密码框按 Esc
  // 会把这层「关掉面板」理解成窗口消失，而窗口其实是 Hide，热键再开还是锁层。
  if (isAppLocked()) return
  if (e.key !== 'Escape') return
  // 输入法正在组词时 Esc 用于取消候选，不能顺手把面板关掉
  if (e.isComposing || e.keyCode === 229) return
  // 备忘单浮在上面时 Esc 归它，别顺手把面板也关了
  if (showCheatSheet.value) { e.preventDefault(); showCheatSheet.value = false; return }
  e.preventDefault()
  if (actionMenuOpen.value) { closeActionMenu(); return }
  // 预览区内的文本搜索：Esc 先退出搜索，再按一次才关面板（与动作菜单/内联页同一收起顺序）
  if (previewSearching.value) { previewSearching.value = false; return }
  // 放大后的预览：Esc 先还原成带列表的正常布局，避免「只想退出放大却把面板关了」
  if (previewExpanded.value) { previewExpanded.value = false; return }
  if (inlineQuicklink.value) { cancelInlineQuicklink(); return }
  if (inlineCreateKind.value) { cancelInlineCreate(); return }
  // 内联插件页：Esc 是「退回搜索」，与 iframe 里转发出来的 qd:plugin-esc 同一语义。
  // 少了这一支会直接关掉整个面板 —— 而插件页没有输入框，document 级兜底才是
  // 唯一收到这个 Esc 的地方，输入框上的 onKeydown 根本轮不到。
  if (inlinePluginId.value) { closeInlinePlugin(); return }
  closePalette()
}

// 方向键/数字直达等导航键是否握在输入框手里（避免与 input @keydown 双处理）
function navFocused(): boolean {
  const el = document.activeElement as HTMLElement | null
  if (el === inputRef.value || el === inlineInputRef.value || el === inlineCreateRef.value) return true
  // 预览区里的文本搜索框：左右键要用来移动光标，不能被当成「切换结果」。
  // 这里靠 class 判断是因为捕获阶段拿不到组件边界，而 role=searchbox 这类
  // 语义属性又会同时命中别的输入框。
  return !!el && !!el.closest('.fp-search-input')
}

// 文档级导航兜底（capture）：焦点不在输入框时（窗口激活竞态、点过结果/菜单项后）
// 方向键、1-9、Home/End、Enter 依然可靠——与 onGlobalEsc 同思路，根治「方向键时灵时不灵」。
// Escape 专由 onGlobalEsc 处理，这里跳过避免双触发。
function onGlobalKey(e: KeyboardEvent) {
  // 这条最致命：它在捕获阶段、且只看「焦点是不是面板自己的输入框」。
  // 锁定时焦点在密码框，判据不成立，于是 Enter 会走到 onKeydown 去「执行当前
  // 选中项」——用户输完密码一按回车，面板执行动作甚至直接关窗。
  if (isAppLocked()) return
  if (e.key === 'Escape') return
  // 备忘单打开时导航键归它，方向键别去动背后的结果列表
  if (showCheatSheet.value) return
  // 结果项自带 v-key-click（Enter/Space 会合成 click）。若这里再执行一次
  // executeSelected，同一次回车会跑两遍、还可能先跑当前高亮项。方向键仍要放行
  // 给下面的 onKeydown，所以只跳过 Enter/Space，不整体 return。
  const focused = document.activeElement as HTMLElement | null
  if ((e.key === 'Enter' || e.key === ' ') && focused?.closest('.result-item')) return
  if (navFocused()) return
  onKeydown(e)
}

// ---- 加载数据（代次守卫 / 节流 / 图标 TTL 都在 usePaletteData 里）----
// 面板只提供数据落点（items / apps / notes / 插件索引与图标 / 最近使用）与构建函数。
const { loadPluginIndex, rebuildAppIndex, loadPaletteData, refreshRecentCache } = usePaletteData({
  items,
  installedApps,
  notes,
  scenes,
  collections,
  repos,
  sshHosts,
  installedPlugins,
  pluginCmdIndex,
  pluginIcons,
  recentCache,
  loading,
  t,
  toast,
  buildPluginIndex,
  loadFrecency,
})

// ---- 执行（路由在 usePaletteExecutor，这里只提供它需要的面板状态）----
// 内联 quicklink 输入态与内联插件页都由面板持有，执行器通过这两个回调进入对应状态：
// 它们既是 UI 状态（模板要绑），又有执行语义（执行器要设），放在持有方最省事。
async function beginQuicklink(item: CollectionItem) {
  inlineQuicklink.value = item
  inlineQuery.value = ''
  await nextTick()
  inlineInputRef.value?.focus()
}

function openInlinePlugin(pluginId: string, commandId: string, text: string) {
  inlinePluginName.value = ''
  inlinePluginInit.value = { text, command: commandId }
  inlinePluginId.value = pluginId
}

// 新建动作：选中「新建笔记 / 待办」后不关面板，切到内联标题输入态（与 quicklink 同构）。
// 提交时才落库，随后复用现成的 OpenNoteFromPalette / OpenTodoFromPalette 深链跳到新条目 ——
// 面板是独立浮窗，这两条链路会隐藏面板、唤起主窗口并广播新条目 id。
function beginCreate(kind: 'note' | 'todo') {
  inlineCreateKind.value = kind
  inlineCreateTitle.value = ''
  nextTick(() => inlineCreateRef.value?.focus())
}

function cancelInlineCreate() {
  inlineCreateKind.value = null
  inlineCreateTitle.value = ''
  nextTick(() => inputRef.value?.focus())
}

async function commitInlineCreate() {
  const kind = inlineCreateKind.value
  const title = inlineCreateTitle.value.trim()
  if (!kind || !title) return
  let id: string
  try {
    id = kind === 'note' ? await createNoteFromPalette(title) : await createTodoFromPalette(title)
  } catch (e) {
    toast?.error?.(getErrorMessage(e))
    nextTick(() => inlineCreateRef.value?.focus())
    return
  }
  inlineCreateKind.value = null
  inlineCreateTitle.value = ''
  try {
    if (kind === 'note') await OpenNoteFromPalette(id)
    else await OpenTodoFromPalette(id)
  } catch (e) {
    console.error('[CmdPalette] open created entity:', e)
  }
  void closePalette()
}

const { executeSelected } = usePaletteExecutor({
  displayFlat, selectedIndex, selectedSet, lastAnchor,
  flushSearch,
  pluginCmdIndex, recentCache,
  recordUsage,
  refreshRecent: () => refreshRecentCache(),
  closePalette,
  markPluginSeen,
  loadPluginIndex,
  executeEnvAction,
  writeClipboard,
  beginQuicklink,
  openInlinePlugin,
  beginCreate,
  // 最近使用列表只在输入框为空时出现（见 useCommandSearch.displayGroups），
  // 用它判断「这次点击是否是一次重跑」
  isRecentMode: () => !query.value.trim(),
})

async function commitInlineQuicklink() {
  if (!inlineQuicklink.value) return
  const item = inlineQuicklink.value
  const q = inlineQuery.value || ''
  // 值里的 {query} 由后端替换（条目内容以库为准，前端不再回传整个 item）
  recordUsage('item:' + item.id, 'item', item.name, (item.value || '').replace(/\{query\}/g, q))
  try { await OpenItemWithQuery(item.id, q) } catch (e) { console.error('[CmdPalette] OpenItem:', e) }
  inlineQuicklink.value = null; inlineQuery.value = ''; closePalette()
}

function cancelInlineQuicklink() { inlineQuicklink.value = null; inlineQuery.value = ''; nextTick(() => inputRef.value?.focus()) }

function selectResult(groupIdx: number, itemIdx: number) {
  let flatIdx = 0; for (let i = 0; i < groupIdx; i++) flatIdx += displayGroups.value[i].results.length
  selectedIndex.value = flatIdx + itemIdx
}

function onResultClick(gIdx: number, iIdx: number, ev: MouseEvent) {
  const flat = getFlatIndex(gIdx, iIdx)
  if (ev.ctrlKey || ev.metaKey) { const s = new Set(selectedSet.value); if (s.has(flat)) s.delete(flat); else s.add(flat); selectedSet.value = s; lastAnchor.value = flat; selectedIndex.value = flat; return }
  if (ev.shiftKey && lastAnchor.value >= 0) { const [a, b] = [lastAnchor.value, flat].sort((x, y) => x - y); const s = new Set(selectedSet.value); for (let i = a; i <= b; i++) s.add(i); selectedSet.value = s; selectedIndex.value = flat; return }
  selectedSet.value = new Set(); lastAnchor.value = flat; selectedIndex.value = flat; executeSelected()
}

function getFlatIndex(groupIdx: number, itemIdx: number): number {
  let flatIdx = 0; for (let i = 0; i < groupIdx; i++) flatIdx += displayGroups.value[i].results.length
  return flatIdx + itemIdx
}

// ---- Ctrl+K 二级动作菜单（动作表 + 菜单开关在 usePaletteActions）----
// 这里只传面板状态：选中项、条目池、最近使用池、选中游标，以及几个动作回调。
// 主操作用执行器那份 executeSelected，避免「动作菜单里的打开」和「回车」两套实现。
const actionTarget = computed<SearchResult | undefined>(() => displayFlat.value[selectedIndex.value])
const { actionMenuOpen, actionMenuIndex, contextActions, openActionMenu, closeActionMenu, runAction } =
  usePaletteActions({
    actionTarget,
    items,
    recentCache,
    selectedIndex,
    t,
    toast,
    executeSelected,
    closePalette,
    writeClipboard,
    detachPluginFor,
    recordUsage,
    focusInput,
    currentQuery: () => query.value,
    askAi: async (text) => {
      // 与 ai-new 同一条链路：先发事件再切页，避免 HidePaletteWindow 之后
      // WebView 被节流丢事件。autoSend 缺省 —— 只预填，等用户确认发送。
      emitToMain('ai:ask', { text, autoSend: false })
      await gotoMainPage('ai')
    },
  })

// ---- 剪贴板预填：刚复制完直接按 Ctrl+K，内容已经在输入框里 ----
//
// 判据不用前端自己听 clipboard:updated：那个事件只说「剪贴板变了」，分不清是复制了
// 一段文字还是截图 —— 拿着上一次的旧文本预填，是纯干扰。后端随 palette:shown 一起
// 送来「最近一次**真实捕获**的类型与时刻」，两者都吻合才预填。
const CLIPBOARD_PREFILL_WINDOW_MS = 5000
// 普通文本的预填上限（40 字符）：再长又不是已知结构化格式的（随手复制的一段话），
// 填进去只会在列表里搜出一片空白 —— 用户还得先 Ctrl+A 删掉才能搜别的。
// 结构化内容（JSON / SQL / JWT / URL …）不受这条限制，见下方 DETECT 分支。
const CLIPBOARD_PREFILL_TEXT_MAX = 40
// 结构化内容的上限：单行输入框能承载的量，再大就跳过。
const CLIPBOARD_PREFILL_CONTENT_MAX = 20_000

async function prefillFromClipboard(info?: { lastCopyKind?: string; lastCopyAtMs?: number }) {
  if (info?.lastCopyKind !== 'text') return
  const at = info?.lastCopyAtMs || 0
  if (!at || Date.now() - at > CLIPBOARD_PREFILL_WINDOW_MS) return
  try {
    const copied = (unwrap<string>(await GetLastCopiedText()) || '').trim()
    if (!copied || copied.length > CLIPBOARD_PREFILL_CONTENT_MAX) return
    // 结构化内容一律带入：这类文本正是插件内容通道要吃的东西（粘一段 JSON →
    // 「JSON 工具箱」出现在最佳匹配 → 回车带内容打开）。长段落则跳过。
    if (copied.length > CLIPBOARD_PREFILL_TEXT_MAX && !detectContentFormat(copied)) return
    const isHttp = /^https?:\/\//i.test(copied)
    const looksDomain = !isHttp && /^[a-z0-9][-a-z0-9]*\.[a-z]{2,}(\/|$)/i.test(copied)
      && !/^[\d+\-*/().%^, ]+$/.test(copied)
    if (isHttp || looksDomain) {
      // URL 单独记进 clipboardUrlSource：剪贴板动作组（打开 / 存为条目 / 编码）靠它才出现
      const urlStr = isHttp ? copied : 'https://' + copied
      query.value = urlStr
      clipboardUrlSource.value = urlStr
      return
    }
    query.value = copied
  } catch {
    // 读不到就当没复制过：预填是锦上添花，失败不能挡住正常搜索
  }
}

// ---- 生命周期 ----
onMounted(async () => {
  // 插件 iframe 内的 Esc 经插件桥转发（qd:plugin-esc）：iframe 抢占焦点后
  // 父级 document 收不到 keydown，这是唯一的 Esc 通路
  window.addEventListener('qd:plugin-esc', escFromPlugin)
  // 文档级 Esc 兜底（capture 阶段），确保输入框未获焦点时也能关闭面板
  document.addEventListener('keydown', onGlobalEsc, true)
  // 文档级导航兜底：焦点不在输入框时方向键/数字/Home/End/Enter 依然可用
  document.addEventListener('keydown', onGlobalKey, true)
  // 载荷取 ev?.data ?? ev：Wails 的事件回调给的是事件对象，Go 侧的 data 在 .data 里
  // （与 App.vue 各处的取法一致）。
  Events.On('palette:shown', (ev: any) => {
    loadPluginIndex()
    loadPluginNewFlags().catch(() => {})
    // 面板唤起即拉取环境运行时列表 + 服务状态，供 Ctrl+K 直控启停（独立于内联插件页，提前拉取）
    refreshEnv().catch(e => console.warn('[CmdPalette] refreshEnv:', e))
    // 核心修复：若隐藏前仍停留在内联插件页，重开时保持插件页（「临时收起」而非「主动退出」）。
    // 只有当用户点「返回」/ Esc 触发 closeInlinePlugin 清空 inlinePluginId 后，重开才回到输入框。
    if (inlinePluginId.value) {
      return
    }
    loadPaletteData().catch(e => console.warn('[CmdPalette] loadPaletteData:', e))
    query.value = ''; selectedIndex.value = 0; inlineQuicklink.value = null; inlineQuery.value = ''
    inlineCreateKind.value = null; inlineCreateTitle.value = ''
    clipboardUrlSource.value = ''
    recentExpanded.value = false
    actionMenuOpen.value = false
    previewSearching.value = false
    previewExpanded.value = false
    void prefillFromClipboard(ev?.data ?? ev)
    // 聚焦输入框：单次 rAF 偶发因窗口激活竞态而失效，改为主动多次重试 + 绑定窗口获得焦点事件兜底
    nextTick(() => {
      requestAnimationFrame(focusInput)
      setTimeout(focusInput, 60)
      setTimeout(focusInput, 180)
    })
  })
  // 窗口真正获得 OS 焦点时再补一次聚焦，规避 Show/Focus 异步激活导致的首次聚焦丢失
  window.addEventListener('focus', focusInput)
  await loadPaletteData()
  await loadPluginIndex()
})

// 仅在查询变化时重置选中（避免悬停/频次更新导致选中项跳回顶部）
watch(query, (val) => {
  if (!val.trim()) { inlineQuicklink.value = null; inlineQuery.value = '' }
  if (val.trim() !== clipboardUrlSource.value) clipboardUrlSource.value = ''
  actionMenuOpen.value = false
  selectedIndex.value = 0
  selectedSet.value = new Set()
  lastAnchor.value = -1
})

watch(inlineQuicklink, (v) => { if (v) selectedIndex.value = 0 })

onUnmounted(() => {
  closeInlinePlugin()
  // palette:shown 只有本组件监听，可以按名注销
  Events.Off('palette:shown')
  window.removeEventListener('qd:plugin-esc', escFromPlugin)
  document.removeEventListener('keydown', onGlobalEsc, true)
  document.removeEventListener('keydown', onGlobalKey, true)
  window.removeEventListener('focus', focusInput)
})
</script>

<template>
  <!-- Inline 插件模式 -->
  <div v-if="inlinePluginId" class="palette-root palette-plugin-mode" @click.self="closeInlinePlugin">
    <div class="palette-plugin-header">
      <button class="plugin-back-btn qd-btn" @click="closeInlinePlugin">
        <ChevronLeft :size="13" />
        <span>{{ t('back') }}</span>
      </button>
      <span class="plugin-title">{{ inlinePluginName }}</span>
      <div class="plugin-header-actions">
        <button class="plugin-detach-btn qd-btn" @click="detachPlugin" :title="t('pluginDetach')">
          <ExternalLink :size="13" />
        </button>
      </div>
    </div>
    <div class="palette-plugin-body">
      <PluginFrame
        :key="inlinePluginId"
        :plugin-id="inlinePluginId"
        :get-init="inlinePluginInitGetter"
        @title="inlinePluginName = $event || inlinePluginName"
      />
    </div>
  </div>

  <!-- 搜索模式 -->
  <div v-else class="palette-root" @click.self="closePalette">
    <div class="palette-searchbar">
      <Search :size="16" class="search-icon" />
      <input
        v-if="!inlineQuicklink && !inlineCreateKind"
        ref="inputRef"
        v-model="query"
        class="search-input"
        :placeholder="t('cmdPlaceholder')"
        @keydown="onKeydown"
      />
      <template v-else-if="inlineCreateKind">
        <span class="inline-prefix">
          <component :is="inlineCreateKind === 'note' ? FileText : ListChecks" :size="14" />
          <span class="inline-name">{{ t(inlineCreateKind === 'note' ? 'cmdNewNote' : 'cmdNewTodo') }}</span>
          <ChevronRight :size="12" class="inline-sep" />
        </span>
        <input
          ref="inlineCreateRef"
          v-model="inlineCreateTitle"
          class="search-input inline-input"
          :placeholder="t('cmdNewTitlePlaceholder')"
          @keydown="onKeydown"
        />
        <button class="inline-cancel" @click="cancelInlineCreate" :title="t('cancel')">
          <X :size="13" />
        </button>
      </template>
      <!-- 写 v-else-if 而不是 v-else：类型检查器能从这里窄化出 inlineQuicklink 非 null，
           否则模板里 inlineQuicklink.name 会报 TS18047。三个分支合起来仍覆盖全部状态。 -->
      <template v-else-if="inlineQuicklink">
        <span class="inline-prefix">
          <Link :size="14" />
          <span class="inline-name">{{ inlineQuicklink.name }}</span>
          <ChevronRight :size="12" class="inline-sep" />
        </span>
        <input
          ref="inlineInputRef"
          v-model="inlineQuery"
          class="search-input inline-input"
          :placeholder="t('enterQueryParam')"
          @keydown="onKeydown"
        />
        <button class="inline-cancel" @click="cancelInlineQuicklink" :title="t('cancel')">
          <X :size="13" />
        </button>
      </template>
      <button class="palette-close" @click="closePalette" :title="t('close')">
        <X :size="14" />
      </button>
    </div>

    <!-- 放大预览时藏掉列表：用 class 隐藏而不是 v-if 移除 DOM，
         否则 listRef 变 null，跟着 selectedIndex 走的那套滚动逻辑会一起失效。 -->
    <div
      ref="listRef"
      class="palette-results"
      :class="{ 'is-hidden': previewExpanded }"
      v-if="displayGroups.length > 0 && !inlineQuicklink && !inlineCreateKind"
    >
      <template v-for="(group, gIdx) in displayGroups" :key="group.type">
        <div class="group-header">
          <span class="group-title">{{ group.label }}</span>
          <!-- 展开按钮双模：检索态按组折叠/展开（统一检索层的「查看全部」），
               空输入态是「最近使用」的整体展开。阈值不同（8 / 15），状态源也不同。 -->
          <button
            v-if="group.totalCount !== undefined && group.totalCount > (searchMode ? GROUP_SHOWN : RECENT_VISIBLE)"
            class="group-expand"
            :title="groupExpanded(group) ? t('cmdRecentCollapse') : t('cmdRecentExpand')"
            @click.stop="toggleGroupExpanded(group)"
            @mousemove.stop
          >
            <ChevronUp v-if="groupExpanded(group)" :size="12" />
            <ChevronDown v-else :size="12" />
          </button>
          <span class="group-count">{{ group.totalCount ?? group.results.length }}</span>
        </div>
        <div v-key-click
          v-for="(result, iIdx) in group.results"
          :key="group.type + '-' + (result.item?.id || result.cmd?.id || result.note?.id || result.navTarget || result.createKind || result.url || result.clipboardId || (result.type === 'kb' ? result.label : '') || iIdx)"
          :class="['result-item', { active: getFlatIndex(gIdx, iIdx) === selectedIndex, selected: selectedSet.has(getFlatIndex(gIdx, iIdx)) }]"
          @click="onResultClick(gIdx, iIdx, $event)"
          @mousemove="selectResult(gIdx, iIdx)"
        >
          <span v-if="selectedSet.has(getFlatIndex(gIdx, iIdx))" class="result-check"><Check :size="14" /></span>
          <div class="result-icon">
            <img v-if="result.iconBase64" :src="result.iconBase64" class="result-app-icon" alt="" />
            <component v-else :is="result.icon" :size="15" />
          </div>
          <div class="result-body">
            <span class="result-label">{{ result.label }}</span>
            <span v-if="result.type === 'plugin' && result.pluginId && newFlags.has(result.pluginId)" class="result-new-badge">{{ t('pluginNewBadge') }}</span>
            <span class="result-desc" v-if="result.desc">{{ result.desc }}</span>
          </div>
          <div class="result-meta">
            <template v-if="result.type === 'quicklink'">
              <ArrowRight :size="12" />
            </template>
            <template v-else-if="result.type === 'quicklink-inline'">
              <span class="meta-tag"><CornerDownLeft :size="11" /> {{ result.inlineQuery }}</span>
            </template>
            <template v-else-if="result.type === 'system'">
              <span class="meta-tag">cmd</span>
            </template>
            <template v-else-if="result.type === 'note' && result.note?.name">
              <span class="meta-tag">{{ result.note.isFolder ? t('notesFolder') : t('notesDoc') }}</span>
            </template>
            <template v-else-if="result.type === 'clipboard-entry'">
              <span class="meta-tag"><CornerDownLeft :size="11" /> {{ t('actCopyValue') }}</span>
            </template>
            <template v-else-if="result.type === 'kb'">
              <span class="meta-tag">{{ t('cmdGroupKb') }}</span>
            </template>
            <template v-else-if="result.type === 'scene' || result.type === 'collection'">
              <span class="meta-tag">{{ t(result.type === 'scene' ? 'cmdGroupScenes' : 'cmdGroupCollections') }}</span>
            </template>
            <template v-else-if="result.type === 'plugin' && result.matchType">
              <span class="meta-tag">{{ matchTypeI18nKeys[result.matchType] ? t(matchTypeI18nKeys[result.matchType]) : result.matchType }}</span>
            </template>
          </div>
        </div>
      </template>
    </div>

    <div
      class="palette-preview"
      :class="{ 'is-rich': !!selectedFilePath, 'is-expanded': previewExpanded }"
      v-if="previewResult && !inlineQuicklink && !inlineCreateKind"
    >
      <div class="preview-head">
        <span class="preview-title">{{ previewResult.title }}</span>
        <span class="preview-subtitle" v-if="previewResult.subtitle">{{ previewResult.subtitle }}</span>
      </div>
      <FilePreviewPane
        v-if="selectedFilePath"
        v-model:searching="previewSearching"
        v-model:expanded="previewExpanded"
        class="preview-rich-body"
        :path="selectedFilePath"
      />
      <div v-else class="preview-body">
        <div v-for="(line, i) in previewLines" :key="i" class="preview-line">{{ line }}</div>
      </div>
    </div>

    <!-- 冷启动首次打开时数据还在异步拉取，先给加载占位，不要闪「没有找到任何结果」。 -->
    <div
      v-if="loading && displayGroups.length === 0 && !inlineQuicklink && !inlineCreateKind"
      class="palette-empty palette-loading"
    >
      <Search :size="20" class="empty-icon" />
      <p class="empty-title">{{ t('loading') }}</p>
    </div>
    <div v-else-if="displayGroups.length === 0 && !inlineQuicklink && !inlineCreateKind" class="palette-empty">
      <Search :size="20" class="empty-icon" />
      <p class="empty-title">{{ t('cmdEmptyTitle') }}</p>
      <p class="empty-desc">{{ t('cmdEmptyDesc') }}</p>
    </div>

    <!-- Ctrl+K 二级动作菜单 -->
    <div v-if="actionMenuOpen" class="action-backdrop" @click="closeActionMenu()">
      <div v-key-click class="action-menu" @click.stop>
        <div class="action-menu-head">
          <span class="action-menu-target">{{ actionTarget?.label }}</span>
        </div>
        <div class="action-menu-list">
          <button
            v-for="(a, i) in contextActions"
            :key="a.id"
            :class="['action-menu-item', { active: i === actionMenuIndex, danger: a.danger }]"
            @click="runAction(a)"
            @mousemove="actionMenuIndex = i"
          >
            <span class="action-menu-index" v-if="i < 9">{{ i + 1 }}</span>
            <component :is="a.icon" :size="14" class="action-menu-icon" />
            <span class="action-menu-label">{{ a.label }}</span>
            <CornerDownLeft v-if="i === actionMenuIndex" :size="11" class="action-menu-enter" />
          </button>
        </div>
      </div>
    </div>

    <div class="palette-footer" v-if="!inlineQuicklink && !inlineCreateKind">
      <div class="footer-hint">
        <kbd><ChevronUp :size="11" /></kbd>
        <kbd><ChevronDown :size="11" /></kbd>
        <kbd>Tab</kbd>
        <span>{{ t('cmdNavigate') }}</span>
      </div>
      <div class="footer-hint">
        <kbd><CornerDownLeft :size="11" /></kbd>
        <span>{{ t('cmdExecute') }}</span>
      </div>
      <div class="footer-hint" v-if="contextActions.length > 0">
        <kbd>Ctrl</kbd><kbd>Enter</kbd>
        <span>{{ t('cmdActions') }}</span>
      </div>
      <!-- 预览区的两个隐藏能力（点文件夹进入、放大）在界面上都只有一个小图标，
           不在这里说一句基本没人会发现。 -->
      <div class="footer-hint" v-if="selectedFilePath">
        <component :is="previewIsDir ? FolderOpen : Maximize2" :size="11" />
        <span>{{ previewIsDir ? t('previewHintFolder') : t('previewHintExpand') }}</span>
      </div>
      <div class="footer-hint">
        <kbd>Esc</kbd>
        <span>{{ t('close') }}</span>
      </div>
    </div>
  </div>

  <!-- 快捷键备忘单：就地弹窗（系统命令 cheatsheet 触发），关掉后回到搜索 -->
  <CheatSheetModal
    :visible="showCheatSheet"
    @close="showCheatSheet = false"
    @open-settings="openSettingsPage"
  />
</template>

<style scoped>
.palette-root {
  position: relative;
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  background: var(--color-bg-primary);
  overflow: hidden;
}

.palette-searchbar {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-6) var(--space-7);
  border-bottom: 1px solid var(--color-border);
  flex-shrink: 0;
  transition: border-color var(--transition-fast);
}

/* 全局规则统一后所有输入框聚焦都不再发光环；这里再显式声明一次：
   命令面板搜索框是 border:none / outline:none 的无边框设计，聚焦时连 1px
   描边都不该出现，只让底部分隔线深浅各变化一档。输入框是面板里唯一焦点，
   闪烁的光标已经足够说明「可以输入了」。 */
.palette-searchbar:focus-within { border-bottom-color: var(--color-border-light); }

.search-icon { color: var(--color-text-muted); flex-shrink: 0; }

.search-input {
  flex: 1;
  background: none;
  border: none;
  outline: none;
  color: var(--color-text-primary);
  font-size: var(--text-lg);
  font-family: inherit;
  font-weight: 450;
  letter-spacing: 0.01em;
  min-width: 0;
}
.search-input::placeholder { color: var(--color-text-muted); }
/* 组件 scoped 选择器优先级高于全局规则：保证以后全局样式调整也不会让这个
   无边框输入框重新长出描边或光环。border-color 一并归零，免得后来给它加
   边框时又冒出亮蓝色。 */
.search-input:focus-visible {
  outline: none;
  border-color: transparent;
  box-shadow: none;
}

.inline-prefix {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  color: var(--color-accent-ink);
  font-size: var(--text-md);
  font-weight: 500;
  flex-shrink: 0;
}
.inline-name { color: var(--color-accent-ink); }
.inline-sep { color: var(--color-text-muted); }
.inline-input { font-size: var(--text-base); }
.inline-cancel {
  display: flex; align-items: center; justify-content: center;
  width: 24px; height: 24px; border: none; border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary); color: var(--color-text-muted);
  cursor: pointer; flex-shrink: 0;
  transition: background 0.12s, color 0.12s;
}
.inline-cancel:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }

.palette-results {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--space-2) var(--space-4);
  align-content: start;
  flex: 1;
  overflow-y: auto;
  padding: var(--space-3) var(--space-4) 10px;
}

.group-header {
  grid-column: 1 / -1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  font-size: var(--text-caption);
  font-weight: 600;
  color: var(--color-text-caption);
  
  letter-spacing: 0.09em;
  padding: 14px var(--space-5) var(--space-3);
  user-select: none;
}
.group-header:not(:first-of-type) {
  border-top: 1px solid var(--color-border);
  margin-top: var(--space-2);
}
.group-title { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.group-expand {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border: none;
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--color-text-muted);
  cursor: pointer;
  transition: background 150ms ease, color 150ms ease;
}
.group-expand:hover { background: var(--color-bg-tertiary); color: var(--color-text-primary); }
.group-count {
  flex-shrink: 0;
  font-size: var(--text-2xs);
  font-weight: 500;
  letter-spacing: 0;
  color: var(--color-text-muted);
  background: var(--color-bg-tertiary);
  padding: 1px 7px;
  border-radius: var(--radius-full);
}

.result-item {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-lg);
  cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast);
}
.result-item:hover { background: var(--color-bg-hover); }
.result-item.active { background: var(--color-select-bg); }
.result-item.active::before {
  content: '';
  position: absolute;
  left: 3px;
  top: 50%;
  transform: translateY(-50%);
  width: 3px;
  height: 56%;
  border-radius: 0 var(--radius-2xs) var(--radius-2xs) 0;
  background: var(--color-accent);
}

.result-icon {
  width: 30px; height: 30px; border-radius: var(--radius-sm);
  background: var(--color-bg-tertiary);
  display: flex; align-items: center; justify-content: center;
  color: var(--color-text-secondary); flex-shrink: 0;
  transition: color var(--transition-fast), background var(--transition-fast);
}
.result-item:hover .result-icon { color: var(--color-text-primary); }
.result-item.active .result-icon { color: var(--color-accent-ink); background: var(--color-select-bg); }

.result-app-icon { width: 20px; height: 20px; object-fit: contain; border-radius: var(--radius-xs); }

.result-body { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--space-1); }

.result-label {
  font-size: var(--text-base); font-weight: 500; color: var(--color-text-primary);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; letter-spacing: 0.01em;
}

/* 「新」角标：内联在结果标签后 */
.result-new-badge {
  flex-shrink: 0;
  font-size: var(--text-2xs); line-height: 14px; font-weight: 600;
  padding: 0 5px; border-radius: var(--radius-sm);
  background: var(--color-accent); color: var(--color-accent-text);
  letter-spacing: 0.5px; align-self: center;
}

.result-desc {
  font-size: var(--text-sm); color: var(--color-text-muted);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis; letter-spacing: 0.01em;
}

.result-meta { color: var(--color-text-muted); flex-shrink: 0; display: flex; align-items: center; gap: var(--space-2); }
.result-item.active .result-meta { color: var(--color-text-secondary); }

.meta-tag {
  font-size: var(--text-caption);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  padding: var(--space-1) 7px;
  border-radius: var(--radius-full);
  color: var(--color-text-caption);
  letter-spacing: 0.02em;
  white-space: nowrap;
}
.result-item.active .meta-tag { background: var(--color-bg-hover); border-color: var(--color-accent-border); color: var(--color-text-secondary); }

.palette-empty {
  flex: 1; display: flex; flex-direction: column; align-items: center;
  justify-content: center; gap: var(--space-4); padding: var(--space-9);
}
/* 空态图标：44 方底 + 细边，与各页空状态同一套语汇（浮层里也一样） */
.empty-icon {
  width: 44px;
  height: 44px;
  box-sizing: border-box;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--color-text-muted);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  box-shadow: inset 0 1px 0 var(--color-hairline);
  margin-bottom: var(--space-3);
}
.empty-title { font-size: var(--text-base); font-weight: 500; color: var(--color-text-secondary); margin: 0; }
.empty-desc { font-size: var(--text-sm); color: var(--color-text-muted); margin: 0; text-align: center; max-width: 360px; line-height: 1.5; }
/* 加载占位：图标轻微呼吸，明确「还在取数据」而不是「没有结果」。 */
.palette-loading .empty-icon { animation: palette-loading-pulse 1.2s ease-in-out infinite; }
@keyframes palette-loading-pulse {
  0%, 100% { opacity: 0.45; }
  50% { opacity: 1; }
}

.palette-footer {
  display: flex; align-items: center; gap: var(--space-7);
  padding: var(--space-4) var(--space-7); border-top: 1px solid var(--color-border); flex-shrink: 0;
}
.footer-hint { display: flex; align-items: center; gap: var(--space-2); font-size: var(--text-caption); color: var(--color-text-caption); }
.footer-hint kbd {
  display: flex; align-items: center; justify-content: center;
  min-width: 18px; height: 18px; padding: 0 var(--space-2); border-radius: var(--radius-xs);
  background: var(--color-bg-tertiary); color: var(--color-text-secondary);
  font-size: var(--text-2xs); font-family: var(--font-mono); font-weight: 500;
}

/* 勾选态（Ctrl 多选）与选中态（键盘焦点）必须视觉可分：
   active 保留淡底 + 竖条，selected 只由 result-check 表达，不铺底色、不画竖条。 */
.result-check {
  display: flex; align-items: center; justify-content: center;
  width: 18px; height: 18px; border-radius: var(--radius-sm); background: var(--color-accent); color: var(--color-accent-text); flex-shrink: 0;
}

.palette-close {
  display: flex; align-items: center; justify-content: center;
  width: 24px; height: 24px; margin-left: var(--space-1); flex-shrink: 0;
  border: none; background: transparent; border-radius: var(--radius-sm);
  color: var(--color-text-muted); cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast);
}
.palette-close:hover { background: var(--color-bg-active); color: var(--color-text-primary); }

.palette-preview {
  flex-shrink: 0; max-height: 170px; overflow-y: auto;
  padding: var(--space-4) var(--space-6); border-top: 1px solid var(--color-border); background: var(--color-bg-secondary);
}
/* 文件预览要高一些才看得清内容（图片/PDF/代码），滚动交给内层各区块自己管，
   否则整个预览区被一条滚动条拖住，头部信息会跟着划走。 */
.palette-preview.is-rich {
  height: 262px; max-height: 55vh; overflow: hidden;
  /* 允许收缩：窗口高度不够时优先保住结果列表，预览最多退到 140px，
     否则禁用收缩的预览区会把列表压没，用户连按方向键都看不到选中哪条。 */
  flex-shrink: 1; min-height: 140px;
  display: flex; flex-direction: column; gap: var(--space-2);
}
/* 放大态：列表已隐藏，预览吃掉全部剩余高度。
   height/min-height/max-height 三个都要显式覆盖，否则会被上面的 262px、
   140px 下限和 55vh 上限按回原样 —— 那正是这次要治的问题。 */
.palette-preview.is-rich.is-expanded {
  height: auto;
  max-height: none;
  min-height: 0;
  flex: 1 1 auto;
}
.palette-results.is-hidden { display: none; }
/* 预览体吃掉标题行剩下的高度；不给 min-height: 0 的话，内部滚动区会被
   flex 的最小内容尺寸顶出去，长文件把面板撑破。 */
.palette-preview.is-rich .preview-rich-body { flex: 1; min-height: 0; }
.preview-head { display: flex; align-items: baseline; gap: var(--space-4); margin-bottom: var(--space-2); }
.preview-title { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.preview-subtitle { font-size: var(--text-caption); color: var(--color-text-caption); flex-shrink: 0; }
.preview-body { display: flex; flex-direction: column; gap: var(--space-1); }
.preview-line { font-size: var(--text-sm); color: var(--color-text-secondary); font-family: var(--font-mono); white-space: pre-wrap; word-break: break-all; line-height: 1.45; }

.palette-results::-webkit-scrollbar { width: 5px; }
.palette-results::-webkit-scrollbar-track { background: transparent; }
.palette-results::-webkit-scrollbar-thumb { background: var(--color-scrollbar-thumb); border-radius: var(--radius-xs); }
.palette-results::-webkit-scrollbar-thumb:hover { background: var(--color-scrollbar-hover); }

/* ---- Ctrl+K 二级动作菜单 ---- */
.action-backdrop {
  position: absolute;
  inset: 0;
  z-index: var(--z-dropdown);
  display: flex;
  align-items: flex-end;
  justify-content: flex-end;
  padding: 0 var(--space-5) var(--space-10);
  background: var(--color-bg-overlay);
  backdrop-filter: blur(1.5px);
}

.action-menu {
  width: 268px;
  max-height: 74%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  background: var(--color-popover-bg);
  box-shadow: 0 12px 34px var(--color-bg-overlay);
  animation: action-menu-in 0.12s ease-out;
}

@keyframes action-menu-in {
  from { opacity: 0; transform: translateY(6px) scale(0.985); }
  to { opacity: 1; transform: translateY(0) scale(1); }
}

.action-menu-head {
  flex-shrink: 0;
  padding: var(--space-4) var(--space-5) var(--space-3);
  border-bottom: 1px solid var(--color-border);
}
.action-menu-target {
  display: block;
  font-size: var(--text-caption);
  font-weight: 600;
  letter-spacing: 0.06em;
  
  color: var(--color-text-caption);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.action-menu-list {
  flex: 1;
  overflow-y: auto;
  padding: var(--space-2);
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.action-menu-list::-webkit-scrollbar { width: 5px; }
.action-menu-list::-webkit-scrollbar-track { background: transparent; }
.action-menu-list::-webkit-scrollbar-thumb { background: var(--color-scrollbar-thumb); border-radius: var(--radius-xs); }

.action-menu-item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4);
  border: none;
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--color-text-secondary);
  font-size: var(--text-md);
  font-family: inherit;
  font-weight: 450;
  text-align: left;
  cursor: pointer;
  transition: background var(--transition-fast), color var(--transition-fast);
}
.action-menu-item:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.action-menu-item.active { background: var(--color-select-bg); color: var(--color-text-primary); }
.action-menu-item.danger { color: var(--color-danger-ink); }
.action-menu-item.danger.active,
.action-menu-item.danger:hover { background: var(--color-danger-bg); color: var(--color-danger-ink); }

.action-menu-icon { flex-shrink: 0; opacity: 0.85; }
.action-menu-index {
  flex-shrink: 0; min-width: 14px; text-align: center;
  font-size: var(--text-2xs); line-height: 14px; font-weight: 600;
  color: var(--color-text-muted);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-xs); padding: 0 3px; opacity: 0.8;
}
.action-menu-label { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.action-menu-enter { flex-shrink: 0; opacity: 0.5; }

.palette-plugin-mode { background: var(--color-bg-primary); }

/* 插件子页头：二级面板头，与 panels.css 的 .qd-panel-header 同高（38px）。
   拖拽一律用 Wails v3 的 --wails-draggable：-webkit-app-region 在本程序未开启
   NonClientRegionSupport 时不生效，还会吞掉 mousedown 让整扇窗口拖不动。
   分隔线用 border-bottom，不用 inset shadow（底色压深后几乎看不见）。 */
.palette-plugin-header {
  display: flex; align-items: center; gap: var(--space-3); height: 38px; flex-shrink: 0;
  padding: 0 var(--space-5); background: var(--color-bg-secondary);
  border-bottom: 1px solid var(--color-border);
  --wails-draggable: drag; user-select: none;
}

.plugin-back-btn {
  display: flex; align-items: center; gap: var(--space-1); height: 28px; padding: 0 var(--space-3);
  border: none; border-radius: var(--radius-sm); background: transparent; color: var(--color-text-muted);
  font-size: var(--text-sm); font-weight: 500; font-family: inherit; cursor: pointer;
  --wails-draggable: no-drag;
  transition: background var(--transition-fast), color var(--transition-fast);
}
.plugin-back-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }
.plugin-back-btn:active { background: var(--color-bg-active); }
.plugin-back-btn svg { width: 15px; height: 15px; }

.plugin-title {
  flex: 1; font-size: var(--text-sm); font-weight: 500; color: var(--color-text-muted);
  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;
  text-align: center; letter-spacing: 0.02em;
}

.plugin-header-actions { display: flex; align-items: center; gap: var(--space-1); flex-shrink: 0; }

.plugin-detach-btn {
  display: flex; align-items: center; justify-content: center;
  width: 28px; height: 28px; border: none; border-radius: var(--radius-sm);
  background: transparent; color: var(--color-text-muted); cursor: pointer;
  --wails-draggable: no-drag;
  transition: background 0.12s, color 0.12s;
}
.plugin-detach-btn:hover { background: var(--color-bg-hover); color: var(--color-accent-ink); }
.plugin-detach-btn:active { background: var(--color-bg-active); }

.palette-plugin-body { flex: 1; display: flex; overflow: hidden; }

.palette-plugin-status {
  flex: 1; display: flex; align-items: center; justify-content: center;
  font-size: var(--text-md); color: var(--color-text-muted); user-select: none;
}
.palette-plugin-error { color: var(--color-danger-ink); padding: 0 var(--space-8); text-align: center; line-height: 1.6; }

.palette-plugin-iframe { flex: 1; width: 100%; height: 100%; border: none; background: var(--color-bg-primary); }
</style>
