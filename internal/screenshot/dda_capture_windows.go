//go:build windows

package screenshot

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"quickdock/internal/logger"
)

// 本文件把 dda_windows.go 的探测结论变成真正的抓帧：captureRect 先试 DDA，
// 任何一步失败都静默回退 BitBlt——调用方（captureRect 的 7 处调用点）完全无感。
//
// 为什么值得：双屏 4K 上 BitBlt 稳定 225ms（地板是驱动把合成结果回读内存），
// 且走 GDI 合成路径的内容抓不到 MPO 硬件叠加面（浏览器视频黑块）。DDA 从
// 显卡合成输出直接复制，两个问题同时解决；单帧 10~20ms 还让 10fps 录屏与
// 90ms 滚动拼接在 4K 上真正跑得到标称帧率。
//
// 虚表下标全部经过 mingw-w64 d3d11.h 逐项核对（外部交叉验证：
// reverseengineering.wiki 的 vtable facts + winapi/d3d11-win Rust 绑定）：
//
//	ID3D11Device：CreateTexture2D=5，GetImmediateContext=40
//	ID3D11DeviceContext：Map=14，Unmap=15，CopyResource=47
//	IDXGIOutputDuplication：GetDesc=7，AcquireNextFrame=8，ReleaseFrame=11
//	  （8/11 已被探测的完整周期测试在真机上验证过）
//
// IID_ID3D11Texture2D 取自 d3d11.h：6f15aaf2-d208-4e89-9ab4-489535d34f9c。
//
// 降级规则（宁可不加速，不能截坏）：
//   - 输出旋转 90°/270°、非 BGRA8 格式（HDR 开启时属预期）→ 永久拉黑该输出；
//   - DuplicateOutput / 取帧 / ReleaseFrame 失败 → 整体重建一次，连续 2 次
//     失败永久拉黑（探测发现远程/虚拟显示驱动会拒绝 ReleaseFrame，正是这种
//     情况——拉黑后行为与旧版完全一致）；
//   - 屏幕静止时 AcquireNextFrame 超时：staging 里就是上一帧，直接读它；
//   - 任一输出失败 → 本次抓屏整体回退 BitBlt，绝不输出半张混合图。
const (
	// D3D11_CREATE_DEVICE_FLAG：BGRA 让 DuplicateOutput 不吃 E_INVALIDARG；
	// MULTITHREADED 让同一个设备能被覆盖层消息线程与 services goroutine
	// 并发使用（驱动级加锁，帧率级别下开销可忽略）。
	d3d11CreateMultithreaded = 0x2

	dxgiFormatB8G8R8A8 = 87 // DXGI_FORMAT_B8G8R8A8_UNORM

	d3d11UsageStaging   = 3
	d3d11CpuAccessRead  = 0x20000
	d3d11MapRead        = 1
	dxgiModeRotIdentity = 1

	idxDeviceCreateTexture2D     = 5
	idxDeviceGetImmediateContext = 40
	idxCtxCopyResource           = 47
	idxCtxMap                    = 14
	idxCtxUnmap                  = 15

	idxDupGetDesc          = 7
	idxDupAcquireNextFrame = 8
	idxDupReleaseFrame     = 11
)

