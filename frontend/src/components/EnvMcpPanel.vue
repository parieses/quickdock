<script setup lang="ts">
/**
 * 环境页 · MCP 接入面板（启停、监听地址、工具权限、客户端配置与工具清单）。
 *
 * 逻辑在 useMCPPanel：自带 selectedId 监听（切到 mcp 时拉状态）；客户端接入片段的
 * 选中态（mcpClientId/Picked/Config）原本定义在页面 script，只服务本面板，一并搬入。
 * 从 EnvironmentPage.vue 拆出，父组件用 v-if="selected.id === 'mcp'" 控制挂载。
 */
import { toRef, ref, computed, watch, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useMCPPanel } from '../composables/useMCPPanel'

const { t } = useI18n()

const props = defineProps<{ selectedId: string }>()

const {
  mcpInfo, mcpTools, mcpToolGroups, mcpClients, mcpLoading, mcpBusy, mcpLevelHint, mcpCheck,
  mcpToken, mcpTokenMasked,
  loadMCP, copyMCP, setMCPLevel, setMCPToolEnabled, startMCP, stopMCP, restartMCP, checkMCP,
  toggleMCPTokenVisible, copyMCPToken, setMCPTokenRequired, rotateMCPToken,
} = useMCPPanel(toRef(props, 'selectedId'))

// useMCPPanel 的 watch(selectedId) 无 immediate：v-if 挂载时 id 已是 'mcp'、不会
// 再变，watch 不会触发。这里手动补一次首载（原页面靠 selectedId 从别处切过来的
// watch 触发，拆成按需挂载后必须显式调用）。
onMounted(() => { void loadMCP() })

// 客户端接入：选中态只存后端给的 id（不存数组下标）。开启/轮换令牌会重新拉一遍
// mcpClients，列表内容变了但 id 不变，用户停在哪个客户端就还是哪个。
const mcpClientId = ref('')
const mcpClientPicked = computed(() =>
  mcpClients.value.find((c) => c.id === mcpClientId.value) ?? mcpClients.value[0] ?? null)
const mcpClientConfig = computed(() => mcpClientPicked.value?.config ?? '')
watch(mcpClients, (list) => {
  if (!list.some((c) => c.id === mcpClientId.value)) {
    mcpClientId.value = list[0]?.id ?? ''
  }
}, { immediate: true })
</script>

