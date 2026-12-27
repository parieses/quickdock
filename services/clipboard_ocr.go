package services

// 剪贴板图片的后台 OCR。
//
// 为什么要有这一层：图片条目入库时 text_content 是空的，而 SearchClipboardEntries
// 只对 text_content 做 LIKE —— 截图因此成了搜索盲区（「我记得截过那张带报错的图，
// 但搜不到」）。这里在图片首存后异步识别一次，把文字写回 text_content，
// 搜索、AI 面板都与文本条目走同一条路。
//
// 三条纪律：
//   - **绝不阻塞捕获**：捕获协程把 PNG 落盘后只做一次非阻塞入队，队列满了就丢弃
//     （宁可少识别一张，也不能让用户下次复制卡住）。
//   - **单 worker 串行**：PaddleOCR 引擎非并发安全，且和知识库索引共用同一个引擎实例，
//     并发识别会互相拖死；这里只排一个 goroutine，天然串行。
//   - **不碰已有内容**：只有 text_content 为空的条目才写（复制图片文件时那列存的是
//     文件路径列表，见 db.UpdateClipboardImageText 的条件）。
import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/ocr"
)

const (
	// 队列容量：正常使用下截图间隔是分钟级，32 已经远超实际需要；
	// 批量导入截图（几十张一口气复制）时后进先丢，不值当为极端场景扩内存。
	clipOCRQueueSize = 32
	// 单张识别的墙钟上限：4K 截图在原生引擎上 1~3 秒，90 秒只防引擎卡死。
	clipOCRTimeout = 90 * time.Second
	// 写回文本上限：只服务搜索与一行预览，没必要把整页 OCR 结果（含乱码）都存进去。
	clipOCRMaxRunes = 4000
	// 单图字节上限：超过这个尺寸的「截图」基本是原图/设计稿，识别又慢收益又低。
	clipOCRMaxFileSize = 24 << 20
	// 队列排空后多久释放识别引擎：剪贴板 OCR 是后台任务，复制一张图识别一次，
	// 没必要让几百 MB 的引擎因为每次复制都重置闲置计时、整段时间常驻内存。
	// 留 30 秒合并连续复制；期间若有新图会重新识别，引擎不会在用时被销毁。
	clipOCRReleaseDelay = 30 * time.Second
)

type clipOCRJob struct {
	db   *db.Database
	id   string
	path string
	emit func()
}

var clipOCR struct {
	once sync.Once
	ch   chan clipOCRJob
	// engineOff 只在引擎不可用时打一次日志：用户压根没用 OCR 时，
	// 每张截图刷一行「跳过」只会把日志淹掉。
	engineOff bool
}

// enqueueClipboardImageOCR 图片首存后调用。非阻塞：队列满直接放弃这张。
func enqueueClipboardImageOCR(database *db.Database, id, path string, emit func()) {
	if database == nil || id == "" || path == "" {
		return
	}
	// 队列与 worker 一起在首次入队时建立：捕获协程是并发的，用 once 而不是
	// 「nil 就新建」，避免两张图同时到达时各建一个队列。
	clipOCR.once.Do(func() {
		clipOCR.ch = make(chan clipOCRJob, clipOCRQueueSize)
		go clipOCRWorker(clipOCR.ch)
	})
	select {
	case clipOCR.ch <- clipOCRJob{db: database, id: id, path: path, emit: emit}:
	default:
		logger.W("QuickDock: 剪贴板 OCR 队列已满，跳过 [%s]", clipShortID(id))
	}
}

func clipOCRWorker(ch <-chan clipOCRJob) {
	for job := range ch {
		func() {
			defer logger.RecoverPanic("clipboard image ocr")
			runClipboardImageOCR(job)
		}()
		// 队列排空说明这一批识别做完了：让引擎 30 秒后归还内存，别常驻白占。
		// 若期间又入队新图，recognize 会把倒计时恢复成通用闲置时长，不会误杀。
		if len(ch) == 0 {
			ocr.Default.ReleaseSoon(clipOCRReleaseDelay)
		}
	}
}

func runClipboardImageOCR(job clipOCRJob) {
	// 引擎没准备（没语言包 / 没下模型）时静静跳过——识别失败不该在日志里刷屏，
	// 用户想用会去环境管理页看到「不可用」。
	if !ocr.Default.Status().CurrentReady {
		if !clipOCR.engineOff {
			clipOCR.engineOff = true
			logger.I("QuickDock: 剪贴板 OCR 未启用（环境管理里引擎不可用），图片只入库不做文字识别")
		}
		return
	}
	clipOCR.engineOff = false

	if info, err := os.Stat(job.path); err != nil || info.Size() > clipOCRMaxFileSize {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), clipOCRTimeout)
	defer cancel()

	res, err := ocr.Default.Recognize(ctx, job.path)
	if err != nil {
		logger.W("QuickDock: 剪贴板图片 OCR 失败 [%s]: %v", clipShortID(job.id), err)
		return
	}
	text := normalizeClipOCRText(res.Text)
	if text == "" {
		return // 纯图（照片/图标）识别不出字是常态，不留痕
	}
	ok, err := job.db.UpdateClipboardImageText(job.id, text)
	if err != nil {
		logger.W("QuickDock: 剪贴板 OCR 写回失败 [%s]: %v", clipShortID(job.id), err)
		return
	}
	if !ok {
		return // 条目已被删/清空，或本来就有内容（文件路径），不动它
	}
	logger.I("QuickDock: 剪贴板图片 OCR 完成 [%s] %d 字", clipShortID(job.id), len([]rune(text)))
	if job.emit != nil {
		job.emit() // 复用捕获事件：列表按 id 重新拉一次，卡片下那行文字立刻出现
	}
}

// normalizeClipOCRText 压掉 OCR 输出里的空行与行尾空白，并按上限截断。
// 不合并成一行：卡片预览按单行省略显示，搜索也不区分换行，保留分行对
// 「展开看全部识别结果」更友好。
func normalizeClipOCRText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	joined := strings.Join(out, "\n")
	runes := []rune(joined)
	if len(runes) > clipOCRMaxRunes {
		joined = string(runes[:clipOCRMaxRunes])
	}
	return strings.TrimSpace(joined)
}

// clipShortID 日志里只留前 8 位，和剪贴板其它日志的写法一致。
func clipShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
