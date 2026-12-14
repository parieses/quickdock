<script setup lang="ts">
import { logErr } from '../utils/logger'
import { ref, computed, onMounted, onUnmounted, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import { Keyboard, RotateCcw, Monitor, Clipboard, Command, Camera, SquareTerminal, FileCode2, Lock } from '@lucide/vue'
import { GetHotkeyConfig, SetHotkeyConfig, GetClipboardHotkeyConfig, SetClipboardHotkeyConfig, GetPaletteHotkeyConfig, SetPaletteHotkeyConfig, GetScreenshotHotkeyConfig, SetScreenshotHotkeyConfig, GetSshHotkeyConfig, SetSshHotkeyConfig, GetEditorHotkeyConfig, SetEditorHotkeyConfig, GetLockHotkeyConfig, SetLockHotkeyConfig } from '../../bindings/quickdock/services/appservice'
import {
  SuspendHotkeys,
  ResumeHotkeys,
} from '../../bindings/quickdock/services/clipboard/clipboardservice'
import { getErrorMessage } from '../utils/error'
import { unwrap } from '../utils/api'
import { isAppLocked } from '../utils/appLock'
import CheatSheetModal from './CheatSheetModal.vue'
import type { HotkeyConfig, ToastAPI } from '../types'

import { reportError } from '../utils/reportError'
const { t } = useI18n()
const toast = inject<ToastAPI>('toast')!

const currentLabel = ref('Ctrl+Space')
const currentModifiers = ref(2)
const currentVk = ref(32)
const clipLabel = ref('Ctrl+`')
const clipModifiers = ref(2)
const clipVk = ref(0xC0)
const paletteLabel = ref('Ctrl+K')
const paletteModifiers = ref(2)
const paletteVk = ref(0x4B)
// 截图默认 F1：无修饰键，故 modifiers 为 0（后端 parseHotkeySetting 已支持 mods=0）
const shotLabel = ref('F1')
const shotModifiers = ref(0)
const shotVk = ref(0x70)
// SSH 终端窗口默认 Ctrl+Alt+S：与 tray.go 的 SSH_ACCEL 默认值一致
const sshLabel = ref('Ctrl+Alt+S')
const sshModifiers = ref(3)
const sshVk = ref(0x53)
// 编辑器窗口默认 Ctrl+Alt+E：与 tray.go 的 EDITOR_ACCEL、hotkeySettings 表一致
const editorLabel = ref('Ctrl+Alt+E')
const editorModifiers = ref(3)
const editorVk = ref(0x45)
// 启动锁默认 Ctrl+Alt+L：与 tray.go 的默认值、hotkeySettings 表保持一致
const lockLabel = ref('Ctrl+Alt+L')
const lockModifiers = ref(3)
const lockVk = ref(0x4C)
const capturing = ref<'app' | 'clipboard' | 'palette' | 'screenshot' | 'ssh' | 'editor' | 'lock' | null>(null)
const showCheatSheet = ref(false)
const message = ref('')
// 提示色调：冲突/失败是 err（红），保存成功/恢复默认是 ok（绿）。
// 旧版一律绿色，结果"热键冲突"这条报错看起来像成功提示。
const msgTone = ref<'ok' | 'err'>('ok')
const msgTimer = ref<ReturnType<typeof setTimeout> | null>(null)

type CaptureType = 'app' | 'clipboard' | 'palette' | 'screenshot' | 'ssh' | 'editor' | 'lock'
// 录制只改本地 ref，落库只在「保存全部」。按热键分别记脏：「恢复默认」是单项
// 即时落库，只清那一项的脏标记，两种语义不能混；关窗时由父组件据此拦截。
const dirtyTypes = ref<CaptureType[]>([])
function markDirty(type: CaptureType) {
  if (!dirtyTypes.value.includes(type)) dirtyTypes.value = [...dirtyTypes.value, type]
}
function clearDirty(type: CaptureType) {
  dirtyTypes.value = dirtyTypes.value.filter((x) => x !== type)
}
const hasUnsaved = computed(() => dirtyTypes.value.length > 0)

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

// 保存/恢复默认失败的统一收尾：页内提示 + toast + 日志。
// 只记日志的话，打包版用户看不到 DevTools，界面上仍是一片「成功」的错觉。
function onSaveError(e: unknown) {
  const msg = getErrorMessage(e)
  msgTone.value = 'err'
  message.value = t('saveFailed2') + ': ' + msg
  toast.error(msg)
  logErr('HotkeySettings', e)
}

function toVK(e: KeyboardEvent): number | null {
  const map: Record<string, number> = {
    'Space':0x20,'Enter':0x0D,'Escape':0x1B,'Tab':0x09,
    'Backspace':0x08,'Delete':0x2E,'Insert':0x2D,
    'PageUp':0x21,'PageDown':0x22,'Home':0x24,'End':0x23,
    'ArrowLeft':0x25,'ArrowUp':0x26,'ArrowRight':0x27,'ArrowDown':0x28,
    'Backquote':0xC0,
    'F1':0x70,'F2':0x71,'F3':0x72,'F4':0x73,'F5':0x74,'F6':0x75,
    'F7':0x76,'F8':0x77,'F9':0x78,'F10':0x79,'F11':0x7A,'F12':0x7B,
    'Digit0':0x30,'Digit1':0x31,'Digit2':0x32,'Digit3':0x33,'Digit4':0x34,
    'Digit5':0x35,'Digit6':0x36,'Digit7':0x37,'Digit8':0x38,'Digit9':0x39,
  }
  if (e.code.startsWith('Key') && e.code.length === 4) return e.code.charCodeAt(3)
  return map[e.code] ?? null
}

function toLabel(mods: number, vk: number): string {
  const names: [number, string][] = [[2,'Ctrl'],[1,'Alt'],[4,'Shift'],[8,'Win']]
  const parts = names.filter(([m]) => (mods & m) !== 0).map(([, n]) => n)
  parts.push(vkToName(vk) || `VK_${vk}`)
  return parts.join('+')
}

function vkToName(vk: number): string {
  const n: Record<number, string> = {
    0x20:'Space',0x0D:'Enter',0x1B:'Esc',0x09:'Tab',
    0x08:'Backspace',0x2E:'Del',0x2D:'Ins',
    0x21:'PgUp',0x22:'PgDn',0x24:'Home',0x23:'End',
    0x25:'Left',0x26:'Up',0x27:'Right',0x28:'Down',0xC0:'`',
    0x70:'F1',0x71:'F2',0x72:'F3',0x73:'F4',
    0x74:'F5',0x75:'F6',0x76:'F7',0x77:'F8',
    0x78:'F9',0x79:'F10',0x7A:'F11',0x7B:'F12',
    0x30:'0',0x31:'1',0x32:'2',0x33:'3',0x34:'4',
    0x35:'5',0x36:'6',0x37:'7',0x38:'8',0x39:'9',
    0x41:'A',0x42:'B',0x43:'C',0x44:'D',0x45:'E',
    0x46:'F',0x47:'G',0x48:'H',0x49:'I',0x4A:'J',
    0x4B:'K',0x4C:'L',0x4D:'M',0x4E:'N',0x4F:'O',
    0x50:'P',0x51:'Q',0x52:'R',0x53:'S',0x54:'T',
    0x55:'U',0x56:'V',0x57:'W',0x58:'X',0x59:'Y',0x5A:'Z',
  }
  return n[vk] || ''
}

// 全局 keydown 监听（不依赖元素焦点）
function onGlobalKeyDown(e: KeyboardEvent) {
  // 锁定期间设置页被锁层盖着，但这条捕获监听仍在跑：用户在密码框里打的每个键
  // 都会被当成「录制快捷键」写进配置。必须短路。
  if (isAppLocked()) return
  if (!capturing.value) return
  const type = capturing.value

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
    // 与上面的 Escape 分支同样退出捕获 + 恢复热键，再提示换键。
    capturing.value = null
    ResumeHotkeys()
    toast.error(t('hotkeyUnsupportedKey'))
    return
  }

  const mods = (e.ctrlKey ? 2 : 0) | (e.altKey ? 1 : 0) | (e.shiftKey ? 4 : 0) | (e.metaKey ? 8 : 0)
  if ([0x10, 0x11, 0x12, 0x5B, 0x5C].includes(vk)) return

  if (type === 'app') {
    currentVk.value = vk; currentModifiers.value = mods; currentLabel.value = toLabel(mods, vk)
  } else if (type === 'clipboard') {
    clipVk.value = vk; clipModifiers.value = mods; clipLabel.value = toLabel(mods, vk)
  } else if (type === 'palette') {
    paletteVk.value = vk; paletteModifiers.value = mods; paletteLabel.value = toLabel(mods, vk)
  } else if (type === 'screenshot') {
    shotVk.value = vk; shotModifiers.value = mods; shotLabel.value = toLabel(mods, vk)
  } else if (type === 'ssh') {
    sshVk.value = vk; sshModifiers.value = mods; sshLabel.value = toLabel(mods, vk)
  } else if (type === 'editor') {
    editorVk.value = vk; editorModifiers.value = mods; editorLabel.value = toLabel(mods, vk)
  } else if (type === 'lock') {
    lockVk.value = vk; lockModifiers.value = mods; lockLabel.value = toLabel(mods, vk)
  }
  markDirty(type)
  capturing.value = null
  ResumeHotkeys()
}

