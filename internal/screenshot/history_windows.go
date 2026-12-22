//go:build windows

package screenshot

// 截图历史：跨会话保留的最近 N 张切好的图 + 上次选区。
//
// 与 Overlay.history（本次会话内的撤销栈）是两码事：那个 finish 时清空，
// 这个跨会话留着，供 PageUp 回看 / PageDown 重选上次区域。缩略图按宽度
// 等比缩小存储（默认 480 宽），8 张 ≈ 4MB，相对一张 4K 原图（33MB）可忽略。
//
// 交互（全在覆盖层里，无新窗口）：
//   - PageUp：进入/循环回看最近截图；再按切到更早一张，到头后回到实时画面。
//   - PageDown：退出回看，回到实时画面。
//   - 回看中 Enter：把回看图的选区设为当前选区（重选该区域），退出回看。
//   - 框选阶段直接按 PageDown：重选上次区域（lastSel，夹进当前桌面）。
//
// 之所以用缩略图而不是复用 Result.Bitmap：那张位图交付给上层后会被 Close
// （可能是 33MB 的 GDI DIB），历史必须持有一份独立、轻量、可持续更新的副本。

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	// recentShotLimit 历史保留张数。8 张足够覆盖「刚截过的一组图」，再多的回看
	// 价值很低，反而线性吃内存。注意与 overlay_windows.go 的 historyLimit
	// （本次会话的撤销栈深度）区分——那是另一套机制。
	recentShotLimit = 8
	// historyThumbW 缩略图目标宽度。480 宽下文字仍可辨认，8 张约 4MB。
	historyThumbW = 480
)

// recentItem 一条历史：选区（虚拟桌面绝对坐标）+ 缩略位图。
type recentItem struct {
	sel   Rect
	thumb *Bitmap
}

// recordShot 在一次成功截图收尾时记录选区与缩略图。由 finishWith 调用，
// 在 deliver 之前——此刻 renderSelection 已经得到成品位图，直接缩一份即可。
//
// img 是本次交付给上层的成品位图（含标注），所有权仍归上层；这里只读取它，
// 生成完全独立的缩略图副本。
func (o *Overlay) recordShot(sel Rect, img *Bitmap) {
	o.lastSel = sel
	if img.Empty() {
		return
	}
	thumb := shrinkBitmap(img, historyThumbW)
	if thumb.Empty() {
		return
	}
	o.recent = append(o.recent, recentItem{sel: sel, thumb: thumb})
	if len(o.recent) > recentShotLimit {
		// 丢掉最旧的：Bitmap 由 Go GC 回收（Pix 是普通切片，release 为 nil）。
		o.recent = o.recent[len(o.recent)-recentShotLimit:]
	}
}

