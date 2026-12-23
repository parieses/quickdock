package services

// D7（技术债 · 前向约定）：本文件属 services 根包，承载 *AppService 的区域截图编排方法 + 包级覆盖窗口单例。
// 按目录决策树，新增的「截图」能力应落入 services/screenshot 子包；此处为历史遗留，待后续在不破坏
// Wails 绑定契约（前端 bindings/quickdock/services/appservice 由 *AppService 方法生成）的前提下逐步收敛。
// 新增功能请勿继续往根包加，统一走子包。
import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/internal/screenshot"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// ScreenshotSaveDirKey 快速保存的截图目录设置键（public：前端设置页可读写）。
// 空值表示用默认目录 <数据目录>/screenshots。
const ScreenshotSaveDirKey = "screenshot_save_dir"

// 截图标注偏好设置键（internal：仅后端读写，不进设置页）。颜色存 "#RRGGBB"，
// 字号存十进制像素高度；工具条上改完即落盘，下次截图（含应用重启后）继续用。
const (
	screenshotAnnotColorKey     = "screenshot_annot_color"
	screenshotAnnotFontSizeKey  = "screenshot_annot_fontsize"
	screenshotCaptureBackendKey = "screenshot_capture_backend"
)

// annotPrefsOnce 保证偏好只从库恢复一次；之后以覆盖层内存值为准（回调写穿库）。
var annotPrefsOnce sync.Once

// ensureAnnotPrefs 在每次截图会话开始前调用：挂保存回调 + 首次从设置恢复
// 上次的颜色/字号。覆盖层是进程级单例，会话之间本来就保留内存值，
// 这里只负责「应用重启后」从库恢复。
func (a *AppService) ensureAnnotPrefs() {
	if screenshotOverlay == nil || a.DB == nil {
		return
	}
	screenshotOverlay.SetPrefsChangeHook(a.saveAnnotPrefs)
	annotPrefsOnce.Do(func() {
		if v, err := a.DB.GetSetting(screenshotAnnotColorKey); err == nil {
			if rgb, perr := strconv.ParseUint(strings.TrimPrefix(v, "#"), 16, 32); perr == nil {
				screenshotOverlay.ApplyAnnotPrefs(uint32(rgb), 0)
			}
		}
		if v, err := a.DB.GetSetting(screenshotAnnotFontSizeKey); err == nil {
			if fs, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil {
				screenshotOverlay.ApplyAnnotPrefs(0, fs)
			}
		}
		// 抓屏后端：默认 auto（DDA 优先、失败回退 BitBlt）。设置成 gdi 可
		// 一键回到旧路径排查问题，改完重启应用生效（internal 键，无 UI 入口，
		// 属诊断开关，故随偏好一起只读一次）。
		if v, err := a.DB.GetSetting(screenshotCaptureBackendKey); err == nil && strings.TrimSpace(v) != "" {
			screenshot.SetCaptureBackend(strings.TrimSpace(v))
		}
	})
}

// saveAnnotPrefs 覆盖层颜色/字号变化的落盘回调。面板每次点击都会触发，
// app_state 写穿缓存，开销可忽略；失败静默——偏好丢了只是回默认，不值得弹错。
func (a *AppService) saveAnnotPrefs(colorRGB uint32, fontSize int) {
	_ = a.DB.SetSetting(screenshotAnnotColorKey, fmt.Sprintf("#%06X", colorRGB))
	_ = a.DB.SetSetting(screenshotAnnotFontSizeKey, strconv.Itoa(fontSize))
}

// ===== 区域截图 =====
//
// 抓屏、框选、工具条、标注全部在 internal/screenshot 的同一个原生分层窗口里完成
// （Windows 侧自绘，不用 Wails 的 WebView 窗口——见该包注释，闪屏根因在那里）。
// 本文件只负责宿主侧编排：交给覆盖层 → 按用户选的动作复制或保存。
// 截图期间不收起自身窗口（见 CaptureSelection 说明）。
//
// 覆盖层不再弹出第二个标注窗口：工具条与标注图形都和框选共用同一张 DIB，
// 因此「框选完工具条出现」这个动作本身也不会有任何闪动。

