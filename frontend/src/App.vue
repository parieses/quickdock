<script lang="ts" setup>
import { eventData } from './utils/eventData'
import { computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, provide, ref, watch } from 'vue';
import { Events } from '@wailsio/runtime';
import { useI18n } from 'vue-i18n'
import { useWorkspaceStore } from './stores/workspace';
import { useToast } from './composables/useToast';
import { GetValue, SetValue, ApplyTheme, GetWindowBackdrop, LockStatus, ConsumeDeepLink } from '../bindings/quickdock/services/appservice'
import {
  OpenDSHWindow,
  DetectNodeEnv,
  SetupDSH,
} from '../bindings/quickdock/services/dsh/dshservice';
import { OpenSshWindow } from '../bindings/quickdock/services/sshx/sshservice'
import { i18n } from './i18n';
import { unwrap } from './utils/api';
import { logErr } from './utils/logger';
import { getErrorMessage } from './utils/error';
import { installExternalLinkGuard } from './utils/externalLinks';
import { navigate, navigateTo, pendingAskText, pendingOpenNoteId, pendingOpenScriptId, pendingOpenTodoId, setNavigator } from './composables/bridge';
import Sidebar from './components/Sidebar.vue';
import ModuleOffNotice from './components/ModuleOffNotice.vue';
import Toast from './components/Toast.vue';
import QdSaveAsMenu from './components/QdSaveAsMenu.vue';
import ConfirmDialog from './components/ConfirmDialog.vue';
// 密码索取弹层：与 ConfirmDialog 同款「全局唯一实例 + 幂等挂载」。
// 挂在这里而不是各页面，是因为调用方遍布全应用（SSH 连接、Git 推送、设置页……），
// 每个页面各挂一份会出现两层输入框同时弹出。
import CredentialPrompt from './components/CredentialPrompt.vue';
// 启动锁层：静态 import 而非 defineAsyncComponent —— 它必须在首帧之后立刻可用，
// 懒加载会留出一段「内容已经可见、锁层还没到」的空窗。组件本身只有几十行。
import LockScreen from './components/LockScreen.vue';
import LockedNotice from './components/LockedNotice.vue';
// 懒加载失败的兜底面板：SshPage 是 App 里唯一自带重试的异步组件，
// 重试仍失败时必须能画出「加载失败 + 重试」，否则 SSH 窗口就是一块永久白屏。
import PageLoadError from './components/PageLoadError.vue';
// 页面注册表：主窗口内容页与侧边栏导航项的单一数据源（替代 currentPage 手动 switch）
import { findContentPage, findNavEntry, KEEP_ALIVE_PAGES, PAGE_REDIRECTS, retryChunkLoad, type PageContext } from './pages/registry'
import { useNavPrefs } from './composables/useNavPrefs'
import { useAiVoice } from './composables/useAiVoice'

import { writeStored } from './utils/storage'
// 异步加载的页面级组件（仅在主窗口中用，减少独立窗口的加载体积）
const SettingsModal = defineAsyncComponent(() => import('./components/SettingsModal.vue'))
// NotePanel（含 CodeMirror 编辑器内核）只在 #/note 独立窗口分支渲染，主窗口从不显示。
// 必须动态 import：静态引用会把 CodeMirror 全链路（约 300KB）无条件编进主 chunk，
// 主窗口首屏白付这笔下载与解析。与下方 ClipboardPanel 同因同解。
const NotePanel = defineAsyncComponent(() => import('./components/NotePanel.vue'))
// 主窗口内容页（含工作空间复合页 WorkspacePage）的异步组件与导航信息已收敛到
// pages/registry，由注册表驱动渲染，替代手工 v-if 切换链。
const CommandPalette = defineAsyncComponent(() => import('./components/CommandPalette.vue'))
// 主窗口内容页（notes/plugins/todo/schedule/monitor/ai/environments/clipboard）的
// 异步组件与导航信息已收敛到 pages/registry，由注册表驱动渲染，替代手工 v-if 切换链。
const PluginPage = defineAsyncComponent(() => import('./components/PluginPage.vue'))
const WindowManager = defineAsyncComponent(() => import('./components/WindowManager.vue'))
const UpdatePrompt = defineAsyncComponent(() => import('./components/UpdatePrompt.vue'))
// 30 秒上手弹框：只有首启 / 设置里主动重看时才加载，不进主 chunk。
const QuickStartDialog = defineAsyncComponent(() => import('./components/QuickStartDialog.vue'))
// SSH 终端窗口专用页：只在该独立窗口内加载，不进主窗口体积。
//
// dev 期 Vite 重跑 optimizeDeps 会换掉依赖的 ?v= 哈希，已经加载完的模块图再去拉
// 这个懒加载 chunk 就会吃到 504（Outdated Optimize Dep）。defineAsyncComponent 没配
// errorComponent 时渲染结果是一片空白，表现就是「SSH 窗口打开全白」。
// 先就地重试：比整页 location.reload() 温和得多——SSH 窗口是 Hide/Show 保活的，
// 刷新会清空 xterm 屏幕而 Go 侧会话还活着。
// 退避窗口按「一次全量预构建的实测耗时」定：本机 46 个依赖约 4 秒（见 2026-11-15 日志），
// 原来 3 次 × 300ms 只有 1.8 秒，正好卡在预构建没完成就放弃 —— 于是明明等一会儿就能好，
// 却每次都判死刑。阈值与注册表的 lazy() 共用 retryChunkLoad（约 8 秒）。
// 连试几次仍失败就 fail()，交给 main.ts 的 stale-dep 自愈做整页重载兜底；
// 自愈配额用尽（15 秒内已刷过 2 次）时它只记日志不再刷新 —— 那就退到 errorComponent，
// 至少让用户看到「加载失败」和一个重试按钮，而不是对着白屏怀疑功能坏了。
const SshPage = defineAsyncComponent({
  loader: () => import('./components/SshPage.vue'),
  errorComponent: PageLoadError,
  onError: retryChunkLoad,
})
// 剪贴板面板：独立剪贴板窗口（#/clipboard）与主窗口内容页共用它。
// 这里必须也是动态 import，不能静态 import —— 静态引用会把它无条件编进主 chunk，
// 于是 ① pages/registry 里的动态 import 拆不出独立 chunk（Vite 报 INEFFECTIVE_DYNAMIC_IMPORT），
// ② 笔记窗口、命令面板窗口、窗口管理浮窗也各自白载一份剪贴板面板代码。
// 两处用的是同一个 import specifier，Rollup 会把它们合并成同一个 chunk，不会重复打包。
const ClipboardPanel = defineAsyncComponent(() => import('./components/ClipboardPanel.vue'))
// 内置编辑器窗口专用页：只在 #/editor 独立窗口里加载。同 SshPage 一样配重试，
// 因为它是「打开文件」的唯一落点，白屏时用户没有任何别的入口可以绕。
const EditorPage = defineAsyncComponent({
  loader: () => import('./components/editor/EditorPage.vue'),
  errorComponent: PageLoadError,
  onError: retryChunkLoad,
})

