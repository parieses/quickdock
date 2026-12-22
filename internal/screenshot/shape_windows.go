//go:build windows

package screenshot

import (
	"math"
	"strconv"
)

// 标注图形：只存矢量参数（类型 / 两端点 / 颜色 / 线宽），不存像素。
//
// 这样做的好处是撤销栈的内存占用与操作次数无关：撤销 = 数组末尾弹出，
// 重做 = 反向；每帧从选区原图重放全部图形，任何一步都能被完整重建。
// 马赛克也从原始截图取样而不是取当前画布，所以叠两层不会越糊越失真。

type shapeKind uint8

const (
	shapeRect shapeKind = iota
	shapeEllipse
	shapeArrow
	shapeLine
	shapeMosaic
	shapeText
	shapeNumber      // 序号标注：一个实心圆 + 白色数字，点击即放
	shapePen         // 画笔：自由笔迹，points 存整条路径
	shapeHighlighter // 荧光笔：半透明宽笔迹，叠在底图上
	shapeSpotlight   // 聚光灯：圆内保持原图、圆外在选区内压暗
)

type shape struct {
	kind   shapeKind
	x0, y0 int
	x1, y1 int
	width  int
	color  col
	// text 仅 shapeText 使用，锚点为 (x0, y0) 左上角；fontSize 是文字像素高度，
	// 由工具条的「字号」档位决定（见 annotFontSizes），与线宽无关。
	text     string
	fontSize int
	// num 仅 shapeNumber 使用：显示的数字。(x0, y0) 是圆心而不是左上角，
	// x1/y1 与它相同，只是为了让「移动图形」的通用位移代码不用分叉。
	num int
	// points 仅 shapePen / shapeHighlighter 使用：整条自由笔迹的采样点。
	// 画笔按折线逐段连，起点是 points[0]；x0/y0/x1/y1 仍保留首尾点，
	// 让包围盒 / 位移 / 命中这些通用逻辑不用为笔迹单独分叉。
	points []pt
	// bend 仅 shapeArrow 使用：弧度，单位是「中点偏离直线的像素数」，
	// 带符号（正负决定弯向哪一侧）。0 = 直线箭头。选中后拖中点手柄调整。
	// 存相对量而不是控制点绝对坐标，移动/缩放端点时弧度自动跟着走。
	bend int
}

const (
	mosaicBlock    = 9 // 马赛克块边长（像素）
	annotMinExtent = 3 // 小于此尺寸的图形视为误触丢弃

	// 序号圆的半径由字号推出来，而不是写死：用户把字号调到 44 时，
	// 一个 24px 的小圆塞不下两位数。下限保证默认字号下也点得中。
	numberMinRadius = 12
	numberOutline   = 2 // 深色外环宽度，让白/浅色序号在任何底图上都分得清

	// 荧光笔：约 40% 不透明度叠在底图上像马克笔。颜色与粗细跟随调色板 /
	// 线宽面板（荧光笔有自己的一档更宽的线宽，见 annotHiWidths），
	// 透明度是荧光笔自身语义，不暴露给面板。
	highlighterAlpha = 100 // 0..255
	// 聚光灯：圆外压暗到 35% 亮度（与 composeBase 的 50% 区分，更暗才显出聚光）。
	spotlightDim = 90 // 0..255，圆外像素 = 原值 * (255-dim)/255
)

// colAnnot 是标注默认色（BGR 顺序的 #E53935，Snipaste 默认红）。
var colAnnot = col{0x35, 0x39, 0xE5}

// annotColors 是调色板可选色，顺序即工具条面板中的排列顺序。
var annotColors = []col{
	{0x35, 0x39, 0xE5}, // #E53935 红
	{0x00, 0x8C, 0xFB}, // #FB8C00 橙
	{0x35, 0xD8, 0xFD}, // #FDD835 黄
	{0x47, 0xA0, 0x43}, // #43A047 绿
	{0xD4, 0xBC, 0x00}, // #00BCD4 青
	{0xE5, 0x88, 0x1E}, // #1E88E5 蓝
	{0xAA, 0x24, 0x8E}, // #8E24AA 紫
	{0xFF, 0xFF, 0xFF}, // #FFFFFF 白
	{0x21, 0x21, 0x21}, // #212121 近黑
}

