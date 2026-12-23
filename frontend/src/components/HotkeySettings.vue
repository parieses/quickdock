<script setup lang="ts">
/**
 * 统一的快捷键设置页：用分段把「常用快捷键」与「窗口排版」合在一起。
 *
 * 以前拆成 HotkeySettings + SettingsWinmgr 两页，两页各自查重，才出现了
 * 录屏Ctrl+Alt+R/M 与窗口管理「还原/最小化」互相抢占、启动报注册失败的问题。
 * 现在所有可改绑热键共用一份状态、一份捕获逻辑、一份查重表，从根上避免撞键。
 */
import { logErr } from '../utils/logger'
import { ref, computed, onMounted, onUnmounted, inject, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Keyboard, RotateCcw, Monitor, Clipboard, Command, Camera, Video, Film,
  SquareTerminal, FileCode2, Lock, LayoutGrid,
} from '@lucide/vue'
import QdTabs from './QdTabs.vue'
import {
  GetHotkeyConfig, SetHotkeyConfig,
  GetClipboardHotkeyConfig, SetClipboardHotkeyConfig,
  GetPaletteHotkeyConfig, SetPaletteHotkeyConfig,
  GetScreenshotHotkeyConfig, SetScreenshotHotkeyConfig,
  GetSshHotkeyConfig, SetSshHotkeyConfig,
  GetEditorHotkeyConfig, SetEditorHotkeyConfig,
  GetLockHotkeyConfig, SetLockHotkeyConfig,
  GetRecordGifHotkeyConfig, SetRecordGifHotkeyConfig,
  GetRecordMp4HotkeyConfig, SetRecordMp4HotkeyConfig,
  GetWinmgrHotkeyConfig, SetWinmgrHotkeyConfig,
  GetWinmgrRatio, SetWinmgrRatio,
  GetWinmgrFloatHotkeyConfig, SetWinmgrFloatHotkeyConfig,
} from '../../bindings/quickdock/services/appservice'
import { SuspendHotkeys, ResumeHotkeys } from '../../bindings/quickdock/services/clipboard/clipboardservice'
import { getErrorMessage } from '../utils/error'
import { unwrap } from '../utils/api'
import { isAppLocked } from '../utils/appLock'
import CheatSheetModal from './CheatSheetModal.vue'
import type { ApiResult } from '../../bindings/quickdock/services/models'
import type { HotkeyConfig, ToastAPI } from '../types'

const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!

type TabId = 'main' | 'winmgr'
const props = defineProps<{ tab?: string }>()
const activeTab = ref<TabId>(props.tab === 'winmgr' ? 'winmgr' : 'main')
watch(() => props.tab, (v) => { activeTab.value = v === 'winmgr' ? 'winmgr' : 'main' })
const tabItems = computed<{ id: TabId; label: string }[]>(() => [
  { id: 'main', label: t('hotkeyTabMain') },
  { id: 'winmgr', label: t('hotkeyTabWinmgr') },
])

interface HotkeyEntry {
  id: string
  labelKey: string
  descKey?: string
  defMod: number
  defVK: number
  mods: number
  vk: number
  group: TabId
  get: () => Promise<ApiResult | null>
  set: (mods: number, vk: number) => Promise<ApiResult | null>
}

