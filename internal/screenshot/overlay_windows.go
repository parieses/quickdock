//go:build windows

package screenshot

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"quickdock/internal/logger"
)

// forceFullFrame 让每一帧都整帧重绘 + 整帧提交。
//
// 脏矩形是纯性能优化，任何机器上出现「残影 / 画面不刷新」的怀疑时，设
// QD_SHOT_FULL=1 就能退回最保守的老路径，用来快速判断问题是不是它引起的。
var forceFullFrame = os.Getenv("QD_SHOT_FULL") == "1"

// 覆盖整个虚拟桌面的原生分层窗口，承载「框选 → 工具条 → 标注 → 导出」全流程。
//
// 为什么不用 Wails 的 WebviewWindow：
//   - WebView2 渲染在独立子 HWND 里，ShowWindow 之后要等它 paint 出第一帧；
//     这段时间窗口已覆盖全屏却是纯色空白——就是肉眼可见的"闪屏"。
//   - 且 v3 alpha2.122 在 Windows 上没有透明窗口的一等支持（WindowsWindow 结构体
//     无对应透明字段），做不出"暗化桌面 + 高亮选区"的效果。
//
// 工具条与标注图形同样画进这张 DIB，共用一次 UpdateLayeredWindow 提交。
// 因此「框选完工具条凭空出现」也不会闪——它不是第二个窗口，只是同一帧里多画了几百
// 个像素。
//
// 本实现的关键点：
//  1. 启动时预创建窗口（1×1 隐藏），热键触发时不再承担建窗开销。
//  2. 内容画进一张 32 位 top-down DIB，用 UpdateLayeredWindow 整帧提交，
//     不走 WM_PAINT，不存在"先铺底色、再等内容"的两步。
//  3. 严格「先画完、后显示」：ShowWindow 落下时像素已就位，无空窗期。
type Overlay struct {
	cmdCh  chan *overlayCmd
	mu     sync.Mutex
	closed bool

	// showing 标记覆盖层正在使用中。连按热键时用来挡掉重复请求：
	// 后到的直接以「取消」返回，不会打断正在进行的那次。
	showing atomic.Bool

	// hwnd 由消息线程写入，Show 只读；Start 返回后即为稳定值。
	hwnd uintptr

	// ===== 以下字段仅消息线程访问 =====

	className  *uint16
	hInstance  uintptr
	hMemDC     uintptr
	hBitmap    uintptr
	hOldBitmap uintptr
	hFont      uintptr
	pixels     unsafe.Pointer
	dibPix     []byte // 提交给窗口的整帧像素
	dibW, dibH int    // 当前 DIB 的尺寸（判断能否跨会话复用）
	base       []byte // 截图 + 暗化的预合成底图
	src        *Bitmap
	bounds     Rect
	resultCh   chan outcome

	// winRect 是窗口当前的客户区矩形，用来跳过「尺寸没变」时的 SetWindowPos。
	// 4K 双屏下把 1×1 的分层窗口改成 3439×2160 要 40ms 以上（实测日志里那段
	// 「其余」计时），而虚拟桌面尺寸在一次运行里几乎不变，所以 Start 时就先按
	// 当前桌面预置好，Show 时只做比较。
	winRect Rect

	// dibDimmed 表示 composeBase 已把暗化后的整屏直接写进 dibPix，首帧不必再
	// 从 base 整屏拷一遍。用完即清，后续整帧重绘仍走 copy(base)。
	dibDimmed bool

	// 长生命周期像素缓冲是否已锁进工作集。锁失败（工作集配额不足）保持 false，
	// 只是省不掉那次换入，不影响功能。quotaRaised 表示已尝试抬高过配额——
	// 默认配额只有 1.3MB 上限，不抬的话 VirtualLock 必然失败。
	lockBase, lockDib bool
	lockLogged        bool
	quotaRaised       bool
	lockErrBase       error
	lockErrDib        error

	// 合帧：鼠标消息只更新状态，出帧由 requestFrame 按预算调度。
	frameDue   bool      // 有未提交的画面变更
	frameTimer bool      // 定时器已挂，别重复挂
	lastFrame  time.Time // 上一帧开始绘制的时刻（预算基准）
	// 上一帧实测耗时（含提交）。合帧判据不能只看「距上一帧开始多久」：
	// 帧成本超过预算时那段时间早就过去了，wait 恒为 0，反而退化成同步出帧。
	lastFrameCost time.Duration

	// 脏矩形：上一帧实际落笔的范围（见 footprint），下一帧只需还原 + 重提交这
	// 些区域。paintKnown 为 false 表示范围无法枚举（或刚开新会话），下一帧必须
	// 整帧重绘。
	paintLast  [maxPaintRects]Rect
	paintLastN int
	paintKnown bool

	// 帧耗时统计：每次会话结束打一行日志。「拖框卡不卡」是主观感受，没有这行
	// 数字就只能靠猜——平均帧耗时和整帧比例能直接区分「帧太贵」和「出帧太少」。
	profFrames int
	profFull   int
	profNanos  int64
	profMax    int64
	profSlow   int // 走了「帧太贵」降档合帧的请求次数
	// 分段耗时与提交块数。三者之和约等于单帧耗时，用它定位瓶颈：
	// 提交贵 → 减少提交块数；绘制贵 → 缓存工具条；还原贵 → 换架构。
	profRestore int64
	profDraw    int64
	profFlush   int64
	profRects   int

	// 启动准备耗时。与逐帧统计分开记：这段是「按下热键 → 看见遮罩」的一次性
	// 成本，抓屏一项就比整帧贵一个数量级，混进帧均值会把逐帧优化的效果完全盖住。
	// 拆成四段是为了让「按 F1 那一下的迟滞」能直接定位到抓屏、暗化还是首帧绘制。
	launch         launchStats
	profPrepare    time.Duration // 建/复用 DIB 等绘制资源
	profCompose    time.Duration // 截图暗化合成底图
	profFirstPaint time.Duration // 首帧绘制 + 提交
	profVisible    time.Duration // 热键 → 窗口可见（含上面全部）

	// 会话状态
	phase    phase
	drag     dragMode
	sel      Rect // 选区（客户区坐标）
	dragOrig Rect // 开始拖拽时的选区
	dragFrom pt   // 按下时的鼠标位置

	activeTool toolID
	hoverIdx   int
	shapes     []shape
	draft      *shape

	// 撤销 / 重做存的是「整张图形表的快照」，而不是逐条操作记录。
	//
	// 图形只是几十字节的小结构体，快照一份的代价远小于为每种操作（新增 / 移动 /
	// 改字 / 删除）各写一套逆操作；也顺带避免了一类很难解释的不一致——
	// 早先 redoStack 只有 shape，配合「改选区会裁剪图形」的行为，
	// 撤销有可能弹掉一个用户根本看不见的图形。
	history []snapshot
	future  []snapshot

	// selected 是当前被选中的图形下标（-1 表示无）。
	// moveIndex / moveOrig 记录拖动开始时的下标与原始图形，
	// 前者用来把每帧的位移换算成绝对位置（避免逐帧累加产生漂移），
	// 后者用来判断这次拖动到底有没有产生位移。
	selected  int
	moveIndex int
	moveOrig  shape
	// resizeCorner 在 dragResizeShape 时记录拖的是哪个控制点。
	// 角点 0=NW 1=NE 2=SW 3=SE；线/箭头 0=起点 1=终点。
	resizeCorner int

	// frameOrig 是选框平移 / 缩放开始时的选区，用来判断这次拖框有没有实际变化
	// （点了一下没动就不该占一个撤销位）。
	frameOrig Rect

	// 窗口吸附（实现见 snap_windows.go）。
	// snap 是光标下窗口在客户区坐标下的矩形；snapOK 为 false 时它无意义。
	snap   Rect
	snapOK bool
	// snapWheelIdx 是滚轮在「光标下窗口 z 序栈」里的层级偏移：
	// 0 = 最顶层（默认），滚轮往下滚一层 +1。鼠标一移动就复位。
	snapWheelIdx   int
	snapWheelCount int // 最近一次吸附计算时栈里的窗口总数（画层级提示用）
	// pendingSnap 是按下左键那一刻的吸附候选：松手时若几乎没拖动过，
	// 就把它当作「点选整个窗口」，否则按自由框选处理。
	pendingSnap   Rect
	pendingSnapOK bool

	// 标注属性（工具条上的「颜色」「线宽」「字号」按钮改的就是这三个）
	curColor    col
	curWidth    int
	curFontSize int
	panel       panelID
	// curHiWidth 是荧光笔的线宽，与普通线宽（curWidth）分开记忆：荧光笔
	// 要宽笔才像高亮，两套档位互不干扰（见 annotHiWidths）。
	curHiWidth int
	// onPrefsChange 颜色/字号变化时回调宿主（services 层落设置键，跨重启记忆）。
	// nil 表示宿主没接（照样能用，只是不持久化）。
	onPrefsChange func(colorRGB uint32, fontSize int)

	// 工具条 / 面板避让任务栏用的工作区缓存（见 toolbar_windows.go 的 clientWorkArea）。
	// 按显示器句柄缓存：updateHover 在每次 mousemove 都会问到它，
	// 没必要每次都打两轮 user32。
	workMon uintptr
	work    Rect

	// 文字标注：popup 输入窗 + GDI 文本渲染用的离屏资源
	ti        textInput
	scratch   textScratch
	fontCache map[int]uintptr

	mouseX, mouseY int
	mouseIn        bool

	// 取色器（见 colorpicker_windows.go）。pickerZoomIdx 跨会话保留：用户调过倍率，
	// 下一张截图不该又回到默认值。pickerDrawn 记「上一帧到底画没画卡片」，
	// 用来在卡片刚被隐藏时也排一帧，把旧位置的残影还原掉。
	pickerShow    bool
	pickerZoomIdx int
	pickerCopied  string
	pickerDrawn   bool

	// 工具条布局缓存：footprint 与 drawToolbar 每帧各问一次，鼠标命中还要再问一次。
	// 选区与工作区不变时摆放结果完全相同，没必要每次重新算一遍并分配 cells 切片。
	tbCache    tbLayout
	tbCacheKey tbCacheKey
	tbCached   bool

	// 窗口吸附的跨消息缓存：连续 mousemove 大多落在同一个窗口里，
	// 不必每条消息都从 z 序顶端重新枚举一遍（上百次 user32 调用）。
	snapCheckedAt time.Time
	snapElement   bool

	// 选区静态图层（原图 + 已提交图形），见 layer_windows.go。
	// 每帧只把它 blit 回脏区，不再重放全部图形 + 整选区回填。
	layer        []byte
	layerSel     Rect
	layerShapes  []shape
	layerEditing int
	layerValid   bool
	// layerChanged 记「本帧 ensureLayer 重建了图层」。静态内容一变就必须整帧
	// 重画：靠脏矩形无法安全枚举「上一版图层留在屏上的所有像素」。
	layerChanged bool

	// 会话结束后的空闲释放（见 finish / onIdleTimer）。
	lastFinish time.Time
	idleTimer  bool

	// 截图历史（跨会话保留，见 history_windows.go）。与上面的 history/future
	// 是两码事：那两个是「本次会话内的撤销栈」，finish 时清空；这两个是
	// 「跨会话的最近截图」，供 PageUp 回看 / 重选上次区域，finish 时保留。
	lastSel   Rect         // 上一次成功截图的选区（虚拟桌面绝对坐标）
	recent    []recentItem // 最近 N 张切好的图（缩略图 + 选区）
	reviewIdx int          // 回看游标：-1 表示不在回看；0 = 最近一张

	// quickSave 由 SelectQuickSave 设置：本次会话无论 Enter 还是 Ctrl+S，
	// 收尾动作都当 ActionQuickSave（不弹保存框）。会话结束即清，不跨会话。
	quickSave bool

	// scrollMode 由 SelectScroll 设置：本次会话是「滚动长截图」链路——
	// 框选后按 Enter 不进标注，而是隐藏覆盖层、自动滚动拼接（见
	// scroll_windows.go）。会话结束即清，不跨会话。
	scrollMode bool

	// recordMode 由 SelectRecord 设置：本次会话是「录屏」链路——
	// 框选即录，选区一落定（松开鼠标）就隐藏覆盖层开始抓帧（见
	// record_windows.go / record_mp4_windows.go）。会话结束即清，不跨会话。
	recordMode bool
	recMp4     bool // recordMode 下再分格式：false = GIF（Ctrl+Alt+Shift+R），true = MP4（Ctrl+Alt+Shift+M）
}

// sessionFlags 一次会话的模式标志集合。从前的 show() 收过 3 个位置布尔，
// 再加就要出错了——聚合成结构体，调用点用字段名自解释。
type sessionFlags struct {
	quickSave  bool // Enter/Ctrl+S 直接落盘（Shift+F1 快速保存）
	scrollMode bool // 滚动长截图链路（Ctrl+Alt+J）
	recordMode bool // 录屏链路（Ctrl+Alt+Shift+R / Ctrl+Alt+Shift+M）
	recMp4     bool // recordMode 的格式：MP4
}

type overlayCmd struct {
	src    *Bitmap
	bounds Rect
	// preset 非空时会话一开始就是「选区已定」状态（跳过框选，工具条立即可见）。
	// 全屏截图走这条路：用户不需要拖拽，抓完屏直接能复制/保存/贴图。
	preset   Rect
	flags    sessionFlags
	resultCh chan outcome
	launch   launchStats
}

type phase uint8

const (
	phaseSelecting phase = iota // 正在拖拽框选（尚无有效选区）
	phaseAdjusting              // 选区已定：可调框 / 可标注 / 工具条可见
)

type dragMode uint8

const (
	dragNone dragMode = iota
	dragNew
	dragMove
	dragResizeNW
	dragResizeN
	dragResizeNE
	dragResizeE
	dragResizeSE
	dragResizeS
	dragResizeSW
	dragResizeW
	dragShape
	// dragMoveShape 是拖动一条已画好的标注（区别于 dragShape「拖出一笔新的」）。
	dragMoveShape
	// dragResizeShape 拖选中标注的角点 / 端点缩放它，具体拖的哪个由 resizeCorner 记。
	dragResizeShape
	// dragBendShape 拖弯曲箭头的中点手柄改弧度。
	dragBendShape
)

const (
	minSelectExtent = 5 // 小于此尺寸的框选视为误触
	handleSize      = 7 // 控制点边长
	handleGrip      = 6 // 控制点的命中容差（±像素）
	hintHeight      = 22
	hintPadX        = 10

	// historyLimit 是撤销栈深度上限。图形是小结构体，60 步只占几 KB，
	// 足够覆盖一次截图会话里的全部操作。
	historyLimit = 60

	// timerFrame 是合帧定时器的 id；timerIdle 是空闲释放定时器（见 onIdleTimer）。
	// 贴图窗口的 pinTimerPierce=2 属于另一个 hwnd，id 空间互不相干，这里仍避开。
	timerFrame = 1
	timerIdle  = 3

	// 连续 mousemove 复用窗口吸附结果的时长（见 updateHover）。太短省不到枚举，
	// 太长则窗口被切换/关闭后吸附框会跟着旧目标停太久。
	snapCacheTTL = 120 * time.Millisecond

	// 会话结束超过 idleTimeout 就释放锁页缓冲（4K 下 66MB 不可回收物理内存）。
	// 定时器按 idlePollMs 轮询即可，空闲判定不需要毫秒级精度；连着截几张图时
	// 每次 finish 都会把 lastFinish 往后推，缓冲照旧跨会话复用。
	idleTimeout = 60 * time.Second
	idlePollMs  = 5000

	// frameBudget 是一帧的时间预算：只用它决定「这次鼠标移动要不要立刻画」，
	// 与 WM_TIMER 的系统时钟粒度无关（见 requestFrame）。
	frameBudget = 6 * time.Millisecond

	// 帧太贵时的主动降档。鼠标消息典型间隔 8ms（125Hz），一帧比这还贵时，
	// 每次移动都同步画一帧必然让消息队列越积越多（拖框发涩）。取 2×预算
	// 当阈值是留余量，避免帧成本在临界点上下抖动时反复切换调度模式。
	slowFrameThreshold = 2 * frameBudget
	// SetTimer 受系统时钟粒度约束，8ms 实际约 15.6ms 触发：这段时间内到达的
	// 多条 WM_MOUSEMOVE 会被 frameTimer 并成一帧，队列不再积压。
	slowFrameWait = 8 * time.Millisecond

	// maxPaintRects 是一帧的落笔矩形上限。单帧最多 8 条（选区、尺寸提示、两条
	// 辅助线、工具条、面板、图形提示），而脏区是「上一帧 ∪ 这一帧」，所以要给到
	// 两倍余量；再超就整帧重绘兜底。
	maxPaintRects = 16

	// 提交与还原的成本模型，来自 1920×1080 可见分层窗口上的实测拟合
	// （隐藏窗口测出来偏低，别用那组数）：
	//
	//   逐块提交 dirty 25%  0.996ms / 50% 1.742ms / 75% 2.673ms / 100% 3.064ms
	//   三条窄条（十字线 + 提示）合计 0.529ms，四条 0.577ms
	//   整屏还原（memcpy 8MB）1.1–1.7ms
	//
	// 拟合结果：一次 UpdateLayeredWindow ≈ 0.2ms 固定 + 1.45ms/百万像素。
	// 固定项小、面积项大 —— 这跟「提交次数才是最贵的」直觉相反，实测是
	// 「多提交一块只多 0.2ms，多搬 1 百万像素要多 1.45ms」。
	// 换到 4K 时面积项涨 4 倍、固定项不变，所以路径选择必须用模型算，
	// 不能写死百分比（当初那个 55% 在 4K 上必然判错）。
	flushCallMs     = 0.2
	flushPerMpxMs   = 1.45
	restorePerMpxMs = 0.68

	// dirtyHardLimitPercent 是硬上限：脏区超过它就一律整帧，兜住模型失准的情况
	// （比如某台机器上局部提交特别贵）。
	dirtyHardLimitPercent = 92

	// coalesceWastePercent 是合并脏矩形时允许的「空搬」比例：包围盒面积不超过
	// 两块面积之和的 (100+这个值)%。相交或紧邻的矩形远低于它，隔着半屏的不会合并。
	coalesceWastePercent = 40
)

