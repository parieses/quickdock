import { describe, it, expect } from 'vitest'
import {
  WORKSPACE_ALL, WORKSPACE_NONE, workspaceKey, workspaceBaseName, workspaceMatches, groupByWorkspace,
  isScratchTaskDir, effectiveWorkspaceDir,
} from './aiWorkspace'

describe('aiWorkspace', () => {
  it('规范化斜杠、尾部斜杠与大小写', () => {
    expect(workspaceKey('  D:\\Proj\\QuickDock\\  ')).toBe('d:/proj/quickdock')
    expect(workspaceKey('D:/proj/quickdock')).toBe('d:/proj/quickdock')
    expect(workspaceKey('')).toBe('')
    expect(workspaceKey(undefined)).toBe('')
  })

  it('目录显示名取最后一段，空目录回退未分组', () => {
    expect(workspaceBaseName('D:\\proj\\quickdock\\', '未分组')).toBe('quickdock')
    expect(workspaceBaseName('D:/', '未分组')).toBe('D:')
    expect(workspaceBaseName('', '未分组')).toBe('未分组')
  })

  it('筛选放行全部/未分组/指定目录，忽略大小写与斜杠差异', () => {
    expect(workspaceMatches('D:\\proj\\a', WORKSPACE_ALL)).toBe(true)
    expect(workspaceMatches('', WORKSPACE_ALL)).toBe(true)
    expect(workspaceMatches('', WORKSPACE_NONE)).toBe(true)
    expect(workspaceMatches('D:\\proj\\a', WORKSPACE_NONE)).toBe(false)
    expect(workspaceMatches('D:\\proj\\a\\', 'd:/proj/a')).toBe(true)
    expect(workspaceMatches('D:\\proj\\b', 'd:/proj/a')).toBe(false)
  })

  it('按目录分组，空目录归入未分组且保持首次出现顺序', () => {
    const items = [
      { id: 1, dir: 'D:\\proj\\a' },
      { id: 2, dir: '' },
      { id: 3, dir: 'd:/proj/a/' },
      { id: 4, dir: 'D:\\proj\\b' },
    ]
    const groups = groupByWorkspace(items, (x) => x.dir, '未分组')
    expect(groups.map((g) => g.label)).toEqual(['a', '未分组', 'b'])
    expect(groups.map((g) => g.tasks.map((x) => x.id))).toEqual([[1, 3], [2], [4]])
    expect(groups[1].key).toBe(WORKSPACE_NONE)
  })
})

describe('effectiveWorkspaceDir / isScratchTaskDir', () => {
  it('识别 ai/tasks/<任务短码> 内部目录，归入未分组', () => {
    const dir = 'C:/Users/me/AppData/Roaming/QuickDock/ai/tasks/bb0becf2'
    expect(isScratchTaskDir(dir, 'bb0becf2-1234-5678')).toBe(true)
    expect(effectiveWorkspaceDir(dir, 'bb0becf2-1234-5678')).toBe('')
    // 短码对不上（别的任务、或用户同名目录）不误判
    expect(isScratchTaskDir(dir, '5cf71d8d-aaaa')).toBe(false)
    expect(effectiveWorkspaceDir('D:/proj/app', 'bb0becf2-1234')).toBe('D:/proj/app')
    expect(effectiveWorkspaceDir('', 'bb0becf2')).toBe('')
  })
})
