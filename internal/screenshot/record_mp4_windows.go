//go:build windows

package screenshot

// 录屏 MP4（Ctrl+Alt+Shift+M）：与 GIF 录屏（record_windows.go）同一条「框选即录」
// 交互，编码走 Windows Media Foundation 的 H.264 编码器（系统自带，Win8+ 可用），
// 产出 MP4 文件。GIF 是 256 色、体积大一个数量级的格式，教程分享用 MP4：
// 百万色、文字清晰、文件小。
//
// 架构：MFCreateSinkWriterFromURL 直接把录制帧写进临时 MP4 文件——每帧
// WriteSample 由编码器实时编码，录制结束后 Flush + Finalize 即成品，
// 全程不积累原始帧内存（GIF 链路要攒调色板帧，MP4 这边几乎零内存）。
//
// COM 虚表下标全部经多源核对（Wine IDL / windows-rs 生成文档 / 实机 dump）：
//   IMFSinkWriter: AddStream=3 SetInputMediaType=4 BeginWriting=5 WriteSample=6
//                  Flush=10 Finalize=11
//   IMFAttributes: SetUINT32=21 SetUINT64=22 SetGUID=24
//   IMFSample（继承 IMFAttributes，基类占 0-32）:
//                  SetSampleTime=36 SetSampleDuration=38 AddBuffer=42
//   IMFMediaBuffer: Lock=3 Unlock=4 SetCurrentLength=6
// GUID（MFMediaType_Video='vids' 等）取自 Wine mfapi.h，与实机 dump 吻合。
//
// 线程模型与 GIF 链路一致：录制与 WriteSample 都跑在覆盖层消息线程上
//（WriteSample 同步编码，一帧几毫秒～几十毫秒，远小于 100ms 采集间隔），
// COM apartment 也在该线程初始化，随录制结束释放。

import (
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"

	"quickdock/internal/logger"
)

// ===== MF DLL 与入口 =====

var (
	ole32       = syscall.NewLazyDLL("ole32.dll")
	mfplat      = syscall.NewLazyDLL("mfplat.dll")
	mfreadwrite = syscall.NewLazyDLL("mfreadwrite.dll")

	procCoInitializeEx            = ole32.NewProc("CoInitializeEx")
	procCoUninitialize            = ole32.NewProc("CoUninitialize")
	procMFStartup                 = mfplat.NewProc("MFStartup")
	procMFShutdown                = mfplat.NewProc("MFShutdown")
	procMFCreateMediaType         = mfplat.NewProc("MFCreateMediaType")
	procMFCreateSample            = mfplat.NewProc("MFCreateSample")
	procMFCreateMemoryBuffer      = mfplat.NewProc("MFCreateMemoryBuffer")
	procMFCreateSinkWriterFromURL = mfreadwrite.NewProc("MFCreateSinkWriterFromURL")
)

const (
	coinitApartmentThreaded = 0x2
	mfVersion               = 0x00020070 // MF_VERSION（SDK 2 / API 0x70，Win8+ 语义）
	mfStartupLite           = 0x1        // MFSTARTUP_LITE：不需要网络栈
)

// ===== COM vtable 下标 =====

const (
	idxSinkAddStream     = 3
	idxSinkSetInputType  = 4
	idxSinkBeginWriting  = 5
	idxSinkWriteSample   = 6
	idxSinkFlush         = 10
	idxSinkFinalize      = 11
	idxAttrSetUINT32     = 21
	idxAttrSetUINT64     = 22
	idxAttrSetGUID       = 24
	idxSampleSetTime     = 36
	idxSampleSetDuration = 38
	idxSampleAddBuffer   = 42
	idxBufLock           = 3
	idxBufUnlock         = 4
	idxBufSetCurrentLen  = 6
)

// ===== GUID =====

// mediaGUID 生成 16 字节 GUID 内存（按 COM 的 FIELD 布局：3 个小端整数 + 8 字节）。
func mediaGUID(d1 uint32, d2, d3 uint16, rest [8]byte) (g [16]byte) {
	g[0], g[1], g[2], g[3] = byte(d1), byte(d1>>8), byte(d1>>16), byte(d1>>24)
	g[4], g[5] = byte(d2), byte(d2>>8)
	g[6], g[7] = byte(d3), byte(d3>>8)
	copy(g[8:], rest[:])
	return
}