document.title = i18n.global.t('appName');
watch(() => i18n.global.locale.value, () => {
  document.title = i18n.global.t('appName');
});

const store = useWorkspaceStore();
const { t } = useI18n()
const aiVoice = useAiVoice()
const { items, remove, error, success, confirm, confirmItems, resolveConfirm } = useToast();
const showSettings = ref(false);
const settingsPage = ref<string | undefined>(undefined);
// 首启 30 秒上手。标记写 localStorage：它只管「这一台这个浏览器看过没有」，
// 与用户偏好（导航预设）分开——后者在 useNavPrefs 里，是可改的产品设置。
const QUICK_START_KEY = 'qd_quickstart_done'
const showQuickStart = ref(false)
function closeQuickStart() {
  showQuickStart.value = false
  try { localStorage.setItem(QUICK_START_KEY, '1') } catch (e) { logErr('App', e) }
}
// ---- 启动锁 ----
// 唯一真相源在 Go（internal/lock），这里只是它的投影。主窗口与 5 个浮窗
// 共用本 SPA（index.html + hash 路由），所以锁层只写在模板最外层一处，
// 就同时锁住了所有窗口——这也是热键回调不需要逐个加锁判断的原因。
// 初值读 URL 上的 locked=1：Go 侧建窗时若已锁定会带上（见 windows.go lockAwareURL），
// 让浮窗首帧就是锁层——否则剪贴板浮窗会先闪一帧历史列表，等于没锁。
// 之后以 LockStatus 与实际事件为准。
const locked = ref(new URLSearchParams(window.location.search).get('locked') === '1');

// releaseBootMask 撤掉 index.html 里的启动遮罩。
// 遮罩挡的是「Vue 挂载前」那几帧：主窗口建窗时 DB 还没打开、不可能知道锁没锁，
// 所以第一帧一律先铺遮罩，拿到真实状态后要么淡出（未锁）要么被锁层接住（已锁）。
function releaseBootMask() {
  const mask = document.getElementById('qd-boot-mask')
  if (!mask) return
  mask.classList.add('qd-boot-mask-out')
  window.setTimeout(() => mask.remove(), 180)
}

// syncLockState 向后端校准锁状态。晚一步就会先闪一帧解锁界面，故由 onMounted 最先发起。
// 末次校准时间用于 show 校准的节流（见 syncLockOnShow）。
let lastLockSyncAt = 0
async function syncLockState() {
  lastLockSyncAt = Date.now()
  try {
    const st = unwrap<{ locked?: boolean }>(await LockStatus())
    locked.value = !!st?.locked
  } catch (e) {
    logErr('App.lockStatus', e)
    // 查不到时按「未锁」处理：误锁一个没设密码的用户比漏锁更糟（后者至少后台还在）
  } finally {
    releaseBootMask()
  }
}

// 窗口重新获焦 / 从隐藏恢复时，用真相源再校准一次。
//
// 浮窗是 Hide/Show 保活的：隐藏期间收到的 lock:changed 可能只改了 JS 状态、
// 来得及保存但没来得及重合成，显示出来的一瞬仍是旧帧（锁层）。启动遮罩能兜住
// 「首次加载」那一种，这一条兜「已经加载过、只是被藏起来过」那一种。
// 400ms 节流：切焦点很频繁，没必要每次都问。
function syncLockOnShow() {
  if (Date.now() - lastLockSyncAt < 400) return
  void syncLockState()
}
// 后台自动更新提示弹窗状态
const updatePromptVisible = ref(false);
const updatePromptData = ref<{ version: string; currentVersion: string; releaseNotes: string } | null>(null);
const updatePromptHandled = new Set<string>();
// 环境管理定位区块：侧边栏点击 harness 时，让 EnvironmentPage 自动选中 harness 区块
const envInitialSection = ref<string | undefined>(undefined);
// 阅读页落哪个 tab（'feed' = 订阅）：由 setPage 按 registry 的重定向表写入。
// 与 envInitialSection 同一个套路——注册表只透传，不解析页内有哪些 tab。
const readingTab = ref<string | undefined>(undefined);

// 页面路由：默认落在总览（待办/健康/环境/端口一屏可见），
// 工作空间从侧栏第二项进入——「今天要处理什么」比「打开哪个项目」更靠前。
const currentPage = ref('dashboard')
// 打开设置模态框（供 AIPage 等注册页经注册表事件回调复用，替代模板内联箭头）
function openSettings(page?: string) {
  settingsPage.value = page
  showSettings.value = true
}
// 页面注册表运行期上下文：内容页拿它算动态 props/events，非内容页入口（ssh/dsh）
// 拿它执行 activate。注册表只依赖这个接口，不依赖 App 内部实现。
// openDSH / openSsh 是函数声明（提升），此处引用安全；真正调用发生在用户点击之后。
const pageContext: PageContext = {
  envInitialSection,
  readingTab,
  openSettings,
  openDsh: () => openDSH(),
  openSsh: () => openSsh(),
}
const currentContentPage = computed(() => findContentPage(currentPage.value))

// 导航分发：条目自己声明点击行为 —— 有 activate 就执行它（唤起独立窗口），否则切页。
// 这里刻意不认识 dsh / ssh：之前它们是两条 if 分支，等于把「哪些 id 不是内容页」
// 这份知识同时写在注册表和 App 里，加一个窗口入口就要改两处。
function setPage(page: string) {
  // 先过旧 id 重定向表：页面被并走之后（如 feed → 书签页的订阅 tab），深链、
  // 命令面板的历史项、用户的肌肉记忆都还会送老 id 过来。不翻译的话
  // findContentPage 找不到条目，内容区渲染 undefined，整块空白。
  const redirect = PAGE_REDIRECTS[page];
  // 每次切页都重设页内分段，不留上回的值：否则用深链到过「订阅」之后，
  // 再从侧栏点书签也会落在订阅上，看起来像「书签打不开了」。
  readingTab.value = redirect?.tab;
  if (redirect) page = redirect.page;
  const entry = findNavEntry(page);
  if (entry?.activate) {
    void entry.activate(pageContext);
    return;
  }
  currentPage.value = page;
}

