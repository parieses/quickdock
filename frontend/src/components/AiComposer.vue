<script setup lang="ts">
/**
 * 聊天区底部输入区：钩子批准条 + 待发送图片 + 图片链接 + @ 引用 + 输入行。
 *
 * 状态全部归 AIPage（与落地页 hero 共用同一份 input / attachments / urlDraft），
 * 这里只负责渲染与把交互 emit 回去。`@` 补全弹层用 absolute 挂在输入区上沿——
 * 输入区贴着窗口底部，往下弹会被切掉；也不跟光标跑（textarea 里算光标坐标
 * 要镜像一个 div，得不偿失）。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Events } from '@wailsio/runtime'
import { Image as ImageIcon, Link2, ArrowUp, Plus, Sparkles, Loader2, Square, X } from '@lucide/vue'
import { useAiPromptEnhance } from '../composables/useAiPromptEnhance'
import type { AIConnector, AIHooksInfo, AIMentionItem, AIPrompt, AISkill } from '../types/ai'
import type { PendingImage } from '../types'
import type { AttachedFile } from '../composables/useAiAttachedFiles'
import type { AIProfile } from '../../bindings/quickdock/services/ai/models'
import AiAttachedFileChips from './AiAttachedFileChips.vue'
import AiPlusPanel from './AiPlusPanel.vue'
import AiSlashPanel from './AiSlashPanel.vue'
import AiRichInput from './AiRichInput.vue'
import AiMentionBox from './AiMentionBox.vue'
import AiPermissionBadge from './AiPermissionBadge.vue'
import AiWorktreeToggle from './AiWorktreeToggle.vue'
// 发送按钮 / 分支 chip / 模型胶囊与落地页共用同一份实现（盒模型与禁用态只写一次）
import AiSendButton from './AiSendButton.vue'
import AiGitBranchChip from './AiGitBranchChip.vue'
import AiModelSelect from './AiModelSelect.vue'

const props = defineProps<{
  hooks: AIHooksInfo | null
  attachments: PendingImage[]
  urlInputOpen: boolean
  urlDraft: string
  mentions: AIMentionItem[]
  /** 插入的本地文件（后端按后缀解析成文本，与落地页共用同一份状态） */
  attachedFiles: AttachedFile[]
  mentionOpen: boolean
  mentionItems: AIMentionItem[]
  mentionIdx: number
  input: string
  hasKey: boolean
  // 模型选择放在这个输入框里：它是「这条任务用哪个模型」的属性，
  // 与技能、权限、工作区同属一排，而不是右上角的全局开关。
  aiProfiles: AIProfile[]
  aiActive: string
  // 这条会话在档案内选中的具体型号（空 = 跟随档案自己的 ModelID）。
  // 与 aiActive 是两个维度：档案决定走哪家网关，型号决定用哪个具体模型。
  activeModel?: string
  streaming: boolean
  allowFileImage: boolean
  allowUrlImage: boolean
  gitRepo: boolean
  gitBranch: string
  // 「技能和连接器」面板：状态归 AIPage，这里只渲染。
  plusOpen: boolean
  skills: AISkill[]
  connectors: AIConnector[]
  // 提示词库：点一下把正文填进输入框（与技能胶囊不是一回事，见 AiPlusPanel）
  prompts: AIPrompt[]
  // 输入框里已选中的技能（行内胶囊，见 AiRichInput）：只给面板标「已选」用
  pickedSkills: string[]
  // + 面板「引用」：本对话文件 / 工作目录候选 / 已引用的 path
  files: AIMentionItem[]
  cwdFiles: AIMentionItem[]
  pickedFiles: string[]
  // 「/ 选技能」补全：打字时按名字过滤候选
  slashOpen: boolean
  slashItems: AISkill[]
  slashIdx: number
  /** 常驻上下文水位（0 = 还没数据）；悬停看分项，点开详情弹框 */
  ctxPercent: number
  ctxDetail: Record<string, number>
  // 正文非空：只挂了技能胶囊、正文空着时发送按钮该是灰的
  canSend: boolean
  // 这条对话的执行权限三档：'' 默认 / 'readonly' 只读 / 'full' 完全访问
  permissionLevel: string
  // 隔离工作区（见 AiWorktreeToggle）：只在 git 仓库里显示
  worktreeActive: boolean
  worktreePath: string
  worktreeBranch: string
  worktreeEnabled: boolean
  worktreeBranches: string[]
  worktreeBranchOpen: boolean
}>()