var (
	guidMFMediaTypeVideo = mediaGUID(0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}) // 'vids'
	guidMFVideoH264      = mediaGUID(0x34363248, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}) // 'H264'
	guidMFVideoRGB32     = mediaGUID(0x00000016, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}) // D3DFMT_X8R8G8B8
	guidMtMajorType      = mediaGUID(0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f})
	guidMtSubtype        = mediaGUID(0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5})
	guidMtAvgBitrate     = mediaGUID(0x20332624, 0xfb0d, 0x4d9e, [8]byte{0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e})
	guidMtInterlace      = mediaGUID(0xe2724bb8, 0xe676, 0x4806, [8]byte{0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4c, 0xcd})
	guidMtFrameSize      = mediaGUID(0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d})
	guidMtFrameRate      = mediaGUID(0xc459a2e8, 0x3d2c, 0x4e44, [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0})
	guidMtAllIndependent = mediaGUID(0xc9173739, 0x5e56, 0x461c, [8]byte{0xb7, 0x13, 0x46, 0xfb, 0x99, 0x5c, 0xb9, 0x5f})
)

// MFVideoInterlace_Progressive = 2（微软官方枚举：0 之后 1 保留，Progressive 是 2）。
const mfInterlaceProgressive = 2

// ===== 媒体类型属性写入 =====

func attrSetGUID(mt unsafe.Pointer, key, val *[16]byte) {
	comCall(mt, idxAttrSetGUID, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(val)))
}

func attrSetUINT32(mt unsafe.Pointer, key *[16]byte, val uint32) {
	comCall(mt, idxAttrSetUINT32, uintptr(unsafe.Pointer(key)), uintptr(val))
}

func attrSetUINT64(mt unsafe.Pointer, key *[16]byte, val uint64) {
	// UINT64 参数按值传递（寄存器），不是引用。
	comCall(mt, idxAttrSetUINT64, uintptr(unsafe.Pointer(key)), uintptr(val))
}

// setCommonVideoAttrs 写两种媒体类型共有的属性（主类型/逐行/尺寸/帧率）。
func setCommonVideoAttrs(mt unsafe.Pointer, w, h int) {
	attrSetGUID(mt, &guidMtMajorType, &guidMFMediaTypeVideo)
	attrSetUINT32(mt, &guidMtInterlace, mfInterlaceProgressive)
	attrSetUINT64(mt, &guidMtFrameSize, uint64(w)<<32|uint64(h))
	attrSetUINT64(mt, &guidMtFrameRate, uint64(recordFPS)<<32|1) // recordFPS/1
}

// mp4Hr 把 DWORD 返回值按 HRESULT 语义报错。
func mp4Hr(what string, hr uintptr) error {
	return fmt.Errorf("%s 失败 hr=%#x", what, uint32(hr))
}

// ===== mp4Writer：一个录制会话的 Sink Writer =====

// mp4Writer 封装 IMFSinkWriter：构造时建好输出(H264)/输入(RGB32)媒体类型，
// writeFrame 逐帧喂数据，finish 收尾。生命周期严格限定在覆盖层消息线程上
// （COM apartment 与录制循环同线程）。
type mp4Writer struct {
	writer unsafe.Pointer
	path   string
	w, h   int
	frame  int // 已写帧数（时间戳 = frame × hnsPerFrame）
}

const (
	hnsPerFrame = 1_000_000 // 10fps → 每帧 100ms = 1,000,000 × 100ns
)