// iidID3D11Texture2D 把 AcquireNextFrame 交回的 IDXGIResource 转成纹理接口。
var iidID3D11Texture2D = guid{0x6f15aaf2, 0xd208, 0x4e89, [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}

// d3d11Texture2DDesc 对应 D3D11_TEXTURE2D_DESC（staging 纹理的创建参数）。
type d3d11Texture2DDesc struct {
	Width, Height, MipLevels, ArraySize  uint32
	Format                               uint32
	SampleCount, SampleQuality           uint32
	Usage                                uint32
	BindFlags, CPUAccessFlags, MiscFlags uint32
}

// ===== 每输出复制管理器 =====
// （抓屏后端选择 SetCaptureBackend 在平台无关的 screenshot.go——非 Windows
// 平台也参与编译，选择器不能放进 _windows 文件。）

func captureBackendMode() string {
	if v, ok := captureBackend.Load().(string); ok && v != "" {
		return v
	}
	return "auto"
}

// ===== 每输出复制管理器 =====

// ddaKey 以输出的桌面坐标定位管理器条目：坐标即身份，热插拔/分辨率变化会
// 让旧条目失效（取帧报 ACCESS_LOST），由失败计数拉黑或重建兜住。
type ddaKey struct{ l, t, w, h int32 }

// ddaOut 是一个显示器输出上的常驻复制会话。COM 对象全程 unsafe.Pointer，
// 释放统一走 comRelease（与 dda_windows.go 同一套约定）。
type ddaOut struct {
	dev, ctx unsafe.Pointer // D3D11 设备与立即上下文
	dup      unsafe.Pointer // IDXGIOutputDuplication
	staging  unsafe.Pointer // CPU 可读的 staging 纹理（存最近一帧）

	w, h    int
	fails   int
	dead    bool   // 已拉黑：本进程内不再尝试（与 reason 分开，避免空 reason 漏拉黑）
	reason  string // 拉黑原因（供日志与诊断）
	lastErr string // 最近一次临时失败的描述（供拉黑日志引用）
}

var ddaMan = struct {
	sync.Mutex
	outs map[ddaKey]*ddaOut
}{outs: map[ddaKey]*ddaOut{}}

// ddaOutputRef 枚举产物：建设备与复制都要用的裸接口指针（调用方负责释放）。
type ddaOutputRef struct {
	adapter, out1 unsafe.Pointer
	key           ddaKey
}

// ddaFillPixels 把区域 r 的屏幕内容填进 dst（captureRect 的 DIB 像素内存，
// top-down BGRA）。返回 false 表示走不了 DDA，调用方回退 BitBlt。
//
// 枚举每次现做：CreateDXGIFactory1 + 枚举只有微秒到毫秒级开销，换来的是
// 热插拔与分辨率变化立即生效；真正的开销（设备、复制会话、staging）都在
// ddaMan 里按输出缓存。
func ddaFillPixels(r Rect, dst unsafe.Pointer) bool {
	if captureBackendMode() == "gdi" {
		return false
	}
	started := time.Now()

	var factory unsafe.Pointer
	hr, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&iidIDXGIFactory1)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(hr) < 0 || factory == nil {
		return false
	}
	defer comRelease(factory)

	refs := ddaEnumerate(factory, r)
	if len(refs) == 0 {
		return false
	}
	defer func() {
		for _, ref := range refs {
			comRelease(ref.out1)
			comRelease(ref.adapter)
		}
	}()

	for _, ref := range refs {
		if !ddaCopyRegion(ref, r, dst) {
			return false
		}
	}
	ddaLogFirstSuccess(len(refs), time.Since(started))
	return true
}

var ddaOnceLog sync.Once

func ddaLogFirstSuccess(n int, elapsed time.Duration) {
	ddaOnceLog.Do(func() {
		logger.I("[screenshot] 抓屏走 DDA（%d 个输出，%v）——硬件加速窗口不再依赖 GDI 合成", n, elapsed.Round(time.Millisecond))
	})
}

// ddaEnumerate 列出与 r 相交的输出。旋转过的显示器（rotation > 1）直接跳过：
// 复制面与桌面坐标是转置关系，v1 不处理，让它们整体回退 BitBlt。
func ddaEnumerate(factory unsafe.Pointer, r Rect) []ddaOutputRef {
	var refs []ddaOutputRef
	for ai := 0; ai < maxEnumerated; ai++ {
		var adapter unsafe.Pointer
		if h := comCall(factory, idxFactoryAdapters, uintptr(ai), uintptr(unsafe.Pointer(&adapter))); int32(h) < 0 || adapter == nil {
			break
		}
		for oi := 0; oi < maxEnumerated; oi++ {
			var out unsafe.Pointer
			if h := comCall(adapter, idxAdapterOutputs, uintptr(oi), uintptr(unsafe.Pointer(&out))); int32(h) < 0 || out == nil {
				break
			}
			var d dxgiOutputDesc
			if h := comCall(out, idxOutputGetDesc, uintptr(unsafe.Pointer(&d))); int32(h) >= 0 &&
				d.AttachedToDesktop != 0 && d.Rotation <= dxgiModeRotIdentity {
				c := d.DesktopCoordinates
				key := ddaKey{c.Left, c.Top, c.Right - c.Left, c.Bottom - c.Top}
				if !key.intersects(r) {
					comRelease(out)
					continue
				}
				var out1 unsafe.Pointer
				if h := comCall(out, idxQueryInterface, uintptr(unsafe.Pointer(&iidIDXGIOutput1)), uintptr(unsafe.Pointer(&out1))); int32(h) >= 0 && out1 != nil {
					// ref 在 ddaFillPixels 的 defer 里会被 comRelease(adapter)；
					// 枚举拿到的这份引用本函数末尾就会放掉，不多 AddRef 一次的话
					// ref.adapter 立刻变成悬空指针（设备创建失败 + 释放时直接崩，
					// 正是 v0.0.74 F1 闪退的原因）。多输出共享同一 adapter 时也靠
					// 每输出各 AddRef 一次保证释放次数与引用次数相等。
					comCall(adapter, idxAddRef)
					refs = append(refs, ddaOutputRef{adapter: adapter, out1: out1, key: key})
				}
			}
			comRelease(out)
		}
		comRelease(adapter)
	}
	return refs
}

