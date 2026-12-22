//go:build !windows

package screenshot

// darwin / linux 占位实现。截图能力目前只在 Windows 落地。
// 提供与 Windows 版本完全一致的 API 形状，保证上层调用点跨平台编译通过。

// Overlay 在 darwin / linux 上是空占位类型。
type Overlay struct{}

// NewOverlay 返回占位实例。
func NewOverlay() *Overlay { return &Overlay{} }

// Start 尚未实现。
func (o *Overlay) Start() error { return ErrUnsupported }

// Stop 无操作。
func (o *Overlay) Stop() {}

// Show 立即以「用户取消」结束本次会话。
func (o *Overlay) Show(src *Bitmap, bounds Rect, result chan outcome, _ launchStats) {
	o.cancelShow(src, result)
}

// ShowQuickSave 在 darwin / linux 上同 Show（截图能力未落地）。
func (o *Overlay) ShowQuickSave(src *Bitmap, bounds Rect, result chan outcome, launch launchStats) {
	o.cancelShow(src, result)
}

func (o *Overlay) cancelShow(src *Bitmap, result chan outcome) {
	src.Close() // 没有接管，交还所有权（普通 Bitmap 上是空操作）
	select {
	case result <- outcome{}:
	default:
	}
	close(result)
}

// ShowPreset 与 Show 同：darwin / linux 尚未实现截图，直接按取消结束。
func (o *Overlay) ShowPreset(src *Bitmap, bounds, preset Rect, result chan outcome, launch launchStats) {
	o.Show(src, bounds, result, launch)
}

// ShowScroll 同 Show：darwin / linux 尚未实现滚动长截图，直接按取消结束。
func (o *Overlay) ShowScroll(src *Bitmap, bounds Rect, result chan outcome, launch launchStats) {
	o.Show(src, bounds, result, launch)
}

// SetPrefsChangeHook 占位：darwin / linux 没有覆盖层，无偏好可记。
func (o *Overlay) SetPrefsChangeHook(fn func(colorRGB uint32, fontSize int)) {}

// ApplyAnnotPrefs 占位：darwin / linux 没有覆盖层，无偏好可恢复。
func (o *Overlay) ApplyAnnotPrefs(colorRGB uint32, fontSize int) {}