// newMfWriter 创建写 MP4 的 Sink Writer。path 为临时文件路径。失败时返回
// error 且不留半初始化的 COM 对象；MFStartup 成功后的失败由调用方统一
// MFShutdown（本函数只在成功路径持有 writer 引用）。
func newMfWriter(path string, w, h int) (*mp4Writer, error) {
	for _, d := range []*syscall.LazyDLL{ole32, mfplat, mfreadwrite} {
		if err := d.Load(); err != nil {
			return nil, fmt.Errorf("Media Foundation 不可用（%s）: %w", d.Name, err)
		}
	}
	if hr, _, _ := procMFStartup.Call(mfVersion, mfStartupLite); int32(hr) < 0 {
		return nil, mp4Hr("MFStartup", hr)
	}

	// 1. 建 Sink Writer（按扩展名 .mp4 自动选 MP4 容器 + H264 编码器 MFT）。
	p16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var sw unsafe.Pointer
	if hr, _, _ := procMFCreateSinkWriterFromURL.Call(
		uintptr(unsafe.Pointer(p16)), 0, 0, uintptr(unsafe.Pointer(&sw)),
	); int32(hr) < 0 || sw == nil {
		return nil, mp4Hr("MFCreateSinkWriterFromURL", hr)
	}
	wr := &mp4Writer{path: path, w: w, h: h, writer: sw}

	// 2. 输出类型（流格式）：H.264 + 码率 → AddStream 建视频流。
	// 码率取 ~8bit/像素/帧（UI 文字类内容足够清晰），夹在 4～24Mbps。
	var mtOut unsafe.Pointer
	if hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&mtOut))); int32(hr) < 0 || mtOut == nil {
		wr.release()
		return nil, mp4Hr("MFCreateMediaType(out)", hr)
	}
	bitrate := uint32(w * h * 8)
	if bitrate < 4_000_000 {
		bitrate = 4_000_000
	} else if bitrate > 24_000_000 {
		bitrate = 24_000_000
	}
	setCommonVideoAttrs(mtOut, w, h)
	attrSetGUID(mtOut, &guidMtSubtype, &guidMFVideoH264)
	attrSetUINT32(mtOut, &guidMtAvgBitrate, bitrate)

	// AddStream(pMediaType, &pdwStreamIndex)：类型在前，流下标在后。
	var streamIdx uint32
	if hr := comCall(sw, idxSinkAddStream,
		uintptr(unsafe.Pointer(mtOut)), uintptr(unsafe.Pointer(&streamIdx))); int32(hr) < 0 {
		comRelease(mtOut)
		wr.release()
		return nil, mp4Hr("AddStream", hr)
	}
	comRelease(mtOut)

	// 3. 输入类型：RGB32（top-down BGRA 由 writeFrame 翻成 bottom-up 喂入——
	// MF 对 RGB 格式默认按正 stride 即 bottom-up 解释）。Sink Writer 默认
	// 启用转换器，RGB32→NV12 的色彩转换交给它插的 Video Processor。
	var mtIn unsafe.Pointer
	if hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&mtIn))); int32(hr) < 0 || mtIn == nil {
		wr.release()
		return nil, mp4Hr("MFCreateMediaType(in)", hr)
	}
	setCommonVideoAttrs(mtIn, w, h)
	attrSetGUID(mtIn, &guidMtSubtype, &guidMFVideoRGB32)
	attrSetUINT32(mtIn, &guidMtAllIndependent, 1)
	if hr := comCall(sw, idxSinkSetInputType, uintptr(streamIdx),
		uintptr(unsafe.Pointer(mtIn)), 0); int32(hr) < 0 {
		comRelease(mtIn)
		wr.release()
		return nil, mp4Hr("SetInputMediaType", hr)
	}
	comRelease(mtIn)

	// 4. BeginWriting：之后才能 WriteSample。
	if hr := comCall(sw, idxSinkBeginWriting); int32(hr) < 0 {
		wr.release()
		return nil, mp4Hr("BeginWriting", hr)
	}
	return wr, nil
}

// release 释放 writer（不 Finalize）。abandon 与 finish 的公共尾部。
func (wr *mp4Writer) release() {
	if wr.writer != nil {
		comRelease(wr.writer)
		wr.writer = nil
	}
}

// abandon 放弃：不 Finalize（文件不成形），由调用方删除临时文件。
func (wr *mp4Writer) abandon() { wr.release() }

// finish 收尾：Flush 排空队列，Finalize 让 MP4 容器写完索引元数据。
// 之后文件就是可播放的成品。
func (wr *mp4Writer) finish() error {
	if wr.writer == nil {
		return fmt.Errorf("mp4Writer 已释放")
	}
	if hr := comCall(wr.writer, idxSinkFlush, 0); int32(hr) < 0 {
		wr.release()
		return mp4Hr("Flush", hr)
	}
	if hr := comCall(wr.writer, idxSinkFinalize); int32(hr) < 0 {
		wr.release()
		return mp4Hr("Finalize", hr)
	}
	wr.release()
	return nil
}