func (k ddaKey) intersects(r Rect) bool {
	return int(k.l) < r.X+r.W && int(k.l)+int(k.w) > r.X &&
		int(k.t) < r.Y+r.H && int(k.t)+int(k.h) > r.Y
}

// ddaCopyRegion 取一个输出上与 r 交集部分的帧并写进 dst。
func ddaCopyRegion(ref ddaOutputRef, r Rect, dst unsafe.Pointer) bool {
	dd := &ddaMan
	dd.Lock()
	defer dd.Unlock()

	o := ddaEnsure(ref)
	if o == nil {
		return false
	}
	if !o.acquireInto(ref.key, r, dst) {
		// 只有真失败才计次（lastErr 非空）：屏幕静止且 staging 为空属正常
		// 边况（会话刚建、内容未变），不该往失败计数里掺。
		if o.lastErr != "" {
			o.noteFailure()
		}
		return false
	}
	o.fails = 0 // 成功一帧，连续失败计数归零
	return true
}

// ddaEnsure 返回该输出的可用复制会话；返回 nil 表示本输出走不了（已拉黑或
// 初始化失败）。条目常驻：初始化失败也留在 map 里计次，连续两次才拉黑。
func ddaEnsure(ref ddaOutputRef) *ddaOut {
	o, ok := ddaMan.outs[ref.key]
	if !ok {
		o = &ddaOut{}
		ddaMan.outs[ref.key] = o
	}
	if o.dead {
		return nil
	}
	if o.dup == nil {
		if err := o.init(ref); err != nil {
			// 临时失败也记下原因：此前只在永久不兼容分支写 reason，
			// lastErr 为空时 blacklist("") 会让「已拉黑」判断失效，
			// 每次抓屏重试一次、重打一条「不可用（）」日志。
			o.lastErr = err.Error()
			if o.reason != "" {
				// 永久性不兼容（旋转/格式/尺寸）：立刻拉黑并释放资源，
				// 否则设备与复制会话会一直挂在 map 里泄漏。
				o.blacklist(o.reason)
				return nil
			}
			o.fails++
			if o.fails >= 2 {
				o.blacklist(o.lastErr)
			} else {
				logger.W("[screenshot] DDA 输出 %dx%d 初始化失败（%v），本次回退 BitBlt", ref.key.w, ref.key.h, err)
			}
			return nil
		}
		o.fails = 0
	}
	return o
}

// blacklist 永久拉黑一个输出。拉黑后 ddaEnsure 直接返回 nil，行为与旧版
// BitBlt 路径完全一致，且不再产生任何日志噪声。
func (o *ddaOut) blacklist(reason string) {
	o.teardown()
	if reason == "" {
		reason = o.lastErr
	}
	if reason == "" {
		reason = "未知原因"
	}
	o.dead = true
	o.reason = reason
	logger.W("[screenshot] DDA 输出不可用（%s），该输出此后直接回退 BitBlt", reason)
}

// noteFailure 在取帧失败后计次：连续两次同一会话失败即拉黑。探测阶段发现
// 的「ReleaseFrame 被拒」就会走到这里——那种机器上不拉黑的话每次抓屏都要
// 白付一次建设备 + 复制会话的开销再失败。
func (o *ddaOut) noteFailure() {
	o.fails++
	if o.fails >= 2 {
		msg := o.lastErr
		if msg == "" {
			msg = "连续取帧失败"
		}
		o.blacklist(msg)
	}
}

