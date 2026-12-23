// Package screenshot 提供屏幕捕获与区域框选能力。
//
// 坐标系约定：本包所有矩形均为「虚拟桌面坐标系」，单位为物理像素，原点为
// 所有显示器包围盒的左上角。主显示器不一定位于原点——位于其左侧或上方的
// 显示器会引入负坐标。
//
// 宿主已在 build/windows/wails.exe.manifest 声明 permonitorv2 DPI 感知，
// 因此 GetSystemMetrics / BitBlt / SetWindowPos 全部以物理像素工作，无需换算。
//
// 平台实现划分（业务文件不引 syscall，符合仓库的平台隔离约定）：
//   - win32_windows.go / capture_windows.go / overlay_windows.go — Windows 实现
//   - capture_unix.go / overlay_unix.go — darwin / linux 占位
package screenshot

import (
	"errors"
	"image"
	"sync/atomic"
	"time"
	"unsafe"
)

// ErrUnsupported 表示当前平台尚未实现截图能力。
var ErrUnsupported = errors.New("screenshot: 当前平台暂不支持")

// Rect 是虚拟桌面坐标系下的矩形。
type Rect struct {
	X, Y, W, H int
}

// Empty 报告矩形是否没有面积。
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// captureBackend 抓屏后端选择（"auto"/"dda"/"gdi"），见 SetCaptureBackend。
// 平台无关存放：只有 Windows 实现读它（dda_capture_windows.go），其余平台
// 抓屏本来就不可用。
var captureBackend atomic.Value

// SetCaptureBackend 设置抓屏后端。"auto"（默认）：Windows 上每输出优先走
// DXGI Desktop Duplication，任何失败静默回退 BitBlt；"dda" / "gdi" 强制指定，
// 供诊断与一键回退；其他值一律按 auto 处理。修改即时生效。
func SetCaptureBackend(mode string) {
	switch mode {
	case "dda", "gdi":
		captureBackend.Store(mode)
	default:
		captureBackend.Store("auto")
	}
}

// Bitmap 是 top-down 排列的 32 位 BGRA 位图，内存布局与 GDI 的 BI_RGB 32bpp 一致。
// 每像素 4 字节，顺序为 B、G、R、A。
type Bitmap struct {
	W   int
	H   int
	Pix []byte // len(Pix) == W*H*4

	// release 非 nil 表示 Pix 指向的不是 Go 堆，而是外部（GDI DIB section）内存，
	// 必须由持有者调用 Close 释放；为 nil 时 Pix 是普通切片，GC 负责回收。
	//
	// 为什么允许 Pix 指向外部内存：4K 下一张整屏图是 33MB，抓屏时先 make 一块
	// 再把 DIB 里的像素 copy 过去，等于白付一次 33MB 分配 + 33MB 拷贝，还因为
	// 新页未触碰而在后续遍历（补 alpha、暗化）里再付一次缺页。线上 4K 实测：
	// 首次会话光「补 alpha」就 213ms，稳态 12.6ms，差的就是缺页。
	//
	// 代价是生命周期必须显式管理——忘了 Close 就是一次 33MB（4K）的泄漏。
	release func()
}

// Close 释放 Pix 背后的外部内存。对普通 Bitmap（release 为 nil）是空操作，
// 可重复调用。
//
// 调用方约定：captureRect 返回的 Bitmap 所有权归调用者；传给 Show 之后由覆盖层
// 在会话结束时释放（见 Overlay.finish）。未被接管的 Bitmap 必须由调用方 Close。
func (b *Bitmap) Close() {
	if b == nil || b.release == nil {
		return
	}
	b.release()
	b.release = nil
	b.Pix = nil
}

// Empty 报告位图是否没有有效像素。
func (b *Bitmap) Empty() bool {
	return b == nil || b.W <= 0 || b.H <= 0 || len(b.Pix) < b.W*b.H*4
}

// Action 是用户在覆盖层里选的收尾动作。
type Action int

const (
	ActionCancel    Action = iota // 取消（Esc / 右键 / 关闭按钮）
	ActionCopy                    // 复制到剪贴板
	ActionSave                    // 保存为文件
	ActionPin                     // 贴到屏幕上（钉屏）
	ActionQuickSave               // 不弹框，按保存目录+文件名格式直接落盘（Shift+F1）
)

