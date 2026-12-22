//go:build windows

package screenshot

// 滚动长截图（Ctrl+Alt+J）：框选一块会滚动的区域，按 Enter 后进入「手动滚轮」
// 拼接——用户用自己的鼠标滚轮向下滚，引擎只负责盯屏幕：每轮抓一帧选区，
// 把相对画布新出现的行去重追加。完成方式全程有效：
//
//	Enter = 完成并复制到剪贴板
//	S     = 完成并弹出保存对话框
//	Esc   = 放弃
//
// 与自动模拟滚动的方案相比，手动滚轮对任何应用都有效（浏览器、聊天窗口、
// 自绘 DirectUI 通吃），速度也由用户自己掌控——此前试过的 PostMessage /
// SendInput 模拟滚动在 Chromium 系应用上不可靠，已放弃。
//
// 与普通截图链路的关系：选区阶段完全复用覆盖层的框选交互（scrollMode 下
// 隐藏工具条/标注，只留选框）；按下 Enter 之后覆盖层把自己藏起来，在本线程
// 上同步跑拼接引擎——期间消息由引擎自己泵（嵌套消息循环），进度窗在这个
// 线程上创建和绘制，不需要额外的 OS 线程。
//
// 拼接原理：每轮抓一帧选区，在画布里按「行哈希定位候选 + 整行比对验证」
// 找出本帧相对画布的滚动量 s；帧的第 s 行起对应画布第 H 行（H 为画布当前
// 高度），把帧尾多出来的 s+fh-H 行追加进画布。
//
// 已知限制：滚轮一口气滚过一整屏（两次抓帧之间内容位移超过帧高）时，
// 中间内容抓不到，那一段会缺失——请匀速滚动。

import (
	"bytes"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"quickdock/internal/logger"
)

// ===== 拼接引擎参数 =====

const (
	// scrollMinOverlap 验证拼接时最少要比对的行数。太小的重叠区分不出
	// 「滚动了一格」和「没滚动」，低于它视为本轮无新内容。
	scrollMinOverlap = 24
	// scrollSkipTop 验证时跳过帧顶部的行数：很多页面（浏览器工具栏、聊天
	// 窗口头部）有吸顶区域，它不随内容滚动，按整行比对会全部失败。
	// 48px 覆盖绝大多数吸顶条；真正的吸顶大标题（>48px）v1 不处理。
	scrollSkipTop = 48
	// scrollPollEvery 抓帧间隔。太快白费 CPU，太慢会在用户快速滚动时漏
	// 掉中间内容（见文件头的已知限制）。
	scrollPollEvery = 90 * time.Millisecond
	// scrollMaxHeight 画布高度上限（物理像素）。PNG 本身没有这个限制，
	// 剪贴板 CF_DIB 和部分看图软件在超大尺寸下会出问题，封个顶。
	scrollMaxHeight = 30000
	// scrollMaxRounds 轮数保险丝：按每轮 90ms 算约 45 秒，防止忘按收尾键
	// 时空转。到上限后进完成态，让用户选复制/保存。
	scrollMaxRounds = 500
)

// scrollState 一次滚动拼接的画布状态。
type scrollState struct {
	region Rect     // 选区（虚拟桌面绝对坐标），每轮按它抓帧
	pix    []byte   // 拼接画布：W×H 的 top-down BGRA（普通 Go 堆内存）
	H      int      // 画布当前高度（行数）
	hashes []uint32 // 每行内容的 FNV-1a 哈希，len == H
}

