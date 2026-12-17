package platform

import "io"

// LocalPty 本地伪终端会话句柄。
//
// 抽象出来是为了让 services/terminal 不关心平台差异：Windows 走 ConPTY
// （internal/sysutil 已有实现），Unix 走 /dev/ptmx + openpty ioctl。
//
// 生命周期契约（调用方按此顺序走，避免平台句柄的未定义行为）：
//  1. Read 在独立 goroutine 里持续读；进程退出或调用 Kill 后应返回 EOF/错误。
//  2. Wait 阻塞等子进程退出并返回退出码。
//  3. 进程退出后先 ClosePty 让可能仍阻塞在 Read 上的读取端尽快收到 EOF，
//     等读取端结束后再 Close 释放全部句柄。
type LocalPty interface {
	io.Reader
	io.Writer
	Resize(cols, rows int) error
	Wait() (int, error)
	Kill() error
	ClosePty()
	Close() error
}