// init 建立设备、复制会话与 staging 纹理。永久性不兼容（旋转/格式/尺寸）
// 直接写 reason 并返回非 nil error，由调用方记一次失败。
func (o *ddaOut) init(ref ddaOutputRef) error {
	var dev, ctx unsafe.Pointer
	var fl uint32
	hr, _, _ := procD3D11CreateDevice.Call(
		uintptr(ref.adapter),
		d3dDriverTypeUnknown, // 指定了显式适配器就必须用 UNKNOWN
		0,
		uintptr(d3d11CreateBGRA|d3d11CreateMultithreaded),
		0, 0,
		d3d11SDKVersion,
		uintptr(unsafe.Pointer(&dev)),
		uintptr(unsafe.Pointer(&fl)),
		uintptr(unsafe.Pointer(&ctx)),
	)
	if int32(hr) < 0 || dev == nil || ctx == nil {
		return fmt.Errorf("建 D3D11 设备失败 hr=%#x", uint32(hr))
	}
	o.dev, o.ctx = dev, ctx

	var dup unsafe.Pointer
	dh := comCall(ref.out1, idxDuplicateOutput, uintptr(dev), uintptr(unsafe.Pointer(&dup)))
	if int32(dh) < 0 || dup == nil {
		o.teardown()
		return fmt.Errorf("DuplicateOutput 失败 hr=%#x", uint32(dh))
	}
	o.dup = dup

	// DXGI_OUTDUPL_DESC：ModeDesc(0..31) + Rotation(32) + InSystemMemory(36)。
	// ModeDesc 里 Width@0、Height@4、Format@16（Scaling/ScanlineOrdering 各占
	// 4 字节，无论先后顺序不影响这三个偏移）。
	var desc [40]byte
	comCall(o.dup, idxDupGetDesc, uintptr(unsafe.Pointer(&desc)))
	o.w = int(binary.LittleEndian.Uint32(desc[0:4]))
	o.h = int(binary.LittleEndian.Uint32(desc[4:8]))
	format := binary.LittleEndian.Uint32(desc[16:20])
	rot := binary.LittleEndian.Uint32(desc[32:36])

	if rot > dxgiModeRotIdentity {
		o.reason = fmt.Sprintf("显示旋转 %d", rot)
		return fmt.Errorf("%s，暂不处理", o.reason)
	}
	if format != dxgiFormatB8G8R8A8 {
		o.reason = fmt.Sprintf("复制格式 %#x 非 BGRA8（HDR 开启时属预期）", format)
		return fmt.Errorf("%s", o.reason)
	}
	if o.w != int(ref.key.w) || o.h != int(ref.key.h) {
		o.reason = fmt.Sprintf("复制面 %dx%d 与输出 %dx%d 不一致", o.w, o.h, ref.key.w, ref.key.h)
		return fmt.Errorf("%s", o.reason)
	}

	td := d3d11Texture2DDesc{
		Width:          uint32(o.w),
		Height:         uint32(o.h),
		MipLevels:      1,
		ArraySize:      1,
		Format:         dxgiFormatB8G8R8A8,
		SampleCount:    1,
		Usage:          d3d11UsageStaging,
		CPUAccessFlags: d3d11CpuAccessRead,
	}
	var staging unsafe.Pointer
	ch := comCall(o.dev, idxDeviceCreateTexture2D,
		uintptr(unsafe.Pointer(&td)), 0, uintptr(unsafe.Pointer(&staging)))
	if int32(ch) < 0 || staging == nil {
		o.teardown()
		return fmt.Errorf("建 staging 纹理失败 hr=%#x", uint32(ch))
	}
	o.staging = staging
	return nil
}

