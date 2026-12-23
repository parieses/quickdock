//go:build !windows

package env

// killProcessesByExe 仅在 Windows 需要解除运行中的 exe 文件锁；
// darwin/linux 上替换二进制不会因进程正在运行而失败（进程持旧 inode），故为空实现。
func killProcessesByExe(_ string) int { return 0 }
