//go:build windows

package screenshot

// 录屏 GIF（Ctrl+Alt+Shift+R）：「框选即录」——覆盖层里拖完框、松开鼠标的瞬间录制就
// 开始了，不进标注、不按确认键。录制期间屏幕上只留两样东西：选区外侧的框线
// 窗（复用滚动长截图的 scrollFrame）和一条状态条（显示时长，点它停止）。
// 停止方式任意一个都行：
//
//	再按 Ctrl+Alt+Shift+R   （全局热键二段式：开始 / 停止）
//	点击状态条
//	Enter          停止并编码
//	Esc            放弃（丢弃已录内容）
//
// 停止后在本线程上把帧编码成 GIF（编码放 goroutine，消息循环继续泵，
// 状态条切到「正在编码」），成品经 outcome.gif 交给 services 层弹保存对话框。
// GIF 不进剪贴板——CF_DIB 只装得下静态位图，动图走文件是唯一正道。
//
// 编码器：纯 Go 标准库 image/gif，零外部依赖。调色板用中位切分法从首帧
// 提取 256 色，后续帧按精确 24 位色最近邻映射（结果缓存）；录屏内容以
// 平面 UI 为主，首帧调色板基本够用。清晰度三要素：输出宽度上限 1440
// （常见教程区域 1:1 不缩放）、缩放走盒式均值（保文字抗锯齿）、精确色
// 映射（字缘灰阶不被归并）。帧内存按缩放后的调色板图存放，预算
// recordMaxFrameBytes（800MB）兜底。
//
// 与滚动长截图（scroll_windows.go）同一条工程路线：抓帧、拼接引擎、
// 小窗全部跑在覆盖层消息线程上，靠嵌套 PeekMessage 泵绘制，不新增 OS 线程
// （编码那一段是唯一例外，见 encodeGIF 的调用处注释）。

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"sort"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"quickdock/internal/logger"
)

// ===== 引擎参数 =====

const (
	// recordFPS 采集帧率。GIF 动图演示 10fps 足够流畅，再高体积翻倍。
	recordFPS = 10
	// recordFrameInterval 采集间隔（= 1s / recordFPS）。
	recordFrameInterval = 100 * time.Millisecond
	// recordGifDelay GIF 帧延迟单位是 10ms，100ms → 10。
	recordGifDelay = 10
	// recordMaxW 输出帧最大宽度：超过就等比缩小。教程录屏的核心诉求是
	// 「文字看得清」——800px 会把 1300px 的选区缩到 62%，细字直接糊掉，
	// 这里放宽到 1440：常见窗口区域录出来 1:1 不缩放；再大的全屏录制
	// 由盒式均值缩放兜底（见 downscaleBGRA）。代价是文件变大（宽 1440
	// 的 GIF 单帧 LZW 后 ~1MB 起），动图分享场景请选区小一点。
	recordMaxW = 1440
	// recordMaxFrameBytes 已存帧的字节预算：分辨率 × 时长双上限之外的
	// 第三道保险（超高选区 × 长时间会同时顶满前两个），到顶自动停止
	// 并保留已录内容编码，防止忘按停止键把内存吃穿。
	recordMaxFrameBytes = 800 << 20 // 800 MB（调色板图 ≈ 1.3MB/帧 @1440×900）
	// recordMaxDuration 录制时长上限：防忘按停止键把内存吃穿。
	recordMaxDuration = 60 * time.Second
	// recordMaxFrames 帧数上限（与时长上限双保险）。
	recordMaxFrames = recordFPS * 60
	// recordRegionMin 选区最小边长，与普通截图的 minSelectExtent 同级。
	recordRegionMin = 16
)

// ===== 跨线程停止信号 =====
//
// 录制循环跑在覆盖层消息线程上，热键回调（tray）与状态条点击（窗口过程）
// 都在别的 goroutine / 回调里，只能靠原子标志通信。