// 修饰键位掩码与 tray.go 保持一致：Alt=1, Ctrl=2, Shift=4, Win=8。
const MOD = { ALT: 1, CTRL: 2, SHIFT: 4 }
const initialEntries: HotkeyEntry[] = [
  // 主快捷键
  { id: 'hotkey', labelKey: 'globalActivate', descKey: 'hotkeyDesc', defMod: MOD.CTRL, defVK: 0x20,
    get: GetHotkeyConfig, set: SetHotkeyConfig, group: 'main' as TabId },
  { id: 'clipboard_hotkey', labelKey: 'clipboardHotkey', descKey: 'clipboardHotkeyDesc', defMod: MOD.CTRL, defVK: 0xC0,
    get: GetClipboardHotkeyConfig, set: SetClipboardHotkeyConfig, group: 'main' as TabId },
  { id: 'palette_hotkey', labelKey: 'paletteHotkey', descKey: 'paletteHotkeyDesc', defMod: MOD.CTRL, defVK: 0x4B,
    get: GetPaletteHotkeyConfig, set: SetPaletteHotkeyConfig, group: 'main' as TabId },
  // 截图与录屏
  { id: 'screenshot_hotkey', labelKey: 'screenshotHotkey', descKey: 'screenshotHotkeyDesc', defMod: 0, defVK: 0x70,
    get: GetScreenshotHotkeyConfig, set: SetScreenshotHotkeyConfig, group: 'main' as TabId },
  { id: 'record_gif_hotkey', labelKey: 'recordGifHotkey', descKey: 'recordGifHotkeyDesc',
    defMod: MOD.CTRL | MOD.ALT | MOD.SHIFT, defVK: 0x52,
    get: GetRecordGifHotkeyConfig, set: SetRecordGifHotkeyConfig, group: 'main' as TabId },
  { id: 'record_mp4_hotkey', labelKey: 'recordMp4Hotkey', descKey: 'recordMp4HotkeyDesc',
    defMod: MOD.CTRL | MOD.ALT | MOD.SHIFT, defVK: 0x4D,
    get: GetRecordMp4HotkeyConfig, set: SetRecordMp4HotkeyConfig, group: 'main' as TabId },
  // 独立窗口
  { id: 'ssh_hotkey', labelKey: 'sshHotkey', descKey: 'sshHotkeyDesc', defMod: MOD.CTRL | MOD.ALT, defVK: 0x53,
    get: GetSshHotkeyConfig, set: SetSshHotkeyConfig, group: 'main' as TabId },
  { id: 'editor_hotkey', labelKey: 'editorHotkey', descKey: 'editorHotkeyDesc', defMod: MOD.CTRL | MOD.ALT, defVK: 0x45,
    get: GetEditorHotkeyConfig, set: SetEditorHotkeyConfig, group: 'main' as TabId },
  { id: 'lock_hotkey', labelKey: 'lockHotkey', descKey: 'lockHotkeyDesc', defMod: MOD.CTRL | MOD.ALT, defVK: 0x4C,
    get: GetLockHotkeyConfig, set: SetLockHotkeyConfig, group: 'main' as TabId },
  // 窗口排版
  { id: 'winmgr_float_hotkey', labelKey: 'winmgrFloatOpen', defMod: MOD.CTRL | MOD.ALT, defVK: 0x57,
    get: GetWinmgrFloatHotkeyConfig, set: SetWinmgrFloatHotkeyConfig, group: 'winmgr' as TabId },
  ...([
    ['winmgr_left', 'winmgrLeft', 0x25], ['winmgr_right', 'winmgrRight', 0x27],
    ['winmgr_top', 'winmgrTop', 0x26], ['winmgr_bottom', 'winmgrBottom', 0x28],
    ['winmgr_tl', 'winmgrTl', 0x31], ['winmgr_tr', 'winmgrTr', 0x32],
    ['winmgr_bl', 'winmgrBl', 0x33], ['winmgr_br', 'winmgrBr', 0x34],
    ['winmgr_center', 'winmgrCenter', 0x43], ['winmgr_maximize', 'winmgrMaximize', 0x0D],
    ['winmgr_restore', 'winmgrRestore', 0x52], ['winmgr_minimize', 'winmgrMinimize', 0x4D],
    ['winmgr_topmost', 'winmgrTopmost', 0x54],
    ['winmgr_monitor_prev', 'winmgrMonitorPrev', 0xDB], ['winmgr_monitor_next', 'winmgrMonitorNext', 0xDD],
  ] as [string, string, number][]).map(([id, labelKey, vk]): HotkeyEntry => ({
    id, labelKey, defMod: MOD.CTRL | MOD.ALT, defVK: vk, mods: MOD.CTRL | MOD.ALT, vk, group: 'winmgr',
    get: () => GetWinmgrHotkeyConfig(id, MOD.CTRL | MOD.ALT, vk),
    set: (m: number, v: number) => SetWinmgrHotkeyConfig(id, m, v),
  })),
].map((e): HotkeyEntry => ({ ...e, mods: e.defMod, vk: e.defVK }))
const entries = ref<HotkeyEntry[]>(initialEntries)

