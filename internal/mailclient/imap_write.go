// Package mailclient 的写操作（P2）。
//
// 与 P1 只读路径分离：这些函数只由用户主动点击「标已读 / 星标 / 移动 / 删除」
// 触发，使用可写 SELECT；打开邮件看正文仍走 imap.go 的 READ-ONLY + BODY.PEEK。
package mailclient

import (
	"errors"

	"github.com/emersion/go-imap/v2"
)

func uidSet(uids []uint32) imap.UIDSet {
	out := make([]imap.UID, len(uids))
	for i, u := range uids {
		out[i] = imap.UID(u)
	}
	return imap.UIDSetNum(out...)
}

// SetFlags 对同一文件夹内的一组 UID 增删 flag（如 \Seen、\Flagged）。
func SetFlags(cfg Config, folder string, uids []uint32, flag string, add bool) error {
	if len(uids) == 0 {
		return nil
	}
	c, stop, hit, err := dial(cfg)
	if err != nil {
		return err
	}
	defer stop()
	if _, err := c.Select(folder, nil).Wait(); err != nil {
		return wrapTimeout(hit, "打开文件夹失败", err)
	}
	op := imap.StoreFlagsDel
	if add {
		op = imap.StoreFlagsAdd
	}
	_, err = c.Store(uidSet(uids), &imap.StoreFlags{
		Op: op, Silent: true, Flags: []imap.Flag{imap.Flag(flag)},
	}, nil).Collect()
	if err != nil {
		return wrapTimeout(hit, "更新邮件标记失败", err)
	}
	return nil
}

// MoveMessages 将同一文件夹内的一组 UID 移动到目标文件夹。
func MoveMessages(cfg Config, folder string, uids []uint32, dest string) error {
	if len(uids) == 0 {
		return nil
	}
	if dest == "" {
		return errors.New("目标文件夹不能为空")
	}
	c, stop, hit, err := dial(cfg)
	if err != nil {
		return err
	}
	defer stop()
	if _, err := c.Select(folder, nil).Wait(); err != nil {
		return wrapTimeout(hit, "打开文件夹失败", err)
	}
	if _, err := c.Move(uidSet(uids), dest).Wait(); err != nil {
		return wrapTimeout(hit, "移动邮件失败", err)
	}
	return nil
}

// AppendSent 把已发送邮件追加到服务端文件夹，返回新 UID（不支持 UIDPLUS 时为 0）。
func AppendSent(cfg Config, dest string, raw []byte) (uint32, error) {
	if dest == "" {
		return 0, errors.New("已发送文件夹不能为空")
	}
	c, stop, hit, err := dial(cfg)
	if err != nil {
		return 0, err
	}
	defer stop()
	cmd := c.Append(dest, int64(len(raw)), &imap.AppendOptions{
		Flags: []imap.Flag{imap.FlagSeen},
	})
	if _, err := cmd.Write(raw); err != nil {
		return 0, err
	}
	if err := cmd.Close(); err != nil {
		return 0, err
	}
	data, err := cmd.Wait()
	if err != nil {
		return 0, wrapTimeout(hit, "写入已发送失败", err)
	}
	return uint32(data.UID), nil
}