const emit = defineEmits<{
  (e: 'update:urlDraft', v: string): void
  (e: 'update:input', v: string): void
  (e: 'update:aiActive', v: string): void
  (e: 'open-ctx'): void
  (e: 'approve-hooks', on: boolean): void
  // 编辑钩子：已批准时 Banner 不显示，输入栏的常驻入口仍可触发（见下方模板）
  (e: 'edit-hooks'): void
  (e: 'remove-attachment', i: number): void
  (e: 'remove-attached-file', i: number): void
  (e: 'pick-local-file'): void
  (e: 'confirm-url'): void
  (e: 'remove-mention', i: number): void
  (e: 'pick-mention', it: AIMentionItem): void
  (e: 'composer-key', ev: KeyboardEvent): void
  (e: 'model-change'): void
  // 档案内二级切模型（多模型接入的 optgroup 选项）：值为勾选的模型 id，空串=回落档案默认
  (e: 'pick-model', v: string): void
  (e: 'send'): void
  (e: 'stop'): void
  (e: 'paste', ev: ClipboardEvent): void
  (e: 'drop', ev: DragEvent): void
  (e: 'open-file-picker'): void
  (e: 'toggle-url'): void
  (e: 'toggle-plus'): void
  (e: 'pick-skill', sk: AISkill): void
  (e: 'pick-prompt', p: AIPrompt): void
  (e: 'pick-file', it: AIMentionItem): void
  (e: 'manage-prompts'): void
  (e: 'update:skills', names: string[]): void
  (e: 'toggle-connector', c: AIConnector): void
  (e: 'install-skill'): void
  (e: 'manage-connectors'): void
  (e: 'change-permission', level: string): void
  (e: 'update:worktreeEnabled', v: boolean): void
  (e: 'toggle-worktree-branch'): void
  (e: 'pick-worktree-branch', name: string): void
  (e: 'remove-worktree'): void
}>()

const { t } = useI18n()

/** pill 悬停分项：够读就行，不引入弹框那套完整 fmtTokens。 */
function fmtCtx(n = 0): string {
  return n >= 1000 ? `${Math.round(n / 1000)}k` : String(n)
}

// 圆环周长（r=11）：dasharray 首段是占比弧长，第二段给满周长，余下自然留空。
// 不写死 69.1，改半径时这里跟着变，免得弧长和轨道对不上。
const CTX_RING_C = 2 * Math.PI * 11
const ctxRingDash = computed(() => {
  const pct = Math.max(0, Math.min(100, props.ctxPercent))
  return `${((pct / 100) * CTX_RING_C).toFixed(2)} ${CTX_RING_C.toFixed(2)}`
})
const ctxAria = computed(() => `${t('aiCtxTitle')} ${props.ctxPercent}%`)

// 没 Key 时输入框和发送键都是灰的：与落地页 AiHero 一样给一条自救入口。
// 走全局 open-settings 事件通道（Sidebar / 命令面板同一条），落点就是模型/Key 配置页。
function openAiSettings() {
  try { Events.Emit('app:open-settings', 'ai:model') } catch { /* 主窗口未就绪时忽略 */ }
}

// 从 + 面板点技能后要把焦点还给输入框，否则光标停在面板按钮上，
// 用户得先点一下输入框才能接着打正文。
const inputEl = ref<InstanceType<typeof AiRichInput> | null>(null)

// ── 增强提示词 ─────────────────────────────────────────────────────────
// 发送键旁的 ✨ 按钮：把输入框里那句话一次性改写成清晰、可执行的任务描述，
// 结果直接回填输入框（用户仍可改）。链路与新建任务落地页共用，见 composable。
const { enhancing, enhancePrompt } = useAiPromptEnhance({
  getText: () => props.input,
  apply: (v) => emit('update:input', v),
  canRun: () => !props.streaming,
  getModel: () => props.activeModel ?? '',
})

defineExpose({
  focus: () => inputEl.value?.focus(),
  // 技能胶囊在输入框内部（行内），所以「插入技能」这件事只能由富输入框自己做
  insertSkill: (name: string) => inputEl.value?.insertSkill(name),
  // 提示词是普通正文（不是胶囊），同样只能由富输入框插到光标处
  insertPromptText: (text: string) => inputEl.value?.insertPromptText(text),
  // 最后一段非空选区（点面板时焦点已移走，只能靠输入框缓存的那份）
  takeSelectedText: () => inputEl.value?.takeSelectedText() || '',
})

</script>