// 固定键位：启动注册，不落库、不可改；一并展示是为了让用户知道「还有哪些键」，
// 同时也纳入保存查重，避免把可改键设成和它们一样导致抢占。
const FIXED_KEYS = [
  { key: 'Shift+F1', mods: MOD.SHIFT, vk: 0x70, labelKey: 'hotkeyQuickSave', descKey: 'hotkeyQuickSaveDesc' },
  { key: 'Ctrl+Alt+J', mods: MOD.CTRL | MOD.ALT, vk: 0x4A, labelKey: 'hotkeyScrollShot', descKey: 'hotkeyScrollShotDesc' },
  { key: 'F3', mods: 0, vk: 0x72, labelKey: 'hotkeyPinClip', descKey: 'hotkeyPinClipDesc' },
  { key: 'Shift+F3', mods: MOD.SHIFT, vk: 0x72, labelKey: 'hotkeyTogglePins', descKey: 'hotkeyTogglePinsDesc' },
]

const ICONS: Record<string, unknown> = {
  hotkey: Monitor, clipboard_hotkey: Clipboard, palette_hotkey: Command,
  screenshot_hotkey: Camera, record_gif_hotkey: Video, record_mp4_hotkey: Film,
  ssh_hotkey: SquareTerminal, editor_hotkey: FileCode2, lock_hotkey: Lock,
  winmgr_float_hotkey: LayoutGrid,
}
function iconFor(id: string) { return ICONS[id] ?? Monitor }

const MAIN_SECTIONS = [
  { titleKey: 'hotkeyGroupMain', ids: ['hotkey', 'clipboard_hotkey', 'palette_hotkey'] },
  { titleKey: 'hotkeyGroupCapture', ids: ['screenshot_hotkey', 'record_gif_hotkey', 'record_mp4_hotkey'] },
  { titleKey: 'hotkeyGroupWindows', ids: ['ssh_hotkey', 'editor_hotkey', 'lock_hotkey'] },
]
const mainSections = computed(() => MAIN_SECTIONS.map((s) => ({
  titleKey: s.titleKey,
  items: s.ids.map((id) => entries.value.find((e) => e.id === id)).filter((e): e is HotkeyEntry => !!e),
})))

const ratio = ref(50)
const ratioDirty = ref(false)
const capturing = ref<string | null>(null)
const showCheatSheet = ref(false)
const message = ref('')
const msgTone = ref<'ok' | 'err'>('ok')
const msgTimer = ref<ReturnType<typeof setTimeout> | null>(null)

// 只改本地 ref、落库在「保存全部」；「恢复默认」单项即时落库，只清该项脏标记。
const dirtyIds = ref<string[]>([])
function markDirty(id: string) {
  if (!dirtyIds.value.includes(id)) dirtyIds.value = [...dirtyIds.value, id]
}
function clearDirty(id: string) {
  dirtyIds.value = dirtyIds.value.filter((x) => x !== id)
}
const hasUnsaved = computed(() => dirtyIds.value.length > 0 || ratioDirty.value)

function clearMsgTimer() {
  if (msgTimer.value !== null) {
    clearTimeout(msgTimer.value)
    msgTimer.value = null
  }
}
function setMsgAndClear(text: string, delay: number, tone: 'ok' | 'err' = 'ok') {
  clearMsgTimer()
  msgTone.value = tone
  message.value = text
  msgTimer.value = setTimeout(() => { message.value = ''; msgTimer.value = null }, delay)
}
function onSaveError(e: unknown) {
  msgTone.value = 'err'
  message.value = t('saveFailed2') + ': ' + getErrorMessage(e)
  toast.error(getErrorMessage(e))
  logErr('HotkeySettings', e)
}