// writeFrame 写一帧。bgra 是 top-down BGRA（captureRect 的原生布局），
// 宽高必须与构造时的 w×h 一致。RGB 帧在 MF 里默认 bottom-up，这里按行
// 翻转拷进 IMFSample 的缓冲——不改抓屏链路，翻转成本一帧约 1ms。
func (wr *mp4Writer) writeFrame(bgra []byte) error {
	if wr.writer == nil {
		return fmt.Errorf("mp4Writer 已释放")
	}
	size := wr.w * wr.h * 4
	if len(bgra) < size {
		return fmt.Errorf("帧数据不足：%d < %d", len(bgra), size)
	}

	var buf unsafe.Pointer
	if hr, _, _ := procMFCreateMemoryBuffer.Call(uintptr(size), uintptr(unsafe.Pointer(&buf))); int32(hr) < 0 || buf == nil {
		return mp4Hr("MFCreateMemoryBuffer", hr)
	}
	defer comRelease(buf)

	var pData unsafe.Pointer
	var maxLen, curLen uint32
	if hr := comCall(buf, idxBufLock,
		uintptr(unsafe.Pointer(&pData)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen)),
	); int32(hr) < 0 || pData == nil {
		return mp4Hr("IMFMediaBuffer::Lock", hr)
	}
	dst := unsafe.Slice((*byte)(pData), maxLen)
	rowLen := wr.w * 4
	for y := 0; y < wr.h; y++ {
		// bottom-up：MF 的第 y 行 = 抓屏的第 h-1-y 行。
		copy(dst[y*rowLen:(y+1)*rowLen], bgra[(wr.h-1-y)*rowLen:(wr.h-y)*rowLen])
	}
	comCall(buf, idxBufSetCurrentLen, uintptr(size))
	comCall(buf, idxBufUnlock)

	var sample unsafe.Pointer
	if hr, _, _ := procMFCreateSample.Call(uintptr(unsafe.Pointer(&sample))); int32(hr) < 0 || sample == nil {
		return mp4Hr("MFCreateSample", hr)
	}
	defer comRelease(sample)

	if hr := comCall(sample, idxSampleAddBuffer, uintptr(buf)); int32(hr) < 0 {
		return mp4Hr("IMFSample::AddBuffer", hr)
	}
	ts := uint64(wr.frame) * hnsPerFrame
	// SetSampleTime(LONGLONG) 的 64 位时间戳按值传递；时长恰等于帧间隔，
	// SetSampleDuration 的语义与不设时长等价（编码器按帧率推），省一次调用。
	comCall(sample, idxSampleSetTime, uintptr(ts))
	if hr := comCall(wr.writer, idxSinkWriteSample, 0, uintptr(sample)); int32(hr) < 0 {
		return mp4Hr("WriteSample", hr)
	}
	wr.frame++
	return nil
}

// ===== 录制编排（Ctrl+Alt+Shift+M） =====

