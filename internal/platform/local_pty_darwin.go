//go:build darwin

package platform

import (
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openUnixPty 在 macOS 上打开一对主/从伪终端。
//
// macOS 的 /dev/ptmx 需要先 grantpt + unlockpt，再用 TIOCPTYGNAME 取从端路径
// （不像 Linux 用 TIOCGPTN 拿编号拼 /dev/pts/N）。
func openUnixPty(cols, rows int) (*os.File, *os.File, error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 /dev/ptmx 失败: %w", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("grantpt 失败: %w", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("unlockpt 失败: %w", err)
	}
	var name [128]byte
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0])))
	if errno != 0 {
		_ = unix.Close(fd)
		return nil, nil, fmt.Errorf("NOTTY ioctl 失败: %w", errno)
	}
	slavePath := string(name[:])
	if i := strings.IndexByte(slavePath, 0); i >= 0 {
		slavePath = slavePath[:i]
	}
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