// colSelBorder 是选区边框/控制点描边色（BGR 顺序的 #0078D7）。
var colSelBorder = col{0xD7, 0x78, 0x00}

var (
	// 回调必须保存在包级变量，否则会被 GC 回收导致窗口过程变成野指针。
	overlayWndProcCallback = syscall.NewCallback(overlayWndProc)
	overlayInstance        *Overlay
)

// NewOverlay 创建覆盖窗口管理器。真正建窗发生在 Start。
// 颜色 / 字号给默认值（跨会话记忆后它们只在这里初始化一次）。
func NewOverlay() *Overlay {
	return &Overlay{pickerShow: true, pickerZoomIdx: 1, reviewIdx: -1,
		curColor: colAnnot, curFontSize: annotFontSize}
}

// Start 创建覆盖窗口并启动其消息泵（独立 OS 线程，GetMessage 阻塞）。
// 应在 app.Run() 之前调用：预创建后，热键触发路径只剩"抓屏 + 投递命令 + 显示窗口"。
func (o *Overlay) Start() error {
	o.cmdCh = make(chan *overlayCmd, 4)
	overlayInstance = o

	ready := make(chan error, 1)
	go o.messageLoop(ready)
	return <-ready
}

// Show 显示覆盖层并把会话结果写入返回的 channel。
// 用户取消或选区无效时，channel 收到零值 outcome。
//
// 所有权：调用成功即由覆盖层接管 src，并在会话结束时释放（见 finish）。三条提前
// 返回的路径都没有接管，必须在这里 Close——src 的 Pix 可能指向 33MB 的 DIB 内存
// （4K），漏一次就是一次实打实的泄漏。
func (o *Overlay) Show(src *Bitmap, bounds Rect, result chan outcome, launch launchStats) {
	o.show(src, bounds, Rect{}, result, launch, sessionFlags{})
}

// ShowPreset 同 Show，但会话开始时就把 preset 当作已定选区（跳过框选，
// 工具条立即可见）。全屏截图这类「不需要用户拖拽」的入口走这条路。
func (o *Overlay) ShowPreset(src *Bitmap, bounds, preset Rect, result chan outcome, launch launchStats) {
	o.show(src, bounds, preset, result, launch, sessionFlags{})
}

// ShowQuickSave 同 Show，但本次会话的 Enter/Ctrl+S 收尾改为直接落盘
// （Shift+F1 快速保存，不弹保存框）。
func (o *Overlay) ShowQuickSave(src *Bitmap, bounds Rect, result chan outcome, launch launchStats) {
	o.show(src, bounds, Rect{}, result, launch, sessionFlags{quickSave: true})
}

// ShowScroll 同 Show，但进入「滚动长截图」模式：框选后按 Enter 开始自动
// 滚动拼接（Ctrl+Alt+J 链路，见 scroll_windows.go），工具条与标注不可用。
func (o *Overlay) ShowScroll(src *Bitmap, bounds Rect, result chan outcome, launch launchStats) {
	o.show(src, bounds, Rect{}, result, launch, sessionFlags{scrollMode: true})
}

// ShowRecord 同 Show，但进入「录屏 GIF」模式：框选即录，选区一落定
// 就隐藏覆盖层开始抓帧（Ctrl+Alt+Shift+R 链路，见 record_windows.go）。
func (o *Overlay) ShowRecord(src *Bitmap, bounds Rect, result chan outcome, launch launchStats) {
	o.show(src, bounds, Rect{}, result, launch, sessionFlags{recordMode: true})
}

// ShowRecordMp4 同 ShowRecord，但录制格式是 MP4/H.264（Ctrl+Alt+Shift+M 链路，
// 见 record_mp4_windows.go）。
func (o *Overlay) ShowRecordMp4(src *Bitmap, bounds Rect, result chan outcome, launch launchStats) {
	o.show(src, bounds, Rect{}, result, launch, sessionFlags{recordMode: true, recMp4: true})
}

func (o *Overlay) show(src *Bitmap, bounds, preset Rect, result chan outcome, launch launchStats, f sessionFlags) {
	// 连按热键时挡掉重复请求：正在用就以「取消」立刻返回，
	// 不打断已显示的那一次。
	if !o.showing.CompareAndSwap(false, true) {
		src.Close()
		close(result)
		return
	}

	o.mu.Lock()
	hwnd := o.hwnd
	closed := o.closed
	o.mu.Unlock()
	if closed || hwnd == 0 {
		o.showing.Store(false)
		src.Close()
		close(result)
		return
	}

	o.cmdCh <- &overlayCmd{src: src, bounds: bounds, preset: preset, flags: f, resultCh: result, launch: launch}
	procPostMessageW.Call(hwnd, wmOverlayShow, 0, 0)
}

// Stop 结束消息泵并销毁窗口。
func (o *Overlay) Stop() {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	o.closed = true
	hwnd := o.hwnd
	o.mu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmOverlayStop, 0, 0)
	}
}

func (o *Overlay) messageLoop(ready chan<- error) {
	// GetMessage 阻塞等待，必须独占一个 OS 线程。
	runtime.LockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	o.hInstance = hInst

	cls, _ := syscall.UTF16PtrFromString("QuickDock_Screenshot_Overlay_v1")
	o.className = cls

	// 用 RegisterClassW + WNDCLASSW（与 platform 包的剪贴板监听窗口同一范式）。
	// HbrBackground 留 0：否则 ShowWindow 时系统会先擦一遍背景，照样闪。
	wc := wndClassW{
		LpfnWndProc:   overlayWndProcCallback,
		HInstance:     hInst,
		HCursor:       loadCursor(idcCross),
		LpszClassName: cls,
	}
	if ret, _, _ := procRegisterClassW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		ready <- fmt.Errorf("screenshot: 注册覆盖窗口类失败")
		return
	}

	// 预创建，初始 1×1 且不显示；真正的位置尺寸在每次 Show 时给定。
	hwnd, _, _ := procCreateWindowExW.Call(
		wsExLayered|wsExTopmost|wsExToolWindow,
		uintptr(unsafe.Pointer(cls)),
		0,
		wsPopup,
		0, 0, 1, 1,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		ready <- fmt.Errorf("screenshot: 创建覆盖窗口失败")
		return
	}

	o.mu.Lock()
	o.hwnd = hwnd
	o.mu.Unlock()

	// 预置成当前虚拟桌面的尺寸。窗口此时是隐藏的，这一步不产生任何可见效果，
	// 但能把 Show 路径上的一次大尺寸 SetWindowPos（4K 双屏 40ms+）省掉。
	// 显示器接插导致桌面尺寸变化时，handleShow 会再比一次并补上。
	if b := VirtualDesktopBounds(); !b.Empty() {
		procSetWindowPos.Call(hwnd, hwndTopmost,
			iptr(b.X), iptr(b.Y), uintptr(b.W), uintptr(b.H),
			swpNoActivate|swpNoZOrder)
		o.winRect = b
	}

	ready <- nil

	var msg msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if ret == 0 { // WM_QUIT
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	o.releaseDraw()
	o.scratch.release()
	o.destroyTextInput()
	if o.className != nil {
		procUnregisterClassW.Call(uintptr(unsafe.Pointer(o.className)), o.hInstance)
	}
	logger.I("[screenshot] 覆盖窗口消息泵已退出")
}

// ===== 会话生命周期 =====

// handleShow 在消息线程上执行一次完整的"显示覆盖层"流程。
func (o *Overlay) handleShow(cmd *overlayCmd) {
	if cmd == nil {
		return
	}
	// resultCh 必须在任何校验之前挂上。
	//
	// 早期版本把它放在尺寸校验之后，于是「尺寸不符」这条早退路径上 deliver
	// 投递给的是 nil 通道（首轮）或上一轮的旧通道；而 deliver 对 nil 通道
	// 什么都不做——连 close 都不做。调用方 Select() 里的 <-result 因此永远
	// 等不到东西：用户按下截图热键完全没反应，那条 goroutine 也永久挂起。
	// 多显示器热插拔后 VirtualDesktopBounds 与抓屏尺寸不一致就会走到这里。
	o.resultCh = cmd.resultCh

	// 无效输入：投递空结果让调用方返回，切勿静默 return。
	if cmd.src == nil || cmd.bounds.Empty() {
		if cmd.src != nil {
			cmd.src.Close()
		}
		o.deliver(outcome{})
		return
	}
	// src 必须是整虚拟桌面的截图：尺寸对不上时逐行拷贝会越界。
	if len(cmd.src.Pix) < cmd.bounds.W*cmd.bounds.H*4 {
		logger.W("[screenshot] 截图尺寸与虚拟桌面不符，放弃本次框选")
		cmd.src.Close()
		o.deliver(outcome{})
		return
	}

	// 1. 先藏起来，清掉上一轮的残留内容。
	procShowWindow.Call(o.hwnd, swHide)

	o.src = cmd.src
	o.bounds = cmd.bounds
	o.launch = cmd.launch
	o.hideTextInput()
	o.resetSession()
	o.quickSave = cmd.flags.quickSave // 必须在 resetSession 之后：会话级标志，本次生效
	o.scrollMode = cmd.flags.scrollMode
	o.recordMode = cmd.flags.recordMode
	o.recMp4 = cmd.flags.recMp4
	// 预置选区（全屏截图）：resetSession 之后设置，否则会被它清掉。
	// 必须裁进 bounds —— 覆盖层后续 crop/绘制都以虚拟桌面坐标为准，
	// 越界的选区会在合成时读写到 DIB 之外。
	if !cmd.preset.Empty() {
		o.sel = cmd.preset.intersect(cmd.bounds)
		if !o.sel.Empty() {
			o.phase = phaseAdjusting
		}
	}

	// 2. 建绘制资源 + 预合成暗化底图（一次性开销，不参与逐帧重绘）。
	tPrepare := time.Now()
	if !o.prepareDraw() {
		o.cancel()
		return
	}
	o.profPrepare = time.Since(tPrepare)

	tCompose := time.Now()
	o.composeBase()
	o.profCompose = time.Since(tCompose)

	// 暗化底图与提交缓冲都是整屏大小、且跨会话复用，容易被系统当成可回收内存。
	// 锁一次就常驻，后面每轮会话都不必再付换入成本。
	o.lockWorkingSet()

	// 3. 位置尺寸在显示之前定死，避免先显示再 resize 造成的"跳一下"。
	// 尺寸与 Start 时预置的一致就跳过——4K 双屏下这一步本身要 40ms 量级。
	if o.winRect != o.bounds {
		procSetWindowPos.Call(o.hwnd, hwndTopmost,
			iptr(o.bounds.X), iptr(o.bounds.Y),
			uintptr(o.bounds.W), uintptr(o.bounds.H), 0)
		o.winRect = o.bounds
	}

	// 4. 把像素全部画完——此刻窗口仍不可见，用户看不到任何中间态。
	tPaint := time.Now()
	o.redraw()
	o.profFirstPaint = time.Since(tPaint)

	// 5. 再显示：UpdateLayeredWindow 已把整帧内容提交，Show 落下一帧到位。
	procShowWindow.Call(o.hwnd, swShow)

	// 首帧可见口径：热键 → ShowWindow 返回。比 ms 更精细的抖动没有意义，
	// 这里只关心「抓屏是不是占了大头」这种量级问题。
	if !o.launch.started.IsZero() {
		o.profVisible = time.Since(o.launch.started)
	}

	// 6. 抢焦点以接收 Esc 与快捷键。
	procSetForegroundWindow.Call(o.hwnd)
	procSetFocus.Call(o.hwnd)
}

func (o *Overlay) resetSession() {
	o.phase = phaseSelecting
	o.drag = dragNone
	o.sel = Rect{}
	o.dragOrig = Rect{}
	o.dragFrom = pt{}
	o.activeTool = toolNone
	o.hoverIdx = -1
	o.shapes = o.shapes[:0]
	o.draft = nil
	o.history = o.history[:0]
	o.future = o.future[:0]
	o.selected = -1
	o.snap = Rect{}
	o.snapOK = false
	o.pendingSnap = Rect{}
	o.pendingSnapOK = false
	// 颜色 / 字号跨会话记忆：resetSession 不再回默认，会话间保留上次的选择；
	// 跨应用重启由 services 层经 ApplyAnnotPrefs 从设置键恢复（见 services/screenshot.go）。
	// 线宽仍每次回默认——细线不遮内容是「圈一下」场景的安全起点。
	o.curWidth = annotWidths[0] // 默认最细
	o.curHiWidth = annotHiWidths[1]
	o.panel = panelNone
	o.reviewIdx = -1              // 每次新会话都从实时画面开始；历史本身跨会话保留
	o.workMon, o.work = 0, Rect{} // 工作区缓存随会话失效（显示器可能变过）
	o.tbCached = false            // 工具条布局的输入含工作区，一起失效
	o.snapCheckedAt = time.Time{} // 吸附缓存不跨会话复用
	o.dropLayer()                 // 抓屏原图换了，图层内容必须重建（缓冲区仍可复用）
	o.mouseX, o.mouseY = -1, -1
	o.mouseIn = false
	// 预算基准清零：上一轮的时间戳与这一次无关，留着会让首帧白等一个预算；
	// 帧成本同理，上一轮 4K 的大值不该把这一轮首帧钉在降档模式。
	o.lastFrame = time.Time{}
	o.lastFrameCost = 0
	o.frameDue = false
	// 启动统计是本轮的量测输出，随会话开始一并清零；launch 是 Select 传进来的
	// 输入，由 handleShow 单独赋值，刻意不在这里动。
	o.profVisible, o.profPrepare, o.profCompose, o.profFirstPaint = 0, 0, 0, 0
	// DIB 里还是上一轮的内容（甚至是第一次使用的垃圾页），首帧必须整帧重绘。
	o.paintKnown = false
	o.paintLastN = 0
	// 首帧的整屏内容由本轮 composeBase 双写生成，跨越会话残留的标记必须清掉。
	o.dibDimmed = false
	// 取色卡每次新会话都恢复显示、清掉上次的「已复制」；倍率刻意保留。
	o.pickerShow = true
	o.pickerCopied = ""
	o.pickerDrawn = false
}

// confirmAction 返回 Enter 的收尾动作。快速保存模式（Shift+F1）下改为直接
// 落盘；普通截图下仍是复制到剪贴板。
func (o *Overlay) confirmAction() Action {
	if o.quickSave {
		return ActionQuickSave
	}
	return ActionCopy
}

// saveAction 返回 Ctrl+S 的收尾动作。快速保存模式下同样不弹框，直接落盘。
func (o *Overlay) saveAction() Action {
	if o.quickSave {
		return ActionQuickSave
	}
	return ActionSave
}

// finishWith 结束会话并按 action 交付结果。
//
// 会话结束前先把进行中的文字输入结掉：正在打字时点「复制」应该带上这段字，
// 而不是静默丢掉。
func (o *Overlay) finishWith(a Action) {
	if o.ti.active {
		if a == ActionCancel {
			o.cancelTextInput()
		} else {
			o.commitTextInput()
		}
	}
	if a == ActionCancel || o.sel.Empty() {
		o.deliver(outcome{})
		return
	}
	img := o.renderSelection()
	abs := o.selAbs()
	// 跨会话历史：在交付前留一份轻量缩略图（独立副本，不碰交付给上层的 img）。
	o.recordShot(abs, img)
	o.deliver(outcome{action: a, rect: abs, image: img})
}

// cancel 放弃本次会话。
func (o *Overlay) cancel() { o.deliver(outcome{}) }

// deliver 把结果交给等待方（非阻塞，避免卡住消息线程）。
func (o *Overlay) deliver(res outcome) {
	ch := o.resultCh
	o.resultCh = nil
	o.finish()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
		close(ch)
	}
}

// finish 隐藏覆盖层并释放本轮的位图引用。
//
// 不立刻释放 DIB 与 base：下一张截图会拿到同样尺寸的画布，重建 DIB 是一次
// VirtualAlloc + 逐页缺页中断，base 是一次 8MB 分配（4K 下 33MB），连着截几张图
// 时这笔钱每张都要付一遍。但也不能一直留着——两块缓冲被 VirtualLock 锁进物理
// 内存（1080p 16MB / 4K 66MB，不可回收），原先要等消息泵退出才释放，等于应用
// 开着就永久占着。折中做法是空闲 60s 后释放（见 onIdleTimer）；每次 finish 都把
// 计时起点往后推，所以连续截图的复用不受影响。
//
// 但 src 必须在这里释放：它的 Pix 指向抓屏用的 DIB section（见 captureRect），
// 4K 下一张就 33MB，而且与绘制用的 DIB 是两块不同的内存，留着不会复用。
func (o *Overlay) finish() {
	procShowWindow.Call(o.hwnd, swHide)
	o.hideTextInput()
	o.logFrameStats()
	o.logLaunchStats()
	// 首次会话结束后顺带探一次渲染能力（只打日志，不影响抓屏）。
	// 放在这里而不是启动路径上：探测器要建 D3D11 设备，几十毫秒的 GPU 调用跟
	// Wails 启动、首次截图抢资源都不划算，而用户此刻已经截完图，机器是闲的。
	logRenderCapability()
	o.src.Close()
	o.src = nil
	// 选区图层与抓屏原图同量级，会话结束就释放；下次截图按需重建。
	o.dropLayer()
	o.layer = nil
	o.frameDue = false
	o.shapes = o.shapes[:0]
	o.history = o.history[:0]
	o.future = o.future[:0]
	o.draft = nil
	o.selected = -1
	o.snapOK = false
	o.pendingSnapOK = false
	o.panel = panelNone
	o.reviewIdx = -1 // 会话结束退回实时画面；历史本身保留供下次回看
	o.showing.Store(false)
	// 空闲计时从这一刻起算；定时器只在首次 finish 时挂一次。
	o.lastFinish = time.Now()
	o.startIdleTimer()
}