function toVK(e: KeyboardEvent): number | null {
  const map: Record<string, number> = {
    'Space': 0x20, 'Enter': 0x0D, 'Escape': 0x1B, 'Tab': 0x09,
    'Backspace': 0x08, 'Delete': 0x2E, 'Insert': 0x2D,
    'PageUp': 0x21, 'PageDown': 0x22, 'Home': 0x24, 'End': 0x23,
    'ArrowLeft': 0x25, 'ArrowUp': 0x26, 'ArrowRight': 0x27, 'ArrowDown': 0x28,
    'Backquote': 0xC0, 'BracketLeft': 0xDB, 'BracketRight': 0xDD,
    'F1': 0x70, 'F2': 0x71, 'F3': 0x72, 'F4': 0x73, 'F5': 0x74, 'F6': 0x75,
    'F7': 0x76, 'F8': 0x77, 'F9': 0x78, 'F10': 0x79, 'F11': 0x7A, 'F12': 0x7B,
    'Digit0': 0x30, 'Digit1': 0x31, 'Digit2': 0x32, 'Digit3': 0x33, 'Digit4': 0x34,
    'Digit5': 0x35, 'Digit6': 0x36, 'Digit7': 0x37, 'Digit8': 0x38, 'Digit9': 0x39,
  }
  if (e.code.startsWith('Key') && e.code.length === 4) return e.code.charCodeAt(3)
  return map[e.code] ?? null
}
function vkToName(vk: number): string {
  const n: Record<number, string> = {
    0x20: 'Space', 0x0D: 'Enter', 0x1B: 'Esc', 0x09: 'Tab',
    0x08: 'Backspace', 0x2E: 'Del', 0x2D: 'Ins',
    0x21: 'PgUp', 0x22: 'PgDn', 0x24: 'Home', 0x23: 'End',
    0x25: 'Left', 0x26: 'Up', 0x27: 'Right', 0x28: 'Down', 0xC0: '`',
    0xDB: '[', 0xDD: ']',
    0x70: 'F1', 0x71: 'F2', 0x72: 'F3', 0x73: 'F4',
    0x74: 'F5', 0x75: 'F6', 0x76: 'F7', 0x77: 'F8',
    0x78: 'F9', 0x79: 'F10', 0x7A: 'F11', 0x7B: 'F12',
    0x30: '0', 0x31: '1', 0x32: '2', 0x33: '3', 0x34: '4',
    0x35: '5', 0x36: '6', 0x37: '7', 0x38: '8', 0x39: '9',
    0x41: 'A', 0x42: 'B', 0x43: 'C', 0x44: 'D', 0x45: 'E',
    0x46: 'F', 0x47: 'G', 0x48: 'H', 0x49: 'I', 0x4A: 'J',
    0x4B: 'K', 0x4C: 'L', 0x4D: 'M', 0x4E: 'N', 0x4F: 'O',
    0x50: 'P', 0x51: 'Q', 0x52: 'R', 0x53: 'S', 0x54: 'T',
    0x55: 'U', 0x56: 'V', 0x57: 'W', 0x58: 'X', 0x59: 'Y', 0x5A: 'Z',
  }
  return n[vk] || ''
}
function toLabel(mods: number, vk: number): string {
  const names: [number, string][] = [[MOD.CTRL, 'Ctrl'], [MOD.ALT, 'Alt'], [MOD.SHIFT, 'Shift'], [8, 'Win']]
  const parts = names.filter(([m]) => (mods & m) !== 0).map(([, n]) => n)
  parts.push(vkToName(vk) || `VK_${vk}`)
  return parts.join('+')
}

// 全局 keydown 监听（不依赖元素焦点）
function onGlobalKeyDown(e: KeyboardEvent) {
  // 锁定期间设置页被锁层盖着，但这条捕获监听仍在跑：用户在密码框里打的每个键
  // 都会被当成「录制快捷键」写进配置。必须短路。
  if (isAppLocked()) return
  const id = capturing.value
  if (!id) return

  // Escape 只取消捕获，不关闭页面（不透传到 SettingsModal）
  if (e.code === 'Escape' || e.key === 'Escape') {
    e.preventDefault()
    e.stopImmediatePropagation()
    capturing.value = null
    ResumeHotkeys()
    return
  }
  e.preventDefault()
  e.stopPropagation()

  const vk = toVK(e)
  if (!vk) {
    // 标点等不支持的键必须收尾：startCapture 已 SuspendHotkeys，直接 return
    // 会让捕获态一直挂着、全局热键一直挂起，之后每次按键都被这里吞掉。
    capturing.value = null
    ResumeHotkeys()
    toast.error(t('hotkeyUnsupportedKey'))
    return
  }
  const mods = (e.ctrlKey ? MOD.CTRL : 0) | (e.altKey ? MOD.ALT : 0) |
    (e.shiftKey ? MOD.SHIFT : 0) | (e.metaKey ? 8 : 0)
  if ([0x10, 0x11, 0x12, 0x5B, 0x5C].includes(vk)) return

  const target = entries.value.find((x) => x.id === id)
  if (target) {
    target.vk = vk
    target.mods = mods
    markDirty(id)
  }
  capturing.value = null
  ResumeHotkeys()
}