onMounted(async () => {
  document.addEventListener('keydown', onGlobalKeyDown, true)
  try {
    const c = unwrap<HotkeyConfig>(await GetHotkeyConfig())
    if (c) { currentLabel.value = c.label; currentModifiers.value = c.modifiers; currentVk.value = c.vk }
  } catch (e) { logErr('HotkeySettings', e) }
  try {
    const c = unwrap<HotkeyConfig>(await GetClipboardHotkeyConfig())
    if (c) { clipLabel.value = c.label; clipModifiers.value = c.modifiers; clipVk.value = c.vk }
  } catch (e) { logErr('HotkeySettings', e) }
  try {
    const c = unwrap<HotkeyConfig>(await GetPaletteHotkeyConfig())
    if (c) { paletteLabel.value = c.label; paletteModifiers.value = c.modifiers; paletteVk.value = c.vk }
  } catch (e) { logErr('HotkeySettings', e) }
  try {
    const c = unwrap<HotkeyConfig>(await GetScreenshotHotkeyConfig())
    if (c) { shotLabel.value = c.label; shotModifiers.value = c.modifiers; shotVk.value = c.vk }
  } catch (e) { logErr('HotkeySettings', e) }
  try {
    const c = unwrap<HotkeyConfig>(await GetSshHotkeyConfig())
    if (c) { sshLabel.value = c.label; sshModifiers.value = c.modifiers; sshVk.value = c.vk }
  } catch (e) { logErr('HotkeySettings', e) }
  try {
    const c = unwrap<HotkeyConfig>(await GetEditorHotkeyConfig())
    if (c) { editorLabel.value = c.label; editorModifiers.value = c.modifiers; editorVk.value = c.vk }
  } catch (e) { logErr('HotkeySettings', e) }
  try {
    const c = unwrap<HotkeyConfig>(await GetLockHotkeyConfig())
    if (c) { lockLabel.value = c.label; lockModifiers.value = c.modifiers; lockVk.value = c.vk }
  } catch (e) { logErr('HotkeySettings', e) }
})