// startIdleTimer 挂一个低频轮询，用来在长时间不截图时释放锁页缓冲。
// 挂在覆盖层的 hwnd 上（消息泵线程），不新起 goroutine、不需要额外锁。
func (o *Overlay) startIdleTimer() {
	if o.idleTimer || o.hwnd == 0 {
		return
	}
	if r, _, _ := procSetTimer.Call(o.hwnd, timerIdle, idlePollMs, 0); r != 0 {
		o.idleTimer = true
	}
}

// onIdleTimer 到点检查：只在「会话确实结束且已空闲够久」时释放。
// showing 是兜底——连按热键重开会话时即便定时器同时到期，也不会把正在用的
// 缓冲抽走。释放后 kill 掉定时器，下一轮 finish 会重新挂。
func (o *Overlay) onIdleTimer() {
	if o.showing.Load() || o.lastFinish.IsZero() || time.Since(o.lastFinish) < idleTimeout {
		return
	}
	o.releaseIdleBuffers()
	procKillTimer.Call(o.hwnd, timerIdle)
	o.idleTimer = false
}

// releaseIdleBuffers 释放所有整屏像素缓冲，并把「可复用」相关状态一并复位。
//
// 顺序要紧：releaseDraw 内部先 unlockWorkingSet 再 DeleteObject —— 锁着页去删
// DIB 段会无法回收。quotaRaised 刻意保留：工作集配额是进程级属性，抬一次就够，
// 下次 prepareDraw 后 lockWorkingSet 会重新锁新建的两块缓冲。
func (o *Overlay) releaseIdleBuffers() {
	mb := float64(len(o.base)+len(o.dibPix)) / 1024 / 1024
	o.releaseDraw()
	o.base = nil
	o.dropLayer()
	o.layer = nil
	o.lockErrBase, o.lockErrDib = nil, nil
	o.dibDimmed = false
	o.paintKnown, o.paintLastN = false, 0
	o.frameDue = false
	o.tbCached = false
	logger.I("[screenshot] 空闲超过 %v，已释放像素缓冲 %.1fMB（下次截图按需重建）", idleTimeout, mb)
}

// selAbs 把选区换算到虚拟桌面坐标系。
func (o *Overlay) selAbs() Rect {
	return Rect{
		X: o.bounds.X + o.sel.X,
		Y: o.bounds.Y + o.sel.Y,
		W: o.sel.W,
		H: o.sel.H,
	}
}

// ===== 绘制资源 =====

// prepareDraw 建 32bpp top-down DIB 与提示文字字体。
//
// 尺寸与上一轮相同时直接复用已有资源：建 DIB 要一次 VirtualAlloc，首帧往里写像素
// 还要逐页触发缺页中断（1080p 8MB / 4K 33MB），这是「按 F1 后那一下」里除了抓屏
// 之外最容易被忽略的一段固定开销。显示器分辨率变了才重建。
func (o *Overlay) prepareDraw() bool {
	if o.hMemDC != 0 && o.hBitmap != 0 && o.dibPix != nil &&
		o.dibW == o.bounds.W && o.dibH == o.bounds.H {
		return true
	}
	o.releaseDraw()

	hScreenDC, _, _ := procGetDC.Call(0)
	if hScreenDC == 0 {
		return false
	}
	defer procReleaseDC.Call(0, hScreenDC)

	hMemDC, _, _ := procCreateCompatibleDC.Call(hScreenDC)
	if hMemDC == 0 {
		return false
	}
	o.hMemDC = hMemDC

	bi := bitmapInfo{
		Header: bitmapInfoHeader{
			Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			Width:       int32(o.bounds.W),
			Height:      -int32(o.bounds.H), // top-down
			Planes:      1,
			BitCount:    32,
			Compression: biRGB,
		},
	}
	var pixels unsafe.Pointer
	hBitmap, _, _ := procCreateDIBSection.Call(
		hMemDC, uintptr(unsafe.Pointer(&bi)), dibRGBColors,
		uintptr(unsafe.Pointer(&pixels)), 0, 0,
	)
	if hBitmap == 0 || pixels == nil {
		return false
	}
	o.hBitmap = hBitmap
	o.pixels = pixels
	o.dibPix = unsafe.Slice((*byte)(pixels), o.bounds.W*o.bounds.H*4)
	o.dibW, o.dibH = o.bounds.W, o.bounds.H

	o.hOldBitmap, _, _ = procSelectObject.Call(hMemDC, hBitmap)

	// 提示文字用 GDI 绘制，支持中文；字体建一次复用。
	face, _ := syscall.UTF16PtrFromString("Microsoft YaHei UI")
	// 字号必须走变量：常量负值转 uintptr 属于编译期求值，会被判溢出
	// （iptr(-14) 同样报错）；运行时转换才拿得到正确的 32 位补码。
	fontHeight := -14
	hFont, _, _ := procCreateFontW.Call(
		iptr(fontHeight), 0, 0, 0, 400, 0, 0, 0,
		1 /*DEFAULT_CHARSET*/, 0, 0, 5 /*CLEARTYPE_QUALITY*/, 0,
		uintptr(unsafe.Pointer(face)),
	)
	o.hFont = hFont

	return true
}

func (o *Overlay) releaseDraw() {
	// 先解锁再释放：锁着页去 DeleteObject 会让 DIB 段无法回收。
	o.unlockWorkingSet()
	if o.hMemDC != 0 {
		if o.hOldBitmap != 0 {
			procSelectObject.Call(o.hMemDC, o.hOldBitmap)
		}
		if o.hBitmap != 0 {
			procDeleteObject.Call(o.hBitmap)
		}
		procDeleteDC.Call(o.hMemDC)
	}
	if o.hFont != 0 {
		procDeleteObject.Call(o.hFont)
	}
	// 文字标注的字号按高度缓存，会话结束一并释放，避免跨会话累积 GDI 对象。
	for h, hf := range o.fontCache {
		if hf != 0 {
			procDeleteObject.Call(hf)
		}
		delete(o.fontCache, h)
	}
	o.hMemDC, o.hBitmap, o.hOldBitmap, o.hFont = 0, 0, 0, 0
	o.pixels, o.dibPix = nil, nil
	o.dibW, o.dibH = 0, 0
}

// noPageLock 关掉缓冲常驻（QD_SHOT_NOLOCK=1）。留这个开关是因为锁页会占用
// 不可回收的物理内存，内存吃紧的机器上用户可能更希望关掉。
var noPageLock = os.Getenv("QD_SHOT_NOLOCK") == "1"

// pageLock 把一段已提交的内存锁进进程工作集；失败返回 false 与系统错误。
//
// 长度不必页对齐——VirtualLock 内部会把起始地址向下、长度向上取整到页边界。
func pageLock(b []byte) (bool, error) {
	if len(b) == 0 {
		return false, nil
	}
	ok, _, err := procVirtualLock.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	if ok == 0 {
		return false, err
	}
	return true, nil
}

func pageUnlock(b []byte) {
	if len(b) == 0 {
		return
	}
	procVirtualUnlock.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
}

// raiseWorkingSetQuota 把进程工作集的保证值抬高到够锁住 need 字节。
//
// 为什么必须有这一步：实测这台机器上进程的默认配额是 min 0.2MB / max 1.3MB
// （没有窗口的进程就是这么快被系统裁剪），而 VirtualLock 要求页必须留在工作集内，
// 锁 33MB 必然返回 ERROR_WORKING_SET_QUOTA——这就是日志里「锁定失败 / 锁定失败」
// 的来源，跟内存类型无关。
//
// 两个约束都踩过：
//   - 只改 max 不改 min 会直接返回 ERROR_INVALID_PARAMETER，而且 min 传 0 也不行；
//   - min 必须真的抬到「要锁的量 + 余量」，实测 min=64MB / max=512MB 就能锁住 32MB。
func raiseWorkingSetQuota(need int) error {
	hProc, _, _ := procGetCurrentProcess.Call()
	if hProc == 0 {
		return fmt.Errorf("GetCurrentProcess 失败")
	}
	const mb = 1024 * 1024
	minWS := uintptr(need) + 32*mb
	maxWS := minWS + 128*mb
	if ok, _, err := procSetProcessWorkingSetSize.Call(hProc, minWS, maxWS); ok == 0 {
		return err
	}
	return nil
}

// lockWorkingSet 把暗化底图与提交缓冲锁进物理内存，防止被系统回收。
//
// 依据来自同机实测（3439×2160）：同一台机器上一个小时前「暗化」是 19–36ms，
// 之后变成 131ms，而同期 BitBlt 抓屏稳定在 225±1ms、补 alpha 反而更快。也就是
// CPU 频率和内存带宽都没变，变的只有「写一块放了很久的内存」这件事——正是工作集
// 被裁剪/压缩的典型特征。这两个缓冲恰好是进程里唯一长生命周期的大块内存。
//
// 锁页的代价：4K 下 66MB 不可回收内存。失败（配额不足）不报错，只记一行日志，
// 功能不受影响，只是省不掉那次换入。
func (o *Overlay) lockWorkingSet() {
	if noPageLock {
		return
	}
	// 先把工作集配额抬起来，否则 VirtualLock 一定失败——默认配额只有 1.3MB 上限。
	// 只做一次：配额是进程级属性，之后连续截图都有效。
	if !o.quotaRaised {
		o.quotaRaised = true
		if err := raiseWorkingSetQuota(len(o.base) + len(o.dibPix)); err != nil {
			logger.W("[screenshot] 调整工作集配额失败（%v），缓冲常驻不可用", err)
		}
	}
	if !o.lockBase && len(o.base) > 0 {
		var err error
		o.lockBase, err = pageLock(o.base)
		o.lockErrBase = err
	}
	if !o.lockDib && len(o.dibPix) > 0 {
		var err error
		o.lockDib, err = pageLock(o.dibPix)
		o.lockErrDib = err
	}
	if !o.lockLogged {
		o.lockLogged = true
		logger.I("[screenshot] 像素缓冲常驻（%d×%d，%.1fMB）：暗化底图 %s / 提交缓冲 %s",
			o.bounds.W, o.bounds.H,
			float64(len(o.base)+len(o.dibPix))/1024/1024,
			lockState(o.lockBase, o.lockErrBase), lockState(o.lockDib, o.lockErrDib))
	}
}

func (o *Overlay) unlockWorkingSet() {
	if o.lockBase {
		pageUnlock(o.base)
		o.lockBase = false
	}
	if o.lockDib {
		pageUnlock(o.dibPix)
		o.lockDib = false
	}
}

func lockState(ok bool, err error) string {
	if noPageLock {
		return "已关闭"
	}
	if ok {
		return "已锁定"
	}
	if err != nil {
		return "锁定失败（" + err.Error() + "）"
	}
	return "锁定失败"
}

// composeBase 把原始截图按 50% 亮度合成到底图，作为每帧重绘的还原起点。
// 这样逐帧重绘只需要一次 memmove + 选区局部还原，而不是每次全屏逐像素重算。
//
// 一趟循环直接「读抓屏结果 → 写底图」，不再先整帧 copy 一遍再原地压暗：
// 后者要在 8MB 上多走一次读 + 一次写（实测 1.8ms），而压暗本身已经要读源、写目标。
//
// 首帧额外做一件事：把同一份暗化结果也写进 dibPix。首帧本来就要把整屏摆上屏幕，
// 而 base 此刻才刚算出来、内容与首帧要显示的一模一样，先算 base 再拷进 dibPix
// 等于把整屏搬两趟（4K 下 132MB 流量）。双写之后只剩 99MB，首帧的「还原」一步
// 直接归零（见 redraw 里的 dibDimmed 分支）。
func (o *Overlay) composeBase() {
	if o.src == nil {
		return
	}
	n := o.bounds.W * o.bounds.H * 4
	if len(o.base) != n {
		// 换缓冲前必须先解掉旧的锁：地址一换，旧的那 33MB 就再也没人解锁了。
		if o.lockBase {
			pageUnlock(o.base)
			o.lockBase = false
		}
		o.base = make([]byte, n)
	}
	if len(o.dibPix) == n {
		dimHalfInto(o.src.Pix, o.base, o.dibPix)
		o.dibDimmed = true
		return
	}
	// dibPix 不可用（建资源失败等）：只算底图，首帧仍走 copy 路径。
	dimHalf(o.src.Pix, o.base)
}

// screenPainter 是不带裁剪的画笔：用于选区边框、控制点、尺寸提示、辅助线、工具条。
// 这些元素本就压在选区边界上或选区之外，带选区裁剪会被切掉一半。
func (o *Overlay) screenPainter() *painter {
	return &painter{pix: o.dibPix, w: o.bounds.W, h: o.bounds.H}
}

// shapePainter 是裁剪到选区的画笔：标注图形不允许画出选区。
func (o *Overlay) shapePainter() *painter {
	return &painter{pix: o.dibPix, w: o.bounds.W, h: o.bounds.H, clip: o.sel}
}

// ===== 逐帧重绘 =====

// frameKey 是「这一帧画面是否可能变了」的廉价指纹。
//
// 刻意不含鼠标坐标：坐标只影响两处画面——拖拽中的十字辅助线（拖拽已被下面的
// drag != dragNone 无条件覆盖）和尺寸提示的位置（跟随选区走）。非拖拽状态下
// 光标在空白处划来划去，画面一个像素都不会变，也就不该出帧。
type frameKey struct {
	phase      phase
	drag       dragMode
	sel        Rect
	snap       Rect
	snapOK     bool
	hoverIdx   int
	selected   int
	panel      panelID
	activeTool toolID
	nShapes    int
	textActive bool
}

func (o *Overlay) frameKey() frameKey {
	return frameKey{
		phase:      o.phase,
		drag:       o.drag,
		sel:        o.sel,
		snap:       o.snap,
		snapOK:     o.snapOK,
		hoverIdx:   o.hoverIdx,
		selected:   o.selected,
		panel:      o.panel,
		activeTool: o.activeTool,
		nShapes:    len(o.shapes),
		textActive: o.ti.active,
	}
}

// requestFrame 在「预算够就立刻画、不够就排队」两种策略间自适应。
//
// 纯同步重绘的问题是帧成本会随分辨率线性上涨：1080p 一帧约 4.6ms（整屏 memcpy +
// 一次 UpdateLayeredWindow 提交），4K 就是 15ms 以上。125Hz 鼠标每 8ms 来一个移动
// 消息，帧成本一旦超过 8ms，消息队列必然越积越多，鼠标停下后选区还在追——这才是
// 「拖框发涩」的根因。
//
// 纯定时器合帧则反过来：WM_TIMER 受系统时钟粒度约束（默认 15.6ms），10ms 的定时器
// 实际按 ~15.6ms 触发，等于给每一次拖拽都白加一拍延迟，框会明显落在光标后面。
//
// 所以分两档：帧成本低于预算时，距上一帧开始不足 frameBudget 才挂补帧定时器，
// 否则当场画掉（延迟为零）；一旦上一帧实测成本超过 slowFrameThreshold，说明
// 「距帧开始」这个基准已经过期（画完就超预算了），固定预算会算出 wait=0 而退化成
// 每个鼠标消息同步一帧——正是要避免的积压。此时改用固定节拍挂定时器，把期间
// 到达的多条移动消息并成一帧。降档还要求「新消息紧跟着上一帧结束到达」：
// 停顿很久才动一下时消息根本没在排队，那就该零延迟立刻画，别平白多等一拍。
// 帧成本低的机器吃满帧率，4K / 显卡吃紧的机器自动降档合帧，两边都不会排队。
func (o *Overlay) requestFrame() {
	o.frameDue = true
	if o.frameTimer {
		// 已经排了一拍，本次变更会并进那一帧，画面永远画在最新状态上。
		return
	}
	if o.hwnd == 0 {
		o.frameDue = false
		o.redraw()
		return
	}

	wait := frameWait(o.lastFrame, time.Now())
	// lastFrame + lastFrameCost 约等于上一帧画完的时刻。消息在它之后 6ms 内
	// 就到，说明是在绘制期间排进队列的；间隔很久才来的则不算积压。
	sinceEnd := time.Since(o.lastFrame.Add(o.lastFrameCost))
	if o.lastFrameCost > slowFrameThreshold && sinceEnd < frameBudget {
		wait = slowFrameWait
		o.profSlow++
	}
	if wait > 0 {
		ms := uintptr(wait.Milliseconds())
		if ms == 0 {
			ms = 1 // SetTimer 传 0 会变成「尽快」，退回同步重绘更可预期
		}
		if r, _, _ := procSetTimer.Call(o.hwnd, timerFrame, ms, 0); r != 0 {
			o.frameTimer = true
			return
		}
		// 定时器建不起来（极小概率，比如消息队列已销毁）就退化成同步重绘：
		// 宁可慢一点，也不能因为一个 SetTimer 失败就再也不出帧。
	}

	o.frameDue = false
	o.redraw()
}

// frameWait 返回「还差多久才该画下一帧」：0 表示现在就该画。
// 单独拎出来是为了能脱离窗口直接验证这段预算逻辑。
func frameWait(last, now time.Time) time.Duration {
	if last.IsZero() {
		return 0 // 本次会话还没画过
	}
	wait := frameBudget - now.Sub(last)
	if wait <= 0 {
		return 0
	}
	if wait > frameBudget {
		// 系统时间被往回拨过：按满预算等，别算出个离谱的间隔。
		return frameBudget
	}
	return wait
}

// estimatePartialMs 估算「逐块还原 + 逐块提交」这条路径的耗时（毫秒）。
//
// 只算脏区的搬运与提交，不含选区回填和绘制——两条路径都要付那部分，不影响比较。
func estimatePartialMs(dirtyPx, calls int) float64 {
	mpx := float64(dirtyPx) / 1e6
	return float64(calls)*flushCallMs + mpx*(flushPerMpxMs+restorePerMpxMs)
}

// estimateFullMs 估算「整帧还原 + 整帧提交」这条路径的耗时（毫秒）。
func estimateFullMs(screenPx int) float64 {
	mpx := float64(screenPx) / 1e6
	return flushCallMs + mpx*(flushPerMpxMs+restorePerMpxMs)
}