// 注册跨页面导航器（笔记/剪贴板等独立视图 → 侧边栏页面），供 bridge 使用。
// 走 setNavigator 而非直接赋值：bridge 那边会在导航器缺失时排队，注册时补发，
// 于是「事件早于 App setup 到达」不再是一种需要靠执行顺序兜住的情况。
// 内部走 setPage 而不是直接改 currentPage：总览卡片的「常驻服务」里 DSH 那一行
// 的目标页 id 是 dsh（注册表里靠 activate 唤起窗口，没有 component），
// 直接赋值会让内容区变成空白页。setPage 才有那层 activate 分发。
setNavigator((page: string) => {
  if (window.location.hash) window.location.hash = ''
  setPage(page)
})

// 工作空间的四档状态（引导 / 无场景 / 无集合 / 三栏）已随布局一起搬到
// components/WorkspacePage.vue —— 它们与布局强相关，留在 App 只会让内容区
// 恢复成「注册页 + 一支特例分支」两套写法。

// 从侧边栏点 DeepSeek：先探测环境——缺 node/dsh 自动安装并打开设置页展示进度；已就绪直接开原生窗口
interface EnvProbe { nodeFound?: boolean; dshInstalled?: boolean }
const dshOpening = ref(false)
const sshOpening = ref(false)
// 本会话内已确认 node+dsh 就绪后不再重复探测：DetectNodeEnv() 每次会 spawn node/npx 子进程
// 测版本（~1s），dsh 已装好的情况下纯属浪费。后端 Start() 仍会兜底检查入口存在。
const dshEnvReady = ref(false)
async function openDSH() {
  if (dshOpening.value) return // 防连点：首启可能耗时数秒，避免开多个窗口
  dshOpening.value = true
  try {
    if (!dshEnvReady.value) {
      const st = unwrap<EnvProbe | null>(await DetectNodeEnv())
      if (!st?.nodeFound || !st.dshInstalled) {
        // 新电脑：node+dsh 一起自动装；装了 node 没装 dsh：只补 dsh
        // harness 安装配置已迁入「环境管理」，这里直接打开环境管理的 harness 区块展示进度
        currentPage.value = 'environments'
        // 先复位再置位，确保重复点击侧栏 harness 时 EnvironmentPage 的 watch 能再次触发定位
        envInitialSection.value = undefined
        await nextTick()
        envInitialSection.value = 'harness'
        success(t('dshSettingUp'))
        await new Promise(r => setTimeout(r, 150)) // 等环境管理 harness 区块挂载并订阅进度事件
        // 注册监听（done/error 后用返回的 off 自行移除，防泄漏）。
        // 注意：不要用 Events.Off('quickdock:dsh:progress') 全局移除——
        // SettingsDSH 页也注册了同事件监听，全局 Off 会一并杀掉它导致 harness 安装进度丢失。
        const off = Events.On('quickdock:dsh:progress', async (payload) => {
          const p = (payload?.data ?? payload) as { stage: string; message?: string }
          if (p?.stage === 'done') {
            off()
            dshEnvReady.value = true
            success(t('dshLaunching'))
            try {
              unwrap(await OpenDSHWindow())
            } catch (e) {
              error(getErrorMessage(e))
            }
          } else if (p?.stage === 'error') {
            off()
            error(p.message || t('dshError'))
          }
        })
        unwrap(await SetupDSH())
        return
      }
      dshEnvReady.value = true
    }
    success(t('dshLaunching'))
    unwrap(await OpenDSHWindow())
  } catch (e) {
    dshEnvReady.value = false // 环境可能已变化（如 dsh 被卸载），下次点击重新探测
    error(getErrorMessage(e))
    // 出错时同样回退到环境管理的 harness 区块，让用户手动重试
    currentPage.value = 'environments'
    envInitialSection.value = undefined
    await nextTick()
    envInitialSection.value = 'harness'
  } finally {
    dshOpening.value = false
  }
}

provide('toast', { error, success, confirm });

// 全局外链拦截：AI 回答 / markdown 预览里的 <a href> 由 v-html 直接注入 DOM，
// 不经过任何组件，只有 document 级委托才拦得住（否则点击会把整个界面导航走、没法返回）。
// 装在 App.vue 是因为主窗口与剪贴板 / 笔记 / SSH 等独立窗口都挂载它，一处覆盖全部。
// 细节与选型理由见 utils/externalLinks.ts。
installExternalLinkGuard((_url, e) => error(getErrorMessage(e)));

// 侧栏「SSH 终端」：唤起独立窗口（窗口由 Go 侧懒创建；已存在就 Show+Focus 复用）。
// 首次点击时 Go 侧要新建 Wails 窗口 + 加载 WebView，耗时数百毫秒到一两秒，期间主窗口没有任何反馈；
// 复用已有窗口则是瞬时的。这里用 sshOpening 标记「唤起中」，让侧栏 SSH 项转圈 + 文案变「正在打开」，
// 等 OpenSshWindow() 返回（窗口已创建并 Show）再清除——正好盖住「点击→窗口出现」的空窗期。
async function openSsh() {
  if (sshOpening.value) return // 防连点：首启可能耗时，避免重复唤起
  sshOpening.value = true
  try {
    unwrap(await OpenSshWindow())
  } catch (e) {
    error(getErrorMessage(e))
  } finally {
    sshOpening.value = false
  }
}

// ---- 窗口类型检测 ----
// 使用 ref 来使 hash 变化可响应
const hashRef = ref(window.location.hash)
window.addEventListener('hashchange', () => {
  hashRef.value = window.location.hash
})

