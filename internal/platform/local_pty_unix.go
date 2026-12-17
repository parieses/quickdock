//go:build !windows

package platform

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// localPtyUnix Unix 平台本地 PTY 会话。
type localPtyUnix struct {
	master    *os.File
	cmd       *exec.Cmd
	closeOnce sync.Once
	closeErr  error
}

// StartLocalPty 打开一个伪终端并拉起默认 shell。
//
// shell 取 $SHELL，缺省 /bin/sh；登录 shell 与否不在启动时强求，用户可在终端里
// 自己切。TERM 显式设成 xterm-256color：WebView 进程通常没有继承终端类环境的
// TERM，不设的话 ls/vim 之类会按 dumb 输出或拒绝上色。
func StartLocalPty(dir string, cols, rows int) (LocalPty, error) {
	master, slave, err := openUnixPty(cols, rows)
	if err != nil {
		return nil, err
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.Command(shell)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	// 让子进程成为新会话首进程并绑定控制终端（Ctty 0 = 继承 Stdin 的 fd）。
	// 这样作业控制（Ctrl+C / Ctrl+Z）才有进程组可发给，否则 shell 里按 Ctrl+C
	// 只会把字符送进终端的输入缓冲区而没有 Signal 动作。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, err
	}
	// 父进程不再需要 slave：持有它会让主端在子进程退出后依然收不到 EOF。
	_ = slave.Close()
	return &localPtyUnix{master: master, cmd: cmd}, nil
}

func (p *localPtyUnix) Read(b []byte) (int, error) {
	n, err := p.master.Read(b)
	if err != nil && n == 0 && errors.Is(err, syscall.EIO) {
		// 子进程退出后 Linux 的 PTY 主端 Read 返回 EIO，语义上就是 EOF；
		// 统一成 EOF，服务层不用按平台分辨。
		return 0, io.EOF
	}
	return n, err
}

func (p *localPtyUnix) Write(b []byte) (int, error) { return p.master.Write(b) }

func (p *localPtyUnix) Resize(cols, rows int) error {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	if cols > 0xFFFF {
		cols = 0xFFFF
	}
	if rows > 0xFFFF {
		rows = 0xFFFF
	}
	return unix.IoctlSetWinsize(int(p.master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{
		Row: uint16(rows),
		Col: uint16(cols),
	})
}

func (p *localPtyUnix) Wait() (int, error) {
	err := p.cmd.Wait()
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, err
}

func (p *localPtyUnix) Kill() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	// 负 pid = 整个进程组：shell 里起的子命令也在同组，只杀 shell 会把它们留成孤儿。
	err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	if err != nil && errors.Is(err, syscall.ESRCH) {
		return nil // 已经退出
	}
	return err
}

// ClosePty 关闭主端让阻塞中的 Read 尽快返回；Unix 上主端关闭即释放 fd，
// 因此与 Close 等价（用 sync.Once 保证只关一次）。
func (p *localPtyUnix) ClosePty() { _ = p.Close() }

func (p *localPtyUnix) Close() error {
	p.closeOnce.Do(func() {
		if p.master != nil {
			p.closeErr = p.master.Close()
		}
	})
	return p.closeErr
}