// onFrameTimer 是合帧定时器的到期处理：一帧只画一次，画完即摘掉定时器。
func (o *Overlay) onFrameTimer() {
	procKillTimer.Call(o.hwnd, timerFrame)
	o.frameTimer = false
	if !o.frameDue {
		return
	}
	o.frameDue = false
	o.redraw()
}

func (o *Overlay) redraw() {
	if o.dibPix == nil || len(o.base) == 0 || !o.showing.Load() {
		return
	}
	// 回看模式独占整帧绘制，与实时框选画面完全分离。退出回看后强制下一帧
	// 整帧重绘：回看期间的落笔范围没记进 paintLast，脏区口径已失效。
	if o.reviewIdx >= 0 {
		o.paintKnown = false
		o.frameDue = false
		o.redrawReview()
		return
	}
	// 预览状态要在 footprint 之前算：脏矩形得覆盖本帧文字，也要能靠
	// paintLast 擦掉上一帧更长的那一段。
	o.refreshTextPreview()
	// 图层必须先于 footprint / full 判定：静态内容一变就整帧重画，
	// 否则无法安全枚举「上一版图层留在屏上的像素」。
	layerChanged := o.ensureLayer()
	useLayer := layerPaintEnabled()
	// 直接调用（键盘、工具条点击）说明这一帧已经画出来了，
	// 挂着的定时器到期后不要再重复画一遍；同时刷新预算基准。
	o.frameDue = false
	o.lastFrame = time.Now()
	// 帧成本要在所有返回路径上都记下来（dirty 为空时会提前 return），否则
	// 上一帧的大值会残留，把后续帧一直钉在降档模式。
	defer func() { o.lastFrameCost = time.Since(o.lastFrame) }()

	// 先算这一帧会落到哪些矩形，再算需要「还原 + 重新提交」的集合：
	// 上一帧的落笔范围 ∪ 这一帧的落笔范围。
	var curBuf [maxPaintRects]Rect
	cur, known := o.footprint(curBuf[:0])
	if len(cur) > maxPaintRects {
		// 落笔矩形超出上限（正常状态到不了）：记不下完整范围就退化成整帧模式，
		// 否则被截断的那几块会在下一帧变成残影。
		known = false
	}

	var dirtyBuf [2 * maxPaintRects]Rect
	var dirty []Rect
	full := forceFullFrame || !known || !o.paintKnown || layerChanged
	if !full {
		dirty = unionRects(dirtyBuf[:0], o.paintLast[:o.paintLastN], cur)
		if len(dirty) == 0 {
			// 这一帧一个像素都不用改（比如光标在空白处划过、吸附目标没变）。
			o.paintLastN = copy(o.paintLast[:], cur)
			return
		}
		// 合并「并成一个包围盒几乎不多搬像素」的矩形：拖拽时新旧选框大面积重叠，
		// 不合并就是两次全尺寸选区提交，白扔一次调用开销。
		dirty = coalesceRects(dirty, coalesceWastePercent)

		screenPx := o.bounds.W * o.bounds.H
		dirtyPx := rectsArea(dirty)
		full = len(dirty) > maxPaintRects ||
			dirtyPx*100 > screenPx*dirtyHardLimitPercent ||
			// 用实测成本模型在两条路径之间挑便宜的那个，而不是写死百分比。
			estimatePartialMs(dirtyPx, len(dirty)) > estimateFullMs(screenPx)
	}

	// 分段计时：把「还原 / 绘制 / 提交」拆开记进会话统计。三层里哪一层贵，
	// 决定的下一步完全不一样（提交贵 → 减少提交块数；绘制贵 → 缓存工具条；
	// 还原贵 → 换架构），别靠猜。注意「还原」这一段在图层路径里还包含把静态
	// 内容贴回脏区（本质是搬运），看图时要一起算。
	tRestoreStart := time.Now()
	if full {
		// 整帧：一次 memcpy 把整屏还原成暗化底图。
		// 唯一的例外是本会话第一帧——composeBase 刚把暗化结果同时写进了 dibPix，
		// 内容与 base 完全一致，再拷一遍纯属白扔 66MB 流量。
		if o.dibDimmed {
			o.dibDimmed = false
		} else {
			copy(o.dibPix, o.base)
		}
		if useLayer {
			o.blitLayer(o.sel)
		}
	} else {
		for _, r := range dirty {
			o.restoreRect(r)
			if useLayer {
				o.blitLayer(r)
			}
		}
	}
	tRestored := time.Now()

	// 窗口吸附高亮先画：它在选区之外，会被后面的选区边框/工具条压住是正确的层次。
	// 拖拽中不画——那会儿用户在做别的事，一个跟着光标跳的窗口框只有干扰。
	if o.snapOK && o.drag == dragNone && !o.ti.active {
		o.drawSnapHighlight()
	}

	sel := o.sel
	if !sel.Empty() {
		// 重放标注图形。图层路径下已提交的图形都烘焙在 layer 里（还原阶段贴回），
		// 这里只需要画正在拖的那一笔；旧路径仍按原样全量重放。
		// 正在被重新编辑的那条文字在两条路径里都要跳过：它在预览里，
		// 再叠一份原文会在插入符旁边形成重影。
		sp := o.shapePainter()
		editing := o.editingIndex()
		if useLayer {
			if o.draft != nil {
				o.drawShape(sp, o.draft)
			}
		} else {
			o.restoreRegion(sel) // 选区内还原成未暗化的原图
			for i := range o.shapes {
				if i == editing {
					continue
				}
				o.drawShape(sp, &o.shapes[i])
			}
			if o.draft != nil {
				o.drawShape(sp, o.draft)
			}
		}

		// 被选中的图形套一圈虚线框，说明「拖动我 = 移动这个图形」。
		// 正在编辑的那条文字不画：它此刻不在画面上，画个框会很怪。
		if o.selected >= 0 && o.selected < len(o.shapes) && o.selected != editing {
			o.drawShapeSelection(o.shapeBounds(&o.shapes[o.selected]))
		}

		// 十字对齐辅助线：只在拖拽过程中出现。
		// 早先的写法是「编辑态只要鼠标在屏内就画」，那等于全程挂两条贯穿全屏的线，
		// 既挡内容又没有信息量。对齐只在拖的时候才有意义。
		if o.drag != dragNone {
			o.drawGuides()
		}

		// 文字输入中：正在打的字直接画在落字位置（所见即所得）。
		if o.ti.active {
			o.drawTextPreview()
		}

		o.drawBorder(sel)
		o.drawSizeHint(sel)

		if o.phase == phaseAdjusting {
			o.drawHandles(sel)
		}
	}

	if o.scrollMode {
		// 滚动长截图链路：没有工具条与取色卡，选区就绪后顶部给一条提示。
		if o.phase == phaseAdjusting {
			o.drawTopHint("滚动长截图 · Enter 开始拼接 · Esc 取消")
		}
	} else {
		if o.phase == phaseAdjusting {
			o.drawToolbar()
			if o.panel != panelNone {
				o.drawPanel()
			}
		}

		// 取色卡最后画：它要压在选框、工具条、尺寸提示之上，不能被它们盖住。
		o.drawColorCard()
	}

	tDrawn := time.Now()
	if full {
		o.flush()
	} else {
		for _, r := range dirty {
			o.flushDirty(r)
		}
	}
	tFlushed := time.Now()

	o.profRestore += int64(tRestored.Sub(tRestoreStart))
	o.profDraw += int64(tDrawn.Sub(tRestored))
	o.profFlush += int64(tFlushed.Sub(tDrawn))
	if full {
		o.profRects++
	} else {
		o.profRects += len(dirty)
	}

	// 记录这一帧的落笔范围，作为下一帧的还原依据（必须在绘制之后写，
	// 但用的是绘制前算好的 cur）。
	o.paintLastN = copy(o.paintLast[:], cur)
	o.paintKnown = known

	// 统计口径：o.lastFrame 是本帧开始绘制的时刻，差值即整帧成本（含提交）。
	d := time.Since(o.lastFrame)
	o.profFrames++
	o.profNanos += int64(d)
	if int64(d) > o.profMax {
		o.profMax = int64(d)
	}
	if full {
		o.profFull++
	}
}

// logFrameStats 输出本次会话的帧成本，给「卡不卡」提供可核对的数据。
func (o *Overlay) logFrameStats() {
	if o.profFrames == 0 {
		return
	}
	avg := time.Duration(o.profNanos / int64(o.profFrames))
	n := int64(o.profFrames)
	logger.I("[screenshot] 本次会话 %d 帧（%d×%d），平均 %v，最大 %v；拆解：还原 %v / 绘制 %v / 提交 %v，平均每次提交 %.1f 块，整帧 %d 次，降档合帧 %d 次",
		o.profFrames, o.bounds.W, o.bounds.H,
		avg.Round(10*time.Microsecond), time.Duration(o.profMax).Round(10*time.Microsecond),
		time.Duration(o.profRestore/n).Round(10*time.Microsecond),
		time.Duration(o.profDraw/n).Round(10*time.Microsecond),
		time.Duration(o.profFlush/n).Round(10*time.Microsecond),
		float64(o.profRects)/float64(n),
		o.profFull, o.profSlow)
	o.profFrames, o.profFull, o.profNanos, o.profMax, o.profSlow = 0, 0, 0, 0, 0
	o.profRestore, o.profDraw, o.profFlush, o.profRects = 0, 0, 0, 0
}

// logLaunchStats 输出「按下热键 → 看见遮罩」这一段的一次性成本。
//
// 与帧统计分行打印，理由见 launchStats 的注释。五个分项之和加上十几毫秒，约等于
// 「合计可见」；差额来自线程投递、SetWindowPos、ShowWindow 这几个短调用。
//
// 注意 opaque 与 capture 是并列的两段，不是包含关系（2026-10-19 的线上日志
// 里 4 项相加与合计只差 15ms，反证过这一点）。早期注释和日志文案误写成「含」，
// 会让读者把总时长少算一个补 alpha 的时间。
//
// 这张表专治一类误判：用户报「截图很卡」，若不拆开看，很容易把 200ms 级的抓屏和
// 几毫秒的逐帧混为一谈，进而在错误的环节上做优化。
func (o *Overlay) logLaunchStats() {
	if o.profVisible <= 0 {
		return
	}
	logger.I("[screenshot] 启动（%d×%d）：抓屏 %s + 补 alpha %s / 建资源 %s / 暗化 %s / 首帧绘制 %s / 合计可见 %s",
		o.bounds.W, o.bounds.H,
		ms(o.launch.capture), ms(o.launch.opaque),
		ms(o.profPrepare), ms(o.profCompose), ms(o.profFirstPaint), ms(o.profVisible))
	o.launch = launchStats{}
	o.profPrepare, o.profCompose, o.profFirstPaint, o.profVisible = 0, 0, 0, 0
}

// ms 把耗时统一格式化成「0.00ms」。
//
// time.Duration.String() 会按量级自动选单位，一行日志里出现 310µs 和 56.99ms
// 混排时很难横向比较——而这几个数正是拿来比「谁占大头」的，统一单位比省几个字符值。
func ms(d time.Duration) string {
	return fmt.Sprintf("%.2fms", float64(d)/float64(time.Millisecond))
}

// drawTextPreview 把正在输入的文字直接画在锚点上。
//
// 关键：走的是最终落字那条路径（drawText + shapePainter 的选区裁剪），用的
// 也是同一份锚点 / 颜色 / 字号。提交时只是把内容存成 shape 再重放一遍，
// 像素完全一致，所以不会再有「输入完才跳回原来的位置」的位移。
//
// 插入符按 EM_GETSEL 的前缀宽度摆，方向键挪光标时它会跟着走；下面那条细线
// 是编辑态的低调提示，选中一段时那段会变成醒目的粗线（双击编辑原文默认全选，
// 不给反馈的话「一打字整段没了」会莫名其妙）。这些都不进最终图片。
func (o *Overlay) drawTextPreview() {
	if !o.ti.active {
		return
	}
	p := o.shapePainter()
	fs := clampInt(o.curFontSize, 8, 96)
	a := o.ti.anchor
	if o.ti.preview != "" {
		o.drawText(p, o.ti.preview, a.x, a.y, fs, o.curColor)
	}
	h := maxInt(o.ti.previewH, fs)
	p.fillRect(Rect{X: a.x + o.ti.caretX, Y: a.y, W: 2, H: h}, colActiveBg)
	lineY := a.y + h + 1
	p.fillRect(Rect{X: a.x, Y: lineY, W: maxInt(o.ti.previewW, 8), H: 1}, o.curColor)
	if o.ti.selEndX > o.ti.selStartX {
		p.fillRect(Rect{X: a.x + o.ti.selStartX, Y: lineY, W: o.ti.selEndX - o.ti.selStartX, H: 2}, colActiveBg)
	}
}

// restoreRegion 把选区内恢复成原始（未暗化）内容。
func (o *Overlay) restoreRegion(r Rect) {
	if o.src == nil || r.Empty() {
		return
	}
	w := o.bounds.W
	rowBytes := r.W * 4
	for y := 0; y < r.H; y++ {
		py := r.Y + y
		off := (py*w + r.X) * 4
		copy(o.dibPix[off:off+rowBytes], o.src.Pix[off:off+rowBytes])
	}
}

// drawBorder 画 2px 选区边框。
func (o *Overlay) drawBorder(r Rect) {
	o.screenPainter().strokeRect(r, 2, colSelBorder)
}

// drawHandles 画 8 个控制点（4 角 + 4 边中点）。
func (o *Overlay) drawHandles(r Rect) {
	p := o.screenPainter()
	half := handleSize / 2
	for _, h := range handlePoints(r) {
		box := Rect{X: h.x - half, Y: h.y - half, W: handleSize, H: handleSize}
		p.fillRect(box, colActiveIcon)
		p.strokeRect(box, 1, colSelBorder)
	}
}

// handlePoints 返回选区上 8 个控制点的位置（客户区坐标）。
func handlePoints(r Rect) [8]pt {
	cx := r.X + r.W/2
	cy := r.Y + r.H/2
	ex := r.X + r.W - 1
	ey := r.Y + r.H - 1
	return [8]pt{
		{r.X, r.Y}, {cx, r.Y}, {ex, r.Y},
		{r.X, cy}, {ex, cy},
		{r.X, ey}, {cx, ey}, {ex, ey},
	}
}

// drawGuides 画贯穿全屏的十字对齐辅助线。
// 用「提亮」而非覆盖色，这样既不遮挡底图内容，也不会在暗化背景上糊成一条白线。
//
// 只由 redraw 在拖拽中调用（见那里的注释），不要改回「编辑态常驻」。
func (o *Overlay) drawGuides() {
	if !o.mouseIn {
		return
	}
	if o.mouseX < 0 || o.mouseY < 0 || o.mouseX >= o.bounds.W || o.mouseY >= o.bounds.H {
		return
	}
	p := o.screenPainter()
	for x := 0; x < o.bounds.W; x++ {
		p.boost(x, o.mouseY, colGuideBoost)
	}
	for y := 0; y < o.bounds.H; y++ {
		p.boost(o.mouseX, y, colGuideBoost)
	}
}

// sizeHintRect 返回「宽 × 高」提示框的位置与尺寸。
//
// 抽出来是为了让 drawSizeHint 与 footprint 共用同一份摆放算法——两处算得不一样，
// 脏区就会漏掉提示框，屏幕上留下残影。
func (o *Overlay) sizeHintRect(r Rect) Rect {
	if r.Empty() {
		return Rect{}
	}
	w := len([]rune(fmt.Sprintf("%d × %d", r.W, r.H)))*8 + hintPadX*2
	h := hintHeight
	x := r.X
	y := r.Y - h - 6
	if y < 0 {
		y = r.Y + 6 // 上方放不下就贴选区内部顶边
	}
	x = clampInt(x, 0, maxInt(0, o.bounds.W-w))
	y = clampInt(y, 0, maxInt(0, o.bounds.H-h))
	return Rect{X: x, Y: y, W: w, H: h}
}

// drawSizeHint 在选区左上角上方画「宽 × 高」。
func (o *Overlay) drawSizeHint(r Rect) {
	if o.hMemDC == 0 {
		return
	}
	box := o.sizeHintRect(r)
	if box.Empty() {
		return
	}
	text := fmt.Sprintf("%d × %d", r.W, r.H)
	txt, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}

	w, h := box.W, box.H
	x, y := box.X, box.Y
	o.screenPainter().fillRoundRect(box, 4, colHintBg)

	if o.hFont != 0 {
		old, _, _ := procSelectObject.Call(o.hMemDC, o.hFont)
		procSetBkMode.Call(o.hMemDC, dtTransparent)
		procSetTextColor.Call(o.hMemDC, 0x00FFFFFF) // COLORREF 为 0x00BBGGRR

		rc := rectStruct{
			Left:   int32(x),
			Top:    int32(y),
			Right:  int32(x + w),
			Bottom: int32(y + h),
		}
		// cchText 传 -1 表示按 NUL 结尾取整串；常量负值同样要走变量转换。
		cchText := -1
		procDrawTextW.Call(
			o.hMemDC,
			uintptr(unsafe.Pointer(txt)),
			iptr(cchText),
			uintptr(unsafe.Pointer(&rc)),
			dtCenter|dtVCenter|dtSingleLine|dtNoPrefix,
		)
		procSelectObject.Call(o.hMemDC, old)

		// GDI 文本绘制对 alpha 字节没有保证，被写 0 时文字会变成透明洞。
		o.fixAlpha(box)
	}
}

// fixAlpha 把矩形范围内的 alpha 强制补齐为不透明。
func (o *Overlay) fixAlpha(r Rect) {
	r = r.intersect(Rect{X: 0, Y: 0, W: o.bounds.W, H: o.bounds.H})
	if r.Empty() {
		return
	}
	for y := r.Y; y < r.Y+r.H; y++ {
		off := (y*o.bounds.W + r.X) * 4
		for x := 0; x < r.W; x++ {
			o.dibPix[off+3] = 0xFF
			off += 4
		}
	}
}

