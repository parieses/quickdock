//go:build windows

package asr

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func hideProcessWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

func processAlive(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	// STILL_ACTIVE = 259；GetExitCodeProcess 对已退出进程返回其退出码。
	err = windows.GetExitCodeProcess(h, &code)
	return err == nil && code == 259
}
