package screenshot

// CaptureMeta 一次抓屏的坐标元数据：宿主据此把「模型看到的截图坐标」
// 换算回屏幕真实坐标（computer use 工具链用，见 services/ai/tools/computer.go）。
//
// 放在无 build tag 的文件里：unix 占位实现（capture_*_unix.go）的签名也引用它，
// 两个平台的符号必须一致。
type CaptureMeta struct {
	// Rect 实际抓取区域（虚拟桌面物理像素）。窗口截图时为窗口矩形，
	// 此时 X/Y 就是换算公式里的 origin。
	Rect Rect
	// W, H 原始尺寸。
	W, H int
	// ImgW, ImgH 给模型看的缩放后尺寸——模型的坐标基准。
	ImgW, ImgH int
}
