package main

import (
	"sync/atomic"
	"time"

	editorsvc "quickdock/services/editor"
)

// quitConfirmTimeout 退出前等编辑器回答的上限。
//
// 8s 不是「用户多久能点完」，而是「页面还有没有应答能力」的兜底：弹层出来之后
// 读两行字再点一下，正常两三秒，8s 留足余量；真卡死时（WebView2 渲染进程挂了、
// JS 主线程死循环）也得有个出口，否则用户只能去任务管理器杀进程。
//
// 超时按「不保存退出」处理：这次没存进去的内容已经在恢复文件里（见 recovery.go），
// 下次启动会提示找回；而卡住退出是纯粹的坏体验——用户认为应用关不掉。
const quitConfirmTimeout = 8 * time.Second

// quitConfirmed 本次退出是否已经问过。
//
// 重启路径必须在拉起新进程**之前**就问（否则用户取消后，新进程已经在等着旧进程
// 消失），而拉起之后还要走 requestQuit，那里不能再问第二次——否则用户会看到两个
// 一模一样的弹层。用一个标记把「问过」这件事带过两段。
var quitConfirmed atomic.Bool

// confirmQuitIfDirty 有未保存内容时问前端，返回 false 表示用户取消退出。
//
// 只在编辑器页面活着时才可能 >0（脏计数由前端同步），所以「窗口没建出来」这种
// 情况自然落到 0，不需要额外判断窗口是否存在。
func confirmQuitIfDirty() bool {
	n := editorsvc.DirtyCount()
	if n <= 0 {
		return true
	}
	app := getHotkeyApp()
	if app == nil {
		// 没有 app 就没有窗口可问，只能放行（恢复文件兜底）。
		return true
	}
	// Emit 放到独立 goroutine：事件派发是否同步取决于运行时内部实现，而这里随后
	// 就要阻塞等待前端回话——若派发也要占用同一条线程，同步调用就等于自己把自己
	// 锁死（表现为点「退出」后整个应用假死 8 秒再消失）。等待本身只是 channel
	// 阻塞，不占主循环，可以留在当前线程。
	go app.Event.Emit("editor:quit-request", map[string]any{"dirty": n})
	return editorsvc.WaitQuitDecision(quitConfirmTimeout) != editorsvc.QuitDecisionCancel
}