onMounted(async () => {
  document.addEventListener('keydown', onGlobalKeyDown, true)
  try {
    const r = unwrap<number>(await GetWinmgrRatio())
    if (typeof r === 'number') ratio.value = r
  } catch (e) { logErr('HotkeySettings', e) }
  await Promise.all(entries.value.map(async (e) => {
    try {
      const c = unwrap<HotkeyConfig>(await e.get())
      if (c) { e.mods = c.modifiers; e.vk = c.vk }
    } catch (err) { logErr('HotkeySettings:' + e.id, err) }
  }))
})

onUnmounted(() => {
  document.removeEventListener('keydown', onGlobalKeyDown, true)
  clearMsgTimer()
  if (capturing.value) {
    capturing.value = null
    ResumeHotkeys()
  }
})

async function startCapture(id: string) {
  if (capturing.value === id) {
    capturing.value = null
    await ResumeHotkeys()
    return
  }
  capturing.value = id
  message.value = ''
  await SuspendHotkeys()
}

/** 所有可改键 + 固定键一起查重，杜绝跨分段抢占（如录屏撞窗口管理的还原/最小化）。 */
function findConflict(): boolean {
  const pairs: [number, number, string][] = entries.value.map((e) => [e.mods, e.vk, e.id])
  for (const f of FIXED_KEYS) pairs.push([f.mods, f.vk, f.key])
  for (let i = 0; i < pairs.length; i++) {
    for (let j = i + 1; j < pairs.length; j++) {
      if (pairs[i][0] === pairs[j][0] && pairs[i][1] === pairs[j][1]) return true
    }
  }
  return false
}

async function saveAll() {
  message.value = ''
  if (findConflict()) {
    setMsgAndClear(t('hotkeyConflict'), 3000, 'err')
    return
  }
  try {
    // 只写改过的项：一次改一个键不必把 25 项全写一遍，也减少失败面。
    for (const e of entries.value) {
      if (dirtyIds.value.includes(e.id)) unwrap(await e.set(e.mods, e.vk))
    }
    if (ratioDirty.value) unwrap(await SetWinmgrRatio(ratio.value))
    await ResumeHotkeys()
    dirtyIds.value = []
    ratioDirty.value = false
    setMsgAndClear(t('hotkeySaved'), 2000)
  } catch (e) {
    msgTone.value = 'err'
    message.value = t('saveFailed2') + ': ' + getErrorMessage(e)
    logErr('HotkeySettings.saveAll', e)
  }
}

async function resetOne(id: string) {
  const e = entries.value.find((x) => x.id === id)
  if (!e) return
  e.mods = e.defMod
  e.vk = e.defVK
  try {
    unwrap(await e.set(e.mods, e.vk))
    await ResumeHotkeys()
    clearDirty(id)
    setMsgAndClear(t('restoreOk'), 2000)
  } catch (err) { onSaveError(err) }
}

/** 恢复当前分段默认：即时落库，另一分段未保存的改动保留。 */
async function resetCurrentTab() {
  const cur = entries.value.filter((e) => e.group === activeTab.value)
  try {
    for (const e of cur) {
      e.mods = e.defMod
      e.vk = e.defVK
      unwrap(await e.set(e.mods, e.vk))
      clearDirty(e.id)
    }
    if (activeTab.value === 'winmgr') {
      ratio.value = 50
      ratioDirty.value = false
      unwrap(await SetWinmgrRatio(50))
    }
    await ResumeHotkeys()
    setMsgAndClear(t('restoreOk'), 2000)
  } catch (e) { onSaveError(e) }
}

