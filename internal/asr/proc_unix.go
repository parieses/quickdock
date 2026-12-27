//go:build !windows

package asr

import "os/exec"

func hideProcessWindow(_ *exec.Cmd) {}

func processAlive(cmd *exec.Cmd) bool {
	return cmd != nil && cmd.Process != nil && cmd.ProcessState == nil
}