onUnmounted(() => {
  document.removeEventListener('keydown', onGlobalKeyDown, true)
  clearMsgTimer()
  if (capturing.value) {
    capturing.value = null
    ResumeHotkeys()
  }
})

async function startCapture(type: 'app' | 'clipboard' | 'palette' | 'screenshot' | 'ssh' | 'editor' | 'lock') {
  if (capturing.value === type) {
    capturing.value = null
    await ResumeHotkeys()
    return
  }
  capturing.value = type
  message.value = ''
  await SuspendHotkeys()
}

async function saveAll() {
  message.value = ''

  // 七个热键两两查重
  const pairs = [
    [currentModifiers.value, currentVk.value],
    [clipModifiers.value, clipVk.value],
    [paletteModifiers.value, paletteVk.value],
    [shotModifiers.value, shotVk.value],
    [sshModifiers.value, sshVk.value],
    [editorModifiers.value, editorVk.value],
    [lockModifiers.value, lockVk.value],
  ]
  for (let i = 0; i < pairs.length; i++) {
    for (let j = i + 1; j < pairs.length; j++) {
      if (pairs[i][0] === pairs[j][0] && pairs[i][1] === pairs[j][1]) {
        setMsgAndClear(t('hotkeyConflict'), 3000, 'err')
        return
      }
    }
  }

  try {
    // 必须 unwrap：后端失败时也只是一个 code!=0 的结果，不抛错就会提示「已保存」。
    unwrap(await SetHotkeyConfig(currentModifiers.value, currentVk.value))
    unwrap(await SetClipboardHotkeyConfig(clipModifiers.value, clipVk.value))
    unwrap(await SetPaletteHotkeyConfig(paletteModifiers.value, paletteVk.value))
    unwrap(await SetScreenshotHotkeyConfig(shotModifiers.value, shotVk.value))
    unwrap(await SetSshHotkeyConfig(sshModifiers.value, sshVk.value))
    unwrap(await SetEditorHotkeyConfig(editorModifiers.value, editorVk.value))
    unwrap(await SetLockHotkeyConfig(lockModifiers.value, lockVk.value))
    // 重新注册全局快捷键（含命令面板/SSH/编辑器窗口），使新配置立即生效。
    await ResumeHotkeys()
    dirtyTypes.value = []
    setMsgAndClear(t('hotkeySaved'), 2000)
  } catch (e) {
    msgTone.value = 'err'
    message.value = t('saveFailed2') + ': ' + getErrorMessage(e)
    reportError(e, 'HotkeySettings')
  }
}