// annotWidths 是线宽档位（像素），第一档最细。
//
// 会话默认取第一档：截图标注绝大多数是「圈一下 / 指一下」，
// 细线不遮内容；要粗线再点一下面板就行，反过来（默认粗线）的纠正成本更高。
var annotWidths = []int{2, 4, 6, 8}

// annotHiWidths 是荧光笔的线宽档位（像素），与普通线宽面板分开记忆
// （荧光笔要宽笔才像高亮，和画笔共用一套 2..8 的细线档没有意义）。
// 整体比第一版（8..28）细一档：40% 半透明下 8px 起步视觉上已经很重，
// 用户反馈「最细还是粗」。长度必须与 annotWidths 一致：线宽面板的
// 行高按 4 档算（panelSize）。
var annotHiWidths = []int{3, 6, 12, 18}

// annotFontSizes 是文字标注可选的字号（像素高度）。
var annotFontSizes = []int{10, 12, 16, 20, 26, 34, 44, 56, 72}

// annotFontSize 是默认字号（像素高度）。
const annotFontSize = 16

// shapeKindOf 把工具映射成图形类型；非绘制工具返回 shapeRect 且调用方不会用它。
func shapeKindOf(t toolID) shapeKind {
	switch t {
	case toolEllipse:
		return shapeEllipse
	case toolArrow:
		return shapeArrow
	case toolLine:
		return shapeLine
	case toolMosaic:
		return shapeMosaic
	case toolText:
		return shapeText
	case toolNumber:
		return shapeNumber
	case toolPen:
		return shapePen
	case toolHighlighter:
		return shapeHighlighter
	case toolSpotlight:
		return shapeSpotlight
	default:
		return shapeRect
	}
}

// numberRadius 返回序号圆的实心半径（不含深色外环）。
//
// 由字号推出来而不是写死：字号调到 44 时，一个 24px 的小圆塞不下两位数。
// 下限保证默认字号下也点得中。
func numberRadius(s *shape) int {
	return maxInt(numberMinRadius, textHeight(s)*3/4+2)
}

// meaningful 报告这次拖拽是否够得上一笔有效图形（挡住误触产生的零点图形）。
func (s *shape) meaningful() bool {
	if s.kind == shapeNumber {
		return true // 序号是「点一下即落」，没有拖拽过程
	}
	dx := absInt(s.x1 - s.x0)
	dy := absInt(s.y1 - s.y0)
	switch s.kind {
	case shapeMosaic:
		return dx >= mosaicBlock && dy >= mosaicBlock
	case shapeRect, shapeEllipse:
		return dx >= annotMinExtent && dy >= annotMinExtent
	case shapePen, shapeHighlighter:
		// 自由笔迹：至少有两个采样点且总长度够，单点算误触。
		return len(s.points) >= 2
	case shapeSpotlight:
		return spotlightRadius(s) >= annotMinExtent
	default: // 线 / 箭头：只要求有长度
		return dx >= annotMinExtent || dy >= annotMinExtent
	}
}

// spotlightRadius 返回聚光灯圆半径（圆心 x0,y0，边缘点 x1,y1）。
func spotlightRadius(s *shape) int {
	return int(math.Round(math.Hypot(float64(s.x1-s.x0), float64(s.y1-s.y0))))
}

// shapeEqual 比较两条图形是否完全相同，含自由笔迹的 points。
// shape 含切片字段不能整体 ==，所有需要判等的地方（撤销栈、图层脏检查、移动
// 是否真的发生）都走这里，避免漏比较导致「移动没生效却占了撤销位」这类问题。
func shapeEqual(a, b *shape) bool {
	if a.kind != b.kind || a.x0 != b.x0 || a.y0 != b.y0 ||
		a.x1 != b.x1 || a.y1 != b.y1 || a.width != b.width ||
		a.color != b.color || a.text != b.text || a.fontSize != b.fontSize ||
		a.num != b.num || a.bend != b.bend || len(a.points) != len(b.points) {
		return false
	}
	for k := range a.points {
		if a.points[k] != b.points[k] {
			return false
		}
	}
	return true
}

