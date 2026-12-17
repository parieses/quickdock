//go:build !windows

package fsutil

import "os"

// replaceFile 用同目录临时文件 rename 原子替换目标。
// 类 Unix 上 rename 只看目录权限，目标文件自身只读也不妨碍替换，所以只需
// 把原文件的权限位套回新文件（在 rename 前设好，目标不会出现权限空窗）。
func replaceFile(tmp, path string, data []byte, perm os.FileMode) error {
	_ = data // 仅 Windows 的原地兜底需要它
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