// startRecordingMp4 在覆盖层消息线程上同步执行 MP4 录制。调用前提：
// recordMode && recMp4、选区刚落定（onLButtonUp 的 dragNew 分支保证）。
// 与 startRecording（GIF）的差异只在：帧不存调色板图、每帧实时 WriteSample、
// 收尾 Finalize 后交付临时文件路径（services 层弹保存对话框后移动）。
func (o *Overlay) startRecordingMp4() {
	sel := o.selAbs()
	if sel.Empty() || sel.W < recordRegionMin || sel.H < recordRegionMin {
		o.cancel()
		return
	}

	recActive.Store(true)
	defer recActive.Store(false)
	recStopRequest.Store(false)
	recStopClick.Store(false)

	// 藏起覆盖层：之后抓到的帧才是干净内容。
	procShowWindow.Call(o.hwnd, swHide)
	o.paintKnown = false
	time.Sleep(180 * time.Millisecond)

	prog := o.newRecordProgress(sel)
	if prog != nil {
		defer prog.destroy()
	}
	// 框线窗复用滚动长截图的那套（框线画在选区外的带子里，帧里不出现）。
	frameWnd := o.newScrollFrame(sel)
	if frameWnd != nil {
		defer frameWnd.destroy()
	}

	// COM + MF 初始化必须在调用线程（消息线程）。CoInitializeEx 返回
	// RPC_E_CHANGED_MODE 说明线程已是其他 apartment 模式——此时不能用
	// MF（大概率还是先 CoUninitialize 会算错引用），直接放弃本次录制。
	comOwn := false
	if hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded); int32(hr) >= 0 {
		comOwn = true // S_OK / S_FALSE 都要配对 CoUninitialize
	}
	cleanupCOM := func() {
		if comOwn {
			procMFShutdown.Call()
			procCoUninitialize.Call()
		}
	}
	if !comOwn {
		logger.W("[screenshot] MP4 录制失败：线程 COM 模式冲突（RPC_E_CHANGED_MODE）")
		o.cancel()
		return
	}
	defer cleanupCOM()

	// 输出尺寸：与 GIF 同上限，但 H.264 要求宽高为偶数（4:2:0 色度抽样）。
	w, h := sel.W, sel.H
	if w > recordMaxW {
		h = h * recordMaxW / w
		if h < 1 {
			h = 1
		}
		w = recordMaxW
	}
	w &^= 1
	h &^= 1

	// 临时文件：先建后删——借用系统的唯一名，MF 自己创建真正的文件。
	tmp, err := os.CreateTemp("", "quickdock-mp4-*.mp4")
	if err != nil {
		logger.W("[screenshot] MP4 临时文件创建失败: %v", err)
		o.cancel()
		return
	}
	tmpPath := tmp.Name()
	tmp.Close()
	os.Remove(tmpPath)

	wr, werr := newMfWriter(tmpPath, w, h)
	if werr != nil {
		logger.W("[screenshot] MP4 编码器初始化失败: %v", werr)
		o.cancel()
		return
	}

	// 录制循环：与 GIF 同节拍、同停止条件（热键二段式 / 点状态条 / Enter /
	// Esc / 时长上限）。MP4 不攒帧，内存恒定。
	escDown, retDown := false, false
	start := time.Now()
	next := start.Add(recordFrameInterval)
	stopped := false
	frames := 0
	for time.Since(start) < recordMaxDuration && frames < recordMaxFrames {
		pumpMessages()
		if recStopRequest.Swap(false) || recStopClick.Swap(false) {
			stopped = true
			break
		}
		esc, ret := keyPressed(vkEscape), keyPressed(vkReturn)
		if esc && !escDown {
			break // Esc：放弃
		}
		if ret && !retDown {
			stopped = true
			break
		}
		escDown, retDown = esc, ret

		if wait := time.Until(next); wait > 0 {
			scrollWait(wait)
		}
		next = next.Add(recordFrameInterval)
		if time.Until(next).Seconds() < -1 {
			next = time.Now().Add(recordFrameInterval)
		}

		bm, ferr := captureRect(sel)
		if ferr != nil {
			logger.W("[screenshot] 录屏抓帧失败: %v", ferr)
			break
		}
		bm.ensureOpaque()
		src := bm.Pix
		if bm.W != w || bm.H != h {
			src = downscaleBGRA(bm.Pix, bm.W, bm.H, w, h)
		}
		ferr = wr.writeFrame(src)
		bm.Close()
		if ferr != nil {
			logger.W("[screenshot] MP4 写帧失败: %v", ferr)
			break
		}
		frames++

		if prog != nil {
			if s := int(time.Since(start).Seconds()); s > 0 && s != prog.lastSec {
				prog.lastSec = s
				prog.update(time.Since(start), frames)
			}
		}
	}

	if !stopped || frames == 0 {
		// Esc 放弃 / 首帧都没写成：丢弃临时文件。
		wr.abandon()
		os.Remove(tmpPath)
		o.cancel()
		return
	}

	if prog != nil {
		prog.encoding(w, h)
	}
	if ferr := wr.finish(); ferr != nil {
		logger.W("[screenshot] MP4 收尾失败: %v", ferr)
		os.Remove(tmpPath)
		o.cancel()
		return
	}
	st, _ := os.Stat(tmpPath)
	logger.I("[screenshot] MP4 录屏完成 %dx%d，%d 帧 %.1fs，%.1f MB → 临时文件",
		w, h, frames, time.Since(start).Seconds(),
		float64(st.Size())/(1024*1024))
	o.deliver(outcome{action: ActionSave, rect: sel, file: tmpPath})
}

// SelectRecordMp4 抓屏后进入覆盖层的「录屏 MP4」模式（Ctrl+Alt+Shift+M 链路）。
// 与 SelectRecord 同一模板：抓屏样板重复一份，换一条独立链路。取消语义
// 与 Select 一致（ActionCancel，err == nil）。成品经 Result.File 交付
// 临时文件路径——调用方弹保存对话框后把文件移过去，取消保存时负责删除。
func SelectRecordMp4(o *Overlay) (Result, error) {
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
	o.ShowRecordMp4(src, bounds, result, launch)
	res, ok := <-result
	if !ok || res.file == "" {
		return Result{Action: ActionCancel}, nil
	}
	return Result{Action: ActionSave, Rect: res.rect, File: res.file}, nil
}