// Result 是一次截图会话的结果。
//
// Action 决定上层怎么处置 Bitmap：ActionCopy 写剪贴板、ActionSave 弹保存对话框。
// 取消（含选区无效）时 Action 为 ActionCancel 且 Bitmap 为空。
type Result struct {
	Action Action
	Rect   Rect    // 选区（虚拟桌面坐标系）
	Bitmap *Bitmap // 已裁剪、已合成标注的位图
	// GIF 录屏链路的成品字节：非空时 Bitmap 为 nil、Action 恒为 ActionSave
	// （GIF 动图进不了剪贴板，只有保存一条出路，见 record_windows.go）。
	GIF []byte
	// MP4 录屏链路的成品临时文件：非空时语义同 GIF，但内容已经在磁盘上，
	// 调用方弹保存对话框后把文件移动过去；取消保存时负责删除该临时文件
	// （见 record_mp4_windows.go）。
	File string
}

// launchStats 是一次会话「按下热键到看见遮罩」的启动耗时，由 Select 测出来
// 交给覆盖层统一打印。
//
// 为什么不并进逐帧统计：这两类成本差一个数量级。抓屏在这台开发机上是 50ms 量级，
// 而拖框时一帧只有 5–7ms；混在一起算均值，抓屏的抖动会把逐帧优化的效果彻底盖住，
// 反过来也没法从均值里看出抓屏到底占多少。所以拆成两行，各自看各自的。
type launchStats struct {
	started time.Time     // 按下热键的时刻（Select 入口）
	capture time.Duration // 抓屏全程（GDI 回读）；失败时也记，用于排查「按了没反应」
	opaque  time.Duration // 抓屏结果补 alpha 的耗时，与 capture 并列（不重叠）
}

// Empty 报告本次会话是否没有产出内容。
func (r Result) Empty() bool { return r.Bitmap.Empty() }

// Contains 报告点 (x, y) 是否落在矩形内（左闭右开）。
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// intersect 返回两矩形的交集；无交集时返回零值矩形。
func (r Rect) intersect(o Rect) Rect {
	x0 := maxInt(r.X, o.X)
	y0 := maxInt(r.Y, o.Y)
	x1 := minInt(r.X+r.W, o.X+o.W)
	y1 := minInt(r.Y+r.H, o.Y+o.H)
	if x1 <= x0 || y1 <= y0 {
		return Rect{}
	}
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// ensureOpaque 强制把 alpha 通道置为不透明。
//
// GDI BitBlt 抓屏写进 32bpp DIB 时 alpha 字节没有保证——屏幕 DC 本身不含 alpha
// 概念，抓到的位图 alpha 常为 0。而覆盖层用 UpdateLayeredWindow(ULW_ALPHA) 提交，
// alpha=0 会让整块区域在合成时变成透明洞。抓屏后随手抹一遍是最省心的解法。
//
// 按 32 位字读写：一屏 1080p 是 200 万像素，逐字节写 alpha 要跑 200 万次带边界检查
// 的循环，实测 1.7ms，按字处理只要 0.9ms。这只是省时间的写法，语义完全一致。
func (b *Bitmap) ensureOpaque() {
	if b.Empty() {
		return
	}
	if w, ok := asWords(b.Pix); ok {
		for i := range w {
			w[i] |= 0xFF000000
		}
		return
	}
	for i := 3; i < len(b.Pix); i += 4 {
		b.Pix[i] = 0xFF
	}
}

// asWords 把 BGRA 字节切片按 32 位字重新解读（小端下一个字 = B|G<<8|R<<16|A<<24）。
// 长度非 4 的倍数或首地址未按 4 字节对齐时返回 false，调用方退回逐字节路径。
//
// Go 的分配器对大对象至少给 8 字节对齐，所以正常路径不会走到退化分支；
// 保留判断是为了不把「对齐」这件事变成一条隐式约定。
func asWords(pix []byte) ([]uint32, bool) {
	if len(pix) == 0 || len(pix)%4 != 0 || uintptr(unsafe.Pointer(&pix[0]))%4 != 0 {
		return nil, false
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(&pix[0])), len(pix)/4), true
}