async function resetAppDefault() {
  currentModifiers.value = 2; currentVk.value = 32; currentLabel.value = 'Ctrl+Space'
  try { unwrap(await SetHotkeyConfig(2, 32)); await ResumeHotkeys(); clearDirty('app'); setMsgAndClear(t('restoreOk'), 2000) } catch (e) { onSaveError(e) }
}

async function resetClipDefault() {
  clipModifiers.value = 2; clipVk.value = 0xC0; clipLabel.value = 'Ctrl+`'
  try { unwrap(await SetClipboardHotkeyConfig(2, 0xC0)); await ResumeHotkeys(); clearDirty('clipboard'); setMsgAndClear(t('restoreOk'), 2000) } catch (e) { onSaveError(e) }
}

async function resetPaletteDefault() {
  paletteModifiers.value = 2; paletteVk.value = 0x4B; paletteLabel.value = 'Ctrl+K'
  try { unwrap(await SetPaletteHotkeyConfig(2, 0x4B)); await ResumeHotkeys(); clearDirty('palette'); setMsgAndClear(t('restoreOk'), 2000) } catch (e) { onSaveError(e) }
}

async function resetSshDefault() {
  sshModifiers.value = 3; sshVk.value = 0x53; sshLabel.value = 'Ctrl+Alt+S'
  try { unwrap(await SetSshHotkeyConfig(3, 0x53)); await ResumeHotkeys(); clearDirty('ssh'); setMsgAndClear(t('restoreOk'), 2000) } catch (e) { onSaveError(e) }
}

async function resetEditorDefault() {
  editorModifiers.value = 3; editorVk.value = 0x45; editorLabel.value = 'Ctrl+Alt+E'
  try { unwrap(await SetEditorHotkeyConfig(3, 0x45)); await ResumeHotkeys(); clearDirty('editor'); setMsgAndClear(t('restoreOk'), 2000) } catch (e) { onSaveError(e) }
}

async function resetLockDefault() {
  lockModifiers.value = 3; lockVk.value = 0x4C; lockLabel.value = 'Ctrl+Alt+L'
  try { unwrap(await SetLockHotkeyConfig(3, 0x4C)); await ResumeHotkeys(); clearDirty('lock'); setMsgAndClear(t('restoreOk'), 2000) } catch (e) { onSaveError(e) }
}

async function resetScreenshotDefault() {
  shotModifiers.value = 0; shotVk.value = 0x70; shotLabel.value = 'F1'
  try { unwrap(await SetScreenshotHotkeyConfig(0, 0x70)); await ResumeHotkeys(); clearDirty('screenshot'); setMsgAndClear(t('restoreOk'), 2000) } catch (e) { onSaveError(e) }
}

function isDefault(type: 'app' | 'clipboard' | 'palette' | 'screenshot' | 'ssh' | 'editor' | 'lock'): boolean {
  switch (type) {
    case 'app': return currentModifiers.value === 2 && currentVk.value === 32
    case 'clipboard': return clipModifiers.value === 2 && clipVk.value === 0xC0
    case 'palette': return paletteModifiers.value === 2 && paletteVk.value === 0x4B
    case 'screenshot': return shotModifiers.value === 0 && shotVk.value === 0x70
    case 'ssh': return sshModifiers.value === 3 && sshVk.value === 0x53
    case 'editor': return editorModifiers.value === 3 && editorVk.value === 0x45
    case 'lock': return lockModifiers.value === 3 && lockVk.value === 0x4C
  }
  return false
}