function isDefault(e: HotkeyEntry): boolean {
  return e.mods === e.defMod && e.vk === e.defVK
}

// 关窗 / 离开本页时由父组件调用：无未保存改动直接放行，有则弹确认。
async function confirmDiscard(): Promise<boolean> {
  if (!hasUnsaved.value) return true
  return toast.confirm(t('hotkeyUnsavedConfirm'))
}

defineExpose({ capturing, confirmDiscard, navigateTo: (tab: string) => { activeTab.value = tab === 'winmgr' ? 'winmgr' : 'main' } })
</script>

<template>
  <div class="hotkey-page">
    <header class="hk-header">
      <QdTabs v-model="activeTab" :tabs="tabItems" :aria-label="t('hotkeySettings')" />
      <button class="qd-btn qd-btn-ghost" @click="showCheatSheet = true">
        <Keyboard :size="13" />
        <span>{{ t('cheatSheet') }}</span>
      </button>
    </header>

    <!-- 常用快捷键：分组列表，一行一个热键（图标 / 名称与说明 / 键帽 / 重置） -->
    <template v-if="activeTab === 'main'">
      <section v-for="sec in mainSections" :key="sec.titleKey" class="hk-panel">
        <div class="hk-panel-head"><span class="hk-panel-title">{{ t(sec.titleKey) }}</span></div>
        <div v-for="e in sec.items" :key="e.id" class="hk-row" :class="{ capturing: capturing === e.id }">
          <span class="hk-icon"><component :is="iconFor(e.id)" :size="14" /></span>
          <div class="hk-text">
            <span class="hk-name">{{ t(e.labelKey) }}</span>
            <span v-if="e.descKey" class="hk-desc">{{ t(e.descKey) }}</span>
          </div>
          <button class="hk-kbd" :class="{ capturing: capturing === e.id }" :title="t('clickToModify')" @click="startCapture(e.id)">
            <span v-if="capturing === e.id" class="hk-capturing">{{ t('pressKeys') }}</span>
            <span v-else class="hk-keys">{{ toLabel(e.mods, e.vk) }}</span>
          </button>
          <button class="hk-reset" :class="{ 'is-idle': isDefault(e) }" :title="t('restoreDefault')" @click="resetOne(e.id)">
            <RotateCcw :size="13" />
          </button>
        </div>
      </section>

      <section class="hk-panel">
        <div class="hk-panel-head">
          <span class="hk-panel-title">{{ t('hotkeyGroupFixed') }}</span>
          <span class="hk-panel-hint">{{ t('hotkeyFixedHint') }}</span>
        </div>
        <div v-for="f in FIXED_KEYS" :key="f.key" class="hk-row is-fixed">
          <span class="hk-icon"><Keyboard :size="14" /></span>
          <div class="hk-text">
            <span class="hk-name">{{ t(f.labelKey) }}</span>
            <span class="hk-desc">{{ t(f.descKey) }}</span>
          </div>
          <kbd class="hk-kbd hk-kbd-static">{{ f.key }}</kbd>
          <span class="hk-reset-spacer" />
        </div>
      </section>

      <p class="hk-tip"><Keyboard :size="14" class="tip-icon" />{{ t('hotkeyTip') }}</p>
      <p class="hk-tip hk-tip-fallback"><Keyboard :size="14" class="tip-icon" />{{ t('hotkeyFallbackHint') }}</p>
    </template>

    <!-- 窗口排版：15 个贴屏动作两列排布，键帽与上面完全同一套 -->
    <template v-else>
      <section class="hk-panel">
        <div class="hk-panel-head"><span class="hk-panel-title">{{ t('winmgrFloatHotkey') }}</span></div>
        <div v-for="e in entries.filter((x) => x.id === 'winmgr_float_hotkey')" :key="e.id"
          class="hk-row" :class="{ capturing: capturing === e.id }">
          <span class="hk-icon"><component :is="iconFor(e.id)" :size="14" /></span>
          <div class="hk-text">
            <span class="hk-name">{{ t(e.labelKey) }}</span>
            <span class="hk-desc">{{ t('winmgrFloatHotkeyDesc') }}</span>
          </div>
          <button class="hk-kbd" :class="{ capturing: capturing === e.id }" :title="t('clickToModify')" @click="startCapture(e.id)">
            <span v-if="capturing === e.id" class="hk-capturing">{{ t('pressKeys') }}</span>
            <span v-else class="hk-keys">{{ toLabel(e.mods, e.vk) }}</span>
          </button>
          <button class="hk-reset" :class="{ 'is-idle': isDefault(e) }" :title="t('restoreDefault')" @click="resetOne(e.id)">
            <RotateCcw :size="13" />
          </button>
        </div>
      </section>

      <section class="hk-panel">
        <div class="hk-panel-head">
          <span class="hk-panel-title">{{ t('winmgrLayoutTitle') }}</span>
          <span class="hk-panel-hint">{{ t('clickToModify') }}</span>
        </div>
        <div class="hk-grid">
          <div v-for="e in entries.filter((x) => x.group === 'winmgr' && x.id !== 'winmgr_float_hotkey')" :key="e.id"
            class="hk-row hk-row-grid" :class="{ capturing: capturing === e.id }">
            <div class="hk-text">
              <span class="hk-name">{{ t(e.labelKey) }}</span>
            </div>
            <button class="hk-kbd hk-kbd-sm" :class="{ capturing: capturing === e.id }" :title="t('clickToModify')" @click="startCapture(e.id)">
              <span v-if="capturing === e.id" class="hk-capturing">{{ t('pressKeys') }}</span>
              <span v-else class="hk-keys">{{ toLabel(e.mods, e.vk) }}</span>
            </button>
            <button class="hk-reset" :class="{ 'is-idle': isDefault(e) }" :title="t('restoreDefault')" @click="resetOne(e.id)">
              <RotateCcw :size="13" />
            </button>
          </div>
        </div>
      </section>

      <section class="hk-panel hk-panel-pad">
        <div class="hk-panel-head hk-panel-head-flush"><span class="hk-panel-title">{{ t('winmgrRatio') }}</span></div>
        <div class="wm-ratio">
          <input v-model.number="ratio" type="range" min="10" max="90" step="1" class="wm-slider" @input="ratioDirty = true" />
          <span class="wm-ratio-val">{{ ratio }}%</span>
        </div>
        <p class="hk-tip">{{ t('winmgrRatioDesc') }}</p>
        <p class="hk-tip">{{ t('winmgrTip') }}</p>
      </section>
    </template>

    <div class="hk-actions">
      <button class="qd-btn qd-btn-primary" @click="saveAll">{{ t('saveAll') }}</button>
      <button class="qd-btn qd-btn-ghost" @click="resetCurrentTab">
        <RotateCcw :size="13" />{{ t('hotkeyResetCurrent') }}
      </button>
      <p v-if="message" class="hk-msg" :class="{ 'is-error': msgTone === 'err' }">{{ message }}</p>
    </div>

    <CheatSheetModal :visible="showCheatSheet" :show-modify="false" @close="showCheatSheet = false" />
  </div>