<template>
  <section class="detail-block mcp-panel">
    <div class="block-head">
      <span class="block-title">{{ t('mcpPanelTitle') }}</span>
      <span class="block-count">{{ mcpInfo.running ? t('svcRunning') : t('svcNotStarted') }}</span>
      <button class="link-btn import-btn" :disabled="mcpLoading" @click="loadMCP">{{ t('refresh') }}</button>
    </div>

    <div class="mcp-actions">
      <button class="op-btn small" :disabled="mcpBusy || mcpInfo.running" @click="startMCP">{{ t('envStart') }}</button>
      <button class="op-btn small" :disabled="mcpBusy || !mcpInfo.running" @click="stopMCP">{{ t('svcStop') }}</button>
      <button class="op-btn small" :disabled="mcpBusy || !mcpInfo.running" @click="restartMCP">{{ t('svcRestart') }}</button>
      <button
        class="op-btn small"
        :disabled="mcpBusy || mcpCheck.busy || !mcpInfo.running"
        @click="checkMCP"
      >
        {{ mcpCheck.busy ? t('mcpChecking') : t('mcpCheck') }}
      </button>
    </div>
    <p v-if="mcpCheck.text" class="mcp-check" :class="mcpCheck.ok ? 'ok' : 'err'">{{ mcpCheck.text }}</p>

    <div v-if="mcpInfo.running" class="mcp-url-row">
      <code class="mcp-url">{{ mcpInfo.endpoint }}</code>
      <button class="op-btn small" @click="copyMCP(mcpInfo.endpoint)">{{ t('copyAddr') }}</button>
    </div>
    <div v-else class="env-msg">
      {{ t('mcpNotRunning') }}
    </div>
    <p class="mcp-note">{{ t('mcpLocalOnly') }}</p>

    <!-- 访问令牌：默认不强制校验，老客户端配置照常连；开启后所有 /mcp 请求
         都要带令牌，六份接入片段由后端统一补上请求头，不自前端拼字符串。 -->
    <div class="mcp-cfg-head"><span>{{ t('mcpTokenTitle') }}</span></div>
    <div class="mcp-url-row">
      <code class="mcp-url mcp-token-value">{{ mcpToken.visible ? mcpToken.value : mcpTokenMasked }}</code>
      <button class="op-btn small" :disabled="!mcpToken.value" @click="toggleMCPTokenVisible">
        {{ mcpToken.visible ? t('mcpTokenHide') : t('mcpTokenShow') }}
      </button>
      <button class="op-btn small" :disabled="!mcpToken.value" @click="copyMCPToken">{{ t('mcpTokenCopy') }}</button>
      <button class="op-btn small" :disabled="mcpToken.busy" @click="rotateMCPToken">{{ t('mcpTokenRotate') }}</button>
    </div>
    <label class="mcp-token-require">
      <input
        type="checkbox"
        :checked="mcpToken.require"
        :disabled="mcpToken.busy"
        @change="setMCPTokenRequired"
      />
      <span>{{ t('mcpTokenRequire') }}</span>
    </label>
    <p class="mcp-hint">{{ mcpToken.require ? t('mcpTokenOnHint') : t('mcpTokenOffHint') }}</p>
    <p class="mcp-hint">{{ t('mcpTokenSecretHint') }}</p>

    <div class="mcp-level-row">
      <span class="mcp-label">{{ t('mcpToolLevel') }}</span>
      <select
        v-model.number="mcpInfo.maxLevel"
        class="env-input mcp-select"
        :disabled="mcpBusy"
        @change="setMCPLevel"
      >
        <option :value="0">{{ t('mcpLevelReadOnly') }}</option>
        <option :value="1">{{ t('mcpLevelLowWrite') }}</option>
      </select>
      <span class="mcp-hint">{{ t('mcpHighRiskClosed') }}</span>
    </div>
    <p v-if="mcpLevelHint" class="mcp-level-hint">{{ mcpLevelHint }}</p>

    <!-- 客户端接入片段一次只显示一种：六种格式平铺下来要滚很久，而且
         Claude Code 的命令行 / VS Code 的 servers / curl 验证命令长得互不相干，
         混在一起只会让人复制错。选中项按后端给的稳定 id 记忆，令牌轮换
         触发 loadMCP 重拉片段后也不会跳回第一个。 -->
    <template v-if="mcpInfo.running">
      <div class="mcp-cfg-head">
        <span>{{ t('mcpClientsTitle') }}</span>
        <div class="mcp-client-actions">
          <select
            v-model="mcpClientId"
            class="env-input mcp-client-select"
            :disabled="!mcpClients.length"
          >
            <option v-for="c in mcpClients" :key="c.id" :value="c.id">{{ c.label }}</option>
          </select>
          <button class="op-btn small" :disabled="!mcpClientConfig" @click="copyMCP(mcpClientConfig)">
            {{ t('copy') }}
          </button>
        </div>
      </div>
      <p class="mcp-hint mcp-client-hint">{{ t('mcpClientPickHint') }}</p>
      <template v-if="mcpClientPicked">
        <p v-if="mcpClientPicked.path" class="mcp-client-path">
          {{ t('mcpClientPath', { path: mcpClientPicked.path }) }}
        </p>
        <pre class="mcp-code">{{ mcpClientPicked.config }}</pre>
      </template>
    </template>

    <div class="mcp-cfg-head">
      <!-- agent 工具单独报一个数：它们不归 MCP 管，混进 total 会让「被挡住」的
           计数虚高，用户于是去调等级——怎么调都不会变。 -->
      <span>
        {{ t('mcpExposedTools') }} {{ mcpInfo.tools }} / {{ mcpInfo.total }}
        <em v-if="mcpInfo.agent" class="mcp-agent-count">{{ t('mcpAgentTools', { n: mcpInfo.agent }) }}</em>
      </span>
    </div>
    <p class="mcp-hint">{{ t('mcpToolToggleHint') }}</p>
    <div class="mcp-tools">
      <template v-for="g in mcpToolGroups" :key="g.category">
        <div class="mcp-tool-group">{{ g.label }}</div>
        <div v-if="g.desc" class="mcp-tool-group-desc">{{ g.desc }}</div>
        <div
          v-for="tool in g.tools"
          :key="tool.name"
          class="mcp-tool-row"
          :class="{ 'is-blocked': !tool.exposed && !tool.agentOnly, 'is-off': tool.disabled }"
          :title="tool.reason || undefined"
        >
          <span class="mcp-tool-name">{{ tool.name }}</span>
          <span class="badge" :class="tool.level > 0 ? 'warn' : 'plat'">
            {{ tool.level > 1 ? t('mcpToolHighRisk') : tool.level > 0 ? t('mcpToolWritable') : t('mcpToolReadOnly') }}
          </span>
          <!-- agent 专用工具对外部客户端不可见（exposed=false），但那是设计而不是被挡住，
               所以单独标出来：否则用户会以为它「没资格」，去调等级也调不出来。 -->
          <span v-if="tool.agentOnly" class="badge plat">{{ t('mcpToolAgentOnly') }}</span>
          <!-- 环境未就绪：开关开着也调不到（如 file_search 依赖 Everything 正在运行）。
               不标的话，用户会以为是自己没开，反复点开关。 -->
          <span v-if="tool.notReady" class="badge warn" :title="tool.notReadyNote || undefined">{{ t('mcpToolNotReady') }}</span>
          <!-- AI 侧状态：只读徽标。两个开关是两份策略，这里显示出来是为了
               让「为什么 AI 用不了但客户端能用」一眼可见，而不是让用户去猜。 -->
          <span v-if="tool.aiOff" class="badge plat mcp-ai-off" :title="t('mcpAiSideHint')">{{ t('mcpAiSideOff') }}</span>
          <span class="mcp-tool-desc">{{ tool.description }}</span>
          <button
            v-if="tool.level <= mcpInfo.maxLevel"
            class="op-btn small mcp-tool-toggle"
            :disabled="mcpBusy"
            @click="setMCPToolEnabled(tool)"
          >
            {{ tool.disabled ? t('mcpToolEnable') : t('mcpToolDisable') }}
          </button>
        </div>
      </template>
      <div v-if="!mcpTools.length" class="mcp-hint">{{ t('mcpNoTools') }}</div>
    </div>
  </section>
