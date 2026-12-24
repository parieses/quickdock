// 推理档位预设（设置页「推理档位」配置用）。
//
// 后端 AIModelEntry.ReasoningLevels 是「档位名 → {param, value}」的两层映射，
// applyReasoningLevel 只会在模型显式配过档位时才往请求体里加字段——
// 这样老档案和不支持该参数的网关不会因为默认注入而 400。
// 预设因此只作为「一键填入」的模板，由用户主动选择，不自动套用。
//
// 类型直接复用生成的绑定，不另写一份结构。
import type { AIReasoningLevel } from '../../bindings/quickdock/services/ai/models'

export interface AIReasoningPreset {
  id: string
  nameKey: string
  descKey: string
  levels: AIReasoningLevel[]
}

export const aiReasoningPresets: AIReasoningPreset[] = [
  {
    id: 'reasoning_effort',
    nameKey: 'aiReasonPresetEffort',
    descKey: 'aiReasonPresetEffortDesc',
    levels: [
      { name: 'off', param: 'reasoning_effort', value: 'none' },
      { name: 'low', param: 'reasoning_effort', value: 'low' },
      { name: 'medium', param: 'reasoning_effort', value: 'medium' },
      { name: 'high', param: 'reasoning_effort', value: 'high' },
    ],
  },
  {
    id: 'enable_thinking',
    nameKey: 'aiReasonPresetThinking',
    descKey: 'aiReasonPresetThinkingDesc',
    levels: [
      { name: 'off', param: 'enable_thinking', value: 'false' },
      { name: 'on', param: 'enable_thinking', value: 'true' },
    ],
  },
]