// 关窗 / 离开本页时由父组件调用：无未保存改动直接放行，有则弹确认。
// 卸载本身没法拦，所以真正的拦截点在 SettingsModal 的 close/selectMenu。
async function confirmDiscard(): Promise<boolean> {
  if (!hasUnsaved.value) return true
  return toast.confirm(t('hotkeyUnsavedConfirm'))
}

// 暴露 capturing 状态给父组件（SettingsModal）
defineExpose({ capturing, confirmDiscard })
</script>

<template>
  <div class="hotkey-page">
    <!-- 页头：标题 + 备忘单入口（备忘单是"看懂这套键"的出口，放在页头而不是页脚，
         因为它不是保存动作的一部分） -->
    <header class="hk-header">
      <h3 class="page-title">{{ t('hotkeySettings') }}</h3>
      <button class="qd-btn qd-btn-ghost" @click="showCheatSheet = true">
        <Keyboard :size="13" />
        <span>{{ t('cheatSheet') }}</span>
      </button>
    </header>

    <!-- 列表而非卡片墙：一行一个热键（图标 / 功能 / 说明 / 键帽 / 重置），
         6 项一屏看完，改绑时不用在卡片之间跳视线 -->
    <section class="hk-panel">
      <div class="hk-panel-head">
        <span class="hk-panel-title">{{ t('cheatSheetGlobal') }}</span>
        <span class="hk-panel-hint">{{ t('clickToModify') }}</span>
      </div>

      <div class="hk-row" :class="{ capturing: capturing === 'app' }">
        <span class="hk-icon"><Monitor :size="14" /></span>
        <span class="hk-name">{{ t('globalActivate') }}</span>
        <span class="hk-desc" :title="t('hotkeyDesc')">{{ t('hotkeyDesc') }}</span>
        <button class="hk-kbd" :class="{ capturing: capturing === 'app' }" :title="t('clickToModify')" @click="startCapture('app')">
          <span v-if="capturing === 'app'" class="hk-capturing">{{ t('pressKeys') }}</span>
          <span v-else class="hk-keys">{{ currentLabel }}</span>
        </button>
        <button class="hk-reset" :class="{ 'is-idle': isDefault('app') }" :title="t('restoreDefault')" @click="resetAppDefault">
          <RotateCcw :size="13" />
        </button>
      </div>

      <div class="hk-row" :class="{ capturing: capturing === 'clipboard' }">
        <span class="hk-icon"><Clipboard :size="14" /></span>
        <span class="hk-name">{{ t('clipboardHotkey') }}</span>
        <span class="hk-desc" :title="t('clipboardHotkeyDesc')">{{ t('clipboardHotkeyDesc') }}</span>
        <button class="hk-kbd" :class="{ capturing: capturing === 'clipboard' }" :title="t('clickToModify')" @click="startCapture('clipboard')">
          <span v-if="capturing === 'clipboard'" class="hk-capturing">{{ t('pressKeys') }}</span>
          <span v-else class="hk-keys">{{ clipLabel }}</span>
        </button>
        <button class="hk-reset" :class="{ 'is-idle': isDefault('clipboard') }" :title="t('restoreDefault')" @click="resetClipDefault">
          <RotateCcw :size="13" />
        </button>
      </div>

      <div class="hk-row" :class="{ capturing: capturing === 'palette' }">
        <span class="hk-icon"><Command :size="14" /></span>
        <span class="hk-name">{{ t('paletteHotkey') }}</span>
        <span class="hk-desc" :title="t('paletteHotkeyDesc')">{{ t('paletteHotkeyDesc') }}</span>
        <button class="hk-kbd" :class="{ capturing: capturing === 'palette' }" :title="t('clickToModify')" @click="startCapture('palette')">
          <span v-if="capturing === 'palette'" class="hk-capturing">{{ t('pressKeys') }}</span>
          <span v-else class="hk-keys">{{ paletteLabel }}</span>
        </button>
        <button class="hk-reset" :class="{ 'is-idle': isDefault('palette') }" :title="t('restoreDefault')" @click="resetPaletteDefault">
          <RotateCcw :size="13" />
        </button>
      </div>

      <div class="hk-row" :class="{ capturing: capturing === 'screenshot' }">
        <span class="hk-icon"><Camera :size="14" /></span>
        <span class="hk-name">{{ t('screenshotHotkey') }}</span>
        <span class="hk-desc" :title="t('screenshotHotkeyDesc')">{{ t('screenshotHotkeyDesc') }}</span>
        <button class="hk-kbd" :class="{ capturing: capturing === 'screenshot' }" :title="t('clickToModify')" @click="startCapture('screenshot')">
          <span v-if="capturing === 'screenshot'" class="hk-capturing">{{ t('pressKeys') }}</span>
          <span v-else class="hk-keys">{{ shotLabel }}</span>
        </button>
        <button class="hk-reset" :class="{ 'is-idle': isDefault('screenshot') }" :title="t('restoreDefault')" @click="resetScreenshotDefault">
          <RotateCcw :size="13" />
        </button>
      </div>

      <div class="hk-row" :class="{ capturing: capturing === 'ssh' }">
        <span class="hk-icon"><SquareTerminal :size="14" /></span>
        <span class="hk-name">{{ t('sshHotkey') }}</span>
        <span class="hk-desc" :title="t('sshHotkeyDesc')">{{ t('sshHotkeyDesc') }}</span>
        <button class="hk-kbd" :class="{ capturing: capturing === 'ssh' }" :title="t('clickToModify')" @click="startCapture('ssh')">
          <span v-if="capturing === 'ssh'" class="hk-capturing">{{ t('pressKeys') }}</span>
          <span v-else class="hk-keys">{{ sshLabel }}</span>
        </button>
        <button class="hk-reset" :class="{ 'is-idle': isDefault('ssh') }" :title="t('restoreDefault')" @click="resetSshDefault">
          <RotateCcw :size="13" />
        </button>
      </div>

      <div class="hk-row" :class="{ capturing: capturing === 'editor' }">
        <span class="hk-icon"><FileCode2 :size="14" /></span>
        <span class="hk-name">{{ t('editorHotkey') }}</span>
        <span class="hk-desc" :title="t('editorHotkeyDesc')">{{ t('editorHotkeyDesc') }}</span>
        <button class="hk-kbd" :class="{ capturing: capturing === 'editor' }" :title="t('clickToModify')" @click="startCapture('editor')">
          <span v-if="capturing === 'editor'" class="hk-capturing">{{ t('pressKeys') }}</span>
          <span v-else class="hk-keys">{{ editorLabel }}</span>
        </button>
        <button class="hk-reset" :class="{ 'is-idle': isDefault('editor') }" :title="t('restoreDefault')" @click="resetEditorDefault">
          <RotateCcw :size="13" />
        </button>
      </div>

      <!-- 启动锁：未设密码时按下无效（后端不注册），因此描述里点明前置条件 -->
      <div class="hk-row" :class="{ capturing: capturing === 'lock' }">
        <span class="hk-icon"><Lock :size="14" /></span>
        <span class="hk-name">{{ t('lockHotkey') }}</span>
        <span class="hk-desc" :title="t('lockHotkeyDesc')">{{ t('lockHotkeyDesc') }}</span>
        <button class="hk-kbd" :class="{ capturing: capturing === 'lock' }" :title="t('clickToModify')" @click="startCapture('lock')">
          <span v-if="capturing === 'lock'" class="hk-capturing">{{ t('pressKeys') }}</span>
          <span v-else class="hk-keys">{{ lockLabel }}</span>
        </button>
        <button class="hk-reset" :class="{ 'is-idle': isDefault('lock') }" :title="t('restoreDefault')" @click="resetLockDefault">
          <RotateCcw :size="13" />
        </button>
      </div>
    </section>

    <div class="hk-actions">
      <button class="qd-btn qd-btn-primary" @click="saveAll">{{ t('saveAll') }}</button>
      <p v-if="message" class="hk-msg" :class="{ 'is-error': msgTone === 'err' }">{{ message }}</p>
    </div>

    <p class="hk-tip">
      <Keyboard :size="14" class="tip-icon" />
      {{ t('hotkeyTip') }}
    </p>

    <!-- 后端注册失败时只会在内存里回退，不会改写库里的配置；此页读的是库，
         所以显示值可能与真正生效的键不一致，必须明确告知以托盘为准。 -->
    <p class="hk-tip hk-tip-fallback">
      <Keyboard :size="14" class="tip-icon" />
      {{ t('hotkeyFallbackHint') }}
    </p>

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
  margin-bottom: 14px;
}
.page-title { margin: 0; font-size: var(--text-lg); font-weight: 600; color: var(--color-text-primary); }