// flush 把整帧 DIB 提交给分层窗口，同时定住窗口的位置与尺寸。
//
// 每个会话的首帧都走这里：UpdateLayeredWindow 会把分层表面按 psize 建好并摆到
// pptDst，之后 flushDirty 才能在这个表面上做局部更新。
func (o *Overlay) flush() {
	ptSrc := pointStruct{X: 0, Y: 0}
	ptDst := pointStruct{X: int32(o.bounds.X), Y: int32(o.bounds.Y)}
	size := pointStruct{X: int32(o.bounds.W), Y: int32(o.bounds.H)}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		SourceConstantAlpha: 255,
		AlphaFormat:         acSrcAlpha,
	}
	procUpdateLayeredWindow.Call(
		o.hwnd, 0,
		uintptr(unsafe.Pointer(&ptDst)),
		uintptr(unsafe.Pointer(&size)),
		o.hMemDC,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}

// flushDirty 只把 r 这块提交给分层窗口。
//
// 为什么要换 UpdateLayeredWindowIndirect：UpdateLayeredWindow 的 psize 会改变
// 窗口尺寸，直接传脏区大小会把整个覆盖层缩成一小块。带 ULW_EX_NORESIZE 才表示
// 「尺寸位置按 psize/pptDst 认，但不真的改」，再靠 prcDirty 指定搬运范围。
//
// 实测（1080p）：整屏 2.4ms，900×600 只要 0.84ms，64×64 只要 0.125ms。
func (o *Overlay) flushDirty(r Rect) {
	if r.Empty() {
		return
	}
	ptSrc := pointStruct{X: 0, Y: 0}
	ptDst := pointStruct{X: int32(o.bounds.X), Y: int32(o.bounds.Y)}
	size := pointStruct{X: int32(o.bounds.W), Y: int32(o.bounds.H)}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		SourceConstantAlpha: 255,
		AlphaFormat:         acSrcAlpha,
	}
	dirty := rectStruct{
		Left:   int32(r.X),
		Top:    int32(r.Y),
		Right:  int32(r.X + r.W),
		Bottom: int32(r.Y + r.H),
	}
	info := updateLayeredWindowInfo{
		CbSize:   uint32(unsafe.Sizeof(updateLayeredWindowInfo{})),
		PptDst:   &ptDst,
		Psize:    &size,
		HdcSrc:   o.hMemDC,
		PptSrc:   &ptSrc,
		Pblend:   &blend,
		DwFlags:  ulwAlpha | ulwExNoResize,
		PrcDirty: &dirty,
	}
	procUpdateLayeredWindowIndirect.Call(o.hwnd, uintptr(unsafe.Pointer(&info)))
}

// restoreRect 把 r 从暗化底图拷回 DIB。
//
// 逐行 memcpy 而不是整块：r 通常是选区那块，行间距与 DIB 步长一致，所以能按行
// 定位；整块 memcpy 只适用于「从 x=0 开始的整幅」。
func (o *Overlay) restoreRect(r Rect) {
	if r.Empty() {
		return
	}
	w := o.bounds.W
	rowBytes := r.W * 4
	for y := r.Y; y < r.Y+r.H; y++ {
		off := (y*w + r.X) * 4
		copy(o.dibPix[off:off+rowBytes], o.base[off:off+rowBytes])
	}
}

// footprint 收集「这一帧可能被写到的像素」。
//
// 返回的矩形不需要精确，但必须是 redraw 里所有落笔范围的超集：多算只是多搬
// 一点像素，漏算就会在屏幕上留下上一帧的残影。
//
// known=false 表示当前状态无法安全枚举（调用方必须整帧处理）。目前的绘制路径都
// 能穷举，这个出口是给以后新增绘制元素留的保险。
func (o *Overlay) footprint(dst []Rect) ([]Rect, bool) {
	W, H := o.bounds.W, o.bounds.H
	bounds := Rect{W: W, H: H}
	add := func(x, y, w, h int) {
		if r := (Rect{X: x, Y: y, W: w, H: h}).intersect(bounds); !r.Empty() {
			dst = append(dst, r)
		}
	}

	// 十字辅助线贯穿整个客户区——这是框选时唯一会「横跨全屏」的元素，
	// 所以单独拆成两条窄条，而不是把整个屏幕算进脏区。
	if o.drag != dragNone && o.mouseIn &&
		o.mouseX >= 0 && o.mouseY >= 0 && o.mouseX < W && o.mouseY < H {
		add(0, o.mouseY-1, W, 3)
		add(o.mouseX-1, 0, 3, H)
	}

	// 窗口吸附高亮（含它自己的尺寸提示）。
	if o.snapOK && o.drag == dragNone && !o.ti.active && !o.snap.Empty() {
		add(o.snap.X-2, o.snap.Y-2, o.snap.W+4, o.snap.H+4)
		if hr := o.sizeHintRect(o.snap); !hr.Empty() {
			add(hr.X, hr.Y, hr.W, hr.H)
		}
	}

	// 取色卡片：位置跟着光标走。这里只需登记「这一帧」的位置，上一帧的
	// 位置已在 paintLast 里，redraw 取两者的并集做还原，残影不会留下。
	// 必须放在 sel.Empty() 的提前返回之前——框选之前就该能取色。
	if r := o.colorCardRect(); !r.Empty() {
		add(r.X, r.Y, r.W, r.H)
	}

	if o.sel.Empty() {
		return dst, true
	}

	// 选区边框 / 控制点 / 尺寸提示（提示会挂在选区外侧）。
	m := handleSize/2 + 2
	outer := Rect{X: o.sel.X - m, Y: o.sel.Y - m, W: o.sel.W + 2*m, H: o.sel.H + 2*m}
	if layerPaintEnabled() {
		// 选区内部已烘焙进静态图层，每帧只重画边框与控制点：登记 4 条窄带就够。
		// 原先登记整个外扩矩形，等于把「选区面积」直接算进脏区，大选区必然判
		// full → 每帧整屏 copy + 整屏提交，正是局部提交想避免的那一笔。
		band := 2*m + 2
		add(outer.X, outer.Y, outer.W, band)
		add(outer.X, outer.Y+outer.H-band, outer.W, band)
		add(outer.X, outer.Y, band, outer.H)
		add(outer.X+outer.W-band, outer.Y, band, outer.H)
		// 正在拖的那一笔是唯一「每帧重画且在选区内部」的图形，必须登记。
		// 已提交图形的变化会让 ensureLayer 重建图层并强制整帧，不必逐条登记，
		// 否则图形一多就顶破 maxPaintRects 又退化成整帧。
		if o.draft != nil {
			if r := o.shapeBounds(o.draft).intersect(o.sel); !r.Empty() {
				add(r.X, r.Y, r.W, r.H)
			}
		}
	} else {
		add(outer.X, outer.Y, outer.W, outer.H)
	}
	if hr := o.sizeHintRect(o.sel); !hr.Empty() {
		add(hr.X, hr.Y, hr.W, hr.H)
	}

	// 文字输入中的实时预览（文字 + 插入符 + 下划线）。
	// 范围由 refreshTextPreview 按本帧文本量好；上一帧更长的那部分靠
	// paintLast 与这里取并集还原，删字不会留下残影。
	if o.ti.active {
		r := o.ti.previewRect
		add(r.X, r.Y, r.W, r.H)
	}

	// 被选中图形的虚线框与它旁边的操作提示。
	//
	// 图形本身被 painter 的 clip 限制在选区内，但虚线框走的是不带裁剪的
	// screenPainter，而图形只是「完全落到框外才被丢掉」，所以半出框的图形其虚线框
	// 会伸到选区外面——这里必须按图形自己的外接矩形算。
	if o.selected >= 0 && o.selected < len(o.shapes) {
		b := o.shapeBounds(&o.shapes[o.selected])
		padded := Rect{X: b.X - 2, Y: b.Y - 2, W: b.W + 4, H: b.H + 4}
		if !padded.Empty() {
			add(padded.X, padded.Y, padded.W, padded.H)
		}
		if hr := o.shapeHintRect(padded); !hr.Empty() {
			add(hr.X, hr.Y, hr.W, hr.H)
		}
	}

	if o.phase == phaseAdjusting {
		if bar := o.layoutToolbar(o.sel).bar; !bar.Empty() {
			add(bar.X-1, bar.Y-1, bar.W+2, bar.H+2)
		}
		if pr := o.panelRect(); !pr.Empty() {
			add(pr.X-1, pr.Y-1, pr.W+2, pr.H+2)
		}
	}
	return dst, true
}

// renderSelection 生成最终结果位图：选区原图 + 重放全部标注图形。
//
// 刻意不直接截取 dibPix——那上面还叠着选框边框、控制点、尺寸提示、十字辅助线
// 和工具条，没有一样能进最终图片。重新合成比事后再擦一遍可靠得多。
func (o *Overlay) renderSelection() *Bitmap {
	r := o.sel
	out := &Bitmap{W: r.W, H: r.H, Pix: make([]byte, r.W*r.H*4)}

	rowBytes := r.W * 4
	for y := 0; y < r.H; y++ {
		srcOff := ((r.Y+y)*o.bounds.W + r.X) * 4
		copy(out.Pix[y*rowBytes:(y+1)*rowBytes], o.src.Pix[srcOff:srcOff+rowBytes])
	}

	// dx/dy 把客户区坐标平移进结果位图，clip 保证图形不越出选区。
	p := &painter{pix: out.Pix, w: r.W, h: r.H, dx: -r.X, dy: -r.Y, clip: r}
	for i := range o.shapes {
		o.drawShape(p, &o.shapes[i])
	}
	return out
}

// ===== 撤销 / 重做 =====

// snapshot 是一次可撤销的会话状态：选区 + 全部图形。
//
// 把选区也放进快照，是因为「移动 / 缩放选框」本身就是一个会改变最终结果的动作，
// 而且它还会连带裁掉框外的图形——只有连框一起还原，撤销才是完整的。
type snapshot struct {
	sel    Rect
	shapes []shape
}

// cloneShapes 复制一份图形表。
// 快照必须是独立数组：还原之后用户还会继续原地修改图形，共享底层数组会写脏历史。
func (o *Overlay) cloneShapes() []shape {
	out := make([]shape, len(o.shapes))
	copy(out, o.shapes)
	// 自由笔迹的 points 是切片，浅拷贝会与历史共享底层数组：撤销后用户继续
	// 画同一笔会写脏历史里的快照。逐条深拷贝这些变长字段。
	for i := range out {
		if n := len(out[i].points); n > 0 {
			pts := make([]pt, n)
			copy(pts, out[i].points)
			out[i].points = pts
		}
	}
	return out
}

func copyShapes(s []shape) []shape {
	out := make([]shape, len(s))
	copy(out, s)
	return out
}

// snapshotNow 取当前状态的快照。
func (o *Overlay) snapshotNow() snapshot {
	return snapshot{sel: o.sel, shapes: o.cloneShapes()}
}

// pushSnapshot 压入一条撤销记录并清空重做栈。
func (o *Overlay) pushSnapshot(s snapshot) {
	o.history = append(o.history, s)
	if len(o.history) > historyLimit {
		o.history = o.history[len(o.history)-historyLimit:]
	}
	o.future = o.future[:0]
}

// pushHistory 在任何会改变结果的拖拽开始时调用：先把当前状态存起来。
//
// 配套约定：如果这次拖拽最后什么也没改（点了一下没动、拖出的图形太小被丢弃），
// 调用 dropLastHistory 把这条记录弹掉——否则撤销栈里会塞满「按了没反应」的空步。
func (o *Overlay) pushHistory() { o.pushSnapshot(o.snapshotNow()) }

// dropLastHistory 撤回最后一次 pushHistory（本次操作没产生实际变化）。
func (o *Overlay) dropLastHistory() {
	if n := len(o.history); n > 0 {
		o.history = o.history[:n-1]
	}
}

func (o *Overlay) applySnapshot(s snapshot) {
	o.sel = s.sel
	o.shapes = copyShapes(s.shapes)
	o.clampSelected()
}

func (o *Overlay) undo() {
	if len(o.history) == 0 {
		return
	}
	o.future = append(o.future, o.snapshotNow())
	last := o.history[len(o.history)-1]
	o.history = o.history[:len(o.history)-1]
	o.applySnapshot(last)
}

func (o *Overlay) redo() {
	if len(o.future) == 0 {
		return
	}
	o.history = append(o.history, o.snapshotNow())
	last := o.future[len(o.future)-1]
	o.future = o.future[:len(o.future)-1]
	o.applySnapshot(last)
}

// ===== 图形选中 / 移动 / 删除 =====

// clampSelected 在图形表变化后清掉越界的选中下标。
func (o *Overlay) clampSelected() {
	if o.selected >= len(o.shapes) {
		o.selected = -1
	}
	if o.moveIndex >= len(o.shapes) {
		o.moveIndex = -1
	}
}

// shapeBounds 返回图形在客户区坐标下的外接矩形（按线宽外扩）。
//
// 外扩是必需的：水平或垂直的线 / 箭头外接框有一边为 0，
// 直接拿去判「是否还在选区内」会把它们全部当成空而误删。
func (o *Overlay) shapeBounds(s *shape) Rect {
	if s.kind == shapeNumber {
		// 序号以 (x0,y0) 为圆心，x1/y1 与圆心相同（不参与几何）。
		// 走 normRect 会得到一个 0×0 的点，命中/裁剪/拖动就全废了。
		r := numberRadius(s) + numberOutline + 2
		return Rect{X: s.x0 - r, Y: s.y0 - r, W: r * 2, H: r * 2}
	}
	var r Rect
	switch {
	case s.kind == shapeText:
		r = o.textBounds(s)
	case s.kind == shapePen || s.kind == shapeHighlighter:
		// 自由笔迹：路径可能拐出首尾两点连成的矩形，按全部采样点取外接框。
		r = pointsBounds(s.points, s.x0, s.y0, s.x1, s.y1)
	case s.kind == shapeSpotlight:
		rad := spotlightRadius(s)
		r = Rect{X: s.x0 - rad, Y: s.y0 - rad, W: rad * 2, H: rad * 2}
	case s.kind == shapeArrow:
		r = normRect(s.x0, s.y0, s.x1, s.y1)
		if s.bend != 0 {
			// 弧线偏离直线的最大值就是 bend（在 t=0.5 处取到），
			// 把弯曲手柄点并入包围盒，否则弧顶溢出：虚线框切掉弧、脏区漏画。
			h := arrowBendHandle(s)
			r = unionPt(r, h)
		}
	default:
		r = normRect(s.x0, s.y0, s.x1, s.y1)
	}
	pad := s.width
	if pad < 1 {
		pad = 1
	}
	return Rect{X: r.X - pad, Y: r.Y - pad, W: r.W + pad*2, H: r.H + pad*2}
}

// nearRectBorder 报告点是否落在矩形边框的 pad 像素内。
func nearRectBorder(r Rect, x, y, pad int) bool {
	if !r.Contains(x, y) {
		return false
	}
	return x < r.X+pad || x >= r.X+r.W-pad || y < r.Y+pad || y >= r.Y+r.H-pad
}

// distToSegment 返回点 (px, py) 到线段 (x0,y0)-(x1,y1) 的距离。
// unionPt 把点并入矩形（最小包围）。
func unionPt(r Rect, p pt) Rect {
	if p.x < r.X {
		r.W += r.X - p.x
		r.X = p.x
	}
	if p.x >= r.X+r.W {
		r.W = p.x - r.X + 1
	}
	if p.y < r.Y {
		r.H += r.Y - p.y
		r.Y = p.y
	}
	if p.y >= r.Y+r.H {
		r.H = p.y - r.Y + 1
	}
	return r
}

func distToSegment(px, py, x0, y0, x1, y1 int) float64 {
	dx := float64(x1 - x0)
	dy := float64(y1 - y0)
	if dx == 0 && dy == 0 {
		return math.Hypot(float64(px-x0), float64(py-y0))
	}
	t := (float64(px-x0)*dx + float64(py-y0)*dy) / (dx*dx + dy*dy)
	switch {
	case t < 0:
		t = 0
	case t > 1:
		t = 1
	}
	return math.Hypot(float64(px)-(float64(x0)+t*dx), float64(py)-(float64(y0)+t*dy))
}

// shapeHit 报告点是否命中第 i 个图形。
//
// 命中策略按图形类型区分，不是简单的「外接框内即命中」：
//   - 线 / 箭头：点到线段的距离 ≤ 半线宽 + 容差（外接框对斜线来说太大了）；
//   - 矩形 / 椭圆：边框附近直接命中；内部只有在「它已经被选中」时才算命中，
//     否则一个画满整框的大矩形会把里面所有小图形全挡住、谁也选不中；
//   - 马赛克 / 文字：整个区域都算（前者本来就是一片色块，后者笔画太细要点得中）。
func (o *Overlay) shapeHit(i, x, y int) bool {
	s := &o.shapes[i]
	switch s.kind {
	case shapeLine, shapeArrow:
		if s.kind == shapeArrow && s.bend != 0 {
			// 弯箭头贴着曲线命中，直线距离会漏掉弧顶、误收弦线外的区域。
			return hitCurvedArrow(s, x, y)
		}
		return distToSegment(x, y, s.x0, s.y0, s.x1, s.y1) <= float64(s.width)/2+5

	case shapeRect, shapeEllipse:
		r := o.shapeBounds(s)
		if !r.Contains(x, y) {
			return false
		}
		if nearRectBorder(r, x, y, s.width+5) {
			return true
		}
		return i == o.selected

	case shapeNumber:
		// 圆内即命中（含外环与一点容差），不要用外接方框：
		// 方框的四角明明是背景，点上去却会把序号拖走。
		return math.Hypot(float64(x-s.x0), float64(y-s.y0)) <= float64(numberRadius(s)+numberOutline+3)

	case shapePen, shapeHighlighter:
		// 自由笔迹：点到任一段折线的距离够近即命中。
		tol := float64(s.width)/2 + 4
		if len(s.points) == 0 {
			return distToSegment(x, y, s.x0, s.y0, s.x1, s.y1) <= tol
		}
		for i := 1; i < len(s.points); i++ {
			a, b := s.points[i-1], s.points[i]
			if distToSegment(x, y, a.x, a.y, b.x, b.y) <= tol {
				return true
			}
		}
		return false

	case shapeSpotlight:
		// 圆内即命中（选中后可拖动聚光灯圆心）。
		return math.Hypot(float64(x-s.x0), float64(y-s.y0)) <= float64(spotlightRadius(s)+3)

	default: // 文字 / 马赛克
		return o.shapeBounds(s).Contains(x, y)
	}
}