// screenshotOverlay 覆盖窗口管理器。启动时预创建，热键触发路径只剩
// 「抓屏 + 显示覆盖层」，不再承担建窗开销。
var screenshotOverlay *screenshot.Overlay

// InitScreenshotOverlay 预创建截图覆盖窗口。必须在 app.Run() 之前调用：
// 与浮窗预创建同理，避免首次热键时在回调 goroutine 上跨线程创建窗口。
func InitScreenshotOverlay() {
	o := screenshot.NewOverlay()
	if err := o.Start(); err != nil {
		logger.W("[screenshot] 覆盖窗口预创建失败: %v", err)
		return
	}
	screenshotOverlay = o
	logger.I("[screenshot] 覆盖窗口已预创建")
}

// InitScreenshotPins 注入贴图钉屏所需的宿主能力。
//
// 钉图窗口是 internal/screenshot 里自建的原生 GDI 窗口（不占 WebView2 进程），
// 它拿不到 Wails 的对话框与剪贴板，所以由这里把两件事交出去：
// 右键菜单的「复制到剪贴板」和「保存为文件」。
func InitScreenshotPins(app *application.App) {
	screenshot.SetPinActions(screenshot.PinActions{
		Copy: func(b *screenshot.Bitmap) error {
			return platform.SetClipboardDIBData(b.Pix, b.W, b.H)
		},
		Save: func(b *screenshot.Bitmap) (string, error) {
			return saveImageDialog(app, b.ToNRGBA())
		},
	})
}

// ScreenshotSupported 报告当前平台是否具备截图能力（darwin / linux 为 false）。
func ScreenshotSupported() bool { return screenshotOverlay != nil }

// CaptureSelection 触发一次区域截图：抓屏 → 框选/标注 →
// 按用户在工具条上选的动作复制到剪贴板或弹出保存对话框。
//
// 设计：截图期间不隐藏宿主窗口与插件窗口，截完也不恢复/抢焦点。
// 即软件本体与各插件窗口的可见性与焦点保持原样，避免「截图时最小化、截完又弹出」
// 的打断感——满足「F1 截图不打扰当前窗口布局」的诉求。
// 代价：若软件窗口当时正显示在屏幕上，会一并被截进图片（与干净的「纯桌面」截图不同）。
// 若日后想要「既不动窗口、又能截出干净桌面」，可改为对自有窗口设置
// SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE)，让它们「可见但被捕获排除」。
//
// 用户取消时 width/height 为 0 且 Code 仍为 0（取消不是错误）。
//
// 注意：本方法会阻塞到用户完成或取消。Wails 的绑定调用不占用 UI 线程，
// 但前端会一直 await，因此调用方应做好「正在截图」的界面提示。
func (a *AppService) CaptureSelection() *ApiResult {
	if screenshotOverlay == nil {
		return FailMsg("截图功能当前不可用")
	}
	a.ensureAnnotPrefs()
	return a.finishCapture(screenshot.Select(screenshotOverlay))
}

// CaptureFullScreen 直接截取整个虚拟桌面（含多显示器），不进入框选。
//
// 抓完屏覆盖层就带着工具条出现，与区域截图完全同一套后续动作：
// Enter / Ctrl+C 复制到剪贴板、Ctrl+S 弹保存对话框、点「贴图」钉在屏幕上，
// 也仍可标注。差别只在省掉「拖一个框」这一步。
//
// 取消语义、阻塞特性与 CaptureSelection 一致。
func (a *AppService) CaptureFullScreen() *ApiResult {
	if screenshotOverlay == nil {
		return FailMsg("截图功能当前不可用")
	}
	a.ensureAnnotPrefs()
	return a.finishCapture(screenshot.SelectFull(screenshotOverlay))
}