/* 列表容器：细边框 + 圆角，行间用 1px 分隔线而不再各自成卡，密度更高 */
.hk-panel {
  background: var(--color-popover-bg);
  border: 1px solid var(--popover-border-color);
  border-radius: var(--radius-lg);
  overflow: hidden;
}
.hk-panel-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5);
  background: var(--color-bg-secondary);
  border-bottom: 1px solid var(--color-border);
}
.hk-panel-title { font-size: var(--text-caption); font-weight: 600; color: var(--color-text-caption); letter-spacing: 0.6px; }
.hk-panel-hint { font-size: var(--text-caption); color: var(--color-text-caption); }

/* 单行栅格：图标 / 功能名 / 说明（可伸长可省略） / 键帽 / 重置 */
.hk-row {
  display: grid;
  grid-template-columns: 20px 84px minmax(0, 1fr) auto 26px;
  align-items: center;
  gap: 10px;
  padding: 7px var(--space-5);
  transition: background-color var(--transition-fast);
}
.hk-row + .hk-row { border-top: 1px solid var(--color-border); }
.hk-row:hover { background: var(--color-bg-hover); }
/* 捕获态：整行点亮，让"正在录哪个键"没有歧义 */
.hk-row.capturing { background: var(--color-accent-bg); }

.hk-icon { display: inline-flex; align-items: center; justify-content: center; color: var(--color-text-muted); }
.hk-row.capturing .hk-icon { color: var(--color-accent-ink); }
.hk-name { font-size: var(--text-md); font-weight: 500; color: var(--color-text-primary); white-space: nowrap; }
.hk-desc {
  font-size: var(--text-sm);
  color: var(--color-text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 键帽：等宽 + 2px 下沿（像真键帽）。宽度按内容走，不再整行铺满 */
.hk-kbd {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 96px;
  height: 26px;
  padding: 0 10px;
  font-family: 'Consolas', ui-monospace, SFMono-Regular, monospace;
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
.hk-kbd:hover { border-color: var(--color-border-focus); background: var(--color-bg-hover); }
.hk-kbd.capturing {
  border-color: var(--color-accent);
  border-bottom-color: var(--color-accent);
  /* 捕获态是「按下待录入」，用低透明强调底；废弃的 --color-surface 比卡片还暗，会像挖了个洞。 */
  background: var(--color-accent-bg);
  color: var(--color-accent-ink);
  box-shadow: 0 0 0 2px var(--color-accent-border);
  animation: hk-pulse 1.1s ease-in-out infinite;
}
@keyframes hk-pulse { 0%, 100% { opacity: 1 } 50% { opacity: 0.6 } }
.hk-capturing { font-family: inherit; font-size: var(--text-xs); font-weight: 500; }

/* 重置：已是默认值时用 visibility 隐藏而不是 display:none ——
   保留栅格列宽，避免某行"少一个按钮"导致键帽位置左右跳动 */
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
  transition: color var(--transition-fast), background-color var(--transition-fast), opacity var(--transition-fast);
}
.hk-reset:hover { color: var(--color-text-primary); background: var(--color-bg-active); }
.hk-reset.is-idle { visibility: hidden; }

.hk-actions { display: flex; align-items: center; gap: var(--space-5); margin-top: var(--space-5); }
.hk-msg { margin: 0; font-size: var(--text-sm); color: var(--color-success-ink); }
.hk-msg.is-error { color: var(--color-danger-ink); }

.hk-tip {
  margin: var(--space-5) 0 0;
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  font-size: var(--text-caption);
  color: var(--color-text-caption);
  line-height: 1.6;
}
.tip-icon { flex-shrink: 0; margin-top: 1px; }
/* 回退提示：与普通说明区分，颜色用 warning 语义色提醒「显示值未必等于生效值」 */
.hk-tip-fallback { margin-top: var(--space-2); color: var(--color-warning-ink); }
</style>
