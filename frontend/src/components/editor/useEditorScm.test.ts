import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { useEditorScm } from './useEditorScm'

function makeScm(root = 'E:/proj') {
  return useEditorScm({
    root: ref(root),
    t: (k: string) => k,
    toast: { success: vi.fn(), error: vi.fn() } as any,
    onReplacedInFiles: vi.fn(async () => {}),
    onTreeMutated: vi.fn(),
    git: { GitRepoStatus: statusMock as any, GitRepoRoot: rootMock as any },
  })
}

const statusMock = vi.fn()
const rootMock = vi.fn()

describe('useEditorScm', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('window', globalThis)
    rootMock.mockResolvedValue({ code: 0, data: { root: 'E:/proj' }, msg: '' })
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('非仓库目录关掉探测并给出对应提示', async () => {
    statusMock.mockResolvedValue({
      code: 0,
      data: { changes: [], error: 'fatal: not a git repository' },
      msg: '',
    })
    const scm = makeScm()
    await scm.loadScm()
    expect(scm.scmRepo.value).toBe(false)
    expect(scm.scmErrorText.value).toBe('editorScmNotRepo')
  })

  it('分支读数含 ahead / behind', async () => {
    statusMock.mockResolvedValue({
      code: 0,
      data: { changes: [], branch: 'main', ahead: 2, behind: 1, error: '' },
      msg: '',
    })
    const scm = makeScm()
    await scm.loadScm()
    expect(scm.scmCount.value).toBe(0)
    expect(scm.branchLabel.value).toBe('main ↑2 ↓1')
  })

  it('scheduleScm 去抖且 clearScmTimer 能取消待触发查询', async () => {
    vi.useFakeTimers()
    statusMock.mockResolvedValue({
      code: 0,
      data: { changes: [], branch: 'main', error: '' },
      msg: '',
    })
    const scm = makeScm()
    scm.scheduleScm(300)
    scm.scheduleScm(300)
    await vi.advanceTimersByTimeAsync(300)
    expect(statusMock).toHaveBeenCalledTimes(1)

    scm.scheduleScm(300)
    scm.clearScmTimer()
    await vi.advanceTimersByTimeAsync(600)
    expect(statusMock).toHaveBeenCalledTimes(1)
  })
})