// CaptureQuickSave 触发一次「快速保存」截图：抓屏 → 框选/标注 → 按 Enter
// 直接落盘，不弹保存对话框（Shift+F1 走这条路）。保存目录取自设置键
// ScreenshotSaveDirKey，未设置时用数据目录下的 screenshots/。
//
// 与 CaptureSelection 的差别只在覆盖层的确认动作；取消语义、阻塞特性一致。
func (a *AppService) CaptureQuickSave() *ApiResult {
	if screenshotOverlay == nil {
		return FailMsg("截图功能当前不可用")
	}
	a.ensureAnnotPrefs()
	return a.finishCapture(screenshot.SelectQuickSave(screenshotOverlay))
}

// CaptureScroll 触发一次「滚动长截图」（Ctrl+Alt+J）：框选要拼接的区域后按
// Enter，覆盖层自动模拟滚动、相邻帧去重拼接成一张长图；拼接完成后
// Enter 复制到剪贴板 / S 弹保存对话框 / Esc 放弃。
//
// 取消语义、阻塞特性与 CaptureSelection 一致。
func (a *AppService) CaptureScroll() *ApiResult {
	if screenshotOverlay == nil {
		return FailMsg("截图功能当前不可用")
	}
	a.ensureAnnotPrefs()
	return a.finishCapture(screenshot.SelectScroll(screenshotOverlay))
}

// CaptureRecord 触发一次「录屏 GIF」（Ctrl+Alt+Shift+R）：覆盖层里框选即录——拖完
// 框松开鼠标就开始抓帧，状态条显示时长，点击状态条 / 再按 Ctrl+Alt+Shift+R / Enter
// 停止并编码，Esc 放弃。成品 GIF 只能落文件（剪贴板装不下动图），停止后
// 弹保存对话框。上限 10fps、60s、输出宽 1440px（见 record_windows.go），
// 宽度放宽是为教程文字清晰（见 2026-12 清晰度修复）。
//
// 取消语义与 CaptureSelection 一致（返回 width/height 为 0）。
func (a *AppService) CaptureRecord() *ApiResult {
	if screenshotOverlay == nil {
		return FailMsg("截图功能当前不可用")
	}
	a.ensureAnnotPrefs()
	res, err := screenshot.SelectRecord(screenshotOverlay)
	if err != nil {
		return Fail(err)
	}
	if res.Action != screenshot.ActionSave || len(res.GIF) == 0 {
		return Ok(map[string]int{"width": 0, "height": 0})
	}
	path, saveErr := saveGifDialog(a.app, res.GIF)
	if saveErr != nil {
		return Fail(saveErr)
	}
	if path == "" {
		return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "path": ""})
	}
	logger.I("[screenshot] GIF 录屏已保存 %dx%d → %s", res.Rect.W, res.Rect.H, path)
	return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "path": path})
}

// CaptureRecordMp4 触发一次「录屏 MP4」（Ctrl+Alt+Shift+M）：交互与 GIF 录屏完全
// 相同（框选即录、状态条停止），编码走 Windows Media Foundation 的 H.264
// 编码器，百万色、体积约为同内容 GIF 的十分之一，教程分享用。成品先落在
// 临时文件里，停止后弹保存对话框，确认时移动到目标位置。
//
// 取消语义与 CaptureSelection 一致（返回 width/height 为 0）。
func (a *AppService) CaptureRecordMp4() *ApiResult {
	if screenshotOverlay == nil {
		return FailMsg("截图功能当前不可用")
	}
	a.ensureAnnotPrefs()
	res, err := screenshot.SelectRecordMp4(screenshotOverlay)
	if err != nil {
		return Fail(err)
	}
	if res.Action != screenshot.ActionSave || res.File == "" {
		// 覆盖层取消路径已删临时文件；这里只处理意外残留。
		if res.File != "" {
			os.Remove(res.File)
		}
		return Ok(map[string]int{"width": 0, "height": 0})
	}
	path, saveErr := saveMp4Dialog(a.app, res.File)
	if saveErr != nil {
		os.Remove(res.File)
		return Fail(saveErr)
	}
	if path == "" {
		os.Remove(res.File) // 用户取消保存：临时文件不留
		return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "path": ""})
	}
	logger.I("[screenshot] MP4 录屏已保存 %dx%d → %s", res.Rect.W, res.Rect.H, path)
	return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "path": path})
}