// hitShapeAt 返回点命中的图形下标；从后往前找（后画的盖在上面）。无则 -1。
func (o *Overlay) hitShapeAt(x, y int) int {
	for i := len(o.shapes) - 1; i >= 0; i-- {
		if o.shapeHit(i, x, y) {
			return i
		}
	}
	return -1
}

// selectShape 选中第 i 个图形，并把工具条的颜色 / 线宽 / 字号同步成它的值。
//
// 同步是为了「选中 → 改色 → 回车」这类操作成立：面板高亮的是这个图形的属性，
// 改完直接写回它，不必先撤销重画。
func (o *Overlay) selectShape(i int) {
	if i < 0 || i >= len(o.shapes) {
		o.selected = -1
		return
	}
	o.selected = i
	s := &o.shapes[i]
	o.curColor = s.color
	if s.width > 0 {
		// 荧光笔的宽度写回自己的档位，避免选中一支粗荧光笔后
		// 把画笔的细线档也带粗。
		if s.kind == shapeHighlighter {
			o.curHiWidth = s.width
		} else {
			o.curWidth = s.width
		}
	}
	if s.fontSize > 0 {
		o.curFontSize = s.fontSize
	}
}

// beginShapeMove 开始拖动第 i 个图形。
func (o *Overlay) beginShapeMove(hwnd uintptr, i, x, y int) {
	if i < 0 || i >= len(o.shapes) {
		return
	}
	o.pushHistory()
	o.drag = dragMoveShape
	o.moveIndex = i
	o.moveOrig = o.shapes[i]
	o.dragFrom = pt{x, y}
	procSetCapture.Call(hwnd)
}

// moveShapeTo 把正在拖动的图形按光标位移摆到该在的位置。
//
// 每帧都从 moveOrig 重新算绝对位置（而不是逐帧累加 dx/dy）：
// 累加会把「被边界夹住的那几帧」的损失带下去，手感上表现为拖回来时对不上。
func (o *Overlay) moveShapeTo(x, y int) {
	if o.moveIndex < 0 || o.moveIndex >= len(o.shapes) {
		return
	}
	b := o.shapeBounds(&o.moveOrig)
	if b.Empty() {
		return
	}
	dx := x - o.dragFrom.x
	dy := y - o.dragFrom.y
	// 位移夹到「图形整体不越出选区」：拖出去就再也看不见、也点不回来了。
	dx = clampSpan(b.X+dx, o.sel.X, o.sel.W, b.W) - b.X
	dy = clampSpan(b.Y+dy, o.sel.Y, o.sel.H, b.H) - b.Y

	s := o.moveOrig
	s.x0, s.y0 = s.x0+dx, s.y0+dy
	s.x1, s.y1 = s.x1+dx, s.y1+dy
	// 自由笔迹的采样点也整体平移，否则移动后只剩首尾在动、路径留在原地。
	if n := len(s.points); n > 0 {
		pts := make([]pt, n)
		for i, p := range s.points {
			pts[i] = pt{p.x + dx, p.y + dy}
		}
		s.points = pts
	}
	o.shapes[o.moveIndex] = s
}

// endShapeMove 结束图形拖动：没真的动过就把刚压的历史弹掉。
func (o *Overlay) endShapeMove() {
	if o.moveIndex >= 0 && o.moveIndex < len(o.shapes) && shapeEqual(&o.shapes[o.moveIndex], &o.moveOrig) {
		o.dropLastHistory()
	}
	o.moveIndex = -1
}

// ===== 选中标注的缩放与弯曲 =====

// shapeGeomRect 图形的几何外接矩形（不含线宽 padding）。
// 缩放手柄钉在几何角点上，比 shapeBounds（带线宽）更贴近用户看到的形状边缘。
func (o *Overlay) shapeGeomRect(s *shape) Rect {
	switch {
	case s.kind == shapeNumber:
		r := numberRadius(s) + numberOutline + 2
		return Rect{X: s.x0 - r, Y: s.y0 - r, W: r * 2, H: r * 2}
	case s.kind == shapeText:
		return o.textBounds(s)
	case s.kind == shapePen || s.kind == shapeHighlighter:
		return pointsBounds(s.points, s.x0, s.y0, s.x1, s.y1)
	case s.kind == shapeSpotlight:
		rad := spotlightRadius(s)
		return Rect{X: s.x0 - rad, Y: s.y0 - rad, W: rad * 2, H: rad * 2}
	case s.kind == shapeArrow:
		r := normRect(s.x0, s.y0, s.x1, s.y1)
		if s.bend != 0 {
			r = unionPt(r, arrowBendHandle(s))
		}
		return r
	default:
		return normRect(s.x0, s.y0, s.x1, s.y1)
	}
}

// shapeHandle 是选中标注上的一个可拖控制点：p 是位置，corner 是编号。
// 角点编号 0=NW 1=NE 2=SW 3=SE；线 / 箭头用 0=起点 1=终点。
type shapeHandle struct {
	p      pt
	corner int
}

// shapeHandlePts 列出选中标注可拖的控制点。
//
// 各类型策略：
//   - 矩形 / 椭圆 / 马赛克 / 笔迹：几何外接矩形的 4 个角（缩放包围盒）
//   - 线 / 箭头：两个真实端点（拖哪个端点就移哪个，比拖包围盒直观）
//   - 文字：只有右下角（文字锚定左上角，拖右下角即改字号）
//   - 序号 / 聚光灯：圆外接框的 4 个角（从圆心按比例缩放半径）
func (o *Overlay) shapeHandlePts() []shapeHandle {
	s := &o.shapes[o.selected]
	switch s.kind {
	case shapeLine, shapeArrow:
		return []shapeHandle{{pt{s.x0, s.y0}, 0}, {pt{s.x1, s.y1}, 1}}
	case shapeText:
		r := o.shapeGeomRect(s)
		return []shapeHandle{{pt{r.X + r.W - 1, r.Y + r.H - 1}, 3}}
	default:
		r := o.shapeGeomRect(s)
		return []shapeHandle{
			{pt{r.X, r.Y}, 0},
			{pt{r.X + r.W - 1, r.Y}, 1},
			{pt{r.X, r.Y + r.H - 1}, 2},
			{pt{r.X + r.W - 1, r.Y + r.H - 1}, 3},
		}
	}
}

// drawShapeHandles 在选中标注上画缩放控制点与弯曲箭头的中点手柄。
// 调用前提：o.selected 有效（drawShapeSelection 的调用方已保证）。
func (o *Overlay) drawShapeHandles() {
	if o.selected < 0 || o.selected >= len(o.shapes) || o.activeTool != toolNone {
		return
	}
	p := o.screenPainter()
	for _, h := range o.shapeHandlePts() {
		r := Rect{X: h.p.x - 3, Y: h.p.y - 3, W: 7, H: 7}
		p.fillRect(r, colHandleBg)
		p.strokeRect(r, 1, colHandleEdge)
	}
	if s := &o.shapes[o.selected]; s.kind == shapeArrow {
		bh := arrowBendHandle(s)
		p.fillCircle(bh.x, bh.y, 5, colHandleEdge)
		p.fillCircle(bh.x, bh.y, 3, colHandleBg)
	}
}

// hitShapeResizeHandle 命中选中标注的控制点，返回编号。
func (o *Overlay) hitShapeResizeHandle(x, y int) (int, bool) {
	if o.selected < 0 || o.selected >= len(o.shapes) || o.activeTool != toolNone {
		return 0, false
	}
	for _, h := range o.shapeHandlePts() {
		if absInt(x-h.p.x) <= handleGrip && absInt(y-h.p.y) <= handleGrip {
			return h.corner, true
		}
	}
	return 0, false
}

// hitBendHandle 命中弯曲箭头的中点手柄（命中容差比角点大一档，
// 弯曲手柄是圆点、目标更小，且点在线中段附近时「弯曲」优先于「移动」）。
func (o *Overlay) hitBendHandle(x, y int) bool {
	if o.selected < 0 || o.selected >= len(o.shapes) || o.activeTool != toolNone {
		return false
	}
	s := &o.shapes[o.selected]
	if s.kind != shapeArrow {
		return false
	}
	bh := arrowBendHandle(s)
	return absInt(x-bh.x) <= handleGrip+2 && absInt(y-bh.y) <= handleGrip+2
}

// beginShapeResize 开始拖角点缩放选中标注（历史在开始时压，没动过再弹）。
func (o *Overlay) beginShapeResize(hwnd uintptr, corner int) {
	if o.selected < 0 || o.selected >= len(o.shapes) {
		return
	}
	o.pushHistory()
	o.drag = dragResizeShape
	o.resizeCorner = corner
	o.moveIndex = o.selected
	o.moveOrig = o.shapes[o.selected]
	procSetCapture.Call(hwnd)
}

// beginShapeBend 开始拖弯曲手柄改箭头弧度。
func (o *Overlay) beginShapeBend(hwnd uintptr) {
	if o.selected < 0 || o.selected >= len(o.shapes) {
		return
	}
	o.pushHistory()
	o.drag = dragBendShape
	o.moveIndex = o.selected
	o.moveOrig = o.shapes[o.selected]
	procSetCapture.Call(hwnd)
}

// resizeShapeTo 按光标位置缩放正在拖的标注。所有计算都从 moveOrig 重放
// （与 moveShapeTo 同思路：累加会把边界夹住的损失带下去，手感对不上）。
func (o *Overlay) resizeShapeTo(x, y int) {
	i := o.moveIndex
	if i < 0 || i >= len(o.shapes) {
		return
	}
	orig := o.moveOrig
	s := orig
	// 光标夹回选区内：缩放出的图形不许伸出选区（拖出去就点不回来了）。
	x = clampInt(x, o.sel.X+1, o.sel.X+o.sel.W-1)
	y = clampInt(y, o.sel.Y+1, o.sel.Y+o.sel.H-1)

	switch orig.kind {
	case shapeRect, shapeEllipse, shapeMosaic:
		// 锚定对角，把拖的角挪到光标处；x0/y0 存储不要求有序（绘制走 normRect）。
		r := o.shapeGeomRect(&orig)
		ax, ay := anchorCorner(r, o.resizeCorner)
		s.x0, s.x1 = ax, x
		s.y0, s.y1 = ay, y

	case shapePen, shapeHighlighter:
		// 自由笔迹：以锚角为原点按比例缩放整条路径（拖过的方向放大、反向镜像）。
		r := o.shapeGeomRect(&orig)
		ax, ay := anchorCorner(r, o.resizeCorner)
		fx, fy := axisScale(r, ax, ay, x, y)
		s.x0 = ax + int(math.Round(float64(orig.x0-ax)*fx))
		s.y0 = ay + int(math.Round(float64(orig.y0-ay)*fy))
		s.x1 = ax + int(math.Round(float64(orig.x1-ax)*fx))
		s.y1 = ay + int(math.Round(float64(orig.y1-ay)*fy))
		if n := len(orig.points); n > 0 {
			pts := make([]pt, n)
			for k, p := range orig.points {
				pts[k] = pt{
					ax + int(math.Round(float64(p.x-ax)*fx)),
					ay + int(math.Round(float64(p.y-ay)*fy)),
				}
			}
			s.points = pts
		}

	case shapeLine, shapeArrow:
		// 线 / 箭头拖的是真实端点：哪个端点的手柄被拖就移哪个，另一端钉住。
		if o.resizeCorner == 0 {
			s.x0, s.y0 = x, y
		} else {
			s.x1, s.y1 = x, y
		}

	case shapeText:
		// 文字锚定左上角，拖右下角按距离比例改字号（其余角点不响应）。
		if o.resizeCorner != 3 {
			return
		}
		r := o.shapeGeomRect(&orig)
		f := radialScale(r.X, r.Y, r.X+r.W-1, r.Y+r.H-1, x, y)
		s.fontSize = clampInt(int(math.Round(float64(orig.fontSize)*f)), 8, 128)

	case shapeNumber:
		// 序号圆心钉住，按比例改字号（半径由字号推出，见 numberRadius）。
		r := o.shapeGeomRect(&orig)
		cx, cy := cornerPt(r, o.resizeCorner)
		f := radialScale(orig.x0, orig.y0, cx, cy, x, y)
		s.fontSize = clampInt(int(math.Round(float64(orig.fontSize)*f)), 8, 128)

	case shapeSpotlight:
		// 聚光灯圆心钉住，按比例改半径（x1/y1 相对圆心等比缩放）。
		r := o.shapeGeomRect(&orig)
		cx, cy := cornerPt(r, o.resizeCorner)
		f := radialScale(orig.x0, orig.y0, cx, cy, x, y)
		s.x1 = s.x0 + int(math.Round(float64(orig.x1-orig.x0)*f))
		s.y1 = s.y0 + int(math.Round(float64(orig.y1-orig.y0)*f))
	}
	o.shapes[i] = s
}

// bendShapeTo 按光标位置改弯曲箭头的弧高：光标到直线段的有向垂直距离就是 bend。
func (o *Overlay) bendShapeTo(x, y int) {
	i := o.moveIndex
	if i < 0 || i >= len(o.shapes) {
		return
	}
	lim := o.sel.W
	if o.sel.H > lim {
		lim = o.sel.H
	}
	s := o.moveOrig
	s.bend = clampInt(arrowBendAt(&o.moveOrig, x, y), -lim, lim)
	o.shapes[i] = s
}

// anchorCorner 返回几何矩形的对角锚点（拖 NW 时锚 SE，以此类推）。
func anchorCorner(r Rect, corner int) (int, int) {
	ax, ay := r.X+r.W, r.Y+r.H
	if corner&1 == 1 {
		ax = r.X
	}
	if corner&2 == 2 {
		ay = r.Y
	}
	return ax, ay
}

// cornerPt 返回几何矩形的第 corner 个角点坐标。
func cornerPt(r Rect, corner int) (int, int) {
	x := r.X
	if corner&1 == 1 {
		x = r.X + r.W - 1
	}
	y := r.Y
	if corner&2 == 2 {
		y = r.Y + r.H - 1
	}
	return x, y
}

// axisScale 以 (ax, ay) 为原点，按拖动目标算 x / y 两个方向的比例因子。
// 原矩形在该方向退化（宽或高为 0）时不缩放（因子 1）。
func axisScale(r Rect, ax, ay, x, y int) (float64, float64) {
	fx, fy := 1.0, 1.0
	if dx := r.X + r.W - ax; dx > 0 {
		fx = float64(x-ax) / float64(dx)
	}
	if dy := r.Y + r.H - ay; dy > 0 {
		fy = float64(y-ay) / float64(dy)
	}
	return fx, fy
}

// radialScale 以 (cx, cy) 为中心，按「拖前角点距离 → 光标距离」的比例。
// 距离为 0（光标压在中心）时返回 1，避免除零把半径缩没。
func radialScale(cx, cy, ox, oy, x, y int) float64 {
	d0 := math.Hypot(float64(ox-cx), float64(oy-cy))
	if d0 < 1 {
		return 1
	}
	return math.Hypot(float64(x-cx), float64(y-cy)) / d0
}

// nextNumber 返回下一个该放的序号。
//
// 从现存序号里取最大值 +1，而不是维护一个只增的计数器：撤销 / 删除之后再放
// 能补回刚消失的号，不会留下「1、2、4」这种跳号，也不需要把计数器塞进快照。
func (o *Overlay) nextNumber() int {
	n := 1
	for i := range o.shapes {
		if o.shapes[i].kind == shapeNumber && o.shapes[i].num >= n {
			n = o.shapes[i].num + 1
		}
	}
	return n
}

// nudgeCursor 用方向键微移系统光标（Ctrl+方向键，框选阶段）。
// 坐标夹回覆盖层范围内；SetCursorPos 自带派发 WM_MOUSEMOVE，取色镜、
// 窗口吸附高亮都会跟着光标走。高速连按时鼠标消息可能被系统合并，
// 主动排一帧保证画面一定跟上。
func (o *Overlay) nudgeCursor(vk uintptr) {
	step := 1
	if keyPressed(vkShift) {
		step = 10
	}
	x, y := o.mouseX, o.mouseY
	switch vk {
	case vkLeft:
		x -= step
	case vkRight:
		x += step
	case vkUp:
		y -= step
	case vkDown:
		y += step
	}
	x = clampInt(x, 0, o.bounds.W-1)
	y = clampInt(y, 0, o.bounds.H-1)
	if x == o.mouseX && y == o.mouseY {
		return
	}
	procSetCursorPos.Call(uintptr(o.bounds.X+x), uintptr(o.bounds.Y+y))
	o.requestFrame()
}

// reorderSelected 把选中的图形在图层顺序里上移（delta<0）或下移（delta>0）。
//
// o.shapes 是按绘制顺序排列的切片，末尾在最上层——交换下标就是换层级。
// 换完让选中跟着图形走（下标变了），撤销压历史：层级也是可撤销的操作。
func (o *Overlay) reorderSelected(delta int) bool {
	i := o.selected
	if i < 0 || i >= len(o.shapes) {
		return false
	}
	j := i + delta
	if j < 0 || j >= len(o.shapes) {
		return false // 已在最顶 / 最底，不动也不报错
	}
	o.pushHistory()
	o.shapes[i], o.shapes[j] = o.shapes[j], o.shapes[i]
	o.selected = j
	if o.moveIndex == i {
		o.moveIndex = j
	}
	return true
}

// deleteSelected 删除当前选中的图形，返回是否删掉了东西。
func (o *Overlay) deleteSelected() bool {
	i := o.selected
	if i < 0 || i >= len(o.shapes) {
		return false
	}
	o.pushHistory()
	o.shapes = append(o.shapes[:i], o.shapes[i+1:]...)
	o.selected = -1
	o.moveIndex = -1
	return true
}

