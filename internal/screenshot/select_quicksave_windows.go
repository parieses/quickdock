//go:build windows

package screenshot

import (
	"fmt"
	"time"

	"quickdock/internal/logger"
)

// SelectQuickSave 与 Select 完全同流程（抓屏 → 框选/标注 → 等待确认），
// 唯一差别是本次会话的 Enter / Ctrl+S 收尾改为 ActionQuickSave —— 不弹保存
// 对话框，由上层按保存目录 + 文件名格式直接落盘。供 Shift+F1 快速保存热键
// 与同名的 Wails 绑定方法调用。
//
// 不复用 Select 是为了不动热路径：Select 是 F1 主入口，任何额外分支都会
// 给它加认知负担；这里重复约 20 行抓屏样板，换两条链路互不干扰。
func SelectQuickSave(o *Overlay) (Result, error) {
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
		logger.W("[screenshot] 快速保存抓屏失败（%v，%d×%d）：%v",
			capture.Round(10*time.Microsecond), bounds.W, bounds.H, err)
		return Result{}, err
	}
	tOpaque := time.Now()
	src.ensureOpaque()
	launch := launchStats{started: started, capture: capture, opaque: time.Since(tOpaque)}

	result := make(chan outcome, 1)
	o.ShowQuickSave(src, bounds, result, launch)
	res, ok := <-result
	if !ok || res.rect.Empty() || res.image.Empty() {
		return Result{Action: ActionCancel}, nil
	}
	return Result{Action: res.action, Rect: res.rect, Bitmap: res.image}, nil
}
