//go:build !windows && !linux && !darwin

package sysutil

// CurrentProcessMemory 未实现平台返回零值。
func CurrentProcessMemory() ProcessMemory {
	return ProcessMemory{}
}
