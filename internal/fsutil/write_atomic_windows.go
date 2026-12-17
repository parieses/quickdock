//go:build windows

package fsutil

import (
	"os"
	"time"
)

// replaceFile 把写好的临时文件替换到 path。
//
// Windows 上 os.Rename（MoveFileEx + REPLACE_EXISTING）比 POSIX 挑剔，失败时
// 统一报 Access is denied，看不出原因：
//   - 目标带只读属性：不允许被替换。先临时摘掉只读位，写完再按 perm 设回；
//   - 目标被别的程序或杀软短暂占用（未共享 DELETE）：等一会儿重试几次；
//   - 仍失败（被以不允许删除共享的方式打开等）：退回原地写目标。
//     原地写失去「rename 原子替换」，但比「永远保存不了」强，且只在 rename
//     已经失败之后才走；写入中途失败会尽量还原旧内容，不把原文件弄坏。
//
// data 传进来就是为了原地兜底时直接写目标，不必再从临时文件读一遍。
func replaceFile(tmp, path string, data []byte, perm os.FileMode) error {
	oldPerm := perm
	hasOld := false
	if st, err := os.Stat(path); err == nil {
		hasOld = true
		oldPerm = st.Mode().Perm()
	}
	// 只读目标不能直接替换：先摘掉只读位，后面成功时再按 perm 设回。
	if hasOld && oldPerm&0o200 == 0 {
		_ = os.Chmod(path, oldPerm|0o200)
	}

	err := os.Rename(tmp, path)
	if err != nil {
		// 杀软 / 索引器 / 语言服务短暂占用很常见：短间隔重试，总等待约 150ms。
		for i := 0; i < 5; i++ {
			time.Sleep(30 * time.Millisecond)
			if err = os.Rename(tmp, path); err == nil {
				break
			}
		}
	}
	if err == nil {
		_ = os.Chmod(path, perm)
		return nil
	}

	// 原地写兜底：打开（或创建）目标 → 截断 → 写入 → fsync。
	var backup []byte
	if hasOld {
		backup, _ = os.ReadFile(path)
	}
	f, oerr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if oerr == nil {
		_, werr := f.Write(data)
		if werr == nil {
			werr = f.Sync()
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr == nil {
			_ = os.Chmod(path, perm)
			return nil
		}
		// 兜底写一半失败：尽量恢复旧内容（新建的文件则删掉半成品）。
		if hasOld && backup != nil {
			_ = os.WriteFile(path, backup, oldPerm)
		} else if !hasOld {
			_ = os.Remove(path)
		}
	}
	// 全部失败：还原目标原来的只读属性。
	if hasOld && oldPerm&0o200 == 0 {
		_ = os.Chmod(path, oldPerm)
	}
	return err
}
