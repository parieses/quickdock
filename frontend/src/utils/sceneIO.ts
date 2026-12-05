// 场景声明式导入/导出。
//
// 导出场景声明（不含 id 与本机统计），导入时**总是新建场景**，不做合并：
// 合并需要「按名字匹配 + 逐字段取舍」的冲突策略，而条目 name 在集合内唯一，
// 用户改过名就对不上，静默合并比新建更危险（后端 SceneImport 同一口径）。
// 同名场景由后端 dedupeName 追加后缀，导入不会因重名失败。
//
// 约定：导入导出只含声明，可放进项目仓库随代码走。

import { Dialogs } from '@wailsio/runtime'
import { SceneExport, SceneImport, SceneImportMerge } from '../../bindings/quickdock/services/scene/sceneservice'
import { unwrap } from './api'

export interface SceneExportResult {
  collections: number
  items: number
}

export type SceneImportStrategy = 'skip' | 'rename'

export interface SceneImportResult {
  sceneId: string
  sceneName: string
  /** dedupeName 后的最终名（重名导入会带后缀）；UI 回显用这个，不用包里的原始名。 */
  finalName: string
  collections: number
  items: number
  skippedEnv: string[]
  merged?: boolean
  skippedNames?: string[]
  renamedNames?: string[]
}

/** 弹出保存对话框并导出；用户取消时返回 null。 */
export async function pickExportScene(
  sceneId: string,
  defaultName: string,
  title: string,
  filterName: string,
): Promise<SceneExportResult | null> {
  const picked = await Dialogs.SaveFile({
    Title: title,
    Filename: (defaultName || 'scene') + '.quickdock-scene.json',
    Filters: [{ DisplayName: filterName, Pattern: '*.json' }],
  })
  if (!picked) return null
  return unwrap<SceneExportResult>(await SceneExport(sceneId, picked)) ?? null
}

/** 弹出打开对话框选场景 JSON 并导入；取消时返回 null。 */
export async function pickImportScene(
  title: string,
  filterName: string,
): Promise<SceneImportResult | null> {
  const picked = await Dialogs.OpenFile({
    Title: title,
    Filters: [{ DisplayName: filterName, Pattern: '*.json' }],
    AllowsMultipleSelection: false,
  })
  const path = Array.isArray(picked) ? picked[0] : picked
  if (!path) return null
  return unwrap<SceneImportResult>(await SceneImport(path)) ?? null
}

/**
 * 按名字合并导入；strategy 只允许 skip / rename（后端同口径，无字段级取舍）。
 * 这是可选入口：默认导入仍走 pickImportScene，始终新建。
 */
export async function importSceneMerge(
  path: string,
  strategy: SceneImportStrategy,
): Promise<SceneImportResult | null> {
  return unwrap<SceneImportResult>(await SceneImportMerge(path, strategy)) ?? null
}
