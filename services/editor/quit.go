package editor

import (
	"sync"
	"sync/atomic"
	"time"

	"quickdock/services"
)

// 退出确认握手：托盘「退出」/「重启」前先问一句「还有 N 个文件没保存」。
//
// 为什么不能只靠恢复文件：恢复文件是「真的丢了再找回来」，用户看到的永远是一次
// 崩溃提示。退出前问一句，是把「保存 → 退出」这条常规路径正常走完；恢复文件只在
// 真崩溃（页面假死、强杀、断电）时兜底。两者不是重复，是常规路径与异常路径。
//
// 为什么状态放包级而不是 EditorService 字段：退出发生在 main 包的 requestQuit，
// 那里不持有 service 实例。为了读一个计数往 AppService 再加注入 Fn 也能做，但
// 这条链路上 services 本来就只被 main 单向 import（R10 允许），直接调包级函数
// 是最短路径，也省掉一个「注入了没」的空值分支。
var (
	// quitDirtyCount 前端同步来的「未保存标签数」。
	//
	// 只有编辑器页面知道哪些标签是脏的（正文 ≠ 基线，且非只读/非截断）。后端若能
	// 自己算当然更好，但每次脏状态变化都要把整份正文比一遍——用户打一个字就要走
	// 一次全量字符串比较，不值得。前端本来就是脏状态的唯一权威（它持有 saved 副本）。
	quitDirtyCount atomic.Int32

	// quitMu / quitRespCh 一次退出确认的等待通道。
	//
	// 用带缓冲的 channel 而不是 sync.Cond：前端回话完全可能早于等待方进入 select
	// （Go 侧刚 Emit 完、用户手快点了「不保存」）。缓冲 1 让那次回话落袋，否则
	// 用户点了按钮却被当成超时——表现是「点了不保存，应用又弹了一次确认」。
	quitMu     sync.Mutex
	quitRespCh chan string
)

// QuitDecisionCancel 前端回传的「取消退出」。其余取值（含空、超时、无人应答）
// 一律按放行处理：退出路径必须永远有出口。
const QuitDecisionCancel = "cancel"

// DirtyCount 当前未保存标签数，供 main 包的退出路径读取。
func DirtyCount() int {
	return int(quitDirtyCount.Load())
}

// EditorSetDirtyCount 前端在脏标签数变化时同步（bound）。
//
// 不做「只在 0↔非0 变化时报」的优化：计数本身也要显示给用户（弹层文案是
// 「N 个文件未保存」），少报一次就得在退出时再问一遍前端，反而多一次往返。
func (s *EditorService) EditorSetDirtyCount(n int) *services.ApiResult {
	if n < 0 {
		n = 0
	}
	quitDirtyCount.Store(int32(n))
	return services.Ok(nil)
}

// WaitQuitDecision 等前端回答退出确认，返回 QuitDecisionCancel 表示用户要中止退出。
//
// 超时一律放行，理由见 quitConfirmTimeout：卡住退出（用户认为关不掉）比丢弃一次
// 未保存内容更糟，何况恢复文件已经兜住了后者。
func WaitQuitDecision(timeout time.Duration) string {
	quitMu.Lock()
	ch := make(chan string, 1)
	quitRespCh = ch
	quitMu.Unlock()

	defer func() {
		quitMu.Lock()
		if quitRespCh == ch {
			quitRespCh = nil
		}
		quitMu.Unlock()
	}()

	select {
	case v := <-ch:
		if v == QuitDecisionCancel {
			return QuitDecisionCancel
		}
		return "quit"
	case <-time.After(timeout):
		return "quit"
	}
}

// EditorQuitDecision 前端回答退出确认（bound）：cancel 中止退出，quit 继续。
func (s *EditorService) EditorQuitDecision(choice string) *services.ApiResult {
	quitMu.Lock()
	ch := quitRespCh
	quitRespCh = nil
	quitMu.Unlock()

	// 没有等待中的确认：Go 侧已超时放行，或用户重复点击。静默成功——这不是
	// 用户能处理的失败，弹「操作失败」只会让一个无关紧要的竞态看起来像 bug。
	if ch == nil {
		return services.Ok(nil)
	}
	select {
	case ch <- choice:
	default:
	}
	return services.Ok(nil)
}

// resetQuitState 清空计数与等待通道。仅供测试使用（跨用例污染会让断言失真）。
func resetQuitState() {
	quitDirtyCount.Store(0)
	quitMu.Lock()
	quitRespCh = nil
	quitMu.Unlock()
}
