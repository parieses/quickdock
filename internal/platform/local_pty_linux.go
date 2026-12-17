//go:build linux

package platform

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// openUnixPty 在 Linux 上打开一对主/从伪终端。
//
// 主端带 O_NONBLOCK，os.NewFile 会把它挂到 Go 的运行时轮询器上：之后 Close
// 能唤醒阻塞中的 Read，不会留下永不返回的 goroutine。
func openUnixPty(cols, rows int) (*os.File, *os.File, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 /dev/ptmx 失败: %w", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("解锁伪终端失败: %w", err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("获取伪终端编号失败: %w", err)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", n)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("打开 %s 失败: %w", slavePath, err)
	}
	master := os.NewFile(uintptr(fd), "/dev/ptmx")
	if cols > 0 && rows > 0 {
		if err := unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{
			Row: uint16(rows),
			Col: uint16(cols),
		}); err != nil {
			_ = slave.Close()
			_ = master.Close()
			return nil, nil, fmt.Errorf("设置伪终端尺寸失败: %w", err)
		}
	}
	return master, slave, nil
}