// finishCapture 是两种截图入口共用的收尾：按用户在工具条上选的动作
// 复制 / 保存 / 贴图。拆出来是为了避免「全屏截图」把这段再抄一遍——
// 抄过去之后，保存对话框的行为迟早会只在一处被修，另一处静默落后。
func (a *AppService) finishCapture(res screenshot.Result, err error) *ApiResult {
	// 收尾无论哪条路径，Bitmap 都不会被接管（ActionSave 走 ToNRGBA 拷贝、
	// ActionPin 走 PinImage 拷贝、复制路径只读 Pix），所以这里统一释放背后的
	// GDI DIB section 内存（4K 下约 33MB）。Close 对普通 Bitmap（release 为 nil）
	// 是空操作，release 非 nil 时才真正 DeleteObject，绝对安全。
	defer res.Bitmap.Close()
	if err != nil {
		return Fail(err)
	}
	if res.Empty() {
		return Ok(map[string]int{"width": 0, "height": 0})
	}

	switch res.Action {
	case screenshot.ActionSave:
		path, saveErr := saveImageDialog(a.app, res.Bitmap.ToNRGBA())
		if saveErr != nil {
			return Fail(saveErr)
		}
		if path == "" {
			// 保存对话框被取消：当作没发生，不算失败。
			return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "path": ""})
		}
		return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "path": path})

	case screenshot.ActionPin:
		// 钉回原位置：用户看到的图和它原来在屏幕上的位置一致。
		// 贴图不进剪贴板——它是「留在屏幕上对照」的用途，与复制是两条路。
		if !screenshot.PinImage(res.Bitmap, res.Rect.X, res.Rect.Y) {
			return FailMsg("贴图失败")
		}
		logger.I("[screenshot] 已贴图 %dx%d @ (%d,%d)",
			res.Rect.W, res.Rect.H, res.Rect.X, res.Rect.Y)
		return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "pinned": true})

	case screenshot.ActionQuickSave:
		path, saveErr := a.quickSaveImage(res.Bitmap.ToNRGBA())
		if saveErr != nil {
			return Fail(saveErr)
		}
		logger.I("[screenshot] 快速保存 %dx%d → %s", res.Rect.W, res.Rect.H, path)
		return Ok(map[string]any{"width": res.Rect.W, "height": res.Rect.H, "path": path, "quick": true})
	}

	// 复制走 CF_DIB 直通：Bitmap 本来就是 top-down BGRA，不必先转 image.NRGBA
	// （逐像素倒通道，1080p 实测 13ms）再被剪贴板路径翻回 BGRA。
	if err := platform.SetClipboardDIBData(res.Bitmap.Pix, res.Bitmap.W, res.Bitmap.H); err != nil {
		return Fail(err)
	}
	logger.I("[screenshot] 已复制 %dx%d 区域到剪贴板", res.Rect.W, res.Rect.H)
	return Ok(map[string]int{"width": res.Rect.W, "height": res.Rect.H})
}

// saveImageDialog 弹原生保存对话框，按扩展名写 PNG 或 JPEG。
//
// JPEG 用固定质量 90：长截图 / 4K 全屏下体积约为 PNG 的 1/5～1/10，
// 90 档肉眼基本无差别；要无损就存 PNG。WebP 需要引 cgo 依赖（纯 Go 没有
// 成熟的 WebP 编码器），本轮不做。返回保存的完整路径；用户取消返回空串。
func saveImageDialog(app *application.App, img image.Image) (string, error) {
	if app == nil {
		return "", errors.New("应用未初始化")
	}

	name := "screenshot-" + time.Now().Format("20060102-150405") + ".png"
	path, err := app.Dialog.SaveFile().
		SetMessage("保存截图").
		SetFilename(name).
		AddFilter("PNG 图片", "*.png").
		AddFilter("JPEG 图片", "*.jpg;*.jpeg").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", nil // 用户取消（部分平台取消返回 error 而非空串）
	}

	// 编码器跟着实际扩展名走：对话框不保证按所选过滤器改扩展名，
	// 想存 JPEG 就在文件名里带 .jpg（或选中 JPEG 过滤器后自己补扩展名）。
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		f, ferr := os.Create(path)
		if ferr != nil {
			return "", ferr
		}
		jerr := jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
		cerr := f.Close()
		if jerr != nil {
			return "", jerr
		}
		if cerr != nil {
			return "", cerr
		}
	default:
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			return "", err
		}
	}
	logger.I("[screenshot] 已保存到 %s", path)
	return path, nil
}