// pointsBounds 取自由笔迹的外接矩形，至少包含首尾两点（points 为空时的兜底）。
func pointsBounds(points []pt, x0, y0, x1, y1 int) Rect {
	minX, maxX := minInt(x0, x1), maxInt(x0, x1)
	minY, maxY := minInt(y0, y1), maxInt(y0, y1)
	for _, p := range points {
		minX, maxX = minInt(minX, p.x), maxInt(maxX, p.x)
		minY, maxY = minInt(minY, p.y), maxInt(maxY, p.y)
	}
	return Rect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

// drawShape 把图形 s 画到 p 上。
func (o *Overlay) drawShape(p *painter, s *shape) {
	switch s.kind {
	case shapeRect:
		r := normRect(s.x0, s.y0, s.x1, s.y1)
		if r.W < annotMinExtent || r.H < annotMinExtent {
			return
		}
		p.strokeRect(r, s.width, s.color)

	case shapeEllipse:
		r := normRect(s.x0, s.y0, s.x1, s.y1)
		if r.W < annotMinExtent || r.H < annotMinExtent {
			return
		}
		p.strokeEllipse(r, s.width, s.color)

	case shapeLine:
		if absInt(s.x1-s.x0) < annotMinExtent && absInt(s.y1-s.y0) < annotMinExtent {
			return
		}
		p.line(s.x0, s.y0, s.x1, s.y1, s.width, s.color)

	case shapeArrow:
		if absInt(s.x1-s.x0) < annotMinExtent && absInt(s.y1-s.y0) < annotMinExtent {
			return
		}
		if s.bend == 0 {
			p.arrow(s.x0, s.y0, s.x1, s.y1, s.width, s.color)
			return
		}
		drawCurvedArrow(p, s)

	case shapeMosaic:
		r := normRect(s.x0, s.y0, s.x1, s.y1)
		if r.W < mosaicBlock || r.H < mosaicBlock {
			return
		}
		o.paintMosaic(p, r)

	case shapeText:
		o.drawText(p, s.text, s.x0, s.y0, textHeight(s), s.color)

	case shapePen:
		// 画笔：折线逐段连。points 为空（刚开始拖）时退化成首尾两点。
		if len(s.points) == 0 {
			p.line(s.x0, s.y0, s.x1, s.y1, s.width, s.color)
			return
		}
		for i := 1; i < len(s.points); i++ {
			a, b := s.points[i-1], s.points[i]
			p.line(a.x, a.y, b.x, b.y, s.width, s.color)
		}

	case shapeHighlighter:
		// 荧光笔：半透明宽笔迹。逐段画带 alpha 的线，叠出「高亮」效果。
		// 颜色与粗细都跟用户面板走（curColor / 荧光笔专用线宽档），
		// 只有透明度是荧光笔自身的语义（40% 左右才像马克笔）。
		if len(s.points) == 0 {
			p.lineBlend(s.x0, s.y0, s.x1, s.y1, s.width, s.color, highlighterAlpha)
			return
		}
		for i := 1; i < len(s.points); i++ {
			a, b := s.points[i-1], s.points[i]
			p.lineBlend(a.x, a.y, b.x, b.y, s.width, s.color, highlighterAlpha)
		}

	case shapeSpotlight:
		// 聚光灯：圆内保持原图，圆外（选区内）压暗。painter 已裁剪到选区，
		// 这里按「到圆心的距离」逐像素判断，圆外调用 dim 混合。
		o.drawSpotlight(p, s)

	case shapeNumber:
		// 两层实心圆叠出「深色外环 + 当前色圆面」：白边在浅色底图上会消失，
		// 深色环在任何底图上都把序号和背景分开。数字统一白色，因为圆面
		// 可能是调色板里的任意一色（含近黑）。
		r := numberRadius(s)
		p.fillCircle(s.x0, s.y0, r+numberOutline, colNumberOutline)
		p.fillCircle(s.x0, s.y0, r, s.color)

		txt := strconv.Itoa(s.num)
		h := textHeight(s)
		tw, th := o.textSize(txt, h)
		if tw > 0 && th > 0 {
			o.drawText(p, txt, s.x0-tw/2, s.y0-th/2, h, colNumberText)
		}
	}
}

// drawSpotlight 把选区内、圆外的像素压暗，圆内保持调用前的内容（选区原图）。
//
// 刻意只压暗、不恢复圆内：调用方在 restoreRegion 之后重放图形，圆内此刻已是
// 原图，无需重写；而"不动圆内"让聚光灯可以叠加在已画的标注之上而不破坏它们。
// 聚光灯是单焦点语义（新画会替换旧的，见 onLButtonUp），因此不存在多圆互相覆盖。
func (o *Overlay) drawSpotlight(p *painter, s *shape) {
	r := spotlightRadius(s)
	if r < 1 {
		return
	}
	cx, cy := s.x0, s.y0
	keep := 255 - spotlightDim
	r2 := float64(r) * float64(r)
	sel := o.sel
	for y := sel.Y; y < sel.Y+sel.H; y++ {
		for x := sel.X; x < sel.X+sel.W; x++ {
			dx, dy := float64(x-cx), float64(y-cy)
			if dx*dx+dy*dy > r2 {
				p.pxDim(x, y, keep)
			}
		}
	}
}

var (
	colNumberOutline = col{0x20, 0x20, 0x20} // #202020
	colNumberText    = col{0xFF, 0xFF, 0xFF}
)

// paintMosaic 在 r 范围内铺马赛克：按 mosaicBlock 网格取原始截图的块均值回填。
//
// 采样源恒为 o.src（抓屏原图）而不是当前画布，因此同一区域叠两层不会越糊越失真；
// 代价是重放时要多算一遍块均值——块数少，可忽略。
func (o *Overlay) paintMosaic(p *painter, r Rect) {
	if o.src == nil {
		return
	}
	r = r.intersect(Rect{X: 0, Y: 0, W: o.bounds.W, H: o.bounds.H})
	if r.Empty() {
		return
	}
	sw := o.bounds.W

	for by := r.Y; by < r.Y+r.H; by += mosaicBlock {
		for bx := r.X; bx < r.X+r.W; bx += mosaicBlock {
			x1 := minInt(bx+mosaicBlock, r.X+r.W)
			y1 := minInt(by+mosaicBlock, r.Y+r.H)

			var sr, sg, sb, n int
			for y := by; y < y1; y++ {
				row := y * sw * 4
				for x := bx; x < x1; x++ {
					off := row + x*4
					sb += int(o.src.Pix[off+0])
					sg += int(o.src.Pix[off+1])
					sr += int(o.src.Pix[off+2])
					n++
				}
			}
			if n == 0 {
				continue
			}
			avg := col{byte(sb / n), byte(sg / n), byte(sr / n)}
			for y := by; y < y1; y++ {
				for x := bx; x < x1; x++ {
					p.px(x, y, avg)
				}
			}
		}
	}
}

// ===== 弯曲箭头 =====

// arrowCurveSamples 弯箭头贝塞尔曲线的采样段数。24 段在常见弧度下肉眼已圆滑，
// 折线用 painter.line 逐段画，段间方块笔刷自然重叠，不会有断缝。
const arrowCurveSamples = 24

// arrowCurveCtrl 弯曲箭头（二次贝塞尔）的控制点。
//
// 二次曲线的中点 = 直线中点 + (控制点 - 直线中点) / 2，所以控制点偏移取
// 2×bend，曲线恰好经过「中点垂直偏 bend」处——bend 即用户看到的弧高，
// 拖中点手柄时改的就是这个值。存相对量而非控制点绝对坐标，
// 平移 / 缩放端点时弧度自动跟随，不用换算。
func arrowCurveCtrl(s *shape) (float64, float64) {
	mx := float64(s.x0+s.x1) / 2
	my := float64(s.y0+s.y1) / 2
	dx := float64(s.x1 - s.x0)
	dy := float64(s.y1 - s.y0)
	d := math.Hypot(dx, dy)
	if d < 1 {
		return mx, my
	}
	return mx - dy/d*float64(s.bend)*2, my + dx/d*float64(s.bend)*2
}

// arrowSamples 沿箭头曲线均匀采样（含首尾点）。直线箭头（bend==0）不适用。
func arrowSamples(s *shape) []pt {
	cx, cy := arrowCurveCtrl(s)
	pts := make([]pt, arrowCurveSamples+1)
	for i := 0; i <= arrowCurveSamples; i++ {
		t := float64(i) / arrowCurveSamples
		mt := 1 - t
		x := mt*mt*float64(s.x0) + 2*mt*t*cx + t*t*float64(s.x1)
		y := mt*mt*float64(s.y0) + 2*mt*t*cy + t*t*float64(s.y1)
		pts[i] = pt{int(math.Round(x)), int(math.Round(y))}
	}
	return pts
}

// drawCurvedArrow 画带弧度的箭头：贝塞尔折线 + 末端箭头。
// 箭头尺寸公式与 painter.arrow 完全一致，保证直/弯箭头视觉统一；
// 主线沿曲线从末端回退 head 长度再停，避免线头从三角底边戳出来。
func drawCurvedArrow(p *painter, s *shape) {
	thick := s.width
	d := math.Hypot(float64(s.x1-s.x0), float64(s.y1-s.y0))
	head := float64(thick*4 + 7)
	half := float64(thick*2 + 4)
	if head > d {
		head = d
		half = math.Max(half*(head/d), 2)
	}

	pts := arrowSamples(s)
	end := len(pts) - 1
	acc := 0.0
	for end > 0 {
		a, b := pts[end], pts[end-1]
		seg := math.Hypot(float64(a.x-b.x), float64(a.y-b.y))
		if acc+seg >= head {
			break
		}
		acc += seg
		end--
	}
	for i := 1; i <= end; i++ {
		p.line(pts[i-1].x, pts[i-1].y, pts[i].x, pts[i].y, thick, s.color)
	}

	// 箭头方向 = 终点切线 = 终点 - 控制点；控制点与终点重合时退回直线方向。
	cx, cy := arrowCurveCtrl(s)
	tx := float64(s.x1) - cx
	ty := float64(s.y1) - cy
	td := math.Hypot(tx, ty)
	if td < 1 {
		tx, ty = float64(s.x1-s.x0), float64(s.y1-s.y0)
		td = math.Hypot(tx, ty)
	}
	ux, uy := tx/td, ty/td
	px, py := -uy, ux
	bx := float64(s.x1) - ux*head
	by := float64(s.y1) - uy*head
	p.fillTriangle(
		pt{s.x1, s.y1},
		pt{int(math.Round(bx + px*half)), int(math.Round(by + py*half))},
		pt{int(math.Round(bx - px*half)), int(math.Round(by - py*half))},
		s.color,
	)
}

// arrowBendHandle 弯曲手柄（选中箭头后显示的小圆点）的位置：
// 曲线中点，即「直线中点垂直偏 bend」。bend==0 时手柄就压在直线中点上。
func arrowBendHandle(s *shape) pt {
	mx := float64(s.x0+s.x1) / 2
	my := float64(s.y0+s.y1) / 2
	dx := float64(s.x1 - s.x0)
	dy := float64(s.y1 - s.y0)
	d := math.Hypot(dx, dy)
	if d < 1 {
		return pt{int(mx), int(my)}
	}
	return pt{int(math.Round(mx - dy/d*float64(s.bend))), int(math.Round(my + dx/d*float64(s.bend)))}
}

// arrowBendAt 按光标位置反算弧高：光标到直线段的有向垂直距离就是 bend。
// （曲线中点恰好偏 bend，所以手柄跟手：拖到哪弧高就是哪。）
func arrowBendAt(s *shape, x, y int) int {
	dx := float64(s.x1 - s.x0)
	dy := float64(s.y1 - s.y0)
	d := math.Hypot(dx, dy)
	if d < 1 {
		return 0
	}
	wx := float64(x) - float64(s.x0)
	wy := float64(y) - float64(s.y0)
	// 单位法向 (-dy, dx)/d 与向量的点积 = 有向距离
	return int(math.Round((-dy*wx + dx*wy) / d))
}

// hitCurvedArrow 弯箭头的命中：点到贝塞尔折线任一段的距离够近即命中。
func hitCurvedArrow(s *shape, x, y int) bool {
	tol := float64(s.width)/2 + 5
	pts := arrowSamples(s)
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		if distToSegment(x, y, a.x, a.y, b.x, b.y) <= tol {
			return true
		}
	}
	return false
}
