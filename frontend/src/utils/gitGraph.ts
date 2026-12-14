/**
 * 提交图 lane 排布（原 GitPage 内联算法，抽出供 SCM 面板复用）。
 *
 * 不用 git 的 ASCII 图：`--graph` 里纯连线的 "/" "\" 行没有 hash，解析时被丢弃，
 * 渲染出来只剩几根互不相连的竖线。这里改用每次提交的父 hash 自己排 lane：
 * 每条 lane 记一个「下一个期待的提交」，自上而下一遍扫完就得到节点位置与连线。
 */

export interface GraphCommit {
  hash: string
  parents?: string[]
}

export interface GraphPath {
  d: string
  color: number
}

export interface GraphRow {
  lane: number
  color: number
  merge: boolean
  x: number
  paths: GraphPath[]
}

export const LANE_W = 12 // 单条 lane 宽（含线间距）
export const ROW_H = 100 // SVG 纵向用 0-100 归一化，实际高度随行高走
const CY = ROW_H / 2
const LANE_COLORS = 6

export const laneX = (l: number) => l * LANE_W + LANE_W / 2

/** lane 配色走 CSS 变量，深浅主题各一套。使用方在根容器上定义 --git-lane-1..6。 */
export const laneVar = (c: number) => `var(--git-lane-${(c % LANE_COLORS) + 1})`

/**
 * 自上而下一遍扫完：每行拿到节点所在 lane、颜色，以及要画的线段。
 * 竖线用 V 一次到底，合并/汇入用三次贝塞尔，圆点最后画上去盖住穿过的线。
 * 配色按 lane 序号固定：lane 空出来再被新分支占用时，颜色不会跟着变——
 * 否则同一列会「上半截紫、下半截蓝」，看着像线断了。
 *
 * opts.firstParentOnly：只连第一父（「当前分支」视图专用——merge 进来的那条
 * 分支的提交都被筛掉了，照旧往右开 lane 只会留下一排悬空到列表底部的线头）。
 */
export function commitGraph(
  commits: GraphCommit[],
  opts: { firstParentOnly?: boolean } = {},
): { rows: GraphRow[]; width: number } {
  const lanes: (string | null)[] = [] // lane → 它正在等的提交
  const colorOf = (k: number) => k % LANE_COLORS
  let maxLanes = 0
  let prevActive: number[] = []
  const rows: GraphRow[] = []

  const alloc = () => {
    const free = lanes.indexOf(null)
    if (free >= 0) return free
    lanes.push(null)
    return lanes.length - 1
  }

  for (const c of commits) {
    let li = lanes.indexOf(c.hash)
    if (li < 0) li = alloc()
    const color = colorOf(li)
    const x = laneX(li)
    const paths: GraphPath[] = []

    // 同一提交被多条 lane 同时等待（合并后重复出现）：其余 lane 在本行并回节点
    const converge: number[] = []
    for (let k = li + 1; k < lanes.length; k++) {
      if (lanes[k] === c.hash) {
        converge.push(k)
        lanes[k] = null
      }
    }

    // 从上一行下来的线：节点 lane 画到中点，其余贯穿整行
    for (const k of prevActive) {
      if (k === li || converge.includes(k)) continue
      paths.push({ d: `M${laneX(k)} 0V${ROW_H}`, color: colorOf(k) })
    }
    if (prevActive.includes(li)) paths.push({ d: `M${x} 0V${CY}`, color })
    for (const k of converge) {
      const kx = laneX(k)
      paths.push({ d: `M${kx} 0C${kx} ${CY - 8} ${x} ${CY - 10} ${x} ${CY}`, color: colorOf(k) })
    }

    // 节点向下：第一个父沿用本 lane；父已被别的 lane 等着就弯过去；其余父各开一条
    const parents = c.parents || []
    let down = false
    const p0 = parents[0]
    if (p0) {
      const dup = lanes.findIndex((h, k) => h === p0 && k !== li)
      if (dup >= 0) {
        const dx = laneX(dup)
        paths.push({ d: `M${x} ${CY}C${x} ${CY + 10} ${dx} ${CY + 12} ${dx} ${ROW_H}`, color: colorOf(dup) })
        lanes[li] = null
      } else {
        lanes[li] = p0
        down = true
      }
    } else {
      lanes[li] = null
    }
    for (const p of opts.firstParentOnly ? [] : parents.slice(1)) {
      let j = lanes.indexOf(p)
      if (j < 0) {
        j = alloc()
        lanes[j] = p
      }
      const jx = laneX(j)
      paths.push({ d: `M${x} ${CY}C${x} ${CY + 10} ${jx} ${CY + 12} ${jx} ${ROW_H}`, color: colorOf(j) })
    }
    if (down) paths.push({ d: `M${x} ${CY}V${ROW_H}`, color })

    rows.push({ lane: li, color, merge: parents.length > 1, x, paths })

    // 行末收缩尾部空 lane，图宽才不会越滚越大
    while (lanes.length && lanes[lanes.length - 1] === null) lanes.pop()
    maxLanes = Math.max(maxLanes, lanes.length, li + 1, converge.length ? converge[converge.length - 1] + 1 : 0)
    prevActive = lanes.map((h, k) => (h !== null ? k : -1)).filter((k) => k >= 0)
  }
  return { rows, width: maxLanes ? maxLanes * LANE_W + 4 : 0 }
}