</template>

<style scoped>
/* 原属 EnvironmentPage.vue 的 <style scoped>，拆组件时只搬了 template 与
   composable，样式留在父组件：scoped 属性只匹配父组件 DOM，子组件内部全部
   失效。这里按原文补齐（父组件同类样式仍被它自己的面板使用，故两边各留一份）。 */
.detail-block {
  background: var(--color-card-bg);
  border: 1px solid var(--card-border-color);
  border-radius: var(--radius-md);
  padding: 14px var(--space-6);
  box-shadow: var(--shadow-card);
}

.block-head { display: flex; align-items: center; gap: var(--space-4); margin-bottom: var(--space-5); }
.block-head--spaced { margin-top: var(--space-6); }
.block-title { font-size: var(--text-md); font-weight: 600; color: var(--color-text-primary); }
.block-count {
  min-width: 20px; text-align: center; font-size: var(--text-xs); padding: 1px 7px; border-radius: var(--radius-md);
  background: var(--color-bg-tertiary); color: var(--color-text-secondary);
}

.link-btn {display: inline-flex; align-items: center; justify-content: center; gap: var(--space-2); 
  flex-shrink: 0; font-size: var(--text-xs); height: 24px; padding: 0 var(--space-4); border-radius: var(--radius-sm); cursor: pointer;
  border: 1px solid var(--color-border); background: transparent; color: var(--color-accent-ink);
  font-family: inherit; transition: background var(--transition-fast);
}
.link-btn:hover { background: var(--color-accent-bg); }
.link-btn:disabled { color: var(--color-text-disabled); border-color: var(--color-border); cursor: default; }

.import-btn {display: inline-flex; align-items: center; justify-content: center; gap: var(--space-2);  margin-left: auto; font-size: var(--text-xs); height: 24px; padding: 0 var(--space-4); border-radius: var(--radius-sm); }

.badge { font-size: var(--text-xs); padding: 1px 7px; border-radius: var(--radius-md); background: var(--color-bg-tertiary); color: var(--color-text-muted); }

.badge.ok { background: var(--color-success-bg); color: var(--color-success-ink); }
.badge.warn { background: var(--color-warning-bg); color: var(--color-warning-ink); }


.env-input, .env-select {
  width: 100%; min-width: 0;
  background: var(--color-bg-tertiary); border: 1px solid var(--color-border);
  color: var(--color-text-primary); border-radius: var(--radius-sm); padding: 7px 9px; font-size: var(--text-sm);
  font-family: inherit; outline: none;
}