// pruneShapes 丢掉完全落在选区之外的图形。
//
// 用在选框被移动 / 缩放之后。图形是钉在图像像素上的（改框不会跟着挪，
// 这正是为了让标注始终和它标注的内容对齐），但落到框外的那些已经不在最终结果里了，
// 留在表里只会让「撤销」弹掉一个用户根本看不见的东西。
func (o *Overlay) pruneShapes() {
	kept := o.shapes[:0]
	for i := range o.shapes {
		if o.shapeBounds(&o.shapes[i]).intersect(o.sel).Empty() {
			continue
		}
		kept = append(kept, o.shapes[i])
	}
	if len(kept) != len(o.shapes) {
		o.shapes = kept
		o.clampSelected()
	}
}

// drawShapeSelection 给选中的图形套一圈虚线框，并附一条操作提示。
//
// 提示不是装饰：选中 / 移动 / 删除这三个能力没有任何工具栏按钮承载，
// 不写出来用户不会知道「点一下图形就能拖」，也不知道 Delete 能删。
func (o *Overlay) drawShapeSelection(b Rect) {
	if b.Empty() {
		return
	}
	const pad = 2
	box := Rect{X: b.X - pad, Y: b.Y - pad, W: b.W + pad*2, H: b.H + pad*2}
	box = box.intersect(Rect{X: 0, Y: 0, W: o.bounds.W, H: o.bounds.H})
	if box.Empty() {
		return
	}
	o.screenPainter().dashedRect(box, colSelectBox)
	o.drawShapeHandles()
	o.drawShapeHint(box)
}

// shapeHintMessage 选中图形的操作提示文案；箭头额外提示弯曲手柄。
func (o *Overlay) shapeHintMessage() string {
	if o.selected >= 0 && o.selected < len(o.shapes) && o.shapes[o.selected].kind == shapeArrow {
		return shapeHintText + " · 中点圆点拖弯"
	}
	return shapeHintText
}

// shapeHintText 是选中图形后的操作提示。
const shapeHintText = "拖动移动 · 角点缩放 · Ctrl+[ ] 层级 · Delete 删除"

// drawShapeHint 在被选中图形下方（放不下则上方）画一条深色提示条。
// shapeHintRect 返回选中图形旁那个操作提示框的位置与尺寸。
// 与 drawShapeHint 共用同一份摆放算法（footprint 要照它算脏区）。
func (o *Overlay) shapeHintRect(b Rect) Rect {
	const (
		h     = 20
		fontH = 13
		padX  = 10
	)
	tw, th := o.textSize(o.shapeHintMessage(), fontH)
	if tw <= 0 || th <= 0 {
		return Rect{}
	}
	w := tw + padX*2
	x := b.X
	y := b.Y + b.H + 6
	if y+h > o.bounds.H {
		y = b.Y - h - 6
	}
	x = clampInt(x, 0, maxInt(0, o.bounds.W-w))
	y = clampInt(y, 0, maxInt(0, o.bounds.H-h))
	return Rect{X: x, Y: y, W: w, H: h}
}

func (o *Overlay) drawShapeHint(b Rect) {
	const (
		fontH = 13
		padX  = 10
	)
	box := o.shapeHintRect(b)
	if box.Empty() {
		return
	}

	p := o.screenPainter()
	p.fillRoundRect(box, 4, colHintBg)
	inner := Rect{X: box.X + padX, Y: box.Y, W: box.W - padX*2, H: box.H}
	o.drawTextVCentered(p, o.shapeHintMessage(), inner, fontH, colHintText)
}

// clampSpan 把一个跨度为 size 的区间起点限制在 [lo, lo+span] 之内。
// size > span（图形比选区还大）时退化为「起点落在 [lo+span-size, lo]」，
// 两端交换后再夹。
func clampSpan(v, lo, span, size int) int {
	a, b := lo, lo+span-size
	if a > b {
		a, b = b, a
	}
	return clampInt(v, a, b)
}

func (o *Overlay) setTool(t toolID) {
	if o.activeTool == t {
		o.activeTool = toolNone
	} else {
		o.activeTool = t
	}
	o.redraw()
}

// ===== 交互 =====

func (o *Overlay) onLButtonDown(hwnd uintptr, x, y int) {
	o.mouseX, o.mouseY, o.mouseIn = x, y, true

	// 吸附高亮的使命是「按下之前先告诉用户会选到哪」，按下即收。
	// 同时把它记成候选：松手时若几乎没拖动过，就把它当作「点选整个窗口」。
	o.pendingSnap, o.pendingSnapOK = o.snap, o.snapOK && o.snap.Contains(x, y)
	o.snapOK = false

	if o.ti.active {
		// 输入中点在工具条 / 弹出面板上：不提交输入，让工具条照常工作，
		// 之后把焦点交还输入框。这样「编辑一条文字时顺手改颜色 / 字号」一次做完。
		if o.onChromeClickIfHit(x, y) {
			o.refocusTextInput()
			return
		}
		// 其它任何位置（含选区、选区外）的点击都视为「确认输入」。
		// 输入窗带 WS_EX_TRANSPARENT，鼠标会穿透到覆盖层，所以连原来
		// 「点在输入框上」的那块区域现在也会走到这里，行为统一。
		// 顺带收起面板：面板开着时点空白只提交输入、不关面板会显得迟钝。
		o.panel = panelNone
		o.commitTextInput()
		return
	}

	if o.phase == phaseAdjusting {
		if o.onChromeClick(x, y) {
			return
		}
		if m, ok := o.hitHandle(x, y); ok {
			o.beginFrameDrag(hwnd, m, x, y)
			return
		}
		// 选中标注的控制点 / 弯曲手柄优先于「点图形移动」：
		// 手柄都压在图形自身上，不先判就永远轮不到缩放 / 弯曲。
		// 选框控制点已在上面先判（选框缩放优先，二者贴边时选框赢）。
		if o.activeTool == toolNone {
			if c, ok := o.hitShapeResizeHandle(x, y); ok {
				o.beginShapeResize(hwnd, c)
				o.dragFrom = pt{x, y}
				return
			}
			if o.hitBendHandle(x, y) {
				o.beginShapeBend(hwnd)
				o.dragFrom = pt{x, y}
				return
			}
		}
		if o.sel.Contains(x, y) {
			switch {
			case o.activeTool == toolText:
				// 文字不走拖拽：落点即锚点，随后弹输入窗。
				// 点在已有文字上则进编辑态（改它），点在空白才新建。
				if i := o.hitTextAt(x, y); i >= 0 {
					o.editTextShape(i)
					return
				}
				o.showTextInput(x, y)
				return
			case o.activeTool == toolNumber:
				// 序号不走拖拽：落点即圆心。命中已有标注时让位给「选中 + 移动」，
				// 否则想在密集标注区拖一下会不停叠出新圆。
				if i := o.hitShapeAt(x, y); i >= 0 {
					o.selectShape(i)
					o.beginShapeMove(hwnd, i, x, y)
					o.redraw()
					return
				}
				o.pushHistory()
				o.selected = -1
				o.shapes = append(o.shapes, shape{
					kind:     shapeNumber,
					x0:       x,
					y0:       y,
					x1:       x,
					y1:       y,
					width:    o.curWidth,
					color:    o.curColor,
					fontSize: o.curFontSize,
					num:      o.nextNumber(),
				})
				o.redraw()
				return
			case o.activeTool != toolNone:
				// 拖出一笔新的标注。历史先压一份，松手时若这笔太小被丢弃再弹掉。
				// 顺带清掉已有选中：正在画新的，旧的那个虚线框留着只会混乱。
				o.selected = -1
				o.pushHistory()
				o.drag = dragShape
				draft := &shape{
					kind:  shapeKindOf(o.activeTool),
					x0:    x,
					y0:    y,
					x1:    x,
					y1:    y,
					width: o.curWidth,
					color: o.curColor,
				}
				switch draft.kind {
				case shapePen, shapeHighlighter:
					// 自由笔迹：起点先入列，拖动过程持续采样。
					draft.points = []pt{{x, y}}
					if draft.kind == shapeHighlighter {
						// 荧光笔用自己的宽线档（比画笔粗），颜色跟调色板走。
						draft.width = o.curHiWidth
					}
				case shapeSpotlight:
					// 聚光灯是单焦点：画新的先移除旧的，避免多圆互相覆盖。
					kept := o.shapes[:0]
					for _, sp := range o.shapes {
						if sp.kind != shapeSpotlight {
							kept = append(kept, sp)
						}
					}
					o.shapes = kept
				}
				o.draft = draft
			default:
				// 没有激活绘制工具时，点在已有标注上 = 选中并拖动它。
				// 选中 / 移动 / 删除只有这一个入口，所以刻意不给绘制工具让路：
				// 否则一个画满整框的矩形会把里面所有图形都变成点不着的。
				if i := o.hitShapeAt(x, y); i >= 0 {
					o.selectShape(i)
					o.beginShapeMove(hwnd, i, x, y)
					o.redraw()
					return
				}
				o.selected = -1
				o.beginFrameDrag(hwnd, dragMove, x, y)
			}
			procSetCapture.Call(hwnd)
			return
		}
	}

	// 点在选区之外（或还没选区）→ 重开一个框，顺带清掉上一轮标注
	o.phase = phaseSelecting
	o.sel = Rect{X: x, Y: y}
	o.dragOrig = Rect{X: x, Y: y}
	o.dragFrom = pt{x, y}
	o.drag = dragNew
	o.activeTool = toolNone
	o.panel = panelNone
	o.hoverIdx = -1
	o.selected = -1
	o.shapes = o.shapes[:0]
	o.history = o.history[:0]
	o.future = o.future[:0]
	o.draft = nil
	procSetCapture.Call(hwnd)
	o.redraw()
}

// beginFrameDrag 开始一次选框平移 / 缩放。
//
// 历史先压一份（选区与图形一起进快照），松手时若框其实没动过再弹掉——
// 单纯点一下空白不该占一个撤销位。
func (o *Overlay) beginFrameDrag(hwnd uintptr, mode dragMode, x, y int) {
	o.pushHistory()
	o.frameOrig = o.sel
	o.drag = mode
	o.dragOrig = o.sel
	o.dragFrom = pt{x, y}
	procSetCapture.Call(hwnd)
}

// onChromeClick 处理落在工具条与弹出面板上的点击（普通态）。
// 返回 true 表示这次点击已被消费，调用方不该再继续别的判定。
//
// 「整条 bar 都要消费掉」（含按钮之间的内边距与分隔格）是必须的：
// 否则点在缝隙上会掉进下面「重开框」的分支，把已有选区清掉。
func (o *Overlay) onChromeClick(x, y int) bool {
	if o.phase != phaseAdjusting || o.scrollMode {
		return false
	}
	if o.panel != panelNone {
		pr := o.panelRect()
		if pr.Contains(x, y) {
			o.onPanelClick(pr, x, y)
			return true
		}
		// 点在面板外 → 关掉面板，本次点击不再有别的含义（与 Snipaste 一致，
		// 避免「关面板顺手把选区推了」的误操作）。
		o.panel = panelNone
		o.redraw()
		return true
	}
	if lay := o.layoutToolbar(o.sel); lay.bar.Contains(x, y) {
		if i := lay.hit(x, y); i >= 0 {
			o.onToolbarClick(i)
		}
		return true
	}
	return false
}

// onChromeClickIfHit 只消费真正命中工具条或弹出面板内部的点击。
//
// 与 onChromeClick 的差别：它不会因为「点在面板外」就顺手关面板——
// 调用它的场景是文字输入中，那里「点空白」要留给「提交输入」。
func (o *Overlay) onChromeClickIfHit(x, y int) bool {
	if o.phase != phaseAdjusting || o.scrollMode {
		return false
	}
	if o.panel != panelNone {
		if pr := o.panelRect(); pr.Contains(x, y) {
			o.onPanelClick(pr, x, y)
			return true
		}
		return false
	}
	if lay := o.layoutToolbar(o.sel); lay.bar.Contains(x, y) {
		if i := lay.hit(x, y); i >= 0 {
			o.onToolbarClick(i)
		}
		return true
	}
	return false
}

// onLButtonDblClk 处理双击：命中文字即进入编辑，与当前工具无关。
//
// 这是「点一下再编辑」的第二条路径（第一条是文字工具下的单击，见 onLButtonDown）。
// 之所以还要双击：只想改一条旧文字时，先去工具条切到文字工具、点完再切回来太绕。
func (o *Overlay) onLButtonDblClk(x, y int) {
	o.mouseX, o.mouseY, o.mouseIn = x, y, true
	if o.phase != phaseAdjusting {
		return
	}

	i := o.hitTextAt(x, y)
	if i < 0 {
		return
	}
	// 已经在编辑这一条：别重开，否则会把用户刚敲的字全选覆盖掉。
	if o.ti.active && o.ti.editIndex == i {
		return
	}

	// 双击的第一次 WM_LBUTTONDOWN 已经走过 onLButtonDown 了：文字工具下它会弹出一个
	// 空输入窗，其它工具下可能已经拉起选区平移；文字工具之外还可能留下半笔草稿。
	// 进编辑态之前先把这些全部撤掉。
	if o.ti.active {
		o.cancelTextInput()
	}
	procReleaseCapture.Call()
	o.drag = dragNone
	o.draft = nil
	o.editTextShape(i)
}

func (o *Overlay) onMouseMove(x, y int) {
	before := o.frameKey()
	o.mouseX, o.mouseY, o.mouseIn = x, y, true

	// 鼠标一动就复位滚轮切层：层级是「光标下的栈」，光标换了栈就该从头数。
	// 拖拽中不复位（拖选框时滚轮位置无意义且不该抖动）。
	if o.drag == dragNone && o.snapWheelIdx != 0 {
		o.snapWheelIdx = 0
	}

	switch {
	case o.drag == dragNew:
		o.sel = normRect(o.dragFrom.x, o.dragFrom.y, x, y)
		o.snapOK = false
	case o.drag == dragShape:
		if o.draft != nil {
			o.draft.x1, o.draft.y1 = x, y
			if o.draft.kind == shapePen || o.draft.kind == shapeHighlighter {
				// 自由笔迹采样：与上一个点距离 >=2px 才记，避免鼠标停留在同一点
				// 时堆出一长串重复点（既费内存又让逐段 line 白画）。
				n := len(o.draft.points)
				if n == 0 || absInt(o.draft.points[n-1].x-x)+absInt(o.draft.points[n-1].y-y) >= 2 {
					o.draft.points = append(o.draft.points, pt{x, y})
				}
			}
		}
	case o.drag == dragMoveShape:
		o.moveShapeTo(x, y)
	case o.drag == dragResizeShape:
		o.resizeShapeTo(x, y)
	case o.drag == dragBendShape:
		o.bendShapeTo(x, y)
	case o.drag != dragNone:
		o.applyDrag(x, y)
	default:
		o.updateHover(x, y)
	}

	o.applyCursor(x, y)
	// 拖拽中画面每帧都在变（选区 / 草稿 / 十字辅助线），无条件排帧；
	// 非拖拽时先比一眼关键状态——光标在空白处划来划去、什么都没变，
	// 以前也要走一整遍整帧 memcpy + 全屏提交。
	//
	// 取色卡是唯一的例外：它跟着光标走，坐标变化不在 frameKey 里（frameKey 刻意
	// 不含坐标），所以卡片可见时必须每次移动都出帧。pickerDrawn 覆盖「这一帧刚
	// 隐藏」的情况——不出帧的话，上一帧的卡片会一直留在屏幕上。
	if o.drag != dragNone || o.colorCardVisible() || o.pickerDrawn || o.frameKey() != before {
		o.requestFrame()
	}
}

// updateHover 更新悬停态：工具条高亮 + 光标下窗口的吸附候选。
func (o *Overlay) updateHover(x, y int) {
	hover := -1
	if o.phase == phaseAdjusting {
		hover = o.layoutToolbar(o.sel).hit(x, y)
	}
	o.hoverIdx = hover

	// 先留住上一帧的吸附结果：连续的 mousemove 绝大多数还在同一个窗口里。
	// 短 TTL 内直接复用，省掉每条消息一次「从 z 序顶端遍历上百个窗口」。
	// TTL 是正确性兜底——期间若有窗口被切换/关闭/移动，最多 120ms 后就会重查。
	prevOK, prevElem := o.snapOK, o.snapElement
	o.snapOK = false
	// 工具条 / 弹出面板 / 正在输入文字时不做吸附：这些场景下光标下方是什么窗口
	// 与用户当下要做的事无关，一个跟着跑的窗口框只会干扰。
	if hover >= 0 || o.ti.active || !o.panelRect().Empty() {
		return
	}
	// 选区内部也不吸附——那是标注的地盘。
	if !o.sel.Empty() && o.sel.Contains(x, y) {
		return
	}
	// 按住 Ctrl 下钻到元素级（光标下的子控件），默认整窗。
	elem := keyPressed(vkControl)
	if prevOK && elem == prevElem && !o.snap.Empty() && o.snap.Contains(x, y) &&
		time.Since(o.snapCheckedAt) < snapCacheTTL {
		o.snapOK = true
		return
	}
	if r, ok := o.snapTargetAt(o.bounds.X+x, o.bounds.Y+y, elem); ok {
		o.snap = Rect{X: r.X - o.bounds.X, Y: r.Y - o.bounds.Y, W: r.W, H: r.H}
		o.snapOK = true
		o.snapCheckedAt = time.Now()
		o.snapElement = elem
	}
}

