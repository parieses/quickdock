package fsutil

import (
	"os"
	"path/filepath"
)

// WriteFileAtomic 把 data 写到 path：先在同目录写临时文件（.qd-edit-*），
// 落盘后再替换目标。
//
// 临时文件放在同一目录是为了让替换保持原子性（跨卷 rename 会退化成复制）。
// 直接 O_TRUNC 写原文件的风险不是「写一半断掉」本身，而是写到一半崩溃后用户
// 看到并留下半个文件且不可恢复。
//
// 权限沿用调用方给的 perm：编辑器顺手把 0644 改成 0600 会破坏共享目录 / 部署
// 脚本的预期。替换动作按平台分开：类 Unix 直接 rename；Windows 见
// write_atomic_windows.go（只读目标、短暂占用、无法原子替换时的原地兜底）。
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	perm = perm.Perm()
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".qd-edit-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		// 替换成功后这个 Remove 是空操作；失败时必须清掉，否则目录里会堆积
		// 一堆 .qd-edit-*，用户看不出它们是什么、也不会去删。
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFile(tmpName, path, data, perm)
}