// 主窗口：不带 hash。锁定态只有它渲染可输入的锁层，浮窗只显示只读提示（见模板）。
const isMainWindow = computed(() => hashRef.value === '')
const isClipboardWindow = computed(() => hashRef.value === '#/clipboard')
const isNoteWindow = computed(() => hashRef.value === '#/note')
const isWinmgrWindow = computed(() => hashRef.value === '#/window-manager')
const isPaletteWindow = computed(() => hashRef.value === '#/command-palette')
// SSH 终端独立窗口（#/ssh）：与其它独立窗口不同，它有边框、可缩放、失焦不隐藏，
// 见 windows.go 的 initSshWindow。
const isSshWindow = computed(() => hashRef.value === '#/ssh')
const isEditorWindow = computed(() => hashRef.value === '#/editor')
const isPluginWindow = computed(() => {
  return hashRef.value.startsWith('#/plugin')
})
const pluginWindowId = computed(() => {
  const m = hashRef.value.match(/^#\/plugin\/([^?]+)/)
  return m ? m[1] : null
})
type Theme = 'dark' | 'light' | 'system'
const currentTheme = ref<Theme>('system')
const prefersDark = window.matchMedia('(prefers-color-scheme: dark)')

function applyTheme(theme: Theme) {
  const isDark = theme === 'dark' || (theme === 'system' && prefersDark.matches)
  document.documentElement.setAttribute('data-theme', isDark ? 'dark' : 'light')
  // 同步到原生窗口：主窗口（系统原生标题栏）跟随 App 主题，插件窗口底色跟随主题
  try { ApplyTheme(isDark) } catch (e) { logErr('App', e) }
}

async function setTheme(theme: Theme) {
  currentTheme.value = theme
  applyTheme(theme)
  try { await SetValue('theme', theme) } catch (e) { logErr('App', e) }
  // 首帧镜像：index.html / plugin.html 的内联脚本在 GetValue 返回前就要用它定色。
  // 后端仍是权威值，这份只解决「手动选了与系统相反主题，每次启动跳一帧」。
  try { localStorage.setItem('qd.theme', theme) } catch (e) { logErr('App', e) }
  // 广播到所有 WebView 窗口（主窗口 + 各浮窗），让它们各自的 document 同步切换主题
  try { Events.Emit('quickdock:theme-changed', theme) } catch (e) { logErr('App', e) }
}

prefersDark.addEventListener('change', () => {
  if (currentTheme.value === 'system') applyTheme('system')
})

onMounted(async () => {
  // 锁状态最先要：放在 store.initialize 之前且不 await，避免初始化耗时把锁层推迟，
  // 让用户先看到一帧真实界面。
  void syncLockState();
  // 锁状态漂移兜底（见 syncLockOnShow）：窗口每次重新可见就校准一次
  window.addEventListener('focus', syncLockOnShow)
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) syncLockOnShow()
  })
  // 锁定/解锁：Go 侧全局广播，所有窗口同步。（主题之外第二个必须全窗口处理的事件）
  Events.On('lock:changed', (payload) => {
    const p = payload?.data ?? payload
    locked.value = !!p?.locked
    if (locked.value) releaseBootMask() // 极端时序：锁层已渲染，遮罩还没撤
  })
  // 窗口材质类**必须最先设**：它只依赖后端启动期判定的生效值（启动日志里的
  // 「本次生效=acrylic」），与前端 store、场景数据毫无关系。原来排在
  // store.initialize() 之后，而那是个未保护的外部调用链——任何一环抛错都会
  // 中止整个 onMounted，材质、主题、语言设置全部不执行，浮窗（Ctrl+K 等）
  // 就永远拿不到 qd-backdrop，退回纯实色。放在最前 + 各自 try/catch，
  // 后面的任何启动故障都不再连坐窗口材质。
  // 必须读 effective（启动时判定的生效值）而不是配置里的档位 —— 用户在设置里
  // 改了但还没重启时，窗口仍是实色；此时若先把 CSS 变透明，会露出一层
  // 没有材质的白/黑底，比不改还难看。Win10 / 未启用时 effective 恒为 off，
  // 这个 class 不会被加上，下面那组半透明 token 也就完全不生效。
  // 浮窗（剪贴板/Ctrl+K 等）同样按 effective 判断：它们也套 Acrylic，必须一起把
  // 根背景转透明，否则只露出 chromium 的实色底。两边由同一个进程级生效值驱动，
  // 见 windows.go 的 floatingWindowBackdropEnabled / applyWindowBackdrop。
  try {
    const st = unwrap<{ effective?: string }>(await GetWindowBackdrop())
    const backdropOn = !!st?.effective && st.effective !== 'off'
    document.documentElement.classList.toggle('qd-backdrop', backdropOn)
  } catch (e) { logErr('App.windowBackdrop', e) }
  // initialize 内部的 fetch 已各自兜错，这里的保护是给「整链中止」兜底：
  // 标签恢复、场景选择一旦抛错，不能带走它后面的深链/主题/语言/引导初始化。
  try { await store.initialize() } catch (e) { logErr('App.initialize', e) }
  // 语音开关与本机识别能力：启动一次加载，composable 内部已兜错，不连坐其它初始化。
  void aiVoice.initVoice()
  // 首启深链兜底：后端在窗口就绪时就把结果放进了槽里，但那时前端还没挂载，
  // 提醒事件已经丢了。挂载后主动取一次，取走即清空，不会重复跳转。
  void drainDeepLink();
  try {
    const saved = unwrap<string>(await GetValue('theme'))
    if (saved === 'dark' || saved === 'light' || saved === 'system') {
      currentTheme.value = saved as Theme
      // 后端是权威值：用它纠正本地镜像，下次启动首帧就不会再用旧主题
      // （跨设备首次启动、后端被重置等场景）。后端无值时不覆盖，保留首帧已用的镜像。
      try { localStorage.setItem('qd.theme', saved) } catch (e) { logErr('App', e) }
    }
  } catch (e) { logErr('App', e) }
  applyTheme(currentTheme.value)
  try {
    const saved = unwrap<string>(await GetValue('locale'))
    if (saved === 'en-US' || saved === 'zh-CN') {
      i18n.global.locale.value = saved
    }
  } catch (e) { logErr('App', e) }
  // 首启 30 秒上手：等首帧与锁状态都稳定后再弹，别盖在锁层上或闪一下。
  // 只在主窗口弹——浮窗是临时入口，弹引导会挡住用户本来要做的事。
  try {
    if (isMainWindow.value && !locked.value && localStorage.getItem(QUICK_START_KEY) !== '1') {
      setTimeout(() => {
        if (!locked.value && !showSettings.value) showQuickStart.value = true
      }, 800)
    }
  } catch (e) { logErr('App', e) }
  // 跨 WebView 广播：主窗口切主题时，所有浮窗同步（每个窗口独立应用）
  Events.On('quickdock:theme-changed', (payload) => {
    const t = (typeof payload === 'string' ? payload : payload?.data) as Theme
    if (t === 'dark' || t === 'light' || t === 'system') {
      currentTheme.value = t
      applyTheme(t)
    }
  })
  // 同理广播语言：设置里切成 English 后，命令面板/剪贴板等浮窗立即跟着变，
  // 不必等下次启动（它们各自跑一份 App，i18n 实例互不相通）。
  Events.On('quickdock:locale-changed', (payload) => {
    const loc = (typeof payload === 'string' ? payload : payload?.data) as string
    if (loc === 'zh-CN' || loc === 'en-US') i18n.global.locale.value = loc
  })
  // 托盘「打开设置」：显示主窗口后由 Go 侧发事件，这里打开设置模态框。
  // 载荷可带目标页签（命令面板的备忘单「去修改」会传 'hotkeys'），Go 侧不带载荷时回落到默认页。
  Events.On('app:open-settings', (ev) => {
    const raw = ev?.data ?? ev
    settingsPage.value = typeof raw === 'string' && raw ? raw : undefined
    showSettings.value = true
  })
  // 浮窗（剪贴板 / SSH）里「问 AI」发现没配 Key 时，Go 侧唤起主窗口并发本事件，
  // 这里直接定位到 AI 配置页 —— 用户无需再自己找入口。
  Events.On('app:open-ai-settings', () => {
    settingsPage.value = 'ai'
    showSettings.value = true
  })
  // 后台自动检查到新版本时弹出应用内更新提示（不再依赖用户主动打开设置）
  Events.On('quickdock:update:status', onUpdateStatus)
  // 全局热键注册失败（多被其它程序占用）：Go 侧延迟投放本事件，弹 toast 引导用户改绑
  Events.On('hotkey:register-failed', (payload) => {
    const list: string[] = Array.isArray(payload) ? payload : (payload?.data ?? [])
    if (!list.length) return
    error(t('hotkeyRegisterFailed', { keys: list.join('、') }))
  })
  // 命令面板选中笔记：面板浮窗经后端广播笔记 id，主窗口写入 pendingOpenNoteId
  // （NoteManagerPage 加载/监听后打开对应文档）并切到笔记页。
  // 事件广播到所有窗口，独立窗口（hash 非空）必须忽略。
  Events.On('note:open-request', (ev) => {
    if (window.location.hash) return
    const raw = ev?.data ?? ev
    const id = typeof raw === 'string' ? raw : ''
    if (!id.trim()) return
    pendingOpenNoteId.value = id
    navigate('notes')
  })
  // 命令面板选中待办：同上，写入 pendingOpenTodoId 并切到待办页
  Events.On('todo:open-request', (ev) => {
    if (window.location.hash) return
    const raw = ev?.data ?? ev
    const id = typeof raw === 'string' ? raw : ''
    if (!id.trim()) return
    pendingOpenTodoId.value = id
    navigate('todo')
  })
  // 定时任务运行历史点「查看会话」：复用 navigateTo 的 pendingTarget 深链，
  // AIPage 的 consumePendingTarget 会取走并 focusConv 到那次跑出来的会话。
  // 不在 AIPage 里监听这条事件——用户从定时任务页点过来时，AI 页可能还没挂载，
  // 事件会丢；根组件始终在，由它负责切页最稳。
  Events.On('ai:open-conversation', (ev) => {
    if (window.location.hash) return
    const raw = ev?.data ?? ev
    const id = typeof raw === 'string'
      ? raw
      : (raw && typeof raw === 'object' ? String(raw.id || '') : '')
    if (!id.trim()) return
    navigateTo('ai', id.trim())
  })
  // 定时任务页「打开任务空间」：只带 taskId（任务可能一次都没跑过，没有会话可点）。
  // 走同一条 pendingTarget 单值通道，用 `task:` 前缀和上一条的 convId 区分——
  // 造两个 ref 反而要维护两套「取走即清空」的时序。
  Events.On('ai:open-space', (ev) => {
    if (window.location.hash) return
    const raw = ev?.data ?? ev
    const id = typeof raw === 'string'
      ? raw
      : (raw && typeof raw === 'object' ? String(raw.id || '') : '')
    if (!id.trim()) return
    navigateTo('ai', 'task:' + id.trim())
  })
  // 命令面板「AI 兜底」：把面板当前输入交给 AI 页。autoSend=true（回车执行
  // 兜底项）时 AI 页填完文本直接发送；false 只预填等用户确认（二级动作菜单）。
  // seq 与 LogViewer/SettingsSkills 的 ++askSeq 同口径：连续注入同文本也能再触发。
  let paletteAskSeq = 0
  Events.On('ai:ask', (ev) => {
    if (window.location.hash) return
    const raw = ev?.data ?? ev
    if (!raw || typeof raw !== 'object') return
    const text = String(raw.text || '').trim()
    if (!text) return
    pendingAskText.value = { text, seq: ++paletteAskSeq, autoSend: !!raw.autoSend }
    navigate('ai')
  })
  // 命令面板「快速导航」：面板浮窗经后端广播页面 id，主窗口直接切页。
  // 走 setPage 而不是 navigate setNavigator 那条：这里就在主窗口内，没有
  // 「导航器尚未注册」的问题，且需要保留 registry 的 activate 分发语义。
  Events.On('nav:goto', (ev) => {
    if (window.location.hash) return
    const raw = ev?.data ?? ev
    const page = typeof raw === 'string' ? raw : ''
    if (!page.trim()) return
    setPage(page)
  })
  // 命令面板选中场景/集合：浮窗已广播 NavigateMainWindow('workspace') 负责切页，
  // 这里只把定位目标交给 bridge；WorkspacePage 在模块顶层也监听同一事件，留存
  // workspaceId / sceneId 这类 pendingTarget 单个字符串装不下的层级信息。
  Events.On('palette:locate', (ev) => {
    if (window.location.hash) return
    const p = ev?.data ?? ev
    if (!p || typeof p !== 'object') return
    const page = typeof p.page === 'string' ? p.page : ''
    const target = typeof p.target === 'string' ? p.target : ''
    if (!page.trim() || !target.trim()) return
    navigateTo(page, target)
  })
  // quickdock:// 深链：动作本身已在后端执行完（建待办 / 建笔记 / 跑脚本），
  // 这里只负责把界面带到那条数据上。结果放在后端的待消费槽里，事件只是提醒——
  // 首启命令行就带链接时前端可能还没挂载，Emit 会丢，所以 onMounted 还会再取一次。
  Events.On('app:deeplink', () => { void drainDeepLink() })
  // 深链失败（未知页面 / 脚本未授权 / 参数非法）：用户是「点了个链接」，
  // 没有任何命令行输出可看，必须弹 toast，否则等于点了没反应。
  Events.On('app:deeplink-error', (ev) => {
    const raw = ev?.data ?? ev
    const msg = typeof raw === 'string' ? raw : ''
    if (msg) error(msg)
  })
});