<template>
  <div class="ai-input-area" @dragover.prevent @drop="emit('drop', $event)">
    <!-- 项目钩子批准条（C3）：只在「配置了但还没批」时出现。 -->
    <div v-if="props.hooks && props.hooks.found && !props.hooks.approved" class="ai-hook-banner">
      <template v-if="props.hooks.error">
        <div class="ai-hook-banner-title">{{ t('aiHookBannerTitle') }}</div>
        <div class="ai-hook-banner-desc">{{ t('aiHookBannerBad', { path: props.hooks.path, err: props.hooks.error }) }}</div>
        <div class="ai-hook-banner-actions">
          <button class="ai-hook-no" @click="emit('edit-hooks')">{{ t('hooksEditEntry') }}</button>
        </div>
      </template>
      <template v-else>
        <div class="ai-hook-banner-title">{{ t('aiHookBannerTitle') }}</div>
        <div class="ai-hook-banner-desc">{{ t('aiHookBannerDesc', { path: props.hooks.path, n1: props.hooks.afterEdit.length, n2: props.hooks.beforeCommand.length }) }}</div>
        <div class="ai-hook-banner-actions">
          <button class="ai-hook-ok" @click="emit('approve-hooks', true)">{{ t('aiHookApprove') }}</button>
          <button class="ai-hook-no" @click="emit('approve-hooks', false)">{{ t('aiHookDecline') }}</button>
          <button class="ai-hook-no" @click="emit('edit-hooks')">{{ t('hooksEditEntry') }}</button>
        </div>
      </template>
    </div>
    <!-- 待发送图片预览 -->
    <div v-if="props.attachments.length" class="ai-attach-preview">
      <div v-for="(a, i) in props.attachments" :key="a.id" class="ai-attach-thumb">
        <img v-if="a.kind === 'file' && a.dataUrl" :src="a.dataUrl" class="ai-attach-img" />
        <img v-else-if="a.kind === 'url'" :src="a.url" class="ai-attach-img" />
        <button class="ai-attach-del" :title="t('delete')" @click="emit('remove-attachment', i)"><X :size="11" /></button>
      </div>
    </div>
    <!-- 图片链接输入框（点击「图片链接」后展开） -->
    <div v-if="props.urlInputOpen" class="ai-url-row">
      <input
        :value="props.urlDraft"
        type="text"
        class="ai-url-input"
        :placeholder="t('aiAddImageUrlPh')"
        @input="emit('update:urlDraft', ($event.target as HTMLInputElement).value)"
        @keydown.enter.prevent="emit('confirm-url')"
      />
      <button class="ai-url-ok" @click="emit('confirm-url')">{{ t('add') }}</button>
    </div>
    <!-- @ 引用（B2）：已选 chip 与补全弹层，与落地页共用同一个组件 -->
    <AiMentionBox
      :mentions="props.mentions"
      :open="props.mentionOpen"
      :items="props.mentionItems"
      :idx="props.mentionIdx"
      @pick="emit('pick-mention', $event)"
      @remove="emit('remove-mention', $event)"
    />
    <!-- 插入的本地文件：发送时由后端按后缀解析成文本展开 -->
    <AiAttachedFileChips
      :files="props.attachedFiles"
      @remove="emit('remove-attached-file', $event)"
    />
    <!-- 输入框本体：透明、无边框，靠外层圆角框承载容器质感（与「新建任务」输入框同款）。 -->
    <!-- 运行中**不禁用**输入：这一句会被插进正在跑的那一轮（见 ai_inject.go），
         而不是另起一轮。禁用输入等于告诉用户「现在只能看着」，而他往往正是要
         补一句刚想到的要求。 -->
    <AiRichInput
      ref="inputEl"
      :model-value="props.input"
      :placeholder="props.streaming ? t('aiInjectPlaceholder') : t('aiPlaceholder')"
      :disabled="!props.hasKey"
      :min-height="44"
      :max-height="200"
      @update:model-value="emit('update:input', $event)"
      @update:skills="emit('update:skills', $event)"
      @key="emit('composer-key', $event)"
      @paste="emit('paste', $event)"
    />
    <!-- 底部工具条：左边是「+ 技能」、模型选择、当前目录的 git 分支（在仓库里才显示），
         右边是权限 / 图片 / 链接 / 发送。 -->
    <div class="ai-input-bar">
      <div class="ai-input-bar-left">
        <!-- 无 Key（含失效）：输入框和发送键全灰，这里给一条和落地页同款的自救入口 -->
        <button
          v-if="!props.hasKey"
          class="qd-btn qd-btn-sm qd-btn-primary"
          @click="openAiSettings"
        >{{ t('aiGoSettings') }}</button>
        <!-- 运行中只收文字：技能要跟着一条新消息一起做上下文组装，图片要过闸门
             与落盘，两者都没法「插进已经跑起来的那一轮」。 -->
        <button
          class="ai-plus-btn"
          :class="{ 'is-open': props.plusOpen }"
          :disabled="props.streaming"
          :title="t('aiPlusTip')"
          @click="emit('toggle-plus')"
        >
          <Plus :size="16" />
        </button>
        <!-- 这条任务用哪个模型：落地页输入框同款胶囊。没配档案时不给一个空下拉，
             那只会让人以为点它就能选（此时该走「去设置」）。 -->
        <AiModelSelect
          v-if="props.aiProfiles.length"
          variant="solid"
          :profiles="props.aiProfiles"
          :active="props.aiActive"
          :active-model="props.activeModel"
          :title="t('aiSwitchModel')"
          @update:active="emit('update:aiActive', $event)"
          @pick-model="emit('pick-model', $event)"
          @model-change="emit('model-change')"
        />
        <AiGitBranchChip v-if="props.gitRepo" :branch="props.gitBranch" :tip="t('aiGitBranchTip')" />
        <!-- 钩子编辑入口：Banner 只在「配置了但未批准」时出现，已批准时也要能改命令，
             所以这里放一枚常驻的小按钮，只要当前目录存在 hooks.json 就显示。 -->
        <button
          v-if="props.hooks?.found"
          class="ai-hooks-edit-btn"
          :title="t('hooksEditEntry')"
          @click="emit('edit-hooks')"
        >{{ t('hooksEditEntry') }}</button>
        <!-- 隔离工作区：勾上后这条任务在独立 git worktree 里干活，原目录不动 -->
        <AiWorktreeToggle
          :git-repo="props.gitRepo"
          :active="props.worktreeActive"
          :path="props.worktreePath"
          :branch="props.worktreeBranch"
          :enabled="props.worktreeEnabled"
          :branches="props.worktreeBranches"
          :branch-open="props.worktreeBranchOpen"
          :disabled="props.streaming"
          @update:enabled="emit('update:worktreeEnabled', $event)"
          @toggle-branch="emit('toggle-worktree-branch')"
          @pick-branch="emit('pick-worktree-branch', $event)"
          @remove="emit('remove-worktree')"
        />
      </div>
      <div class="ai-input-bar-right">
        <!-- 执行权限：一条从紧到松的轴（只读 / 默认 / 完全访问）。
             生成中不给切——这一轮已经按旧口径在跑，切了也不生效。 -->
        <AiPermissionBadge
          :level="props.permissionLevel"
          :disabled="props.streaming"
          @change="emit('change-permission', $event)"
        />
        <!-- 常驻上下文水位：圆环弧长就是占用比（轨道只当底），比带框文字更像水位；
             到 80%（历史压缩线）整环换警示色。悬停给分项，点击展开完整弹框。 -->
        <button
          v-if="props.ctxPercent > 0"
          class="ai-ctx-ring"
          :class="{ 'is-warn': props.ctxPercent >= 80 }"
          :title="t('aiCtxPillTip', {
            n: props.ctxPercent,
            sys: fmtCtx(props.ctxDetail.system),
            tools: fmtCtx(props.ctxDetail.tools),
            msg: fmtCtx(props.ctxDetail.message),
            skill: fmtCtx(props.ctxDetail.skill),
          })"
          :aria-label="ctxAria"
          @click="emit('open-ctx')"
        >
          <!-- viewBox 32 而不是 28：按钮是 32×32（和加图/发送同一档），
               但环本身半径仍是 r=11 → 外径 24.5，四周留 3.75 内缩。
               这样「点击热区」和邻格齐平，环的视觉粗细又不跟着放大。 -->
          <svg viewBox="0 0 32 32" aria-hidden="true">
            <circle class="ai-ctx-ring-track" cx="16" cy="16" r="11" />
            <circle
              class="ai-ctx-ring-arc"
              cx="16"
              cy="16"
              r="11"
              :stroke-dasharray="ctxRingDash"
            />
          </svg>
          <span class="ai-ctx-ring-num">{{ props.ctxPercent }}</span>
        </button>
        <button v-if="props.allowFileImage" class="ai-tool-btn" :disabled="props.streaming" :title="t('aiAttachImage')" @click="emit('open-file-picker')">
          <ImageIcon :size="17" />
        </button>
        <button v-if="props.allowUrlImage" class="ai-tool-btn" :disabled="props.streaming" :title="t('aiAddImageUrl')" @click="emit('toggle-url')">
          <Link2 :size="17" />
        </button>
        <!-- 增强提示词：把输入框内容改写成清晰可执行的任务描述，结果回填输入框。
             空输入不给点（没东西可增强）；跑的过程中换成转圈并禁用，
             防止连点发起多次增强调用。 -->
        <button
          class="ai-tool-btn"
          :disabled="props.streaming || enhancing || !props.input.trim()"
          :title="t('aiEnhanceTip')"
          @click="enhancePrompt"
        >
          <Loader2 v-if="enhancing" :size="17" class="ai-enhance-spin" />
          <Sparkles v-else :size="17" />
        </button>
        <!-- 生成中：红色的停止按钮 + （有字时）一枚插入按钮。
             两个按钮并排而不是把发送换成停止：以前只有停止，用户想补一句就得先
             打断这一轮再说——而他往往并不想打断，只是想让它知道。 -->
        <template v-if="props.streaming">
          <AiSendButton
            v-if="props.canSend"
            :title="t('aiInjectTip')"
            @click="emit('send')"
          >
            <ArrowUp :size="18" />
          </AiSendButton>
          <AiSendButton variant="stop" :title="t('aiStop')" @click="emit('stop')">
            <Square :size="15" />
          </AiSendButton>
        </template>
        <AiSendButton
          v-else
          :disabled="!props.hasKey || (!props.canSend && !props.attachments.length && !props.attachedFiles.length)"
          :title="t('send')"
          @click="emit('send')"
        >
          <ArrowUp :size="18" />
        </AiSendButton>
      </div>
    </div>
    <!-- 「技能和连接器」面板：内容与「新建任务」那个输入框共用一份组件。 -->
    <AiSlashPanel
      v-if="props.slashOpen"
      :items="props.slashItems"
      :idx="props.slashIdx"
      :picked="props.pickedSkills"
      @pick="emit('pick-skill', $event)"
    />
    <AiPlusPanel
      v-if="props.plusOpen"
      :skills="props.skills"
      :connectors="props.connectors"
      :prompts="props.prompts"
      :picked="props.pickedSkills"
      :files="props.files"
      :cwd-files="props.cwdFiles"
      :picked-files="props.pickedFiles"
      @close="emit('toggle-plus')"
      @pick-skill="emit('pick-skill', $event)"
      @pick-prompt="emit('pick-prompt', $event)"
      @pick-file="emit('pick-file', $event)"
      @pick-local-file="emit('pick-local-file')"
      @toggle-connector="emit('toggle-connector', $event)"
      @install-skill="emit('install-skill')"
      @manage-connectors="emit('manage-connectors')"
      @manage-prompts="emit('manage-prompts')"
    />
  </div>
