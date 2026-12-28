package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	fluidwindow "github.com/wailsapp/wails/v3/pkg/fluidui/window"

	"quickdock/internal/platform"
	"quickdock/internal/winmgr"
)

// winmgr_fluid.go：窗口管理浮层（Ctrl+Alt+W）FluidUI 一比一试水。
// 对照 frontend/src/components/WindowManager.vue 复刻：顶栏目标窗口 + 提示行 +
// 按目标屏宽高比绘制的 9 种模板缩略图，点格子 = 目标窗口进该格，其余自动填充。
// 本窗口全 Go 侧闭环，不依赖 Wails runtime / bindings。

type winmgrFluidCell struct {
	col, row, spanC, spanR int
}

type winmgrFluidTpl struct {
	id    string // 绑定记忆的稳定键，不随界面语言变化
	name  string
	cells []winmgrFluidCell
}

// 格子右键绑定与唤起目标均按窗口标题记忆（HWND 重启后失效，标题在会话间稳定）。
const (
	winmgrFluidBindKey        = "winmgr/bindings-by-app"
	winmgrFluidTargetKey      = "winmgr/last-target"
	winmgrFluidNone           = "__none__" // 显式清除第 1 格默认预填
	winmgrFluidRestoreDefault = "__restore_default__"
	winmgrFluidPickerID       = "winmgr-picker"
	winmgrFluidCmdID          = "winmgr-picker-cmd"
)

type winmgrFluidBindings map[string]map[string]string      // tplID -> cellIndex -> windowTitle
type winmgrFluidAppBindings map[string]winmgrFluidBindings // 应用 exe（或标题）-> 该应用的格子绑定

// fluidAppKey 用 exe 路径作为应用分组键：同一应用切换文件标题时绑定不丢。
func fluidAppKey(hwnd uintptr, title string) string {
	if exe := winmgr.WindowExecutablePath(hwnd); exe != "" {
		return exe
	}
	return title
}

func loadWinmgrFluidAppBindings() winmgrFluidAppBindings {
	if winPosKV == nil {
		return winmgrFluidAppBindings{}
	}
	raw, _ := winPosKV.Get(winmgrFluidBindKey).(string)
	if raw == "" {
		return winmgrFluidAppBindings{}
	}
	var m winmgrFluidAppBindings
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return winmgrFluidAppBindings{}
	}
	return m
}

func saveWinmgrFluidAppBindings(m winmgrFluidAppBindings) {
	if winPosKV == nil {
		return
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return
	}
	_ = winPosKV.Set(winmgrFluidBindKey, string(raw))
}

func loadWinmgrFluidLastTarget() string {
	if winPosKV == nil {
		return ""
	}
	s, _ := winPosKV.Get(winmgrFluidTargetKey).(string)
	return s
}

func saveWinmgrFluidLastTarget(title string) {
	if winPosKV == nil || title == "" {
		return
	}
	_ = winPosKV.Set(winmgrFluidTargetKey, title)
}