// 深链连续触发时的 seq：pendingAskText 用 seq 区分「同文本的两次注入」，
// 缺了它，同一个问题点两次链接第二次不会重新填进输入框。
let deepLinkSeq = 0

/**
 * 取走并落地一条深链结果。
 *
 * 只主窗口消费：独立窗口（hash 非空）调了会把槽里的值取走再丢弃，
 * 主窗口之后永远拿不到——所以 hash 判断必须在调用后端**之前**。
 */
async function drainDeepLink() {
  if (window.location.hash) return
  try {
    const r = unwrap<{ page?: string; id?: string; ask?: string } | null>(await ConsumeDeepLink())
    if (!r) return
    if (r.ask) {
      // 只预填不发送：链接是外部给的文本，自动发出去等于让一个链接替用户提问。
      pendingAskText.value = { text: r.ask, seq: ++deepLinkSeq, autoSend: false }
    }
    const page = (r.page || '').trim()
    if (!page) return
    const id = (r.id || '').trim()
    // 定位标志按页分流，与命令面板选中同一条通道（目标页消费即清）。
    if (id) {
      if (page === 'notes') pendingOpenNoteId.value = id
      else if (page === 'todo') pendingOpenTodoId.value = id
      else if (page === 'script') pendingOpenScriptId.value = id
    }
    navigate(page)
  } catch (e) {
    logErr('App.deeplink', e)
  }
}