func (o *Overlay) onLButtonUp(x, y int) {
	procReleaseCapture.Call()

	switch o.drag {
	case dragNew:
		o.drag = dragNone
		switch {
		case o.sel.W >= minSelectExtent && o.sel.H >= minSelectExtent:
			// 正常拖出的选区，保持不变。
		case o.pendingSnapOK:
			// 按下了但几乎没拖动，且光标下有个可吸附的窗口 → 当作「点选整个窗口」。
			// 这是窗口吸附的实际生效点：拖 = 自由框选，点一下 = 整个窗口。
			o.sel = o.pendingSnap
		default:
			// 误触：回到等待框选的状态，不结束会话。
			o.sel = Rect{}
			o.phase = phaseSelecting
			return
		}
		if o.recordMode {
			// 框选即录（Ctrl+Alt+Shift+R / Ctrl+Alt+Shift+M 链路）：选区一落定立刻开始
			// 录制，不进标注态。startRecording(Mp4) 会在收尾时 deliver，
			// 本函数到此为止。
			if o.recMp4 {
				o.startRecordingMp4()
			} else {
				o.startRecording()
			}
			return
		}
		o.phase = phaseAdjusting
	case dragShape:
		o.drag = dragNone
		if o.draft != nil {
			if o.draft.meaningful() {
				// 刻意不自动选中刚画的这一笔：选中会带出一条操作提示，
				// 每画一笔弹一次太吵；要移动它，点它一下即可。
				o.shapes = append(o.shapes, *o.draft)
			} else {
				// 太小的一笔被丢弃 → 刚压的历史也一并弹掉。
				o.dropLastHistory()
			}
			o.draft = nil
		}
	case dragMoveShape, dragResizeShape, dragBendShape:
		o.drag = dragNone
		o.endShapeMove()
	case dragMove,
		dragResizeNW, dragResizeN, dragResizeNE,
		dragResizeE, dragResizeSE, dragResizeS, dragResizeSW, dragResizeW:
		o.drag = dragNone
		// 选框真的动过才裁剪图形；没动过就把它白占的那个撤销位弹掉。
		if o.sel == o.frameOrig {
			o.dropLastHistory()
		} else {
			o.pruneShapes()
		}
	default:
		o.drag = dragNone
	}

	o.pendingSnapOK = false
	o.hoverIdx = -1
	// 松手后光标往往还停在原处，这里补一次悬停计算，
	// 否则「刚刚选中的那个窗口」的高亮要等下一次移动鼠标才出现。
	if o.phase == phaseSelecting {
		o.updateHover(x, y)
	}
	o.applyCursor(x, y)
	o.redraw()
}

// applyDrag 处理选框平移与八向缩放。
func (o *Overlay) applyDrag(x, y int) {
	orig := o.dragOrig
	l, t := orig.X, orig.Y
	r, b := orig.X+orig.W, orig.Y+orig.H

	switch o.drag {
	case dragMove:
		dx := x - o.dragFrom.x
		dy := y - o.dragFrom.y
		l, r = l+dx, r+dx
		t, b = t+dy, b+dy
		// 平移时保持尺寸不变，整体夹回屏幕内
		if l < 0 {
			r -= l
			l = 0
		}
		if r > o.bounds.W {
			l -= r - o.bounds.W
			r = o.bounds.W
		}
		if t < 0 {
			b -= t
			t = 0
		}
		if b > o.bounds.H {
			t -= b - o.bounds.H
			b = o.bounds.H
		}
	case dragResizeNW:
		l, t = x, y
	case dragResizeN:
		t = y
	case dragResizeNE:
		r, t = x, y
	case dragResizeE:
		r = x
	case dragResizeSE:
		r, b = x, y
	case dragResizeS:
		b = y
	case dragResizeSW:
		l, b = x, y
	case dragResizeW:
		l = x
	}

	l = clampInt(l, 0, o.bounds.W-1)
	t = clampInt(t, 0, o.bounds.H-1)
	r = clampInt(r, 1, o.bounds.W)
	b = clampInt(b, 1, o.bounds.H)

	// 缩放时以对边为锚，不允许把框翻过来
	if r-l < minSelectExtent {
		if o.drag == dragResizeNW || o.drag == dragResizeW || o.drag == dragResizeSW {
			l = maxInt(0, r-minSelectExtent)
		} else {
			r = l + minSelectExtent
			if r > o.bounds.W {
				r = o.bounds.W
				l = r - minSelectExtent
			}
		}
	}
	if b-t < minSelectExtent {
		if o.drag == dragResizeNW || o.drag == dragResizeN || o.drag == dragResizeNE {
			t = maxInt(0, b-minSelectExtent)
		} else {
			b = t + minSelectExtent
			if b > o.bounds.H {
				b = o.bounds.H
				t = b - minSelectExtent
			}
		}
	}

	o.sel = Rect{X: l, Y: t, W: r - l, H: b - t}
}

// hitHandle 判断点是否落在某个控制点的命中范围内。
func (o *Overlay) hitHandle(x, y int) (dragMode, bool) {
	if o.sel.Empty() {
		return dragNone, false
	}
	modes := [8]dragMode{
		dragResizeNW, dragResizeN, dragResizeNE,
		dragResizeW, dragResizeE,
		dragResizeSW, dragResizeS, dragResizeSE,
	}
	pts := handlePoints(o.sel)
	for i, p := range pts {
		if absInt(x-p.x) <= handleGrip && absInt(y-p.y) <= handleGrip {
			return modes[i], true
		}
	}
	return dragNone, false
}

func cursorForHandle(m dragMode) uintptr {
	switch m {
	case dragResizeNW, dragResizeSE:
		return idcSizeNWSE
	case dragResizeNE, dragResizeSW:
		return idcSizeNESW
	case dragResizeN, dragResizeS:
		return idcSizeNS
	case dragResizeE, dragResizeW:
		return idcSizeWE
	}
	return idcSizeAll
}

func (o *Overlay) applyCursor(x, y int) {
	id := uintptr(idcCross)

	switch {
	case o.drag == dragMove:
		id = idcSizeAll
	case o.drag != dragNone && o.drag != dragNew && o.drag != dragShape:
		id = cursorForHandle(o.drag)
	case o.drag == dragNew || o.drag == dragShape:
		id = idcCross
	case o.phase == phaseAdjusting:
		lay := o.layoutToolbar(o.sel)
		switch {
		case lay.bar.Contains(x, y), o.panelRect().Contains(x, y):
			id = idcArrow
		default:
			if m, ok := o.hitHandle(x, y); ok {
				id = cursorForHandle(m)
			} else if o.sel.Contains(x, y) {
				switch o.activeTool {
				case toolNone:
					id = idcSizeAll
				case toolText:
					id = idcIBeam
				}
			}
		}
	}

	// 吸附到某个窗口时用手形：手形说明「点一下就把它整个选走」，
	// 而十字只是「在这儿可以开始拖」。snapOK 只在不压选区/工具条时才会置位，
	// 所以这里覆盖上面的判定不会打架。
	if o.snapOK && o.drag == dragNone {
		id = idcHand
	}

	procSetCursor.Call(loadCursor(id))
}

func (o *Overlay) onToolbarClick(i int) {
	it := tbItems[i]
	switch it.kind {
	case tbTool:
		if o.activeTool == it.tool {
			o.activeTool = toolNone
		} else {
			o.activeTool = it.tool
		}
		o.panel = panelNone
	case tbColor, tbWidth, tbFontSize:
		o.panel = togglePanel(o.panel, panelOf(it.kind))
	case tbUndo:
		o.undo()
	case tbRedo:
		o.redo()
	case tbCopy:
		o.finishWith(ActionCopy)
		return
	case tbSave:
		o.finishWith(ActionSave)
		return
	case tbPin:
		o.finishWith(ActionPin)
		return
	case tbClose:
		o.finishWith(ActionCancel)
		return
	}
	o.hoverIdx = -1
	o.redraw()
}

func togglePanel(cur, want panelID) panelID {
	if cur == want {
		return panelNone
	}
	return want
}

// onPanelClick 处理调色板 / 线宽面板里的一次点击。
func (o *Overlay) onPanelClick(pr Rect, x, y int) {
	switch o.panel {
	case panelColor:
		for i := range annotColors {
			if colorSwatchRect(pr, i).Contains(x, y) {
				o.curColor = annotColors[i]
				break
			}
		}
	case panelWidth:
		// 荧光笔激活时面板切到荧光笔的宽线档，两套线宽分开记忆互不覆盖。
		widths := annotWidths
		isHi := o.activeTool == toolHighlighter
		if isHi {
			widths = annotHiWidths
		}
		for i, w := range widths {
			if widthRowRect(pr, i).Contains(x, y) {
				if isHi {
					o.curHiWidth = w
				} else {
					o.curWidth = w
				}
				break
			}
		}
	case panelFontSize:
		for i, fs := range annotFontSizes {
			if fontRowRect(pr, i).Contains(x, y) {
				o.curFontSize = fs
				break
			}
		}
	}
	// 正在输入文字时改配色 / 字号，输入框要立刻跟着变：
	// 否则用户选了红色、输入框里还是白的，「所见即所得」就断了；
	// 字号还会改变窗口尺寸，所以重排也要跟上。
	if o.ti.active {
		o.applyTextInputFont()
		o.applyTextInputColors()
		o.layoutTextInput()
	}
	// 选完不关面板：连续比较几个颜色/线宽是常见操作。
	o.notifyPrefsChange() // 颜色/字号若变了，让宿主落盘；线宽变化只是顺带重存同值
	o.redraw()
}

// SetPrefsChangeHook 注册颜色/字号变化回调（宿主在启动时调用一次）。
func (o *Overlay) SetPrefsChangeHook(fn func(colorRGB uint32, fontSize int)) {
	o.onPrefsChange = fn
}

// ApplyAnnotPrefs 把持久化的标注偏好写回覆盖层（宿主在会话开始前调用）。
// colorRGB 是 0xRRGGBB；0 表示无值不覆盖，fontSize <= 0 同理。
func (o *Overlay) ApplyAnnotPrefs(colorRGB uint32, fontSize int) {
	if c, ok := colFromRGB(colorRGB); ok {
		o.curColor = c
	}
	if fontSize > 0 {
		o.curFontSize = fontSize
	}
}

// notifyPrefsChange 把当前颜色/字号报给宿主（若挂了回调）。
func (o *Overlay) notifyPrefsChange() {
	if o.onPrefsChange != nil {
		o.onPrefsChange(rgbOfCol(o.curColor), o.curFontSize)
	}
}

func (o *Overlay) onKeyDown(vk uintptr) {
	// 文字输入中键盘本该全归输入框（焦点在它上面）。这里兜一手：
	// 万一焦点回到了覆盖层（比如刚点过工具条），Enter / Esc 仍应作用于这次输入，
	// 而不是被下面当成「复制」「取消截图」。
	if o.ti.active {
		switch vk {
		case vkReturn:
			o.commitTextInput()
		case vkEscape:
			o.cancelTextInput()
		}
		return
	}

	// 截图历史回看模式（见 history_windows.go）：这一态独占键盘，
	// Enter 把回看图对应的选区设为当前选区，Esc/PageDown 退回实时画面。
	if o.reviewIdx >= 0 {
		switch vk {
		case vkPrior:
			o.pageUp()
		case vkNext, vkEscape:
			o.pageDown()
		case vkReturn:
			o.reviewReSelect()
		}
		return
	}

	// 滚动长截图模式独占键盘：Enter 启动拼接（在消息线程上同步执行，
	// 之后的消息由滚动引擎自己泵，见 scroll_windows.go），Esc 取消会话。
	// 工具条、标注等快捷键在该模式下全部不可用。
	if o.scrollMode {
		switch vk {
		case vkReturn:
			if o.phase == phaseAdjusting && !o.sel.Empty() {
				o.startScrollCapture()
			}
		case vkEscape:
			o.cancel()
		}
		return
	}

	ctrl := keyPressed(vkControl)
	shift := keyPressed(vkShift)

	if ctrl {
		switch vk {
		case vkC, vkInsert:
			o.finishWith(ActionCopy)
		case vkS:
			o.finishWith(o.saveAction())
		case vkZ:
			if shift {
				o.redo()
			} else {
				o.undo()
			}
			o.redraw()
		case vkY:
			o.redo()
			o.redraw()
		case vkA:
			// 全选整个虚拟桌面
			o.sel = Rect{X: 0, Y: 0, W: o.bounds.W, H: o.bounds.H}
			o.phase = phaseAdjusting
			o.redraw()
		case vkOem5:
			// Ctrl+] 选中标注上移一层（绘制顺序靠后 = 更在上层）
			if o.reorderSelected(+1) {
				o.redraw()
			}
		case vkOem4:
			// Ctrl+[ 下移一层
			if o.reorderSelected(-1) {
				o.redraw()
			}
		case vkLeft, vkRight, vkUp, vkDown:
			// Ctrl+方向键：微移系统光标做取色微调，任何阶段都生效（取色镜
			// 在选区调整阶段也跟着光标显示）。移动选区用无 Ctrl 的方向键，
			// 两个用途的快捷键刻意分开，互不抢。
			// Shift 步长 10；光标夹回覆盖层范围内。
			o.nudgeCursor(vk)
		}
		return
	}

	switch vk {
	case vkEscape:
		// Esc 逐层退出：弹出面板 → 激活的工具 → 选中的图形 → 整个会话（Snipaste 同序）
		if o.panel != panelNone {
			o.panel = panelNone
			o.redraw()
			return
		}
		if o.activeTool != toolNone {
			o.activeTool = toolNone
			o.draft = nil
			o.redraw()
			return
		}
		if o.selected >= 0 {
			o.selected = -1
			o.redraw()
			return
		}
		o.cancel()
	case vkReturn:
		o.finishWith(o.confirmAction())
	case vkDelete, vkBack:
		// 删掉选中的标注。Backspace 一并接受：中文输入习惯下两个键都会被按到。
		if o.deleteSelected() {
			o.redraw()
		}
	case vkC:
		// C 复制 HEX、Shift+C 复制 RGB；Ctrl+C 走上面那条「复制整张截图」，
		// 两者不冲突。复制颜色不结束会话，方便连着取好几个色。
		o.copyColorAtCursor(shift)
	case vkP:
		o.pickerShow = !o.pickerShow
		o.redraw()
	case vkR:
		o.setTool(toolRect)
	case vkE:
		o.setTool(toolEllipse)
	case vkA:
		o.setTool(toolArrow)
	case vkL:
		o.setTool(toolLine)
	case vkM:
		o.setTool(toolMosaic)
	case vkT:
		o.setTool(toolText)
	case vkN:
		o.setTool(toolNumber)
	case vkB:
		o.setTool(toolPen)
	case vkH:
		o.setTool(toolHighlighter)
	case vkO:
		o.setTool(toolSpotlight)
	case vkPrior:
		// PageUp 进入回看；没有历史时 pageUp 只重绘，保持实时画面。
		o.pageUp()
	case vkNext:
		// PageDown 在实时画面下重选上次区域（回看态的退出在上方拦截）。
		o.pageDown()
	case vkLeft, vkRight, vkUp, vkDown:
		o.nudge(vk, shift)
	}
}

// nudge 用方向键微调选区位置（Shift 加速 10px）。
func (o *Overlay) nudge(vk uintptr, shift bool) {
	if o.sel.Empty() {
		return
	}
	step := 1
	if shift {
		step = 10
	}

	r := o.sel
	switch vk {
	case vkLeft:
		r.X -= step
	case vkRight:
		r.X += step
	case vkUp:
		r.Y -= step
	case vkDown:
		r.Y += step
	}
	r.X = clampInt(r.X, 0, maxInt(0, o.bounds.W-r.W))
	r.Y = clampInt(r.Y, 0, maxInt(0, o.bounds.H-r.H))
	o.sel = r
	o.redraw()
}

// keyPressed 查询按键的当前按下状态（用于读 Ctrl / Shift 修饰键）。
func keyPressed(vk uintptr) bool {
	s, _, _ := procGetAsyncKeyState.Call(vk)
	return s&0x8000 != 0
}

// ===== 窗口过程 =====

func overlayWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	o := overlayInstance
	if o == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
		return r
	}

	switch msg {
	case wmOverlayShow:
		select {
		case cmd := <-o.cmdCh:
			o.handleShow(cmd)
		default:
			// 命令已被其他路径消费，忽略。
		}
		return 0

	case wmOverlayStop:
		procPostQuitMessage.Call(0)
		return 0

	case wmTextPreview:
		// 来自文字输入窗：EDIT 内容或光标位置变了。走 requestFrame 而不是
		// 直接 redraw，连续打字会按帧预算合帧，不会每个按键全屏刷一次。
		o.requestFrame()
		return 0

	case wmTimer:
		if wParam == timerIdle {
			o.onIdleTimer()
		} else {
			o.onFrameTimer()
		}
		return 0

	case wmNCHitTest:
		return htClient // 整个窗口都是客户区，保证能收到鼠标消息

	case wmSetCursor:
		o.applyCursor(o.mouseX, o.mouseY)
		return 1

	case wmMouseMove:
		o.onMouseMove(lowWord(lParam), highWord(lParam))
		return 0

	case wmLButtonDown:
		// 回看态：左键等同 Enter（重选该区域），不进框选逻辑。
		if o.reviewIdx >= 0 {
			o.reviewReSelect()
			return 0
		}
		o.onLButtonDown(hwnd, lowWord(lParam), highWord(lParam))
		return 0

	case wmLButtonUp:
		if o.reviewIdx >= 0 {
			return 0
		}
		o.onLButtonUp(lowWord(lParam), highWord(lParam))
		return 0

	case wmLButtonDblClk:
		if o.reviewIdx >= 0 {
			return 0
		}
		o.onLButtonDblClk(lowWord(lParam), highWord(lParam))
		return 0

	case wmRButtonDown:
		// 回看态：右键退回实时画面，不取消整个截图会话。
		if o.reviewIdx >= 0 {
			o.pageDown()
			return 0
		}
		// 右键取消。Esc 依赖 SetForegroundWindow 成功才收得到键盘消息，
		// 被前台锁打断时它是唯一出口——没有它用户会被全屏覆盖层困住。
		o.cancel()
		return 0

	case wmKeyDown:
		o.onKeyDown(wParam)
		return 0

	case wmMouseWheel:
		// 高字是有符号的滚轮增量：向前滚为正。
		if keyPressed(vkMenu) {
			// Alt+滚轮 = 取色镜缩放（滚轮让给窗口切层后挪到这里）。
			o.zoomPicker(highWord(wParam))
			return 0
		}
		// 普通滚轮 = 切换光标下窗口层级（Snipaste 同款）：往下滚一层层下钻，
		// 高亮框跟着换窗口。只在框选阶段有意义——吸附高亮只在这个阶段存在。
		if o.phase == phaseSelecting {
			o.cycleSnapWheel(highWord(wParam))
		}
		return 0

	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}