// shrinkBitmap 按宽度等比缩出缩略图（最近邻）。历史图只用于辨认内容与选区
// 回看，不需要插值质量；最近邻足够快，且 480 宽下放大回屏也不算糊。
func shrinkBitmap(src *Bitmap, maxW int) *Bitmap {
	if src.Empty() {
		return &Bitmap{}
	}
	w, h := src.W, src.H
	if w > maxW {
		h = h * maxW / w
		if h < 1 {
			h = 1
		}
		w = maxW
	}
	out := &Bitmap{W: w, H: h, Pix: make([]byte, w*h*4)}
	for y := 0; y < h; y++ {
		sy := y * src.H / h
		for x := 0; x < w; x++ {
			sx := x * src.W / w
			si := (sy*src.W + sx) * 4
			di := (y*w + x) * 4
			copy(out.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return out
}

// ===== 回看交互 =====

// pageUp 回看：循环切到更早一张。history 为空时保持当前实时画面。
// reviewIdx 语义：-1 = 实时；0 = 最近一张；n = 倒数第 n+1 张。
func (o *Overlay) pageUp() {
	if len(o.recent) == 0 {
		o.redraw()
		return
	}
	o.reviewIdx++
	if o.reviewIdx >= len(o.recent) {
		// 到头后回到实时画面，形成闭环。
		o.reviewIdx = -1
	}
	o.redraw()
}

// pageDown 退出回看（PageDown 在实时画面下承担「重选上次区域」）。
func (o *Overlay) pageDown() {
	if o.reviewIdx >= 0 {
		o.reviewIdx = -1
		o.redraw()
		return
	}
	o.reuseLastSel()
}

// reuseLastSel 把上次选区设为当前选区（夹进当前桌面），进入可调整状态。
func (o *Overlay) reuseLastSel() {
	if o.lastSel.Empty() {
		return
	}
	r := o.lastSel.intersect(Rect{X: o.bounds.X, Y: o.bounds.Y, W: o.bounds.W, H: o.bounds.H})
	if r.Empty() {
		return
	}
	o.sel = Rect{X: r.X - o.bounds.X, Y: r.Y - o.bounds.Y, W: r.W, H: r.H}
	o.phase = phaseAdjusting
	o.activeTool = toolNone
	o.draft = nil
	o.selected = -1
	o.shapes = o.shapes[:0]
	o.history = o.history[:0]
	o.future = o.future[:0]
	o.paintKnown = false // 选区来自历史，上一帧的脏区范围失效
	o.redraw()
}

// reviewReSelect 回看中按 Enter：把该图对应的选区设为当前选区，退出回看。
func (o *Overlay) reviewReSelect() {
	if o.reviewIdx < 0 || o.reviewIdx >= len(o.recent) {
		return
	}
	sel := o.recent[o.reviewIdx].sel
	o.reviewIdx = -1
	if sel.Empty() {
		o.redraw()
		return
	}
	r := sel.intersect(Rect{X: o.bounds.X, Y: o.bounds.Y, W: o.bounds.W, H: o.bounds.H})
	if r.Empty() {
		o.redraw()
		return
	}
	o.sel = Rect{X: r.X - o.bounds.X, Y: r.Y - o.bounds.Y, W: r.W, H: r.H}
	o.phase = phaseAdjusting
	o.activeTool = toolNone
	o.draft = nil
	o.selected = -1
	o.shapes = o.shapes[:0]
	o.history = o.history[:0]
	o.future = o.future[:0]
	o.paintKnown = false
	o.redraw()
}

// redrawReview 画一帧回看：还原暗化底图 → 中央放大缩略图 → 提示条。
// 独占整帧路径（不走脏矩形），因为回看图与实时底图完全不同，无法用上一帧
// 的落笔范围枚举差异；整帧 memcpy 8MB 在这里反而最省事、最可靠。
func (o *Overlay) redrawReview() {
	if o.reviewIdx < 0 || o.reviewIdx >= len(o.recent) {
		return
	}
	copy(o.dibPix, o.base)
	o.dibDimmed = false

	it := o.recent[o.reviewIdx]
	disp := fitCentered(it.thumb, o.bounds)
	blitScaled(o.dibPix, o.bounds.W, o.bounds.H, it.thumb, disp)

	// 缩略图描边，和选区同一色系，便于和实时画面区分。
	p := o.screenPainter()
	p.strokeRect(disp, 2, colSelBorder)

	total := len(o.recent)
	n := o.reviewIdx + 1
	text := fmt.Sprintf("历史 %d/%d · Enter 重选该区域 · PageDown 返回", n, total)
	o.drawTopHint(text)

	o.flush()
}

// fitCentered 把缩略图等比放进目标区域的 75%，居中。
func fitCentered(img *Bitmap, bounds Rect) Rect {
	if img.Empty() || bounds.Empty() {
		return Rect{}
	}
	maxW := bounds.W * 75 / 100
	maxH := bounds.H * 75 / 100
	w, h := img.W, img.H
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	if h > maxH {
		w = w * maxH / h
		h = maxH
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return Rect{
		X: (bounds.W - w) / 2,
		Y: (bounds.H - h) / 2,
		W: w,
		H: h,
	}
}

// blitScaled 把 src 最近邻放大/缩小到 dst 矩形，写进整屏 BGRA 缓冲。
func blitScaled(dst []byte, dstW, dstH int, src *Bitmap, r Rect) {
	if src.Empty() || r.Empty() {
		return
	}
	for y := 0; y < r.H; y++ {
		dy := r.Y + y
		if dy < 0 || dy >= dstH {
			continue
		}
		sy := y * src.H / r.H
		for x := 0; x < r.W; x++ {
			dx := r.X + x
			if dx < 0 || dx >= dstW {
				continue
			}
			sx := x * src.W / r.W
			si := (sy*src.W + sx) * 4
			di := (dy*dstW + dx) * 4
			copy(dst[di:di+4], src.Pix[si:si+4])
		}
	}
}

// drawTopHint 在屏幕顶部画一条提示（GDI 文字，复用 sizeHint 的套路）。
// 回看态与滚动长截图模式共用：都是「覆盖层在、但常规工具条不在」的状态。
func (o *Overlay) drawTopHint(text string) {
	if o.hMemDC == 0 {
		return
	}
	txt, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	const padX, boxH = 14, hintHeight
	// 估算宽度：中文按 2 字节宽、其余按 1 字节，宁可略宽不要截断。
	width := 0
	for _, r := range text {
		if r > 0x7F {
			width += 14
		} else {
			width += 7
		}
	}
	box := Rect{X: (o.bounds.W - width - 2*padX) / 2, Y: 12, W: width + 2*padX, H: boxH}
	if box.X < 0 {
		box.X = 0
	}

	o.screenPainter().fillRoundRect(box, 4, colHintBg)
	if o.hFont == 0 {
		return
	}
	old, _, _ := procSelectObject.Call(o.hMemDC, o.hFont)
	procSetBkMode.Call(o.hMemDC, dtTransparent)
	procSetTextColor.Call(o.hMemDC, 0x00FFFFFF)
	rc := rectStruct{
		Left: int32(box.X), Top: int32(box.Y),
		Right: int32(box.X + box.W), Bottom: int32(box.Y + box.H),
	}
	cchText := -1
	procDrawTextW.Call(
		o.hMemDC,
		uintptr(unsafe.Pointer(txt)),
		iptr(cchText),
		uintptr(unsafe.Pointer(&rc)),
		dtCenter|dtVCenter|dtSingleLine|dtNoPrefix,
	)
	procSelectObject.Call(o.hMemDC, old)
	o.fixAlpha(box)
}

// dropHistory 丢弃历史缓冲（仅在 overlay 销毁时调用；正常 finish 不调）。
func (o *Overlay) dropHistory() {
	o.recent = o.recent[:0]
	o.reviewIdx = -1
	o.lastSel = Rect{}
}