// ---- 后台自动更新提示弹窗 ----
// 后台检查（backgroundCheck）发现新版本会发 quickdock:update:status；此前只在设置弹窗（默认关闭）内
// 默默更新文字 + 发系统通知（易错过），用户感知不到。这里改为应用内自动弹出明显提示。
interface UpdateStatusBody { state?: string; availableVersion?: string; currentVersion?: string; releaseNotes?: string }
function onUpdateStatus(payload: unknown) {
  const st = eventData<UpdateStatusBody>(payload)
  if (!st || st.state !== 'available') return
  const v = st.availableVersion
  if (!v) return
  // 本次会话已处理过该版本，不再弹
  if (updatePromptHandled.has(v)) return
  try {
    const today = new Date().toISOString().slice(0, 10)
    // 当天选过「稍后」则今日不再弹；选过「跳过此版本」则永久不再弹
    if (localStorage.getItem('qd_update_later_' + v) === today) return
    if (localStorage.getItem('qd_update_skip_' + v) === '1') return
  } catch (e) { logErr('App', e) }
  updatePromptData.value = {
    version: v,
    currentVersion: st.currentVersion || '',
    releaseNotes: st.releaseNotes || '',
  }
  updatePromptVisible.value = true
}

function closeUpdatePrompt() {
  updatePromptVisible.value = false
}

function viewUpdate() {
  const v = updatePromptData.value?.version
  if (v) updatePromptHandled.add(v)
  closeUpdatePrompt()
  // 打开「关于」页，更新区（下载/重启）就在那里
  settingsPage.value = 'about'
  showSettings.value = true
}

function laterUpdate() {
  const v = updatePromptData.value?.version
  if (v) {
    updatePromptHandled.add(v)
    try { localStorage.setItem('qd_update_later_' + v, new Date().toISOString().slice(0, 10)) } catch (e) { logErr('App', e) }
  }
  closeUpdatePrompt()
}

async function skipUpdate() {
  const v = updatePromptData.value?.version
  if (v) {
    updatePromptHandled.add(v)
    try {
      writeStored('qd_update_skip_' + v, '1')
      // 与设置页「跳过此版本」共用一份清单，设置页才能列出并清除。
      // 不调 SkipUpdate：Wails v3 的 SkipVersion 会让 Check() 直接判为最新，
      // 连带用户在设置里手动「检查更新」也看不到这个版本。
      const raw = unwrap<string>(await GetValue('qd_update_skipped_versions')) || '[]'
      const parsed: unknown = JSON.parse(raw)
      const list = Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
      if (!list.includes(v)) list.push(v)
      unwrap(await SetValue('qd_update_skipped_versions', JSON.stringify(list)))
    } catch (e) {
      // 跳过失败也要留痕：否则用户点了「跳过」却反复被同一版本打扰，无从排查
      logErr('App:skipUpdate', e)
    }
  }
  closeUpdatePrompt()
}

provide('theme', { current: currentTheme, set: setTheme })

// 当前待确认的对话框：直接取确认队列头部。
// 用 computed 取代「watch + ref 同步」的写法，避免 resolve 处理器与 watch 之间的竞态
// （旧写法在快速连续 confirm 时可能漏掉某些条目 / 留下永不 resolve 的孤儿 Promise）。
const activeConfirm = computed(() =>
  confirmItems[0]
    ? { id: confirmItems[0].id, message: confirmItems[0].message }
    : null
)

// ---- 主窗口 ↑/↓ 切换侧栏导航 ----
// 主窗口里直接按 ↑/↓ 切到侧栏的上一个/下一个可见页面，顺序与显隐读 useNavPrefs
// （与侧栏渲染同一份，用户拖过序/藏过项后跟着他的偏好走）。
// 不接管的情况必须想全，否则会和各页自己的方向键操作打架：
//   · 焦点在输入框/下拉/终端/代码编辑器（contenteditable）→ 方向键归光标；
//   · 弹窗、菜单、设置面板打开 → 归它们自己，不能在盖住的页面上偷偷切页；
//   · 当前页自己处理了方向键（剪贴板列表、文件搜索结果等，在 document/元素上
//     preventDefault）→ 本监听挂 window 冒泡最后跑，看 defaultPrevented 就让行；
//   · 焦点落在复合控件（AI 审批卡、列表/树/标签页等）→ 方向键是它的内部导航。
// 只切内容页：ssh / dsh 是唤起独立窗口的入口，不改变 currentPage，箭头落上去
// 每按一次就弹一次窗口，不是「切菜单」的语义，故跳过。
const { visibleNav } = useNavPrefs()
const navSwitchTargets = computed(() => visibleNav.value.filter((e) => e.component))

function isTypingTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el || typeof el.closest !== 'function') return false
  if (el.isContentEditable) return true
  return !!el.closest('input, textarea, select, [contenteditable]:not([contenteditable="false"])')
}

function hasBlockingOverlay(): boolean {
  if (showSettings.value || showQuickStart.value || updatePromptVisible.value || activeConfirm.value) return true
  // 页面内弹窗靠 v-dialog 给 aria-modal（QdModal 自带 .qd-modal-mask，立即命中）；
  // 右键菜单/下拉菜单/侧栏右键菜单打开时也不该切页。
  return !!document.querySelector(
    '[aria-modal="true"], .qd-modal-mask, [role="menu"], .ctx-menu, .nav-menu, .lock-root'
  )
}

function onMainWindowKey(e: KeyboardEvent) {
  if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return
  if (e.defaultPrevented || e.isComposing || e.keyCode === 229) return
  if (e.ctrlKey || e.altKey || e.metaKey || e.shiftKey) return
  if (!isMainWindow.value || locked.value) return
  if (isTypingTarget(e.target)) return
  if (hasBlockingOverlay()) return
  const active = document.activeElement as HTMLElement | null
  if (active?.closest?.('.ai-approve-card, [role="listbox"], [role="tree"], [role="grid"], [role="tablist"]')) return

  const list = navSwitchTargets.value
  if (!list.length) return
  const cur = list.findIndex((x) => x.id === currentPage.value)
  const step = e.key === 'ArrowDown' ? 1 : -1
  const next = cur < 0
    ? list[step > 0 ? 0 : list.length - 1]
    : list[(cur + step + list.length) % list.length]
  if (!next || next.id === currentPage.value) return
  e.preventDefault()
  // 焦点本来就在侧栏里时跟着挪到新项：否则焦点还停在旧按钮上，回车会把页面切回去。
  const focusMoves = !!active?.closest?.('.sidebar-navigator')
  setPage(next.id)
  void nextTick(() => {
    const btn = document.querySelector<HTMLElement>(
      `.sidebar-navigator .nav-item[data-nav-id="${next.id}"]`
    )
    if (!btn) return
    if (focusMoves) btn.focus({ preventScroll: true })
    btn.scrollIntoView({ block: 'nearest' })
  })
}

onMounted(() => window.addEventListener('keydown', onMainWindowKey))
onUnmounted(() => window.removeEventListener('keydown', onMainWindowKey))
</script>

<template>
  <!-- 启动锁层只在主窗口出现：密码输入只保留这一处。
       浮窗（剪贴板/命令面板/笔记/SSH）在锁定期间由 tray.go 的 lockBlocksHotkey
       拦住不打开，锁定动作本身也会收起已开的浮窗，所以它们只需要一个只读提示兜底，
       不需要能输密码的锁层——那要求每个窗口各适配一套尺寸与紧凑样式，还要逐处确认
       底层键盘监听不会把密码按键漏下去（回车被当成"复制并关闭"、字符被发给 SSH 远端）。
       下面的 LockedNotice 是防漏：将来若有新入口忘了加锁判断，最坏也只露出提示。 -->
  <!-- 例外：窗口排版浮层锁定期间照常可用（它只对别的应用的窗口贴边/等分，
       不读 QuickDock 数据），所以它既不显示锁层也不显示提示。 -->
  <LockScreen v-if="locked && isMainWindow" @unlocked="locked = false" />
  <LockedNotice v-else-if="locked && !isWinmgrWindow" />

  <!-- 独立剪贴板窗口：仅显示剪贴板列表 -->
  <div v-if="isClipboardWindow" class="clipboard-standalone">
    <ClipboardPanel compact />
  </div>

  <!-- 快捷笔记独立窗口：NotePanel 根节点自带 .note-standalone 撑满样式，
       不再套一层同名外壳（原双层只为材质选择器服务，已改由组件根直接承载）。 -->
  <NotePanel v-else-if="isNoteWindow" />

  <!-- 窗口管理浮层：选模板→分配窗口→一键排版 -->
  <div v-else-if="isWinmgrWindow" class="winmgr-standalone">
    <WindowManager />
  </div>

  <!-- 命令面板独立窗口 -->
  <div v-else-if="isPaletteWindow" class="palette-standalone">
    <CommandPalette />
  </div>

  <!-- 插件独立窗口 -->
  <div v-else-if="isPluginWindow" class="plugin-standalone">
    <PluginPage v-if="pluginWindowId" :key="pluginWindowId" :pluginId="pluginWindowId" />
    <div v-else class="plugin-standalone-empty">
      <p>{{ t('loading') }}</p>
    </div>
  </div>

  <!-- SSH 终端独立窗口（多会话工作台，非浮窗） -->
  <div v-else-if="isSshWindow" class="ssh-standalone">
    <SshPage />
  </div>

  <!-- 内置编辑器窗口（标签 + 编辑区 + 状态栏，根节点自己撑满） -->
  <EditorPage v-else-if="isEditorWindow" />

  <!-- 主窗口：完整 UI -->
  <div v-else class="app-container">
    <div class="app-body">
      <Sidebar class="app-sidebar"
        :currentPage="currentPage"
        :busyPage="dshOpening ? 'dsh' : (sshOpening ? 'ssh' : '')"
        @navigate="setPage"
        @open-settings="openSettings"
      />
      <!-- 工作空间的「页头 + 三栏」整体收在 WorkspacePage 里：页头放标题与场景标签，
           其下场景 → 集合 → 项目 共用同一条顶部基线。不再在 .app-body 下另挂
           SceneTags 横栏把集合/项目往下推，那会让三栏的面板头错开一行。 -->
      <div class="app-content">
        <!-- 模块被关掉时先解释一句，否则用户看到的是「功能坏了」而不是「我关的」。
             放在页面之上而不是塞进各页：一处覆盖全部页面，不用改六个组件的模板。 -->
        <ModuleOffNotice :page="currentPage" />
        <!-- 内容区只有一套渲染：注册页（工作空间也在这里，复合布局在 WorkspacePage 内部）。
             此前 workspace 是一支独立分支，四层条件嵌套；现在它与其它页完全同权。 -->
        <div
          v-if="currentContentPage"
          :class="currentContentPage.wrapperClass || 'page-shell'"
        >
          <!-- KeepAlive：白名单内的页离开后继续存活，切回来直接显示上次内容，
               再由各页 onActivated 静默补一次数据（stale-while-revalidate）。
               白名单见 KEEP_ALIVE_PAGES；max 是 LRU 上限——必须 ≥ 白名单数量，
               否则访问过足够多保活页后最久未用的会被驱逐：脚本未保存的草稿被静默重载，
               AI 正在生成的流也会在 unmount 时 abort（见 ScriptPage / AIPage 的生命周期）。
               未列入白名单的页仍是常规卸载重载，保证每次都拿最新数据。 -->
          <Transition name="page" mode="out-in">
            <KeepAlive :include="KEEP_ALIVE_PAGES" :max="12">
              <component
                :is="currentContentPage.component"
                v-bind="currentContentPage.props ? currentContentPage.props(pageContext) : {}"
                v-on="currentContentPage.listeners ? currentContentPage.listeners(pageContext) : {}"
              />
            </KeepAlive>
          </Transition>
        </div>
      </div>
    </div>

    <SettingsModal
      :visible="showSettings"
      :initialPage="settingsPage"
      @close="showSettings = false; settingsPage = undefined"
      @open-quickstart="showQuickStart = true"
    />
    <UpdatePrompt
      :visible="updatePromptVisible"
      :version="updatePromptData?.version || ''"
      :current-version="updatePromptData?.currentVersion || ''"
      :release-notes="updatePromptData?.releaseNotes || ''"
      @view="viewUpdate"
      @later="laterUpdate"
      @skip="skipUpdate"
    />
  </div>

  <!-- 30 秒上手：主窗口专属，v-if 让弹框组件只在需要时才加载 -->
  <QuickStartDialog
    v-if="showQuickStart"
    :visible="true"
    @close="closeQuickStart"
    @navigate="setPage"
  />

  <!-- 全局浮层：主窗口 / 独立剪贴板窗口 / 命令面板窗口 共用 -->
  <QdSaveAsMenu />
  <Toast :messages="items" @remove="remove" />
  <ConfirmDialog
    v-if="activeConfirm"
    :visible="true"
    :message="activeConfirm.message"
    @confirm="resolveConfirm(activeConfirm.id, true)"
    @cancel="resolveConfirm(activeConfirm.id, false)"
  />
  <!-- 密码索取弹层自己从队列取任务，不需要父组件传 visible：
       App 只负责挂一次，其余交给 composables/useCredential。 -->
  <CredentialPrompt />
