package fsutil

import (
	"io"
	"os"
	"path/filepath"
)

// CopyFile 把 src 的内容复制到 dst，返回写入的字节数，目标权限沿用 src。
//
// 走「同目录临时文件 → 原子替换」：直接 os.Create(dst) 覆盖时，中途失败（磁盘满、
// 源文件读错、进程被杀）会在真实路径上留下半截文件，而调用方（模型/书库/数据目录
// 迁移）通常无法判断它是否完整。临时文件与目标同目录，替换才能保持原子性。
//
// 不负责创建 dst 的父目录：调用点通常已经建好，且失败时报错更直观。
func CopyFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return 0, err
	}
	perm := st.Mode().Perm()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".qd-copy-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	n, err := io.Copy(tmp, in)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, err
	}
	if err := replaceFile(tmpName, dst, nil, perm); err != nil {
		return n, err
	}
	return n, nil
}