// acquireInto 取一帧并只把与 r 相交的行写进 dst。返回 false 表示本输出本次
// 走不了（失败细节记在 lastErr，由调用方计次）。屏幕静止（取帧超时）时
// 直接读 staging——里面存的就是最近一帧，录屏与滚动拼接的静止画面都走近路。
//
// 帧不落地 Go 堆：Map 之后按交集行直接拷进 DIB，全屏 33MB 的中间分配省掉
// （录屏 10fps 下这就是 300MB/s 的无谓 GC 压力）。
func (o *ddaOut) acquireInto(k ddaKey, r Rect, dst unsafe.Pointer) bool {
	var info [128]byte // DXGI_OUTDUPL_FRAME_INFO，给足空间不解释布局
	var res unsafe.Pointer
	h := comCall(o.dup, idxDupAcquireNextFrame,
		acquireTimeoutMs,
		uintptr(unsafe.Pointer(&info[0])),
		uintptr(unsafe.Pointer(&res)),
	)
	if int32(h) >= 0 {
		ok := o.copyToStaging(res)
		comRelease(res)
		if !ok {
			o.teardown()
			return false
		}
		// ReleaseFrame 被拒（远程/虚拟显示驱动的已知怪癖，见
		// testDuplicateCycle 注释）→ 本会话不可信，整体重建。
		if rel := comCall(o.dup, idxDupReleaseFrame); int32(rel) < 0 {
			o.teardown()
			o.lastErr = fmt.Sprintf("ReleaseFrame 被拒 hr=%#x", uint32(rel))
			return false
		}
		o.lastErr = "" // 帧完整落地，清除历史失败痕迹
	} else if uint32(h) == dxgiErrorWaitTimeout {
		// 屏幕自上次取帧后没变化。staging 为空说明会话刚建立就遇到静止
		// 屏幕（罕见），放弃本次让 BitBlt 兜底，复制会话保留——下一轮
		// 通常能正常取到首帧。
		if o.staging == nil {
			return false
		}
	} else {
		o.teardown()
		o.lastErr = fmt.Sprintf("取帧失败 hr=%#x", uint32(h))
		return false
	}
	return o.blitStaging(k, r, dst)
}

// copyToStaging 把取到的桌面纹理复制进 staging。CopyResource 是 void 方法。
func (o *ddaOut) copyToStaging(res unsafe.Pointer) bool {
	var tex unsafe.Pointer
	if h := comCall(res, idxQueryInterface, uintptr(unsafe.Pointer(&iidID3D11Texture2D)), uintptr(unsafe.Pointer(&tex))); int32(h) >= 0 && tex != nil {
		defer comRelease(tex)
	} else {
		// QI 失败时退回裸用 IDXGIResource 指针：CopyResource 不调用该指针的
		// 方法，同一对象的接口指针在同一条单继承链上值相同，实践安全。
		tex = res
	}
	comCall(o.ctx, idxCtxCopyResource, uintptr(o.staging), uintptr(tex))
	return true
}

// blitStaging 把 staging 的内容按与 r 的交集行拷进 dst（top-down BGRA）。
// Map 的行距（RowPitch）可能带对齐尾巴，行起点必须单独算。
func (o *ddaOut) blitStaging(k ddaKey, r Rect, dst unsafe.Pointer) bool {
	var mapped [16]byte // D3D11_MAPPED_SUBRESOURCE：pData@0、RowPitch@8
	h := comCall(o.ctx, idxCtxMap,
		uintptr(o.staging), 0, d3d11MapRead, 0, uintptr(unsafe.Pointer(&mapped[0])))
	if int32(h) < 0 {
		o.teardown()
		o.lastErr = fmt.Sprintf("Map 失败 hr=%#x", uint32(h))
		return false
	}
	pData := *(*unsafe.Pointer)(unsafe.Pointer(&mapped[0]))
	rowPitch := int(binary.LittleEndian.Uint32(mapped[8:12]))

	ix0 := max(int(k.l), r.X)
	iy0 := max(int(k.t), r.Y)
	ix1 := min(int(k.l)+int(k.w), r.X+r.W)
	iy1 := min(int(k.t)+int(k.h), r.Y+r.H)
	if ix0 < ix1 && iy0 < iy1 {
		dstRows := unsafe.Slice((*byte)(dst), r.W*r.H*4)
		rowLen := (ix1 - ix0) * 4
		for y := iy0; y < iy1; y++ {
			src := unsafe.Pointer(uintptr(pData) +
				uintptr((y-int(k.t))*rowPitch+(ix0-int(k.l))*4))
			d := ((y-r.Y)*r.W + (ix0 - r.X)) * 4
			copy(dstRows[d:d+rowLen], unsafe.Slice((*byte)(src), rowLen))
		}
	}
	comCall(o.ctx, idxCtxUnmap, uintptr(o.staging), 0)
	return true
}

// teardown 释放全部 COM 资源。设备也一并释放：ACCESS_LOST 之外的失败原因
// 不可细分，重建设备（毫秒级）换最大稳妥。
func (o *ddaOut) teardown() {
	if o.dup != nil {
		comRelease(o.dup)
		o.dup = nil
	}
	if o.staging != nil {
		comRelease(o.staging)
		o.staging = nil
	}
	if o.ctx != nil {
		comRelease(o.ctx)
		o.ctx = nil
	}
	if o.dev != nil {
		comRelease(o.dev)
		o.dev = nil
	}
}
