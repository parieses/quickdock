// 右侧消息快捷列表的高亮计算：按 DOM 顺序找出「最后一条越过顶部阈值」的用户消息。
//
// 消息数可能上百条，每次滚动都把所有节点 getBoundingClientRect 一遍会持续触发布局读；
// 这里把读取收成 topAt(i) 回调并用二分查找，只读 O(log n) 个节点。DOM 顺序与消息顺序
// 一致，top 随 i 单调递增，二分才有意义（调用方只传当前已渲染的用户消息节点）。

/** 返回高亮的消息 id；ids 为空返回空串。 */
export function pickOutlineActiveId(
  ids: string[],
  topAt: (index: number) => number,
  atBottom: boolean,
  threshold = 64,
): string {
  if (!ids.length) return ''
  if (atBottom) return ids[ids.length - 1]
  let lo = 0
  let hi = ids.length - 1
  let hit = -1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (topAt(mid) <= threshold) {
      hit = mid
      lo = mid + 1
    } else {
      hi = mid - 1
    }
  }
  return hit >= 0 ? ids[hit] : ids[0]
}