</template>

<style scoped>
.hotkey-page { width: 100%; max-width: var(--settings-max); }

.hk-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  margin-bottom: var(--space-4);
}

/* 统一卡片层（card-bg），与设置页其它卡片一致；行间 1px 分隔线而非各自成卡 */
.hk-panel {
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  overflow: hidden;
  margin-bottom: var(--space-4);
}
.hk-panel-pad { padding: var(--space-4) var(--space-5) var(--space-5); }
.hk-panel-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-5);
  background: var(--color-bg-secondary);
  border-bottom: 1px solid var(--color-border);
}
.hk-panel-head-flush { padding: 0 0 var(--space-3); background: none; border-bottom: none; }
.hk-panel-title { font-size: var(--text-caption); font-weight: 600; color: var(--color-text-caption); letter-spacing: 0.6px; }
.hk-panel-hint { font-size: var(--text-caption); color: var(--color-text-caption); }

/* 单行栅格：图标 / 名称+说明 / 键帽 / 重置。说明与名称竖排，比原先横排挤在一起更清楚 */
.hk-row {
  display: grid;
  grid-template-columns: 20px minmax(0, 1fr) auto 26px;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-5);
  transition: background-color var(--transition-fast);
}
.hk-row + .hk-row { border-top: 1px solid var(--color-border); }
.hk-row:hover { background: var(--color-bg-hover); }
.hk-row.capturing { background: var(--color-accent-bg); }
.hk-row.is-fixed { opacity: 0.78; }