func fluidShortTitle(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// fluidIconCache 按 exe 路径缓存解码后的图标，避免每次右键重复解码。
var fluidIconCache = map[string]*fluidui.Bitmap{}

// titleHWND 当前可见窗口标题→句柄，供格子自绘与图标选择器复用。
var titleHWND = map[string]uintptr{}

func refreshTitleHWND() {
	wins, err := winmgr.EnumWindows()
	if err != nil {
		return
	}
	titleHWND = make(map[string]uintptr, len(wins))
	for _, w := range wins {
		if _, exists := titleHWND[w.Title]; !exists {
			titleHWND[w.Title] = w.HWND
		}
	}
}

func fluidWindowIcon(hwnd uintptr) *fluidui.Bitmap {
	exe := winmgr.WindowExecutablePath(hwnd)
	if exe == "" {
		return nil
	}
	if bmp, ok := fluidIconCache[exe]; ok {
		return bmp
	}
	dataURL := platform.ExtractIconBase64(exe)
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		return nil
	}
	bmp, err := fluidui.DecodeBitmap(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	fluidIconCache[exe] = bmp
	return bmp
}

// effectiveBindings 计算模板实际生效的窗口绑定：
// 第 1 格默认预填当前唤起目标；若显式绑定了其它窗口或把唤起目标挪到后面格子，则不预填。
func effectiveBindings(bindings winmgrFluidBindings, tplID, targetTitle string) map[int]string {
	out := map[int]string{}
	for k, v := range bindings[tplID] {
		i, err := strconv.Atoi(k)
		if err != nil {
			continue
		}
		if v != winmgrFluidNone {
			out[i] = v
		}
	}
	if _, has0 := bindings[tplID]["0"]; !has0 && targetTitle != "" {
		moved := false
		for i, v := range out {
			if i != 0 && v == targetTitle {
				moved = true
				break
			}
		}
		if !moved {
			out[0] = targetTitle
		}
	}
	return out
}

// winmgrFluidHasBindings 判断模板是否存在「显式窗口绑定」。
// effectiveBindings 会默认预填第 1 格，所以不能用它的长度判断有没有绑定；
// 仅 __none__ 哨兵不算绑定。
func winmgrFluidHasBindings(explicit map[string]string) bool {
	for k, v := range explicit {
		if k == "0" && v == winmgrFluidNone {
			continue
		}
		return true
	}
	return false
}

// assignFluidCellBinding 写入单格绑定（纯函数，便于单测）。
// title=="" 表示清除；winmgrFluidRestoreDefault 表示撤掉第 1 格的 __none__ 恢复默认；
// 其它值为窗口标题，同一窗口重复绑定时自动从旧格移走，避免一个窗口被排两次。
func assignFluidCellBinding(bindings winmgrFluidAppBindings, appKey, tplID string, ci int, title string) {
	b := bindings[appKey]
	if b == nil {
		b = winmgrFluidBindings{}
		bindings[appKey] = b
	}
	cells := b[tplID]
	if cells == nil {
		cells = map[string]string{}
		b[tplID] = cells
	}
	key := strconv.Itoa(ci)
	switch {
	case title == winmgrFluidRestoreDefault:
		delete(cells, "0")
	case title == "":
		if ci == 0 {
			cells[key] = winmgrFluidNone // 第 1 格显式留空，不回填唤起目标
		} else {
			delete(cells, key)
		}
	default:
		for k, v := range cells {
			if k != key && v == title {
				delete(cells, k)
			}
		}
		cells[key] = title
	}
	if len(cells) == 0 {
		delete(b, tplID)
	}
	if len(b) == 0 {
		delete(bindings, appKey)
	}
}

// 几何与前端 WindowManager.vue 的 9 种模板一一对应（6×6 网格：半屏=3、三等分=2）。
func (t winmgrFluidTpl) geometries() []winmgr.TilingCell {
	out := make([]winmgr.TilingCell, 0, len(t.cells))
	for _, c := range t.cells {
		out = append(out, winmgr.TilingCell{
			X: float64(c.col-1) / 6,
			Y: float64(c.row-1) / 6,
			W: float64(c.spanC) / 6,
			H: float64(c.spanR) / 6,
		})
	}
	return out
}

func winmgrFluidTemplates() []winmgrFluidTpl {
	grid9 := make([]winmgrFluidCell, 0, 9)
	for r := 0; r < 3; r++ {
		for c := 0; c < 3; c++ {
			grid9 = append(grid9, winmgrFluidCell{1 + c*2, 1 + r*2, 2, 2})
		}
	}
	return []winmgrFluidTpl{
		{"split-half", uiText("左右对半", "Split Left / Right"), []winmgrFluidCell{{1, 1, 3, 6}, {4, 1, 3, 6}}},
		{"main-left", uiText("左主右二", "Main Left"), []winmgrFluidCell{{1, 1, 3, 6}, {4, 1, 3, 3}, {4, 4, 3, 3}}},
		{"main-right", uiText("右主左二", "Main Right"), []winmgrFluidCell{{4, 1, 3, 6}, {1, 1, 3, 3}, {1, 4, 3, 3}}},
		{"main-top", uiText("上主下二", "Main Top"), []winmgrFluidCell{{1, 1, 6, 3}, {1, 4, 3, 3}, {4, 4, 3, 3}}},
		{"main-bottom", uiText("下主上二", "Main Bottom"), []winmgrFluidCell{{1, 4, 6, 3}, {1, 1, 3, 3}, {4, 1, 3, 3}}},
		{"quarters", uiText("四象限", "Four Quarters"), []winmgrFluidCell{{1, 1, 3, 3}, {4, 1, 3, 3}, {1, 4, 3, 3}, {4, 4, 3, 3}}},
		{"three-col", uiText("三列", "Three Columns"), []winmgrFluidCell{{1, 1, 2, 6}, {3, 1, 2, 6}, {5, 1, 2, 6}}},
		{"three-row", uiText("三行", "Three Rows"), []winmgrFluidCell{{1, 1, 6, 2}, {1, 3, 6, 2}, {1, 5, 6, 2}}},
		{"nine-grid", uiText("九宫格", "Nine Grid"), grid9},
	}
}

// winmgrFluidRefresh 由 tray.go 在每次唤起浮层后调用，语义等同于前端的 winmgr:shown。
var winmgrFluidRefresh func()

// initWinmgrFluidWindow 创建 FluidUI 版窗口管理浮窗，返回同类型 *WebviewWindow，
// 复用位置记忆、失焦隐藏、Alt+F4 钩子与 platform.ShowFloatingWindow 全部壳层逻辑。
func initWinmgrFluidWindow(app *application.App) *application.WebviewWindow {
	templates := winmgrFluidTemplates()
	const defaultHint = "第 1 格默认当前唤起应用；右键任意格子选择窗口，点卡片按绑定分屏"
	const defaultHintEN = "Cell 1 defaults to the current app; right-click any cell to choose a window, then click the card to apply"

	targetText := fluidui.NewProperty("")
	peersText := fluidui.NewProperty("")
	hintText := fluidui.NewProperty(uiText(defaultHint, defaultHintEN))
	warnHint := fluidui.NewProperty(false)
	okHint := fluidui.NewProperty(false)
	aspect := fluidui.NewProperty(16.0 / 9.0)
	bindings := loadWinmgrFluidAppBindings()
	menuTarget := ""
	menuWindows := []winmgr.WindowInfo{}
	var fluidTargetHWND uintptr
	var fluidTargetTitle, fluidTargetAppKey string
	var uiRef atomic.Pointer[fluidui.UI]
	var showGen atomic.Uint64 // 每次唤起自增，防止上一次排版的 700ms 延迟隐藏误关新浮层
	var pickerOpen atomic.Bool
	busy := false
	var hide func()

	showOK := func(msg string) {
		warnHint.Set(false)
		okHint.Set(true)
		hintText.Set(msg)
	}
	finishOK := func(msg string) {
		showOK(msg)
		gen := showGen.Load()
		time.AfterFunc(700*time.Millisecond, func() {
			if showGen.Load() == gen && windowFlags.Winmgr.Load() && hide != nil {
				hide()
			}
		})
	}
	failHint := func(msg string) {
		warnHint.Set(true)
		okHint.Set(false)
		hintText.Set(msg)
	}

	hintColor := func() fluidui.Element {
		return fluidui.Text("").BindText(hintText).FontSize(11).WithBeforeLayout(func(_ *fluidui.UI, w *fluidui.Widget) {
			switch {
			case warnHint.Get():
				w.Tone = fluidui.ToneWarning
			case okHint.Get():
				w.Tone = fluidui.ToneSuccess
			default:
				w.Tone = fluidui.ToneMuted
			}
		})
	}

	place := func(tpl winmgrFluidTpl, ci int) {
		if busy {
			return
		}
		busy = true
		defer func() { busy = false }()
		warnHint.Set(false)
		okHint.Set(false)
		hintText.Set("")

		// 没有任何显式窗口绑定时，走原版整块模板自动填充（目标进点中的格，其余按 Z 序补同屏窗口）；
		// 只要右键绑定过窗口，就只排绑定窗口，不再自动塞其它窗口。
		// 注意 effectiveBindings 会默认预填第 1 格，不能用 len(eff)>0 判断「是否有绑定」。
		explicit := bindings[fluidTargetAppKey][tpl.id]
		if winmgrFluidHasBindings(explicit) {
			eff := effectiveBindings(bindings[fluidTargetAppKey], tpl.id, fluidTargetTitle)
			wins, err := winmgr.EnumWindows()
			if err != nil {
				failHint(err.Error())
				return
			}
			byTitle := make(map[string]uintptr, len(wins))
			for _, w := range wins {
				if _, exists := byTitle[w.Title]; !exists {
					byTitle[w.Title] = w.HWND
				}
			}
			hwnds := make([]uintptr, len(tpl.cells))
			var missing []string
			for i := range tpl.cells {
				title := eff[i]
				if title == "" {
					continue
				}
				if h, ok := byTitle[title]; ok {
					hwnds[i] = h
				} else {
					missing = append(missing, fluidShortTitle(title, 20))
				}
			}
			res, err := winmgr.ApplyTilingToWindows(tpl.geometries(), hwnds, true)
			if err != nil || res.Applied == 0 {
				msg := uiText("绑定窗口未找到，请重新右键绑定", "Bound windows not found; right-click to rebind")
				if len(missing) > 0 {
					msg += " · " + fmt.Sprintf(uiText("未找到：%s", "Missing: %s"), strings.Join(missing, ", "))
				}
				failHint(msg)
				return
			}
			msg := fmt.Sprintf(uiText("已按绑定排版 %d 个窗口", "Tiled %d bound windows"), res.Applied)
			if len(missing) > 0 {
				msg += " · " + fmt.Sprintf(uiText("未找到：%s", "Missing: %s"), strings.Join(missing, ", "))
			}
			finishOK(msg)
			return
		}

		if fluidTargetHWND == 0 || !winmgr.WindowAlive(fluidTargetHWND) {
			failHint(uiText("未捕获到目标窗口：请先点一下要移动的窗口，再按热键", "No target window: click the window to move first, then press the hotkey"))
			return
		}
		res, err := winmgr.ApplyTiling(tpl.geometries(), ci, fluidTargetHWND, true)
		if err != nil || res.Applied == 0 {
			failHint(uiText("没有窗口被排版，请确认目标窗口仍显示在屏幕上", "No window was tiled; make sure the target window is visible"))
			return
		}
		finishOK(fmt.Sprintf(uiText("已排版 %d 个窗口", "Tiled %d windows"), res.Applied))
	}

	tracks := []fluidui.GridTrack{
		fluidui.FractionTrack(1), fluidui.FractionTrack(1), fluidui.FractionTrack(1),
		fluidui.FractionTrack(1), fluidui.FractionTrack(1), fluidui.FractionTrack(1),
	}
	thumbStyle := fluidui.GridStyle{Columns: tracks, Rows: tracks}

	// cellPropsByTpl 让玩家在浮层打开期间反复右键时，所有格子的标签一起刷新。
	cellPropsByTpl := map[string][]*fluidui.Property[string]{}

	setCell := func(tplID string, ci int, title string) {
		if fluidTargetAppKey == "" {
			failHint(uiText("未捕获到目标应用，请先在目标窗口上按热键", "No target app captured; press the hotkey while the target window is active"))
			return
		}
		assignFluidCellBinding(bindings, fluidTargetAppKey, tplID, ci, title)
		saveWinmgrFluidAppBindings(bindings)
		refreshTitleHWND()
		eff := effectiveBindings(bindings[fluidTargetAppKey], tplID, fluidTargetTitle)
		for i, p := range cellPropsByTpl[tplID] {
			if p == nil {
				continue
			}
			p.Set(eff[i])
		}
		switch {
		case title == winmgrFluidRestoreDefault:
			showOK(uiText("已恢复默认：第 1 格为当前应用", "Restored default: cell 1 is the current app"))
		case title == "":
			showOK(uiText("已清除格子绑定", "Cell binding cleared"))
		default:
			showOK(fmt.Sprintf(uiText("已绑定：%s（可继续右键其它格子，点卡片按绑定分屏）", "Bound: %s (right-click more cells, or click the card to apply)"), fluidShortTitle(title, 28)))
		}
	}

	// 右键菜单用 Command 浮层：SelectOption 仅支持 Lucide 图标，CommandItem.PaintIcon 可绘制真实应用图标。
	pickerCmd := fluidui.NewCommand(fluidui.CommandProps{
		Options: fluidui.CommandOptions{
			Placeholder: uiText("搜索窗口…", "Search windows..."),
			EmptyText:   uiText("没有可用窗口", "No windows"),
		},
		OnSelect: func(sel fluidui.CommandSelection) {
			pickerOpen.Store(false)
			if ui := uiRef.Load(); ui != nil {
				_ = ui.CloseOverlay(winmgrFluidPickerID)
			}
			tplID, ciStr, ok := strings.Cut(menuTarget, ":")
			if !ok {
				return
			}
			ci, err := strconv.Atoi(ciStr)
			if err != nil {
				return
			}
			title := ""
			switch sel.ID {
			case "default":
				title = winmgrFluidRestoreDefault
			case "clear":
			default:
				if i, e := strconv.Atoi(sel.ID); e == nil && i >= 0 && i < len(menuWindows) {
					title = menuWindows[i].Title
				}
			}
			setCell(tplID, ci, title)
		},
	}).ID(winmgrFluidCmdID).Grow(1)

	picker := fluidui.NewDialog(fluidui.DialogProps{
		Title: uiText("选择窗口", "Select window"),
	}, pickerCmd).ID(winmgrFluidPickerID)

	openPicker := func(tplID string, ci int) {
		ui := uiRef.Load()
		if ui == nil {
			return
		}
		menuTarget = tplID + ":" + strconv.Itoa(ci)
		wins, err := winmgr.EnumWindows()
		if err != nil {
			menuWindows = nil
		} else {
			menuWindows = wins
		}
		// 当前唤起应用置顶，便于「把第 1 格换到后面的格子」。
		if fluidTargetTitle != "" {
			for i := 1; i < len(menuWindows); i++ {
				if menuWindows[i].Title == fluidTargetTitle {
					cur := menuWindows[i]
					copy(menuWindows[1:i+1], menuWindows[:i])
					menuWindows[0] = cur
					break
				}
			}
		}
		eff := effectiveBindings(bindings[fluidTargetAppKey], tplID, fluidTargetTitle)
		items := make([]fluidui.CommandItem, 0, len(menuWindows)+2)
		if eff[ci] != "" {
			items = append(items, fluidui.CommandItem{
				ID: "clear", Text: uiText("清除绑定", "Clear binding"), Value: "clear",
			})
		}
		// 第 1 格被显式留空（__none__）时给一个回到默认值的出口，避免死胡同。
		if ci == 0 && bindings[fluidTargetAppKey][tplID]["0"] == winmgrFluidNone {
			items = append(items, fluidui.CommandItem{
				ID: "default", Text: uiText("恢复默认（当前应用）", "Restore default (current app)"), Value: "default",
			})
		}
		for i, w := range menuWindows {
			hwnd, idx := w.HWND, i
			items = append(items, fluidui.CommandItem{
				ID: strconv.Itoa(idx), Text: fluidShortTitle(w.Title, 40), Value: w.Title,
				PaintIcon: func(r *fluidui.Renderer, b fluidui.Rect) {
					if bmp := fluidWindowIcon(hwnd); bmp != nil {
						_ = r.DrawBitmap(b, bmp, fluidui.ImageContain, 2)
					}
				},
			})
		}
		_ = ui.SetCommandItems(winmgrFluidCmdID, items)
		_ = ui.SetCommandQuery(winmgrFluidCmdID, "")
		if err := ui.OpenOverlay(winmgrFluidPickerID); err == nil {
			pickerOpen.Store(true)
			// OptionsAt 随后会写入一个空 selectMenu，在 UI 线程清掉避免拦截后续点击。
			ui.Post(func() { ui.CloseSelect() })
		}
	}

	card := func(tpl winmgrFluidTpl) fluidui.Element {
		eff := effectiveBindings(bindings[fluidTargetAppKey], tpl.id, fluidTargetTitle)
		cellProps := make([]*fluidui.Property[string], len(tpl.cells))
		cellPropsByTpl[tpl.id] = cellProps
		cells := make([]fluidui.Element, 0, len(tpl.cells))
		for ci, c := range tpl.cells {
			cell := c
			idx := ci
			prop := fluidui.NewProperty(eff[idx])
			// 自绘 Widget.Paint 读 prop.Get()，不经过 BindText；需主动唤醒 GPU 窗口重绘。
			prop.Watch(func(string) {
				if ui := uiRef.Load(); ui != nil {
					_ = ui.Post(func() {})
				}
			})
			cellProps[ci] = prop
			// ContextMenuKind 自绘格子：左键排版、右键打开带真实应用图标的选择器。
			cm := fluidui.NewContextMenu(fluidui.ContextMenuProps{}).
				OnClick(func() { place(tpl, idx) })
			cm.Widget.Paint = func(r *fluidui.Renderer, b fluidui.Rect) {
				r.Fill(b, 2.5, r.Theme.Secondary)
				r.Border(b, 2.5, 1, r.Theme.Border)
				title := prop.Get()
				if title == "" || b.W < 24 || b.H < 12 {
					return
				}
				const iconSize, gap = 14.0, 4.0
				if h, ok := titleHWND[title]; ok {
					if bmp := fluidWindowIcon(h); bmp != nil {
						_ = r.DrawBitmap(fluidui.Rect{X: b.X + 4, Y: b.Y + (b.H-iconSize)/2, W: iconSize, H: iconSize}, bmp, fluidui.ImageContain, 2)
					}
				}
				tb := fluidui.Rect{X: b.X + 4 + iconSize + gap, Y: b.Y, W: b.W - 8 - iconSize - gap, H: b.H}
				if tb.W <= 0 {
					return
				}
				r.Text(tb, fluidShortTitle(title, 6), 10, 400, r.Theme.SecondaryForeground, true)
			}
			cm.Widget.OptionsAt = func(_, _ float64) []fluidui.SelectOption {
				openPicker(tpl.id, idx)
				return nil
			}
			cells = append(cells, cm.InGrid(fluidui.GridCell{
				Column: cell.col, Row: cell.row, ColumnSpan: cell.spanC, RowSpan: cell.spanR,
			}).Margin(1.6).Grow(1).Height(fluidui.Percent(100)))
		}
		thumb := fluidui.NewGrid(thumbStyle, cells...).Width(fluidui.Percent(100)).
			WithBeforeLayout(func(_ *fluidui.UI, w *fluidui.Widget) {
				if w.Flex != nil {
					a := aspect.Get()
					if a > 0 {
						w.Flex.AspectRatio = a
					}
				}
			})
		// 标题按钮 = 点卡片本身（主位第 1 格）。
		return fluidui.Card(thumb,
			fluidui.Button(tpl.name).Variant(fluidui.Ghost).Muted().FontSize(11).
				OnClick(func() { place(tpl, 0) }),
		).Padding(10).Gap(5)
	}

	tplCards := make([]fluidui.Element, 0, len(templates))
	for _, tpl := range templates {
		tplCards = append(tplCards, card(tpl))
	}

	content := fluidwindow.Content(func() fluidui.Element {
		bar := fluidui.FlexRow(
			fluidui.Text(uiText("窗口排版", "Window Tiling")).FontSize(14).Weight(600).NoShrink(),
			fluidui.Text("").BindText(targetText).FontSize(11).MaxWidth(fluidui.Px(360)).
				WithBeforeLayout(func(_ *fluidui.UI, w *fluidui.Widget) {
					if targetText.Get() == "" {
						w.Tone = fluidui.ToneWarning
					} else {
						w.Tone = fluidui.ToneInfo
					}
				}),
			fluidui.Text("").BindText(peersText).FontSize(11).Muted().Grow(1),
			fluidui.Button("×").Variant(fluidui.Ghost).FontSize(14).WithTooltip("Esc").OnClick(func() {
				if hide != nil {
					hide()
				}
			}),
		).Gap(10).Padding(9, 14).Align(fluidui.AlignCenter)

		grid := fluidui.NewGrid(fluidui.GridStyle{
			Columns: []fluidui.GridTrack{fluidui.FractionTrack(1), fluidui.FractionTrack(1), fluidui.FractionTrack(1)},
		}, tplCards...).Gap(10)

		return fluidui.FlexColumn(bar,
			fluidui.FlexColumn(hintColor(), grid).Padding(10, 16, 14).Gap(10).Grow(1),
			picker,
		).Fill().WithBeforeLayout(func(u *fluidui.UI, _ *fluidui.Widget) {
			uiRef.Store(u)
		})
	})

	opts := application.FluidUIWindowOptions{
		Title:            uiText("快启坞 - 窗口管理", "QuickDock - Window Manager"),
		Width:            winmgrWinWidth,
		Height:           winmgrWinHeight,
		Frameless:        true,
		AlwaysOnTop:      true,
		BackgroundColour: floatingWindowBackground(),
		Hidden:           true,
		Content:          content,
		KeyBindings: map[string]func(application.Window){
			"escape": func(_ application.Window) {
				// 选窗浮层打开时 Esc 只关浮层，不收起整个排版面板。
				if ui := uiRef.Load(); ui != nil && pickerOpen.Load() {
					ui.Post(func() {
						pickerOpen.Store(false)
						_ = ui.CloseOverlay(winmgrFluidPickerID)
						ui.CloseSelect()
					})
					return
				}
				if hide != nil {
					hide()
				}
			},
		},
	}
	opts.Windows.HiddenOnTaskbar = true
	if x, y, ok := loadWinPos(app, "winmgr", winmgrWinWidth, winmgrWinHeight); ok {
		opts.X, opts.Y = x, y
	}
	win := app.Window.NewFluidUIWindow(opts)
	logWindowCreated("floating", opts.Title)
	stripGhostCaptionButtons(win)
	keepBackdropOnShow(win)
	hide = hideFloatingWindow(win, "winmgr", &windowFlags.Winmgr)
	win.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		hide()
	})
	win.RegisterHook(events.Common.WindowClosing, hideOnCloseHook(hide))

	winmgrFluidRefresh = func() {
		svc := appSvc.Load()
		if svc == nil {
			return
		}
		showGen.Add(1)
		ui := uiRef.Load()
		if ui == nil {
			return
		}
		res := svc.GetTilingTarget()
		var info struct {
			HWND    uintptr `json:"HWND"`
			Title   string  `json:"Title"`
			ScreenW int     `json:"ScreenW"`
			ScreenH int     `json:"ScreenH"`
			Peers   int     `json:"Peers"`
		}
		if res.Code == 0 && res.Data != nil {
			if raw, err := json.Marshal(res.Data); err == nil {
				_ = json.Unmarshal(raw, &info)
			}
		}
		var targetHWND uintptr
		var targetTitle, targetAppKey string
		recalled := false
		if info.HWND != 0 && winmgr.WindowAlive(info.HWND) {
			targetHWND, targetTitle = info.HWND, info.Title
			saveWinmgrFluidLastTarget(info.Title)
		} else if last := loadWinmgrFluidLastTarget(); last != "" {
			// 当前前台没捕获到第三方窗口时，沿用上次唤起的目标应用（若仍开着）。
			if wins, err := winmgr.EnumWindows(); err == nil {
				for _, w := range wins {
					if w.Title == last {
						targetHWND, targetTitle, recalled = w.HWND, last, true
						if plan, err := winmgr.PlanTiling(w.HWND, true); err == nil {
							info.ScreenW, info.ScreenH, info.Peers = plan.ScreenW, plan.ScreenH, plan.Peers
						}
						break
					}
				}
			}
		}
		if targetHWND != 0 {
			targetAppKey = fluidAppKey(targetHWND, targetTitle)
		}

		// 全局热键回调跑在独立 goroutine，而 FluidUI 的控件树 / Paint / 交互回调跑在 UI 线程；
		// 所有共享状态（bindings、titleHWND、目标窗口与 Property）统一投递到 UI 线程更新，
		// 避免并发 map 读写崩溃，并触发自定义 Paint 格子重绘。
		ui.Post(func() {
			if pickerOpen.Swap(false) {
				_ = ui.CloseOverlay(winmgrFluidPickerID)
				ui.CloseSelect()
			}
			fluidTargetHWND, fluidTargetTitle, fluidTargetAppKey = targetHWND, targetTitle, targetAppKey
			warnHint.Set(false)
			okHint.Set(false)
			hintText.Set(uiText(defaultHint, defaultHintEN))
			if targetHWND == 0 {
				targetText.Set("")
				peersText.Set("")
				return
			}
			targetText.Set("● " + targetTitle)
			if recalled {
				hintText.Set(fmt.Sprintf(uiText("沿用上次目标：%s", "Recalled target: %s"), fluidShortTitle(targetTitle, 28)))
			}
			if info.Peers > 0 {
				peersText.Set(fmt.Sprintf(uiText("本屏另有 %d 个窗口会被一起排", "%d other windows on this screen will be tiled"), info.Peers))
			} else {
				peersText.Set("")
			}
			refreshTitleHWND()
			for tplID, props := range cellPropsByTpl {
				eff := effectiveBindings(bindings[targetAppKey], tplID, targetTitle)
				for i, p := range props {
					if p == nil {
						continue
					}
					p.Set(eff[i])
				}
			}
			if info.ScreenW > 0 && info.ScreenH > 0 {
				aspect.Set(float64(info.ScreenW) / float64(info.ScreenH))
			}
		})
	}
	return win
}