// SelectScroll 抓屏后进入覆盖层的「滚动长截图」模式。
//
// 与 SelectQuickSave 同一模板：抓屏样板重复一份，换一条独立链路，
// 不给 F1 主路径添分支。取消语义与 Select 一致（零值 Result，err == nil）。
func SelectScroll(o *Overlay) (Result, error) {
	if o == nil {
		return Result{}, ErrUnsupported
	}
	bounds := VirtualDesktopBounds()
	if bounds.Empty() {
		return Result{}, fmt.Errorf("screenshot: 虚拟桌面尺寸无效")
	}
	started := time.Now()
	tCapture := time.Now()
	src, err := captureRect(bounds)
	capture := time.Since(tCapture)
	if err != nil {
		logger.W("[screenshot] 滚动长截图抓屏失败（%v，%d×%d）：%v",
			capture.Round(10*time.Microsecond), bounds.W, bounds.H, err)
		return Result{}, err
	}
	tOpaque := time.Now()
	src.ensureOpaque()
	launch := launchStats{started: started, capture: capture, opaque: time.Since(tOpaque)}

	result := make(chan outcome, 1)
	o.ShowScroll(src, bounds, result, launch)
	res, ok := <-result
	if !ok || res.rect.Empty() || res.image.Empty() {
		return Result{Action: ActionCancel}, nil
	}
	return Result{Action: res.action, Rect: res.rect, Bitmap: res.image}, nil
}

// startScrollCapture 在覆盖层消息线程上同步执行手动滚轮拼接。
// 调用前提：scrollMode、选区已定（onKeyDown 里保证）。
func (o *Overlay) startScrollCapture() {
	sel := o.selAbs()
	if sel.Empty() || sel.W < 16 || sel.H < scrollMinOverlap*2 {
		// 选区太小拼不起来：什么都不做，会话留在调整态，顶部提示条还在。
		return
	}

	// 藏起覆盖层：屏幕回到应用原样，之后抓到的帧才是干净内容。
	procShowWindow.Call(o.hwnd, swHide)
	o.paintKnown = false
	// 等 DWM 合成 + 应用重绘出干净画面；首帧是拼接基准，宁可多等。
	time.Sleep(180 * time.Millisecond)

	st := &scrollState{region: sel}
	prog := o.newScrollProgress(sel)
	if prog != nil {
		defer prog.destroy()
	}
	// 框线窗：滚动期间让用户始终看得到自己框的是哪里。
	frameWnd := o.newScrollFrame(sel)
	if frameWnd != nil {
		defer frameWnd.destroy()
	}

	rounds := 0
	var act Action
	var chosen bool
	// 按键沿检测基线：启动拼接的那次 Enter 此刻往往还没松开，
	// 必须等「松开后的下一次按下」才算收尾指令。
	enterDown, sDown, escDown := keyPressed(vkReturn), keyPressed(vkS), keyPressed(vkEscape)
	for st.H < scrollMaxHeight && rounds < scrollMaxRounds {
		pumpMessages()
		enter, s, esc := keyPressed(vkReturn), keyPressed(vkS), keyPressed(vkEscape)
		if enter && !enterDown {
			act, chosen = ActionCopy, true
			break
		}
		if s && !sDown {
			act, chosen = ActionSave, true
			break
		}
		if esc && !escDown {
			act, chosen = ActionCancel, true
			break
		}
		enterDown, sDown, escDown = enter, s, esc

		frame, err := captureRect(sel)
		if err != nil {
			logger.W("[screenshot] 滚动长截图抓帧失败: %v", err)
			break
		}
		frame.ensureOpaque()
		added := st.appendFrame(frame)
		frame.Close()
		if added > 0 && prog != nil {
			prog.update(st.H, sel.H)
		}
		rounds++
		scrollWait(scrollPollEvery)
	}

	if st.H == 0 {
		o.cancel()
		return
	}
	logger.I("[screenshot] 滚动长截图完成 %dx%d（%d 轮）", sel.W, st.H, rounds)
	if !chosen {
		// 高度/轮数上限自然退出：交给完成态让用户选收尾动作。
		act = o.chooseScrollAction(prog, sel.W, st.H)
	}
	if act == ActionCancel {
		o.cancel()
		return
	}
	img := &Bitmap{W: sel.W, H: st.H, Pix: st.pix}
	// 与 finishWith 同序：交付前先记历史（缩略图是独立副本）。
	o.recordShot(sel, img)
	o.deliver(outcome{action: act, rect: sel, image: img})
}