// saveGifDialog 弹原生保存对话框保存 GIF 录屏成品。与 saveImageDialog
// 分开：GIF 数据已经编好（编码在 internal/screenshot 的录制收尾里），
// 这里只负责挑路径落盘，不再二次编码。用户取消返回空串。
func saveGifDialog(app *application.App, data []byte) (string, error) {
	if app == nil {
		return "", errors.New("应用未初始化")
	}
	name := "screengif-" + time.Now().Format("20060102-150405") + ".gif"
	path, err := app.Dialog.SaveFile().
		SetMessage("保存 GIF 录屏").
		SetFilename(name).
		AddFilter("GIF 动图", "*.gif").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", nil // 用户取消（部分平台取消返回 error 而非空串）
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// saveMp4Dialog 弹原生保存对话框保存 MP4 录屏成品。与 GIF 不同，MP4 在录制
// 收尾时已经 Finalize 成完整文件（临时目录），这里只负责挑目标路径并移动
// 过去——不读进内存（几十 MB 的视频没必要），同盘 rename 是零拷贝；跨盘
// （如临时目录在 C: 而保存到 D:）时回退到复制。用户取消返回空串。
func saveMp4Dialog(app *application.App, tmpPath string) (string, error) {
	if app == nil {
		return "", errors.New("应用未初始化")
	}
	name := "screenmp4-" + time.Now().Format("20060102-150405") + ".mp4"
	path, err := app.Dialog.SaveFile().
		SetMessage("保存 MP4 录屏").
		SetFilename(name).
		AddFilter("MP4 视频", "*.mp4").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", nil // 用户取消（部分平台取消返回 error 而非空串）
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// 跨卷移动：rename 会失败（EXDEV），复制后删除源文件兜底。
		src, rerr := os.Open(tmpPath)
		if rerr != nil {
			return "", rerr
		}
		defer src.Close()
		dst, cerr := os.Create(path)
		if cerr != nil {
			return "", cerr
		}
		_, cerr = io.Copy(dst, src)
		if cl := dst.Close(); cerr == nil {
			cerr = cl
		}
		if cerr != nil {
			os.Remove(path)
			return "", cerr
		}
		os.Remove(tmpPath)
	}
	return path, nil
}

// quickSaveImage 不弹框，按设置目录 + 固定文件名格式直接落盘。
//
// 目录取自 ScreenshotSaveDirKey（public 设置，前端可配）；为空时用
// <数据目录>/screenshots。文件名沿用 saveImageDialog 的格式
// screenshot-YYYYMMDD-HHMMSS.png，撞名时加毫秒后缀，绝不覆盖已有文件——
// 快速保存常用于连拍，静默覆盖等于丢图。
func (a *AppService) quickSaveImage(img image.Image) (string, error) {
	dir := ""
	if a.DB != nil {
		if v, err := a.DB.GetSetting(ScreenshotSaveDirKey); err == nil {
			dir = strings.TrimSpace(v)
		}
	}
	if dir == "" {
		dir = filepath.Join(platform.DefaultDataDir(), "screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建截图目录失败: %w", err)
	}

	name := "screenshot-" + time.Now().Format("20060102-150405") + ".png"
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		// 同秒内连拍：加毫秒避免覆盖。毫秒仍撞（极端）就再加随机后缀。
		path = filepath.Join(dir, "screenshot-"+time.Now().Format("20060102-150405.000")+".png")
		if _, err := os.Stat(path); err == nil {
			var rnd [3]byte
			_, _ = rand.Read(rnd[:])
			path = filepath.Join(dir, fmt.Sprintf("screenshot-%s-%s.png",
				time.Now().Format("20060102-150405"), hex.EncodeToString(rnd[:])))
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return "", err
	}
	return path, nil
}