// dimHalf 把 src 的每个像素按 50% 亮度写入 dst 并把 alpha 置为不透明。
//
// 掩码 0x00FEFEFE 先清掉每个通道的最低位再整体右移一位，等价于三通道各自除以 2；
// 直接 >>1 会把绿色字节的最低位溢进蓝色字节的最高位，画面会泛蓝。
func dimHalf(src, dst []byte) {
	n := minInt(len(src), len(dst))
	if sw, ok := asWords(src[:n]); ok {
		if dw, ok2 := asWords(dst[:n]); ok2 {
			for i := range sw {
				dw[i] = ((sw[i] & 0x00FEFEFE) >> 1) | 0xFF000000
			}
			return
		}
	}
	for i := 0; i+3 < n; i += 4 {
		dst[i] = src[i] >> 1
		dst[i+1] = src[i+1] >> 1
		dst[i+2] = src[i+2] >> 1
		dst[i+3] = 0xFF
	}
}

// dimHalfInto 是 dimHalf 的两路输出版本：一趟读源，同时写进 a 和 b。
//
// 为什么需要：会话首帧既要一份暗化底图（base，供后续逐帧还原用），又要把暗化
// 后的整屏摆进提交缓冲（dibPix，省掉首帧一次 base→dibPix 的整屏拷贝）。分成
// 「先 dim 再 copy」两步，源就要读两遍——4K 下是白扔 33MB 的读带宽。
func dimHalfInto(src, a, b []byte) {
	n := minInt(len(src), minInt(len(a), len(b)))
	if n <= 0 {
		return
	}
	if sw, ok := asWords(src[:n]); ok {
		if aw, ok2 := asWords(a[:n]); ok2 {
			if bw, ok3 := asWords(b[:n]); ok3 {
				for i := range sw {
					v := ((sw[i] & 0x00FEFEFE) >> 1) | 0xFF000000
					aw[i] = v
					bw[i] = v
				}
				return
			}
		}
	}
	for i := 0; i+3 < n; i += 4 {
		v0, v1, v2 := src[i]>>1, src[i+1]>>1, src[i+2]>>1
		a[i], a[i+1], a[i+2], a[i+3] = v0, v1, v2, 0xFF
		b[i], b[i+1], b[i+2], b[i+3] = v0, v1, v2, 0xFF
	}
}

// Crop 按 r 裁出子图。r 使用 b 自身的像素坐标系（原点为 b 的左上角），
// 超出 b 覆盖范围的部分被截掉。
func (b *Bitmap) Crop(r Rect) *Bitmap {
	if b.Empty() || r.Empty() {
		return &Bitmap{}
	}

	x0 := maxInt(r.X, 0)
	y0 := maxInt(r.Y, 0)
	x1 := minInt(r.X+r.W, b.W)
	y1 := minInt(r.Y+r.H, b.H)
	w, h := x1-x0, y1-y0
	if w <= 0 || h <= 0 {
		return &Bitmap{}
	}

	dst := &Bitmap{W: w, H: h, Pix: make([]byte, w*h*4)}
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		src := ((y0+y)*b.W + x0) * 4
		dstOff := y * rowBytes
		copy(dst.Pix[dstOff:dstOff+rowBytes], b.Pix[src:src+rowBytes])
	}
	return dst
}

// ToNRGBA 转成 Go 的 image.NRGBA（BGRA → RGBA，alpha 统一置为不透明），
// 供 PNG 编码使用。截图不含透明通道，强制不透明可避免 alpha=0 被当成全透明。
func (b *Bitmap) ToNRGBA() *image.NRGBA {
	if b.Empty() {
		return image.NewNRGBA(image.Rect(0, 0, 0, 0))
	}
	img := image.NewNRGBA(image.Rect(0, 0, b.W, b.H))
	for y := 0; y < b.H; y++ {
		srcRow := y * b.W * 4
		dstRow := y * img.Stride
		for x := 0; x < b.W; x++ {
			s := srcRow + x*4
			d := dstRow + x*4
			img.Pix[d+0] = b.Pix[s+2] // R
			img.Pix[d+1] = b.Pix[s+1] // G
			img.Pix[d+2] = b.Pix[s+0] // B
			img.Pix[d+3] = 255
		}
	}
	return img
}

// covers 报告 a 是否完全包住 b。
func covers(a, b Rect) bool {
	return b.X >= a.X && b.Y >= a.Y &&
		b.X+b.W <= a.X+a.W && b.Y+b.H <= a.Y+a.H
}

func coveredBy(r Rect, set []Rect) bool {
	for _, e := range set {
		if covers(e, r) {
			return true
		}
	}
	return false
}