</template>

<style>
html, body, #app {
  height: 100%; width: 100%;
  overflow: hidden;
}

body {
  font-family: var(--font-family);
  background: var(--color-bg-primary);
  color: var(--color-text-primary);
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
  user-select: none;
}

/* 切换导航的过渡：纯净淡入 + 轻收敛（out-in）。
   不用「同时过渡」是因为那需要两页绝对定位叠在一起，而各页容器结构不同
   （有的是 .page-shell display:contents、有的要撑满），一叠就错位。
   现代简约档去掉上下位移：玻璃卡片是静态浮层语言，页面滑入像抽屉；
   0.994 的收敛肉眼几乎看不出，提到 0.985 + 180ms 缓出，切换才读得出层次。 */
.page-enter-active { transition: opacity 180ms cubic-bezier(0.16, 1, 0.3, 1), transform 180ms cubic-bezier(0.16, 1, 0.3, 1); }
.page-leave-active { transition: opacity 110ms ease-in; }
.page-enter-from { opacity: 0; transform: scale(0.985); }
.page-leave-to { opacity: 0; }

</style>

<style scoped>
.clipboard-standalone {
  height: 100vh; width: 100vw; overflow: hidden;
  background: var(--color-bg-primary);
}

.palette-standalone {
  height: 100vh; width: 100vw; overflow: hidden;
  background: transparent;
}

.plugin-standalone {
  height: 100vh; width: 100vw; overflow: hidden;
  background: var(--color-bg-primary);
}

.winmgr-standalone {
  height: 100vh; width: 100vw; overflow: hidden;
  background: var(--color-bg-primary);
}

/* SSH 窗口：SshPage 自己撑满并管理内部滚动，这里不加 padding，
   否则终端的 FitAddon 会按父元素高度算尺寸（见 SshTerminal.vue 的注释）。 */
.ssh-standalone {
  height: 100vh; width: 100vw; overflow: hidden;
  background: var(--color-bg-primary);
  /* 窗口首次创建并挂载时播一次入场动画（窗口复用 Hide/Show 不重挂载，故不会每次重播）。
     只做位移、不淡入：`both` 会把 from 样式提前套上，原来的 opacity:0 会让窗口刚出现
     时整页先全透明一帧再淡入，在 Translucent 材质窗口上就是「又闪一下空白 / 感觉慢」。 */
  animation: ssh-win-in 0.28s ease-out both;
}
@keyframes ssh-win-in {
  from { transform: translateY(10px); }
  to { transform: translateY(0); }
}

.plugin-standalone-empty {
  height: 100%; display: flex; align-items: center; justify-content: center;
  color: var(--color-text-muted); font-size: var(--text-md);
}

.app-container {
  display: flex; flex-direction: column;
  height: 100vh; width: 100vw; overflow: hidden;
  background: var(--color-bg-primary);
}
.app-body { display: flex; flex: 1; overflow: hidden; }
.app-sidebar { flex-shrink: 0; }
.app-content {
  flex: 1; min-width: 0;
  display: flex; flex-direction: column; overflow: hidden;
  background: var(--color-bg-primary);
}
/* 注册页外层：默认 display:contents 使其子组件等价于 .app-content 的直接 flex 子项，
   保持与旧 v-if 链一致的布局；clipboard 等需撑满的页由 wrapperClass 覆盖本规则。 */
.page-shell { display: contents; }
/* 工作空间的三栏布局样式（.ws-root / .ws-body / .ws-error-bar 等）随布局
   移到了 WorkspacePage.vue 的 scoped 样式里：父组件的 scoped 规则够不到子组件内部元素。 */

/* 剪贴板页面 */
.clipboard-page {
  flex: 1;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
</style>