var (
	recActive      atomic.Bool // 正在录制（含编码阶段）
	recStopRequest atomic.Bool // Ctrl+Alt+Shift+R 二段式停止（tray 置位）
	recStopClick   atomic.Bool // 状态条点击停止（窗口过程置位）
)

// RecordingActive 报告 GIF 录屏是否正在进行。热键二段式判断用。
func RecordingActive() bool { return recActive.Load() }

// StopRecording 请求停止当前录屏（效果等同点状态条：保留已录内容并编码）。
// 不在录制时是空操作。
func StopRecording() { recStopRequest.Store(true) }

// SelectRecord 抓屏后进入覆盖层的「录屏 GIF」模式（Ctrl+Alt+Shift+R 链路）。
//
// 与 SelectScroll 同一模板：抓屏样板重复一份，换一条独立链路，不给 F1
// 主路径添分支。取消语义与 Select 一致（ActionCancel，err == nil）。
func SelectRecord(o *Overlay) (Result, error) {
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
		logger.W("[screenshot] 录屏抓屏失败（%v，%d×%d）：%v",
			capture.Round(10*time.Microsecond), bounds.W, bounds.H, err)
		return Result{}, err
	}
	tOpaque := time.Now()
	src.ensureOpaque()
	launch := launchStats{started: started, capture: capture, opaque: time.Since(tOpaque)}

	result := make(chan outcome, 1)
	o.ShowRecord(src, bounds, result, launch)
	res, ok := <-result
	if !ok || len(res.gif) == 0 {
		return Result{Action: ActionCancel}, nil
	}
	return Result{Action: ActionSave, Rect: res.rect, GIF: res.gif}, nil
}