// unionRects 把多组矩形合并成一份「需要还原 / 提交」的矩形列表。
//
// 只做两件事：丢掉空矩形、丢掉已被别的矩形完全包住的矩形。刻意不做真正的区域
// 合并——脏区多提交一块只是多花一点带宽，漏掉一块就是屏幕上留残影，两边的代价
// 完全不对称。
func unionRects(dst []Rect, groups ...[]Rect) []Rect {
	for _, g := range groups {
		for _, r := range g {
			if r.Empty() || coveredBy(r, dst) {
				continue
			}
			// 新矩形吞掉了已存在的几块，把它们去掉（就地过滤，写位置永远不超前
			// 读位置）。
			kept := dst[:0]
			for _, e := range dst {
				if covers(r, e) {
					continue
				}
				kept = append(kept, e)
			}
			dst = append(kept, r)
		}
	}
	return dst
}

// unionBox 返回两个矩形的包围盒。
func unionBox(a, b Rect) Rect {
	x0 := minInt(a.X, b.X)
	y0 := minInt(a.Y, b.Y)
	x1 := maxInt(a.X+a.W, b.X+b.W)
	y1 := maxInt(a.Y+a.H, b.Y+b.H)
	return Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// coalesceRects 把「并成一个包围盒不会白搬太多像素」的矩形合并掉。
//
// 为什么需要它：拖拽选框时脏区是「上一帧 ∪ 这一帧」，新旧选框大面积重叠，两者
// 的包围盒几乎就等于新选框本身。不合并的话这一帧要提交两次全尺寸选区，每次提交
// 都有 ~0.66ms 的、与面积无关的固定开销（见 overlay_windows.go 的成本模型），
// 等于白扔 0.66ms；两条平行辅助线同理，合并只多搬几十 KB，却省掉一次调用。
//
// wastePercent 是允许的空搬上限：包围盒面积不超过两块面积之和的
// (100+wastePercent)%。取 40 时，「选框 + 它的尺寸提示」会合并（提示紧贴边框，
// 包围盒几乎不增肥），而「贯穿全屏的辅助线 + 一个小选框」不会合并（那会白白
// 把整屏都算进脏区）。
//
// 合并是 O(n²) 且每次合并后重头扫一遍；落笔矩形上限只有十几块，不值得优化。
func coalesceRects(rs []Rect, wastePercent int) []Rect {
	if len(rs) < 2 {
		return rs
	}
	for merged := true; merged; {
		merged = false
		for i := 0; i < len(rs) && !merged; i++ {
			for j := i + 1; j < len(rs) && !merged; j++ {
				a, b := rs[i], rs[j]
				if a.Empty() || b.Empty() {
					continue
				}
				box := unionBox(a, b)
				if box.W*box.H*100 > (a.W*a.H+b.W*b.H)*(100+wastePercent) {
					continue
				}
				rs[i] = box
				rs = append(rs[:j], rs[j+1:]...)
				merged = true
			}
		}
	}
	return rs
}

// rectsArea 返回一组矩形的面积之和。重叠部分会被重复计算，只用于「整帧还是
// 逐块」这种粗略判断，不需要精确。
func rectsArea(rs []Rect) int {
	sum := 0
	for _, r := range rs {
		sum += r.W * r.H
	}
	return sum
}

// BitmapFromImage 把 Go 的 image.Image 转成 top-down BGRA 位图。
// 供剪贴板贴图、历史回看这类「已有 image.Image、要走钉图/PNG 管线」的入口复用。
func BitmapFromImage(img image.Image) *Bitmap {
	if img == nil {
		return &Bitmap{}
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return &Bitmap{}
	}
	out := &Bitmap{W: w, H: h, Pix: make([]byte, w*h*4)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			s := (y*w + x) * 4
			// RGBA() 返回 16 位色值，右移 8 位回到字节；alpha 非 255 时预乘回来，
			// 与 ToNRGBA 的「截图恒不透明」约定保持一致。
			if a != 0 && a != 0xFFFF {
				r = r * 0xFFFF / a
				g = g * 0xFFFF / a
				bl = bl * 0xFFFF / a
			}
			out.Pix[s+0] = byte(bl >> 8) // B
			out.Pix[s+1] = byte(g >> 8)  // G
			out.Pix[s+2] = byte(r >> 8)  // R
			out.Pix[s+3] = 0xFF
		}
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
