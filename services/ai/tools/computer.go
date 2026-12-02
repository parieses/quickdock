package aitools

// 屏幕操作工具组（computer use）：截图 + 鼠标键盘控制，仅内置 AI。
//
// 归属：注册进 mcpsrv.Agent（外部 MCP 客户端不能点用户的屏幕）；域 computer
// 不在任何 agentRoleSpecs.categories 里，派活子 agent 天然拿不到——无人值守的
// 子 agent 操作用户桌面是不可接受的边界。
//
// 安全模型：
//   - screen_capture / window_list 只读（LevelRead），随时可用；
//   - computer_click / type / key / scroll 是 LevelWrite + 审批卡（RiskNote 写明
//     「会真实操作用户的屏幕」）；GrantKey 固定为 "computer:control"，用户点一次
//     「本次会话允许」后本会话内不再逐次弹卡——粒度是「整个屏幕控制」，
//     不是单次坐标；
//   - Ready 判 Windows：非 Windows 下 6 个工具全部不进装配。
//
// 坐标约定：模型给的是「截图坐标」（以 screen_capture 返回的 image_width /
// image_height 为基准），宿主按最近一次截图的 origin/尺寸换算回屏幕物理像素
// （见 screenBasis）。换算基准存内存——模型换基准必须重新截图，否则报错。
//
// 平台差异：进程名查询需要 Win32（见 computer_windows.go）；其余全部走
// screenshot / winmgr / platform 的跨平台 API（unix 下返回不支持错误，
// Ready 门保证不会真的调到）。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	mcpsrv "quickdock/internal/mcp"
	"quickdock/internal/platform"
	"quickdock/internal/screenshot"
	"quickdock/internal/winmgr"
)

// 截图与会话图片同目录（<数据目录>/ai/images，见 platform.AIImageDir）：
// 历史消息里的截图走前端现成的 AILoadImage 懒加载（loadAIImageDataURL 的
// 防逃逸校验只认 ai/images 前缀，截图放别处历史回放就读不到了）。

// shotFilePrefix 截图文件名前缀：滚动清理只动这类文件，绝不碰用户上传的图片。
const shotFilePrefix = "shot-"

// 截图滚动清理：最多保留 shotKeepCount 张，超过 shotMaxAge 的清掉。
// AI 一天截几十张很正常，不清理迟早堆成垃圾山。
//
// 上限必须远大于「一次长任务会截的张数」：清理只按数量/时间删，不看这张图
// 是否还被历史消息引用。以前是 50，104 轮的长任务截过 50 张后就会把最早的
// 那张清走，而历史里的 image_ref 还在——之后每轮重放都读失败、降级成文字，
// 表现为「AI 看不到任何截图」，且界面上没有任何提示。500 张 ≈ 50MB，
// 足够覆盖单日长任务，又不会让目录无限增长。
const (
	shotKeepCount = 500
	shotMaxAge    = 24 * time.Hour
)

// computerMaxTypeRunes 单次 computer_type 的文本上限。
// 按 8ms/字符的节流，4000 字 ≈ 32 秒的连续注入——再长就该拆多次调用，
// 也避免模型一次甩一篇文档进来把用户的输入框灌爆。
const computerMaxTypeRunes = 4000

// computerGrantKey 审批「记住」的固定 key：整个屏幕控制一个粒度。
func computerGrantKey(map[string]any) (string, bool) { return "computer:control", true }

// screenBasis 最近一次 screen_capture 的坐标基准。
//
// 为什么存内存而不是让模型传 origin：截图结果里有 origin/width/height，
// 但让模型把它们抄进 click 参数只会制造新的抄错机会；宿主记住上次截图，
// click 只按 image_width/image_height 校验基准是否还新鲜。
// 全局单例（跨会话共享）：基准是「最近一次截图」的语义，本来就是全局的。
type screenBasis struct {
	mu     sync.Mutex
	origin screenshot.Rect // 截图左上角在虚拟桌面的坐标 + 原始宽高
	imgW   int             // 给模型看的缩放尺寸（模型的坐标基准）
	imgH   int
	target string // screen 或 window:<标题>，报错时帮模型分辨
}

var shotBasis screenBasis

func (b *screenBasis) remember(m screenshot.CaptureMeta, target string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.origin = m.Rect
	b.imgW, b.imgH = m.ImgW, m.ImgH
	b.target = target
}

// snapshot 取基准快照；没有可用基准时 ok=false。
func (b *screenBasis) snapshot() (origin screenshot.Rect, imgW, imgH int, target string, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.imgW <= 0 || b.imgH <= 0 {
		return screenshot.Rect{}, 0, 0, "", false
	}
	return b.origin, b.imgW, b.imgH, b.target, true
}