// scrollWait 等待 d 并泵消息（进度窗靠它绘制）。收尾按键由调用方轮询，
// 这里只管节拍。
func scrollWait(d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		pumpMessages()
		time.Sleep(8 * time.Millisecond)
	}
}

// pumpMessages 嵌套消息循环：把队列里的消息清空。拼接引擎跑在
// onKeyDown 的 DispatchMessage 里，覆盖层自己的 GetMessage 是停的，
// 进度窗的 WM_PAINT / 定时类消息全靠这里分发。
func pumpMessages() {
	var msg msgStruct
	for {
		ret, _, _ := procPeekMessageW.Call(
			uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove)
		if ret == 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// ===== 拼接 =====

// appendFrame 把一帧并入画布，返回新追加的行数（0 = 无新内容）。
func (st *scrollState) appendFrame(frame *Bitmap) int {
	fh := frame.H
	rowBytes := frame.W * 4
	fhash := make([]uint32, fh)
	for y := 0; y < fh; y++ {
		fhash[y] = rowHash(frame.Pix[y*rowBytes : (y+1)*rowBytes])
	}

	// 首帧即基准：整帧入画布。
	if st.H == 0 {
		st.pix = append(st.pix, frame.Pix...)
		st.hashes = fhash
		st.H = fh
		return fh
	}

	// 用几个探针行在画布里找同名哈希 → 候选滚动量 s，再整行验证。
	// 单靠第一行找会被吸顶区干扰，中段探针给出正确候选。
	best, bestOv := -1, 0
	for _, p := range scrollProbes(fh) {
		for c, ch := range st.hashes {
			if ch != fhash[p] {
				continue
			}
			s := c - p
			if s < 0 {
				continue
			}
			ov := minInt(fh, st.H-s)
			ov -= scrollSkipTop
			if ov < scrollMinOverlap || ov <= bestOv {
				continue // 重叠不足，或不如已验证的候选（省掉重复验证）
			}
			if st.verifyShift(frame, s, ov+scrollSkipTop) {
				best, bestOv = s, ov
			}
		}
	}
	if best < 0 {
		return 0
	}
	newRows := best + fh - st.H
	if newRows <= 0 {
		return 0
	}
	// 帧第 (H-s)+i 行对应内容第 H+i 行：把帧尾多出的行接进画布，
	// 哈希按行增量补齐。
	start := st.H - best
	for i := 0; i < newRows; i++ {
		off := (start + i) * rowBytes
		st.pix = append(st.pix, frame.Pix[off:off+rowBytes]...)
		st.hashes = append(st.hashes, fhash[start+i])
	}
	st.H += newRows
	return newRows
}

// scrollProbes 返回帧内用于定位的探针行号：顶部跳过吸顶区，取 1/4、
// 1/2、3/4 三个中段行（去重、夹进帧内）。
func scrollProbes(fh int) []int {
	probes := make([]int, 0, 3)
	for _, f := range []int{1, 2, 3} {
		p := fh * f / 4
		if p >= scrollSkipTop && p < fh {
			probes = append(probes, p)
		}
	}
	return probes
}

// verifyShift 验证「画布第 s+t 行 == 帧第 t 行」对 t ∈ [skip, ov) 成立。
// skip 跳过吸顶区；哈希相同只是候选，必须逐字节确认（防哈希撞、防
// 内容半透明变化）。
func (st *scrollState) verifyShift(frame *Bitmap, s, ov int) bool {
	rowBytes := frame.W * 4
	for t := scrollSkipTop; t < ov; t++ {
		a := st.pix[(s+t)*rowBytes : (s+t+1)*rowBytes]
		b := frame.Pix[t*rowBytes : (t+1)*rowBytes]
		if !bytes.Equal(a, b) {
			return false
		}
	}
	return true
}

// rowHash 一行像素的 FNV-1a。只用于快速定位候选行，不承担正确性
// （正确性由 verifyShift 的整行比对保证），碰撞多验几次而已。
func rowHash(row []byte) uint32 {
	h := uint32(2166136261)
	for _, b := range row {
		h ^= uint32(b)
		h *= 16777619
	}
	return h
}

// ===== 完成态（仅高度/轮数上限自然退出时用到） =====

// chooseScrollAction 等用户选收尾动作：Enter 复制、S 保存、Esc 放弃。
// 按键用状态沿检测（按下沿才触发）：进入本函数时 Enter 往往还按着
// （刚滚完轮子），必须等松开后的下一次按下才生效。
func (o *Overlay) chooseScrollAction(prog *scrollProg, w, h int) Action {
	if prog != nil {
		prog.finish(w, h)
	}
	var enterDown, sDown, escDown bool
	deadline := time.Now().Add(2 * time.Minute)
	for {
		pumpMessages()
		enter, s, esc := keyPressed(vkReturn), keyPressed(vkS), keyPressed(vkEscape)
		if enter && !enterDown {
			return ActionCopy
		}
		if s && !sDown {
			return ActionSave
		}
		if esc && !escDown {
			return ActionCancel
		}
		enterDown, sDown, escDown = enter, s, esc
		if time.Now().After(deadline) {
			return ActionCopy
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// ===== 进度窗与框线窗 =====

// scrollProg 滚动拼接的进度/提示窗。小尺寸无边框置顶窗，纯 GDI 自绘
// 两行文字。它的绘制时机依赖 pumpMessages 分发 WM_PAINT。
type scrollProg struct {
	hwnd      uintptr
	cls       *uint16
	hInstance uintptr
	w, h      int
	line1     string
	line2     string
}

// scrollFrame 滚动期间罩在选区上的框线窗。
//
// 覆盖层藏起后用户看不到自己框的是哪里、滚到哪了，这个窗补上：整窗填充
// 抠色键（品红）设为 LWA_COLORKEY——品红像素不参与屏幕合成，等于只有
// 画出来的框线可见，中间完全透明；WS_EX_TRANSPARENT 让鼠标点击与滚轮
// 全部穿透到下面的应用。
//
// 关键细节：窗比选区四周各大 scrollFrameBand 像素，框线只画在最外圈的
// 带子里、选区边缘留 2px 空隙——BitBlt(CAPTUREBLT) 会把分层窗口合成进
// 抓屏结果，框线若压在选区内会被拼进长图（每帧四条彩边、哈希全乱）。
// 带子设计保证抓帧区域（选区本身）一个框线像素都不含。
type scrollFrame struct {
	hwnd      uintptr
	cls       *uint16
	hInstance uintptr
	w, h      int
}

// scrollFrameBand 框线带宽度：外圈 4px 画线，选区与框线间留 4px 空隙。
const scrollFrameBand = 8

// scrollKeyColor 抠色键颜色（RGB 品红）。只用于框窗的透明填充，
// 不与任何界面色重叠。
var scrollKeyColor = col{0xFF, 0x00, 0xFF}

// lwaColorKey SetLayeredWindowAttributes：按颜色抠透明。
const lwaColorKey = 0x00000001

// scrollProgInstance 当前进度窗（本包内同时最多一个，用全局指针省去
// GetWindowLongPtr 关联结构体的样板）。
var scrollProgInstance *scrollProg

// scrollFrameInstance 当前的框线窗。
var scrollFrameInstance *scrollFrame

const (
	scrollProgW = 400
	scrollProgH = 58
)

// newScrollProgress 在选区上方（贴顶时改下方）建进度窗并显示。
// 不抢焦点（SW_SHOWNA）：目标应用保持前台，用户的滚轮事件路由不受影响。
func (o *Overlay) newScrollProgress(region Rect) *scrollProg {
	clsName, _ := syscall.UTF16PtrFromString("QuickDock_Screenshot_ScrollProg_v1")
	wc := wndClassW{
		LpfnWndProc:   scrollWndProcCallback,
		HInstance:     o.hInstance,
		HCursor:       loadCursor(idcArrow),
		LpszClassName: clsName,
	}
	if ret, _, _ := procRegisterClassW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		return nil
	}
	p := &scrollProg{cls: clsName, hInstance: o.hInstance, w: scrollProgW, h: scrollProgH}
	p.line1 = "滚动长截图 · 用鼠标滚轮向下滚动"
	p.line2 = "Enter 复制 · S 保存 · Esc 放弃"

	px := region.X + (region.W-scrollProgW)/2
	py := region.Y - scrollProgH - 12
	if py < o.bounds.Y {
		py = region.Y + region.H + 12
	}
	p.hwnd, _, _ = procCreateWindowExW.Call(
		wsExTopmost|wsExToolWindow,
		uintptr(unsafe.Pointer(clsName)), 0,
		wsPopup,
		iptr(px), iptr(py), scrollProgW, scrollProgH,
		0, 0, o.hInstance, 0,
	)
	if p.hwnd == 0 {
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(clsName)), o.hInstance)
		return nil
	}
	scrollProgInstance = p
	procShowWindow.Call(p.hwnd, swShowNoActivate)
	pumpMessages() // 立刻画第一帧，不等抓帧节拍
	return p
}

// update 刷新拼接进度。
func (p *scrollProg) update(canvasH, regionH int) {
	p.line1 = fmt.Sprintf("滚动长截图 · 已拼接 %d px · 继续滚轮", canvasH)
	procInvalidateRect.Call(p.hwnd, 0, 0)
}

// finish 切到「拼接完成」状态，提示收尾按键。
func (p *scrollProg) finish(w, h int) {
	p.line1 = fmt.Sprintf("拼接完成 %d×%d", w, h)
	p.line2 = "Enter 复制 · S 保存 · Esc 放弃"
	procInvalidateRect.Call(p.hwnd, 0, 0)
	pumpMessages()
}

// destroy 销毁进度窗并注销窗口类（按次建/按次销，不留常驻类）。
func (p *scrollProg) destroy() {
	if p.hwnd != 0 {
		procDestroyWindow.Call(p.hwnd)
	}
	if scrollProgInstance == p {
		scrollProgInstance = nil
	}
	if p.cls != nil {
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(p.cls)), p.hInstance)
	}
}