.hk-icon { display: inline-flex; align-items: center; justify-content: center; color: var(--color-text-muted); }
.hk-row.capturing .hk-icon { color: var(--color-accent-ink); }
.hk-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.hk-name { font-size: var(--text-md); font-weight: 500; color: var(--color-text-primary); }
.hk-row.capturing .hk-name { color: var(--color-accent-ink); }
.hk-desc { font-size: var(--text-sm); color: var(--color-text-muted); }

/* 15 个布局动作两列紧凑排列，复用同一套行和键帽 */
.hk-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); }
@media (max-width: 680px) { .hk-grid { grid-template-columns: 1fr; } }
.hk-row-grid { grid-template-columns: minmax(0, 1fr) auto 22px; gap: var(--space-2); padding: var(--space-2) var(--space-4); }
.hk-row-grid:nth-child(even) { border-left: 1px solid var(--color-border); }
.hk-row-grid:nth-child(-n+2) { border-top: none; }
@media (max-width: 680px) { .hk-row-grid:nth-child(even) { border-left: none; } }

/* 键帽：等宽 + 2px 下沿（像真键帽），宽度按内容走 */
.hk-kbd {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 108px;
  height: 26px;
  padding: 0 10px;
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  font-weight: 600;
  line-height: 1;
  color: var(--color-text-primary);
  background: var(--color-bg-tertiary);
  border: 1px solid var(--color-border);
  border-bottom-width: 2px;
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: border-color var(--transition-fast), background-color var(--transition-fast), color var(--transition-fast), box-shadow var(--transition-fast);
}
.hk-kbd-sm { min-width: 94px; }
.hk-kbd-static { cursor: default; opacity: 0.85; }
.hk-kbd:hover:not(.hk-kbd-static) { border-color: var(--color-border-focus); background: var(--color-bg-hover); }
.hk-kbd.capturing {
  border-color: var(--color-accent);
  border-bottom-color: var(--color-accent);
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  box-shadow: 0 0 0 2px var(--color-accent-border);
  animation: hk-pulse 1.1s ease-in-out infinite;
}
@keyframes hk-pulse { 0%, 100% { opacity: 1 } 50% { opacity: 0.6 } }
.hk-capturing { font-family: inherit; font-size: var(--text-xs); font-weight: 500; }

/* 重置：已是默认值时用 visibility 隐藏而不是 display:none，保留栅格列宽 */
.hk-reset {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border: none;
  background: transparent;
  color: var(--color-text-muted);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: color var(--transition-fast), background-color var(--transition-fast);
}
.hk-reset:hover { color: var(--color-text-primary); background: var(--color-bg-active); }
.hk-reset.is-idle { visibility: hidden; }
.hk-reset-spacer { width: 26px; }

.wm-ratio { display: flex; align-items: center; gap: var(--space-5); margin-bottom: var(--space-3); }
.wm-slider { flex: 1; accent-color: var(--color-accent); }
.wm-ratio-val { font-size: var(--text-md); font-weight: 600; color: var(--color-accent-ink); min-width: 44px; text-align: right; }

.hk-actions { display: flex; align-items: center; gap: var(--space-4); margin-top: var(--space-5); }
.hk-msg { margin: 0; font-size: var(--text-sm); color: var(--color-success-ink); }
.hk-msg.is-error { color: var(--color-danger-ink); }

.hk-tip {
  margin: var(--space-4) 0 0;
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  line-height: 1.6;
}
.tip-icon { flex-shrink: 0; margin-top: 1px; }
.hk-panel-pad .hk-tip { margin-top: var(--space-2); }
.hk-tip-fallback { color: var(--color-warning-ink); }
</style>