/* ---- MCP 接入面板 ---- */
.mcp-url-row { display: flex; align-items: center; gap: 10px; margin: 10px 0; }
.mcp-url {
  flex: 1; padding: var(--space-3) 10px; border-radius: var(--radius-sm); font-size: var(--text-sm);
  background: var(--color-bg-secondary); color: var(--color-text-primary);
  border: 1px solid var(--color-border); overflow-x: auto; white-space: nowrap;
}
.mcp-level-row { display: flex; align-items: center; gap: 10px; margin: var(--space-5) 0; flex-wrap: wrap; }
.mcp-label { font-size: var(--text-md); color: var(--color-text-secondary); flex: none; }
.mcp-select { flex: none; min-width: 300px; }
.mcp-hint { font-size: var(--text-caption); color: var(--color-text-caption); }
.mcp-agent-count { font-style: normal; margin-left: var(--space-3); font-size: var(--text-xs); color: var(--color-text-muted); }
.mcp-cfg-head {
  display: flex; align-items: center; justify-content: space-between;
  margin: 14px 0 var(--space-3); font-size: var(--text-md); color: var(--color-text-secondary);
}
.mcp-code {
  margin: 0; padding: 10px var(--space-5); border-radius: var(--radius-sm); font-size: var(--text-sm); line-height: 1.6;
  background: var(--color-bg-secondary); color: var(--color-text-primary);
  border: 1px solid var(--color-border); overflow-x: auto; white-space: pre-wrap; word-break: break-all;
}
.mcp-tools { display: flex; flex-direction: column; gap: var(--space-2); }
.mcp-actions { display: flex; gap: var(--space-3); flex-wrap: wrap; margin: 10px 0; }
.mcp-check { margin: 0 0 var(--space-4); font-size: var(--text-sm); }
.mcp-check.ok { color: var(--color-success-ink); }
.mcp-check.err { color: var(--color-danger-ink); }
.mcp-note { margin: 0 0 var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); }
.mcp-token-value { font-family: var(--font-mono); letter-spacing: .5px; }
.mcp-token-require { display: flex; align-items: center; gap: var(--space-3); margin: var(--space-1) 0 var(--space-3); font-size: var(--text-sm); color: var(--color-text-secondary); cursor: pointer; }
.mcp-level-hint { margin: 0 0 var(--space-3); font-size: var(--text-xs); color: var(--color-warning-ink); }
.mcp-client-path { margin: 0 0 var(--space-3); font-size: var(--text-caption); color: var(--color-text-caption); word-break: break-all; }
.mcp-client-actions { display: flex; align-items: center; gap: var(--space-4); flex: none; }
/* 两条类选择器压过后面的 .env-input{width:100%}：下拉要有确定宽度，
   否则在 flex:none 的容器里 width:100% 会跟内容互相撑，布局随内容抖动。 */
.mcp-client-actions .mcp-client-select { width: 240px; min-width: 200px; max-width: 320px; flex: none; }
.mcp-client-hint { margin: 0 0 var(--space-4); }
.mcp-tool-row.is-blocked { opacity: .55; }
.mcp-tool-row { display: flex; align-items: center; gap: var(--space-4); font-size: var(--text-sm); padding: 3px 0; }
.mcp-tool-row.is-off .mcp-tool-name { text-decoration: line-through; }
.mcp-tool-group { margin: 10px 0 var(--space-1); font-size: var(--text-caption); color: var(--color-text-caption); }
.mcp-tool-group-desc { margin: 0 0 var(--space-2); font-size: var(--text-caption); color: var(--color-text-caption); opacity: .8; }
.mcp-ai-off { cursor: help; }
.mcp-tool-toggle { flex: none; margin-left: auto; }
.mcp-tool-name { font-family: var(--font-mono); color: var(--color-text-primary); flex: none; min-width: 140px; }
.mcp-tool-desc { flex: 1; min-width: 0; color: var(--color-text-muted); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

@media (max-width: 1100px) {
  .mcp-select { min-width: 0; flex: 1 1 200px; }
  .mcp-client-actions .mcp-client-select { width: auto; min-width: 160px; max-width: none; flex: 1 1 160px; }
  .mcp-tool-name { min-width: 100px; }
}
</style>