// paint WM_PAINT：深色底（与选区提示条同色系）+ 两行白字。
func (p *scrollProg) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	keyBrush, _, _ := procCreateSolidBrush.Call(colorRef(colHintBg))
	fillRectXY(hdc, 0, 0, p.w, p.h, keyBrush)
	procDeleteObject.Call(keyBrush)

	var old uintptr
	if o := overlayInstance; o != nil && o.hFont != 0 {
		old, _, _ = procSelectObject.Call(hdc, o.hFont)
	}
	procSetBkMode.Call(hdc, dtTransparent)
	procSetTextColor.Call(hdc, 0x00FFFFFF)
	const margin = 12
	drawTextLine(hdc, p.line1, Rect{X: margin, Y: 8, W: p.w - 2*margin, H: 20})
	drawTextLine(hdc, p.line2, Rect{X: margin, Y: 31, W: p.w - 2*margin, H: 18})
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
}

// drawTextLine 在 hdc 的指定矩形内居中画一行文字。
func drawTextLine(hdc uintptr, text string, r Rect) {
	if text == "" {
		return
	}
	txt, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	rc := rectStruct{
		Left: int32(r.X), Top: int32(r.Y),
		Right: int32(r.X + r.W), Bottom: int32(r.Y + r.H),
	}
	procDrawTextW.Call(
		hdc,
		uintptr(unsafe.Pointer(txt)),
		iptr(-1),
		uintptr(unsafe.Pointer(&rc)),
		dtCenter|dtVCenter|dtSingleLine|dtNoPrefix,
	)
}