// startRecording 在覆盖层消息线程上同步执行录制。调用前提：recordMode、
// 选区刚落定（onLButtonUp 的 dragNew 分支保证）。
func (o *Overlay) startRecording() {
	sel := o.selAbs()
	if sel.Empty() || sel.W < recordRegionMin || sel.H < recordRegionMin {
		o.cancel()
		return
	}

	recActive.Store(true)
	defer recActive.Store(false)
	recStopRequest.Store(false)
	recStopClick.Store(false)

	// 藏起覆盖层：之后抓到的帧才是干净内容（首帧是调色板基准，宁可多等）。
	procShowWindow.Call(o.hwnd, swHide)
	o.paintKnown = false
	time.Sleep(180 * time.Millisecond)

	prog := o.newRecordProgress(sel)
	if prog != nil {
		defer prog.destroy()
	}
	// 框线窗直接复用滚动长截图的那套：它已经解决了「框线别被拼进帧里」
	// 的带子设计问题（见 scroll_windows.go 的 scrollFrame 注释）。
	frameWnd := o.newScrollFrame(sel)
	if frameWnd != nil {
		defer frameWnd.destroy()
	}

	rec := newRecorder(sel)
	first, err := rec.grab()
	if err != nil {
		logger.W("[screenshot] 录屏首帧抓取失败: %v", err)
		o.cancel()
		return
	}
	frames := []*image.Paletted{first}
	delays := []int{recordGifDelay}

	// 停止/放弃按键沿检测：松开鼠标开始录制，此刻键盘干净，但仍按沿处理
	// （循环里可能连续多帧读到同一按下状态）。
	escDown, retDown := false, false
	storedBytes := 0 // 已存帧总字节（调色板图），预算见 recordMaxFrameBytes
	start := time.Now()
	next := start.Add(recordFrameInterval)
	stopped := false // true = 保留并编码；false = Esc 放弃
	for time.Since(start) < recordMaxDuration && len(frames) < recordMaxFrames {
		pumpMessages()
		if storedBytes >= recordMaxFrameBytes {
			// 内存预算到顶：按正常停止处理，保住已录内容。
			logger.W("[screenshot] 录屏帧内存达到预算（%d MB），自动停止", storedBytes>>20)
			stopped = true
			break
		}
		if recStopRequest.Swap(false) || recStopClick.Swap(false) {
			stopped = true
			break
		}
		esc, ret := keyPressed(vkEscape), keyPressed(vkReturn)
		if esc && !escDown {
			break // Esc：放弃
		}
		if ret && !retDown {
			stopped = true // Enter：停止并编码
			break
		}
		escDown, retDown = esc, ret

		// 等到下一个采集节拍（等待期间持续泵消息，状态条才能动）。
		if wait := time.Until(next); wait > 0 {
			scrollWait(wait)
		}
		next = next.Add(recordFrameInterval)
		if time.Until(next).Seconds() < -1 {
			// 系统卡顿导致大幅落后：重新对表，避免连续狂抓补帧。
			next = time.Now().Add(recordFrameInterval)
		}

		frame, ferr := rec.grab()
		if ferr != nil {
			logger.W("[screenshot] 录屏抓帧失败: %v", ferr)
			break
		}
		last := frames[len(frames)-1]
		if bytes.Equal(frame.Pix, last.Pix) {
			// 画面没变：不新增帧，把延迟累到上一帧上——静止片段体积为零。
			delays[len(delays)-1] += recordGifDelay
		} else {
			frames = append(frames, frame)
			delays = append(delays, recordGifDelay)
			storedBytes += len(frame.Pix)
		}
		if prog != nil {
			if s := int(time.Since(start).Seconds()); s > 0 && s != prog.lastSec {
				prog.lastSec = s
				prog.update(time.Since(start), len(frames))
			}
		}
	}

	if !stopped {
		// Esc 放弃，或抓帧失败中断：全部丢弃。
		o.cancel()
		return
	}

	// 编码放 goroutine：LZW 压缩长录屏要几秒，期间消息循环必须继续泵，
	// 状态条的「正在编码」才画得出来。完成后经 channel 收回（单发单收）。
	if prog != nil {
		prog.encoding(sel.W, sel.H)
	}
	type gifJob struct {
		data []byte
		err  error
	}
	done := make(chan gifJob, 1)
	go func() {
		data, e := encodeGIF(frames, delays)
		done <- gifJob{data, e}
	}()
	var job gifJob
	for job.data == nil && job.err == nil {
		pumpMessages()
		select {
		case j := <-done:
			job = j
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.err != nil || len(job.data) == 0 {
		logger.W("[screenshot] GIF 编码失败: %v", job.err)
		o.cancel()
		return
	}
	logger.I("[screenshot] GIF 录屏完成 %dx%d，%d 帧 %.1fs，%.1f MB",
		sel.W, sel.H, len(frames), time.Since(start).Seconds(),
		float64(len(job.data))/(1024*1024))
	o.deliver(outcome{action: ActionSave, rect: sel, gif: job.data})
}

// ===== 采集与量化 =====

// recorder 一次录制的采集状态：输出尺寸 + 从首帧提取的调色板 + 最近邻
// 映射缓存。
type recorder struct {
	region Rect // 抓帧区域（虚拟桌面绝对坐标）
	outW   int  // 输出帧宽（≤ recordMaxW）
	outH   int  // 输出帧高（等比缩放）
	pal    color.Palette
	cache  map[uint32]uint8 // 精确 24 位 RGB → 调色板下标缓存
}

func newRecorder(sel Rect) *recorder {
	w, h := sel.W, sel.H
	if w > recordMaxW {
		h = h * recordMaxW / w
		if h < 1 {
			h = 1
		}
		w = recordMaxW
	}
	return &recorder{region: sel, outW: w, outH: h}
}

// grab 抓一帧选区 → 缩放到输出尺寸 → 映射到调色板。首帧顺带建调色板。
func (r *recorder) grab() (*image.Paletted, error) {
	bm, err := captureRect(r.region)
	if err != nil {
		return nil, err
	}
	bm.ensureOpaque()
	defer bm.Close()

	src := bm.Pix
	if bm.W != r.outW || bm.H != r.outH {
		src = downscaleBGRA(bm.Pix, bm.W, bm.H, r.outW, r.outH)
	}
	if r.pal == nil {
		r.pal = medianCutPalette(src, r.outW, r.outH, 256)
		r.cache = make(map[uint32]uint8, 1<<14)
	}
	img := image.NewPaletted(image.Rect(0, 0, r.outW, r.outH), r.pal)
	mapToPalette(src, img.Pix, r.pal, r.cache)
	return img, nil
}

// downscaleBGRA 盒式均值缩小 BGRA 像素：每个目标像素取源图对应矩形块内
// 全部像素的平均值。文字抗锯齿的中间灰全靠这些过渡色——最近邻缩放按
// 跳格采样，细笔画和字缘灰阶会被整行整列地随机抹掉（教程录屏「看不清」
// 的元凶之一）；均值缩放保得住笔画。成本略高，一帧几毫秒，可接受。
// 调用约定：dw ≤ sw、dh ≤ sh（只缩小不放大）。
func downscaleBGRA(src []byte, sw, sh, dw, dh int) []byte {
	dst := make([]byte, dw*dh*4)
	for y := 0; y < dh; y++ {
		sy0 := y * sh / dh
		sy1 := (y + 1) * sh / dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < dw; x++ {
			sx0 := x * sw / dw
			sx1 := (x + 1) * sw / dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var rb, gb, bb uint32
			for sy := sy0; sy < sy1; sy++ {
				row := src[sy*sw*4:]
				for sx := sx0; sx < sx1; sx++ {
					o := sx * 4
					bb += uint32(row[o])
					gb += uint32(row[o+1])
					rb += uint32(row[o+2])
				}
			}
			n := uint32((sy1 - sy0) * (sx1 - sx0))
			d := dst[(y*dw+x)*4:]
			d[0] = uint8(bb / n)
			d[1] = uint8(gb / n)
			d[2] = uint8(rb / n)
			d[3] = 255
		}
	}
	return dst
}

// rgbTri 中位切分的样本色。
type rgbTri struct{ r, g, b uint8 }

// medianCutPalette 中位切分法：对采样像素递归按最长色轴一分为二，
// 直到桶数达到 maxColors，取各桶均值为调色板色。只从首帧提取——
// 录屏是平面 UI 内容，颜色集合基本恒定；后续出现的新色按最近邻归并。
func medianCutPalette(pix []byte, w, h, maxColors int) color.Palette {
	// 每隔 4 个像素采一个样：90k 样本对中位切分绰绰有余，排序开销可控。
	step := 4
	n := w * h
	samples := make([]rgbTri, 0, n/step+1)
	for i := 0; i < n; i += step {
		o := i * 4
		samples = append(samples, rgbTri{pix[o+2], pix[o+1], pix[o]}) // BGRA → RGB
	}
	buckets := [][]rgbTri{samples}
	// axisValue 取样本的第 axis 个分量。
	axisValue := func(c rgbTri, axis int) uint8 {
		switch axis {
		case 0:
			return c.r
		case 1:
			return c.g
		default:
			return c.b
		}
	}
	for len(buckets) < maxColors {
		// 找「色域最宽」的桶切：切分收益最大。找不到可切桶就收敛退出。
		best, bestRange, bestAxis := -1, 0, 0
		for bi, b := range buckets {
			if len(b) < 2 {
				continue
			}
			for axis := 0; axis < 3; axis++ {
				lo, hi := axisValue(b[0], axis), axisValue(b[0], axis)
				for _, c := range b {
					if v := axisValue(c, axis); v < lo {
						lo = v
					} else if v > hi {
						hi = v
					}
				}
				if int(hi)-int(lo) > bestRange {
					best, bestRange, bestAxis = bi, int(hi)-int(lo), axis
				}
			}
		}
		if best < 0 || bestRange == 0 {
			break
		}
		b := buckets[best]
		sort.Slice(b, func(i, j int) bool {
			return axisValue(b[i], bestAxis) < axisValue(b[j], bestAxis)
		})
		mid := len(b) / 2
		buckets[best] = b[:mid]
		buckets = append(buckets, b[mid:])
	}

	pal := make(color.Palette, 0, len(buckets))
	for _, b := range buckets {
		if len(b) == 0 {
			continue
		}
		var sr, sg, sb uint32
		for _, c := range b {
			sr += uint32(c.r)
			sg += uint32(c.g)
			sb += uint32(c.b)
		}
		nb := uint32(len(b))
		pal = append(pal, color.RGBA{uint8(sr / nb), uint8(sg / nb), uint8(sb / nb), 255})
	}
	return pal
}

// mapToPalette 把 BGRA 像素映射成调色板下标。缓存键用精确 24 位 RGB：
// 早期版本用 5:5:5 粗键（每通道只留 5 位），相邻的两级文字灰被归并成
// 同一色，字缘直接发虚——教程录屏的清晰度杀手。精确键下同一色仍只算
// 一次最近邻（UI 内容唯一色数通常几千，缓存内存可忽略）。
func mapToPalette(src, dst []byte, pal color.Palette, cache map[uint32]uint8) {
	pi := 0
	for o := 0; o+3 < len(src); o, pi = o+4, pi+1 {
		b, g, r := src[o], src[o+1], src[o+2]
		key := uint32(r)<<16 | uint32(g)<<8 | uint32(b)
		idx, ok := cache[key]
		if !ok {
			idx = nearestPaletteIndex(pal, r, g, b)
			cache[key] = idx
		}
		dst[pi] = idx
	}
}

func nearestPaletteIndex(pal color.Palette, r, g, b uint8) uint8 {
	best, bestD := 0, 1<<30
	for i, c := range pal {
		cr, cg, cb, _ := c.RGBA()
		dr := int(r) - int(cr>>8)
		dg := int(g) - int(cg>>8)
		db := int(b) - int(cb>>8)
		if d := dr*dr + dg*dg + db*db; d < bestD {
			best, bestD = i, d
		}
	}
	return uint8(best)
}

// encodeGIF 编码成品。帧共用同一调色板（image/gif 会写本地色表，共用
// 指针不共用内容拷贝，序列化互不影响）。
func encodeGIF(frames []*image.Paletted, delays []int) ([]byte, error) {
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: frames, Delay: delays}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ===== 状态条窗口 =====

// recordProg 录制状态条：小尺寸无边框置顶窗，纯 GDI 自绘一行文字。
// 与 scrollProg 的差别：它接收点击（点它 = 停止录制），因此不能设
// WS_EX_TRANSPARENT 穿透。
type recordProg struct {
	hwnd      uintptr
	cls       *uint16
	hInstance uintptr
	w, h      int
	line      string
	lastSec   int // 上次刷新时显示的秒数（去重无效刷新）
}

// recordProgInstance 当前状态条（本包同时最多一个，同 scrollProg 的套路）。
var recordProgInstance *recordProg

const (
	recordProgW = 440
	recordProgH = 40
)

// newRecordProgress 在选区上方（贴顶时改下方）建状态条并显示。
// SW_SHOWNA 不抢焦点：目标应用保持前台，用户接着操作的窗口不受影响。
func (o *Overlay) newRecordProgress(region Rect) *recordProg {
	clsName, _ := syscall.UTF16PtrFromString("QuickDock_Screenshot_RecordProg_v1")
	wc := wndClassW{
		LpfnWndProc:   recordWndProcCallback,
		HInstance:     o.hInstance,
		HCursor:       loadCursor(idcArrow),
		LpszClassName: clsName,
	}
	if ret, _, _ := procRegisterClassW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		return nil
	}
	p := &recordProg{cls: clsName, hInstance: o.hInstance, w: recordProgW, h: recordProgH}
	p.line = "录制 0:00 · 点击本条或再按录屏热键停止 · Esc 放弃"

	px := region.X + (region.W-recordProgW)/2
	py := region.Y - recordProgH - 12
	if py < o.bounds.Y {
		py = region.Y + region.H + 12
	}
	p.hwnd, _, _ = procCreateWindowExW.Call(
		wsExTopmost|wsExToolWindow,
		uintptr(unsafe.Pointer(clsName)), 0,
		wsPopup,
		iptr(px), iptr(py), recordProgW, recordProgH,
		0, 0, o.hInstance, 0,
	)
	if p.hwnd == 0 {
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(clsName)), o.hInstance)
		return nil
	}
	recordProgInstance = p
	procShowWindow.Call(p.hwnd, swShowNoActivate)
	pumpMessages() // 立刻画第一帧
	return p
}