</template>

<style scoped>
.ai-input-area {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  /* 单圆角框容器：去顶边框、改为整框描边 + 圆角 + 浅底，输入框本体透明无边框，
     整体质感与落地页「新建任务」输入框一致（参考截图）。 */
  padding: 10px var(--space-5) var(--space-4);
  /* 与落地页 hero 的输入框同一个宽度（--ai-column-w，见 style.css）；
     原来是不带上限的 80%，大屏上比 hero 还宽，切页面时会跳一下。 */
  width: var(--ai-column-w);
  margin: 0 auto var(--space-5);
  border: 1px solid var(--color-border-light);
  border-radius: var(--radius-lg);
  background: var(--color-bg-tertiary);
  flex-shrink: 0;
  /* @ 补全弹层的定位锚点：它要贴着输入区上沿向上展开，
     而不是跟着光标跑（textarea 里算光标坐标要镜像一个 div，得不偿失）。 */
  position: relative;
  transition: border-color var(--transition-fast);
}

/* 与落地页 hero 输入框同一套聚焦反馈：整圈换成强调蓝，不加外环。 */
.ai-input-area:focus-within {
  border-color: var(--color-accent);
}

.ai-input-bar {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  margin-top: var(--space-1);
  /* 窄窗口放不下时右侧组整组落到第二行：外层 .ai-main 是 overflow:hidden，
     不折行的结果是权限/图片/发送被裁在视口外（left 有 min-width:0 能缩，
     right 是 flex-shrink:0 不肯缩，两个默认值正好把溢出顶到右边）。 */
  flex-wrap: wrap;
  row-gap: var(--space-2);
}