// toScreen 把截图坐标换算成屏幕物理坐标，并夹回截图矩形内——
// 模型给的坐标偶尔会稍微越界，放任出去可能点到另一个显示器上。
func (b *screenBasis) toScreen(x, y int) (int, int) {
	origin, imgW, imgH, _, _ := b.snapshot()
	sx := origin.X + x*origin.W/imgW
	sy := origin.Y + y*origin.H/imgH
	if sx < origin.X {
		sx = origin.X
	}
	if sy < origin.Y {
		sy = origin.Y
	}
	if sx >= origin.X+origin.W {
		sx = origin.X + origin.W - 1
	}
	if sy >= origin.Y+origin.H {
		sy = origin.Y + origin.H - 1
	}
	return sx, sy
}

// basisForArgs 校验「模型的坐标基准」与最近一次截图一致，返回可用基准。
func basisForArgs(args map[string]any) (*screenBasis, error) {
	origin, imgW, imgH, target, ok := shotBasis.snapshot()
	if !ok {
		return nil, fmt.Errorf("还没有坐标基准：先调 screen_capture 截图，再按返回的 image_width/image_height 给坐标")
	}
	iw := mcpsrv.ArgInt(args, "image_width", 0)
	ih := mcpsrv.ArgInt(args, "image_height", 0)
	if iw > 0 && ih > 0 && (iw != imgW || ih != imgH) {
		return nil, fmt.Errorf("坐标基准与最近一次截图不符（基准是 target=%s 的 image_width=%d/image_height=%d）；"+
			"屏幕可能已经变过，请重新 screen_capture 后再操作", target, imgW, imgH)
	}
	_ = origin
	return &screenBasis{origin: origin, imgW: imgW, imgH: imgH, target: target}, nil
}

// requireInt 取必填整数参数，缺失/非法时报带参数名的错误。
func requireInt(args map[string]any, key string) (int, error) {
	switch v := args[key].(type) {
	case float64:
		return int(v), nil
	case int:
		return v, nil
	}
	return 0, fmt.Errorf("缺少必填参数 %s（整数）", key)
}

// requireString 取必填字符串参数。
func requireString(args map[string]any, key string) (string, error) {
	s := strings.TrimSpace(mcpsrv.Arg(args, key))
	if s == "" {
		return "", fmt.Errorf("缺少必填参数 %s", key)
	}
	return s, nil
}

