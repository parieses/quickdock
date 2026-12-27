package logger

// RecoverPanic 恢复 goroutine panic 防止整个应用崩溃。
//
// 除一行错误日志外，还把 panic 值与当前 goroutine 堆栈落到 crash 日志
// （与 RecoverToLog 同口径）：只有 "panic: xxx" 一行时，事后无法判断
// 是哪个调用栈崩的，尤其是多个 goroutine 共用同一入口的剪贴板/AI 流。
func RecoverPanic(context string) {
	if r := recover(); r != nil {
		E("QuickDock: [PANIC] %s: %v", context, r)
		LogPanic(context, r)
	}
}