/* 左组内部同样允许折行：模型胶囊 + 分支 chip + hooks 按钮 + worktree 全出现时，
   压缩只会把 nowrap 的按钮文字挤出盒子，折行才是可见的降级。 */
.ai-input-bar-left {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  min-width: 0;
  flex-wrap: wrap;
  row-gap: var(--space-2);
}

/* 左下角的 +：与右侧图片/链接同尺寸的图标按钮，只多一个「打开中」的底色。
   它承载「技能和连接器」——不写成文字按钮是因为这里已经有 git 分支 chip，
   再塞一段文字会把发送按钮挤到换行。 */
.ai-plus-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border: none;
  border-radius: 50%;
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast);
}

.ai-plus-btn:hover,
.ai-plus-btn.is-open { background: var(--color-bg-active); color: var(--color-text-primary); }

.ai-input-bar-right { display: flex; align-items: center; gap: var(--space-3); margin-left: auto; flex-shrink: 0; }

/* 上下文水位：28px 圆环，弧线从 12 点顺时针长。轨道用 border 弱色，弧用 accent；
   到 80% 换成 warning，与状态栏那枚 pill 的变色线一致。 */
.ai-ctx-ring {
  position: relative;
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--color-text-secondary);
  cursor: pointer;
  transition: background-color var(--transition-fast);
}
.ai-ctx-ring:hover { background: var(--color-bg-active); }
.ai-ctx-ring svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  transform: rotate(-90deg);
}
.ai-ctx-ring-track {
  fill: none;
  stroke: var(--color-border);
  stroke-width: 2.5;
}
.ai-ctx-ring-arc {
  fill: none;
  stroke: var(--color-accent);
  stroke-width: 2.5;
  stroke-linecap: round;
  transition: stroke-dasharray var(--transition-fast), stroke var(--transition-fast);
}
.ai-ctx-ring-num {
  position: relative;
  font-size: calc(var(--text-caption) - 1px);
  line-height: 1;
  letter-spacing: -0.2px;
  font-variant-numeric: tabular-nums;
}
.ai-ctx-ring:hover .ai-ctx-ring-arc { stroke: var(--color-accent-ink); }
/* 80% 是历史压缩线：到这条线就该提醒用户，而不是等 notice 弹出来 */
.ai-ctx-ring.is-warn .ai-ctx-ring-arc { stroke: var(--color-warning-ink); }
.ai-ctx-ring.is-warn .ai-ctx-ring-num { color: var(--color-warning-ink); }