// newScrollFrame 建框线窗并显示：位置在选区外扩 scrollFrameBand 处，
// 不抢焦点（SW_SHOWNA）、点击穿透。
func (o *Overlay) newScrollFrame(region Rect) *scrollFrame {
	clsName, _ := syscall.UTF16PtrFromString("QuickDock_Screenshot_ScrollFrame_v1")
	wc := wndClassW{
		LpfnWndProc:   scrollWndProcCallback,
		HInstance:     o.hInstance,
		LpszClassName: clsName,
	}
	if ret, _, _ := procRegisterClassW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		return nil
	}
	f := &scrollFrame{cls: clsName, hInstance: o.hInstance}
	f.w = region.W + 2*scrollFrameBand
	f.h = region.H + 2*scrollFrameBand
	f.hwnd, _, _ = procCreateWindowExW.Call(
		wsExLayered|wsExTopmost|wsExToolWindow|wsExTransparent,
		uintptr(unsafe.Pointer(clsName)), 0,
		wsPopup,
		iptr(region.X-scrollFrameBand), iptr(region.Y-scrollFrameBand),
		uintptr(f.w), uintptr(f.h),
		0, 0, o.hInstance, 0,
	)
	if f.hwnd == 0 {
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(clsName)), o.hInstance)
		return nil
	}
	scrollFrameInstance = f
	procSetLayeredWindowAttributes.Call(f.hwnd, colorRef(scrollKeyColor), 0, lwaColorKey)
	procShowWindow.Call(f.hwnd, swShowNoActivate)
	pumpMessages() // 立刻画出框线
	return f
}

