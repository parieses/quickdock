//go:build windows

package platform

import (
	"os"
	"path/filepath"

	"quickdock/internal/sysutil"
)

// StartLocalPty 用 Windows 伪控制台（ConPTY）拉起本机默认 shell。
//
// shell 选 %ComSpec%（通常 cmd.exe），缺省时退回系统目录下的 cmd.exe——
// 必须给完整路径：StartConPty 走 CreateProcessW 的 lpApplicationName，不会按
// PATH 搜相对名，只写 "cmd.exe" 会直接失败。工作目录 dir 由调用方校验过存在。
// ConPTY 需要 Windows 10 1809+，低版本会在这里返回明确错误。
func StartLocalPty(dir string, cols, rows int) (LocalPty, error) {
	shell := os.Getenv("ComSpec")
	if shell == "" {
		if root := os.Getenv("SystemRoot"); root != "" {
			shell = filepath.Join(root, "System32", "cmd.exe")
		} else {
			shell = `C:\Windows\System32\cmd.exe`
		}
	}
	c, err := sysutil.StartConPty(shell, nil, dir)
	if err != nil {
		return nil, err
	}
	// StartConPty 以默认 120×50 建控制台；前端挂上后会马上 Fit 并 Resize，
	// 这里先按请求尺寸设一次，避免首帧输出就按 120 列换行。
	if cols > 0 && rows > 0 {
		if err := c.Resize(cols, rows); err != nil {
			_ = c.Kill()
			c.Close()
			return nil, err
		}
	}
	return &localPtyWin{pty: c}, nil
}

type localPtyWin struct {
	pty *sysutil.ConPty
}

func (p *localPtyWin) Read(b []byte) (int, error)  { return p.pty.Read(b) }
func (p *localPtyWin) Write(b []byte) (int, error) { return p.pty.Write(b) }
func (p *localPtyWin) Resize(cols, rows int) error { return p.pty.Resize(cols, rows) }
func (p *localPtyWin) Wait() (int, error)          { return p.pty.Wait() }
func (p *localPtyWin) Kill() error                 { return p.pty.Kill() }
func (p *localPtyWin) ClosePty()                   { p.pty.ClosePty() }
func (p *localPtyWin) Close() error {
	p.pty.Close()
	return nil
}