func registerComputer(_ Deps) {
	r := registrar{domain: mcpsrv.CategoryComputer}
	ready := func() bool { return runtime.GOOS == "windows" }
	notReady := func() string { return "仅 Windows 支持屏幕操作" }
	str := mcpsrv.Str
	intp := mcpsrv.Int
	anyType := mcpsrv.Any

	// —— 只读两个 ——
	r.addCtx(computerScreenCapture, mcpsrv.LevelRead, "screen_capture",
		"截取当前屏幕或某个窗口，返回截图与坐标基准。执行任何 computer_click / computer_type / "+
			"computer_key / computer_scroll 之前必须先调它确认坐标。坐标按返回的 image_width / image_height 给"+
			"（即你看到的截图的像素坐标），宿主负责换算回屏幕真实坐标。window 与 region 不能同时给；"+
			"都不给时截整个虚拟桌面。"+
			"要操作网页里的按钮/输入框，优先用 browser_dom（按 CSS 选择器，不用截图坐标）；"+
			"这组只用于原生对话框和非网页界面",
		nil, map[string]any{
			"window":    str(`可选。截某个窗口："foreground" = 当前前台窗口（不含 QuickDock 自身）；或窗口标题的子串（先 window_list 看有哪些窗口）。窗口被遮挡时也能截到完整内容`),
			"region":    anyType("可选。只截一块区域 {x,y,width,height}（虚拟桌面物理像素）。与 window 互斥"),
			"max_width": intp("可选。给模型看的截图缩到多宽，默认 1280"),
		},
		withReady(ready), withNotReadyNote(notReady))

	r.addCtx(computerWindowList, mcpsrv.LevelRead, "window_list",
		"列出当前所有可见的顶层窗口（标题、进程名、位置大小、是否前台）。要用 screen_capture 截某个窗口、"+
			"或要操作某个应用前，先调它确认目标存在及标题写法",
		nil, map[string]any{},
		withReady(ready), withNotReadyNote(notReady))

	// —— 写类四个（审批 + GrantKey）——
	coordinateProps := func() map[string]any {
		return map[string]any{
			"image_width":  intp("你截图时的 image_width（必须与最近一次 screen_capture 返回值一致）"),
			"image_height": intp("你截图时的 image_height"),
		}
	}
	coordRisk := func(map[string]any) string {
		return "会真实移动用户的鼠标并在其屏幕上操作，影响当前前台应用。请确认目标位置来自最新的截图。"
	}

	r.addCtx(computerClick, mcpsrv.LevelWrite, "computer_click",
		"在屏幕上的指定位置点击鼠标。x/y 是截图坐标（以最近一次 screen_capture 的 image_width/image_height 为基准）。"+
			"点击前必须先截图确认位置；如果点击后界面没反应，先重新截图看状态，不要盲目连点。"+
			"网页元素请用 browser_dom 的 action=click，不需要截图也不受页面 CSP 影响",
		[]string{"x", "y"}, mergeProps(map[string]any{
			"x":      intp("点击位置 x（截图坐标）"),
			"y":      intp("点击位置 y（截图坐标）"),
			"button": str("left / right / middle，默认 left"),
		}, coordinateProps()),
		withReady(ready), withNotReadyNote(notReady),
		withGrantKey(computerGrantKey), withRiskNote(coordRisk),
		withArgBrief(func(args map[string]any) string {
			return fmt.Sprintf("(%s,%s) %s", mcpsrv.Arg(args, "x"), mcpsrv.Arg(args, "y"),
				orDefault(mcpsrv.Arg(args, "button"), "left"))
		}))

	r.addCtx(computerType, mcpsrv.LevelWrite, "computer_type",
		"向当前焦点位置输入文本（Unicode 注入，中文安全）。输入前先点击目标输入框获得焦点；"+
			"换行会按回车。单次上限 4000 字，更长的文本分多次输入",
		[]string{"text"}, map[string]any{
			"text": str("要输入的文本"),
		},
		withReady(ready), withNotReadyNote(notReady),
		withGrantKey(computerGrantKey), withRiskNote(coordRisk),
		withArgBrief(func(args map[string]any) string {
			return loggerTruncForComputer(mcpsrv.Arg(args, "text"), 40)
		}))

	r.addCtx(computerKey, mcpsrv.LevelWrite, "computer_key",
		"按一组键（如 [\"ctrl\",\"c\"]）。至多一个非修饰键，其余为修饰键。"+
			"支持：字母、数字、f1-f24、enter/esc/tab/space/backspace/delete/home/end/pageup/pagedown/方向键，"+
			"修饰键 ctrl/shift/alt/win。需要连按（如输入密码）请拆成多次调用",
		[]string{"keys"}, map[string]any{
			"keys": mcpsrv.StrArr("键名数组，如 [\"ctrl\",\"shift\",\"esc\"]"),
		},
		withReady(ready), withNotReadyNote(notReady),
		withGrantKey(computerGrantKey), withRiskNote(coordRisk),
		withArgBrief(func(args map[string]any) string {
			return strings.Join(argStrings(args, "keys"), "+")
		}))

	r.addCtx(computerScroll, mcpsrv.LevelWrite, "computer_scroll",
		"在屏幕上的指定位置滚动滚轮。x/y 是截图坐标（以最近一次 screen_capture 为基准），"+
			"direction 取 up/down，amount 是格数（默认 3）",
		[]string{"x", "y"}, mergeProps(map[string]any{
			"x":         intp("滚动位置 x（截图坐标）"),
			"y":         intp("滚动位置 y（截图坐标）"),
			"direction": str("up / down，默认 down"),
			"amount":    intp("格数，默认 3，上限 10"),
		}, coordinateProps()),
		withReady(ready), withNotReadyNote(notReady),
		withGrantKey(computerGrantKey), withRiskNote(coordRisk),
		withArgBrief(func(args map[string]any) string {
			dir := orDefault(mcpsrv.Arg(args, "direction"), "down")
			amount := mcpsrv.ArgInt(args, "amount", 3)
			return fmt.Sprintf("%s×%d @ (%s,%s)", dir, amount, mcpsrv.Arg(args, "x"), mcpsrv.Arg(args, "y"))
		}))
}