// update 刷新录制时长。
func (p *recordProg) update(elapsed time.Duration, frames int) {
	p.line = fmt.Sprintf("录制 %d:%02d · %d 帧 · 点击本条或再按录屏热键停止 · Esc 放弃",
		int(elapsed.Minutes()), int(elapsed.Seconds())%60, frames)
	procInvalidateRect.Call(p.hwnd, 0, 0)
}

// encoding 切到「正在编码」状态。
func (p *recordProg) encoding(w, h int) {
	p.line = fmt.Sprintf("正在编码 GIF %dx%d（长录屏需要几秒）…", w, h)
	procInvalidateRect.Call(p.hwnd, 0, 0)
	pumpMessages()
}

// destroy 销毁状态条并注销窗口类。
func (p *recordProg) destroy() {
	if p.hwnd != 0 {
		procDestroyWindow.Call(p.hwnd)
	}
	if recordProgInstance == p {
		recordProgInstance = nil
	}
	if p.cls != nil {
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(p.cls)), p.hInstance)
	}
}

// paint WM_PAINT：深色底 + 左侧红点 + 居中白字。红点用「●」字形画，
// 省一组 GDI 椭圆入口。
func (p *recordProg) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	bgBrush, _, _ := procCreateSolidBrush.Call(colorRef(colHintBg))
	fillRectXY(hdc, 0, 0, p.w, p.h, bgBrush)
	procDeleteObject.Call(bgBrush)

	var old uintptr
	if o := overlayInstance; o != nil && o.hFont != 0 {
		old, _, _ = procSelectObject.Call(hdc, o.hFont)
	}
	procSetBkMode.Call(hdc, dtTransparent)
	// 红点（左对齐）
	procSetTextColor.Call(hdc, colorRef(col{0xE8, 0x3A, 0x3A})) // 录制红点
	drawTextCol(hdc, "●", Rect{X: 12, Y: 8, W: 18, H: 20}, dtVCenter|dtSingleLine|dtNoPrefix)
	// 主文字（居中）
	procSetTextColor.Call(hdc, 0x00FFFFFF)
	drawTextCol(hdc, p.line, Rect{X: 30, Y: 8, W: p.w - 42, H: 20},
		dtCenter|dtVCenter|dtSingleLine|dtNoPrefix)
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
}

// drawTextCol 在 hdc 的指定矩形内按 flags 画一行指定颜色的文字。
func drawTextCol(hdc uintptr, text string, r Rect, flags uintptr) {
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
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(txt)), iptr(-1),
		uintptr(unsafe.Pointer(&rc)), flags)
}

// recordWndProc 状态条窗口过程：绘制 + 点击停止。
func recordWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	if msg == wmPaint {
		if p := recordProgInstance; p != nil && p.hwnd == hwnd {
			p.paint(hwnd)
			return 0
		}
	}
	if msg == wmLButtonUp {
		recStopClick.Store(true)
		return 0
	}
	if msg == wmEraseBkgnd {
		return 1
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

var recordWndProcCallback = syscall.NewCallback(recordWndProc)