// paint WM_PAINT：整窗填抠色键（合成时全透明），再在最外圈画 4px 框线。
func (f *scrollFrame) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	keyBrush, _, _ := procCreateSolidBrush.Call(colorRef(scrollKeyColor))
	fillRectXY(hdc, 0, 0, f.w, f.h, keyBrush)
	procDeleteObject.Call(keyBrush)

	lineBrush, _, _ := procCreateSolidBrush.Call(colorRef(colSelBorder))
	const ring = 4
	fillRectXY(hdc, 0, 0, f.w, ring, lineBrush)        // 上
	fillRectXY(hdc, 0, f.h-ring, f.w, ring, lineBrush) // 下
	fillRectXY(hdc, 0, 0, ring, f.h, lineBrush)        // 左
	fillRectXY(hdc, f.w-ring, 0, ring, f.h, lineBrush) // 右
	procDeleteObject.Call(lineBrush)
}

// destroy 销毁框线窗并注销窗口类。
func (f *scrollFrame) destroy() {
	if f.hwnd != 0 {
		procDestroyWindow.Call(f.hwnd)
	}
	if scrollFrameInstance == f {
		scrollFrameInstance = nil
	}
	if f.cls != nil {
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(f.cls)), f.hInstance)
	}
}

// fillRectXY 在 hdc 上用画刷填充 (x, y, w, h) 矩形。
func fillRectXY(hdc uintptr, x, y, w, h int, brush uintptr) {
	var rc rectStruct
	rc.Left, rc.Top = int32(x), int32(y)
	rc.Right, rc.Bottom = int32(x+w), int32(y+h)
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brush)
}

// scrollWndProc 进度窗与框线窗共用的窗口过程：按句柄分发绘制。
func scrollWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	if msg == wmPaint {
		// 两个小窗共用一个窗口过程：按句柄分发绘制。
		if p := scrollProgInstance; p != nil && p.hwnd == hwnd {
			p.paint(hwnd)
			return 0
		}
		if f := scrollFrameInstance; f != nil && f.hwnd == hwnd {
			f.paint(hwnd)
			return 0
		}
	}
	if msg == wmEraseBkgnd {
		return 1 // 背景在 paint 里整块填，省一次擦除闪动
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

var scrollWndProcCallback = syscall.NewCallback(scrollWndProc)