// computerScreenCapture 截屏 / 截窗口 → PNG 落盘 → 返回元数据 + _image_ref。
func computerScreenCapture(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	maxW := mcpsrv.ArgInt(args, "max_width", 1280)
	if maxW <= 0 || maxW > 2560 {
		maxW = 1280
	}
	window := strings.TrimSpace(mcpsrv.Arg(args, "window"))

	var pngBytes []byte
	var meta screenshot.CaptureMeta
	var target string
	var err error

	if window != "" {
		if args["region"] != nil {
			return nil, fmt.Errorf("window 与 region 不能同时给")
		}
		var hwnd uintptr
		var title string
		hwnd, title, err = matchWindow(window)
		if err != nil {
			return nil, err
		}
		pngBytes, meta, err = screenshot.CaptureWindowPNG(hwnd, maxW)
		target = "window:" + title
	} else {
		r, rerr := regionFromArgs(args)
		if rerr != nil {
			return nil, rerr
		}
		pngBytes, meta, err = screenshot.CaptureScreen(r, maxW)
		target = "screen"
	}
	if err != nil {
		return nil, err
	}

	rel, err := saveShotPNG(pngBytes)
	if err != nil {
		return nil, err
	}
	// 滚动清理放后台：MoveToTrash 可能上百毫秒，别让它拖慢截图响应。
	go cleanupOldShots()

	shotBasis.remember(meta, target)
	return map[string]any{
		"path":         rel,
		"width":        meta.W,
		"height":       meta.H,
		"image_width":  meta.ImgW,
		"image_height": meta.ImgH,
		"origin":       map[string]int{"x": meta.Rect.X, "y": meta.Rect.Y},
		"target":       target,
		"_image_ref":   rel,
	}, nil
}

// computerWindowList 枚举可见顶层窗口。
func computerWindowList(ctx context.Context, _ Deps, _ map[string]any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wins, err := winmgr.EnumWindows()
	if err != nil {
		return nil, err
	}
	fg, _ := winmgr.ForegroundWindow()
	out := make([]map[string]any, 0, len(wins))
	for _, w := range wins {
		out = append(out, map[string]any{
			"title":      w.Title,
			"process":    windowProcessName(w.HWND),
			"rect":       map[string]int{"x": w.Rect.X, "y": w.Rect.Y, "w": w.Rect.Width, "h": w.Rect.Height},
			"foreground": w.HWND == fg,
		})
	}
	return map[string]any{"count": len(out), "windows": out}, nil
}

// computerClick 点击。
func computerClick(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	if _, err := basisForArgs(args); err != nil {
		return nil, err
	}
	x, err := requireInt(args, "x")
	if err != nil {
		return nil, err
	}
	y, err := requireInt(args, "y")
	if err != nil {
		return nil, err
	}
	sx, sy := shotBasis.toScreen(x, y)
	button := strings.ToLower(strings.TrimSpace(mcpsrv.Arg(args, "button")))
	if err := platform.Click(ctx, sx, sy, button); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":     true,
		"screen": map[string]int{"x": sx, "y": sy},
		"button": orDefault(button, "left"),
	}, nil
}

// computerType 文本输入。
func computerType(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	text, err := requireString(args, "text")
	if err != nil {
		return nil, err
	}
	runes := []rune(text)
	if len(runes) > computerMaxTypeRunes {
		return nil, fmt.Errorf("单次最多输入 %d 字（收到 %d），请分多次", computerMaxTypeRunes, len(runes))
	}
	if err := platform.TypeText(ctx, text); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "typed": len(runes)}, nil
}

// computerKey 组合键。
func computerKey(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	keys := argStrings(args, "keys")
	if len(keys) == 0 {
		return nil, fmt.Errorf("缺少必填参数 keys（键名数组）")
	}
	if err := platform.KeyPress(ctx, keys); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "keys": keys}, nil
}

// computerScroll 滚轮。
func computerScroll(ctx context.Context, _ Deps, args map[string]any) (any, error) {
	if _, err := basisForArgs(args); err != nil {
		return nil, err
	}
	x, err := requireInt(args, "x")
	if err != nil {
		return nil, err
	}
	y, err := requireInt(args, "y")
	if err != nil {
		return nil, err
	}
	sx, sy := shotBasis.toScreen(x, y)
	direction := strings.ToLower(strings.TrimSpace(mcpsrv.Arg(args, "direction")))
	amount := mcpsrv.ArgInt(args, "amount", 3)
	if err := platform.Scroll(ctx, sx, sy, direction, amount); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":        true,
		"screen":    map[string]int{"x": sx, "y": sy},
		"direction": orDefault(direction, "down"),
		"amount":    amount,
	}, nil
}