.ai-hook-banner {
  margin: 0;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--color-warning-border);
  border-radius: var(--radius-sm);
  background: var(--color-warning-bg);
}

.ai-hook-banner-title { font-size: var(--text-sm); font-weight: 600; color: var(--color-text-primary); }

.ai-hook-banner-desc { margin-top: var(--space-1); font-size: var(--text-xs); line-height: 1.5; color: var(--color-text-secondary); word-break: break-all; }

.ai-hook-banner-actions { display: flex; gap: var(--space-4); margin-top: var(--space-3); }

.ai-hook-ok {
  padding: var(--space-1) 10px; font-size: var(--text-xs); border-radius: var(--radius-xs); cursor: pointer;
  border: 1px solid var(--color-accent-fill); background: var(--color-accent-fill); color: var(--color-accent-text);
}

.ai-hook-no {
  padding: var(--space-1) 10px; font-size: var(--text-xs); border-radius: var(--radius-xs); cursor: pointer;
  border: 1px solid var(--color-border); background: transparent; color: var(--color-text-secondary);
}

.ai-hook-no:hover { color: var(--color-text-primary); }

/* 已批准时也要有编辑入口：贴着 git 分支 chip 的一枚低调文字按钮。 */
.ai-hooks-edit-btn {
  padding: 0 var(--space-2);
  height: 22px;
  flex-shrink: 0;
  border: 1px solid transparent;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--color-text-caption);
  font-size: var(--text-caption);
  cursor: pointer;
  transition: background-color var(--transition-fast), color var(--transition-fast);
}
.ai-hooks-edit-btn:hover { background: var(--color-bg-hover); color: var(--color-text-primary); }

/* 发送 / 插入 / 停止按钮的盒模型已抽到 AiSendButton（落地页共用）。
   这里只保留 + 按钮运行中的禁用态。 */
.ai-plus-btn:disabled { color: var(--color-text-disabled); cursor: default; }
.ai-plus-btn:disabled:hover { background: transparent; color: var(--color-text-muted); }
</style>