// matchWindow 把 window 参数解析成 hwnd：foreground 或标题子串（唯一命中，
// 多个命中先试精确匹配，仍不唯一就列出候选让模型用完整标题重试）。
func matchWindow(w string) (uintptr, string, error) {
	if strings.EqualFold(w, "foreground") {
		info, err := winmgr.ForegroundInfo()
		if err != nil {
			return 0, "", fmt.Errorf("取前台窗口失败：%v", err)
		}
		return info.HWND, info.Title, nil
	}
	wins, err := winmgr.EnumWindows()
	if err != nil {
		return 0, "", err
	}
	lower := strings.ToLower(w)
	var matches []winmgr.WindowInfo
	for _, wi := range wins {
		if strings.Contains(strings.ToLower(wi.Title), lower) {
			matches = append(matches, wi)
		}
	}
	switch len(matches) {
	case 0:
		return 0, "", fmt.Errorf("没有找到标题包含 %q 的窗口；先调 window_list 看看有哪些窗口", w)
	case 1:
		return matches[0].HWND, matches[0].Title, nil
	}
	// 精确匹配（忽略大小写）优先：模型常会直接给完整标题。
	for _, m := range matches {
		if strings.EqualFold(m.Title, w) {
			return m.HWND, m.Title, nil
		}
	}
	titles := make([]string, 0, len(matches))
	for i, m := range matches {
		if i == 5 {
			titles = append(titles, fmt.Sprintf("…（共 %d 个）", len(matches)))
			break
		}
		titles = append(titles, m.Title)
	}
	return 0, "", fmt.Errorf("标题包含 %q 的窗口有 %d 个，请用完整标题重试：\n%s", w, len(matches), strings.Join(titles, "\n"))
}

// regionFromArgs 解析可选的 region 参数；缺省返回零矩形（= 整个虚拟桌面）。
func regionFromArgs(args map[string]any) (screenshot.Rect, error) {
	raw, ok := args["region"].(map[string]any)
	if !ok || len(raw) == 0 {
		return screenshot.Rect{}, nil
	}
	intOf := func(k string) int {
		switch v := raw[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		}
		return 0
	}
	r := screenshot.Rect{X: intOf("x"), Y: intOf("y"), W: intOf("width"), H: intOf("height")}
	if r.W <= 0 || r.H <= 0 {
		return screenshot.Rect{}, fmt.Errorf("region 的 width/height 必须为正（收到 %dx%d）", r.W, r.H)
	}
	return r, nil
}

// saveShotPNG 截图落盘到 ai/images/shot-*.png，返回相对数据目录的路径。
//
// 不复用 services/ai 的 saveAIImageBytes：那边用 uuid 文件名，无法按前缀圈出
// 「AI 自己的截图」做滚动清理；用户上传的图也在同一目录，绝不能一起清。
func saveShotPNG(png []byte) (string, error) {
	dir := platform.AIImageDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建截图目录失败: %w", err)
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	// 时间戳 + 随机后缀：纳秒在 Windows 上精度不足会撞名（仓库已知坑），
	// 4 字节随机数补足唯一性。
	name := fmt.Sprintf("%s%s-%s.png", shotFilePrefix, time.Now().Format("20060102-150405"), hex.EncodeToString(rnd[:]))
	if err := os.WriteFile(filepath.Join(dir, name), png, 0o644); err != nil {
		return "", fmt.Errorf("写入截图失败: %w", err)
	}
	return filepath.Join(platform.AIImageRelDir(), name), nil
}

// cleanupOldShots 滚动清理 AI 截图：只动 shot- 前缀，超 24h 或超出保留张数的
// 进回收站（仓库硬约束：删文件不走 os.Remove）。
func cleanupOldShots() {
	dir := platform.AIImageDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type shot struct {
		name string
		mod  time.Time
	}
	var shots []shot
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), shotFilePrefix) || !strings.HasSuffix(e.Name(), ".png") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		shots = append(shots, shot{e.Name(), info.ModTime()})
	}
	// 新的在前：前 shotKeepCount 张里没过期的不动，其余（过期或超量）清掉。
	sort.Slice(shots, func(i, j int) bool { return shots[i].mod.After(shots[j].mod) })
	for i, s := range shots {
		stale := time.Since(s.mod) > shotMaxAge
		over := i >= shotKeepCount
		if !stale && !over {
			continue
		}
		_ = platform.MoveToTrash(filepath.Join(dir, s.name))
	}
}

// argStrings 取字符串数组参数（keys）。
func argStrings(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// mergeProps 合并两组 schema 属性（click/scroll 的坐标参数共用一份基准定义）。
func mergeProps(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// loggerTruncForComputer 审批卡参数摘要的截断（本包不引 logger，避免依赖面扩大）。
func loggerTruncForComputer(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
