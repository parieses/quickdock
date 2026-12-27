package db

import (
	"fmt"
	"strings"

	"quickdock/internal/logger"
)

// clipboardFTSMatch 把剪贴板查询转成 FTS5 trigram 候选条件。
//
// 与 noteFTSMatch 的两点区别：
//   - 不做全角折叠、也不按空白拆词 AND：剪贴板原 LIKE 是「整串子串」语义，
//     FTS 只负责快速缩小候选集，命中后还会用原始 LIKE 精确复核，所以这里宁可
//     放宽（中文 3-gram 取 OR），绝不能漏掉任何可能命中的行；
//   - 短于 3 个 rune 返回空串，trigram 无法索引 1–2 字，调用方回退 LIKE。
//
// noteFTSWord 的双引号包裹同时屏蔽了 FTS5 的 : / . - * NEAR 等语法字符。
func clipboardFTSMatch(query string) string {
	return noteFTSWord(strings.TrimSpace(query))
}

// rebuildClipboardIndex 重建剪贴板全文索引（调用方需持 d.mu 写锁）。
//
// 先 DELETE 再整表重灌；若索引已损坏（267 等）则 DROP 后按 clipboardFtsDDL
// 重建再灌，与 rebuildNoteIndex 同口径。
func (d *Database) rebuildClipboardIndex() error {
	if _, err := d.conn.Exec(`DELETE FROM clipboard_fts`); err != nil {
		logger.W("[db] 清空剪贴板全文索引失败，尝试 DROP 重建: %v", err)
		if _, derr := d.conn.Exec(`DROP TABLE IF EXISTS clipboard_fts`); derr != nil {
			return fmt.Errorf("删除损坏的剪贴板全文索引失败: %w（清空失败: %v）", derr, err)
		}
		if _, derr := d.conn.Exec(clipboardFtsDDL); derr != nil {
			return fmt.Errorf("重建剪贴板全文索引失败: %w（清空失败: %v）", derr, err)
		}
	}
	if _, err := d.conn.Exec(
		`INSERT INTO clipboard_fts(rowid, text_content) SELECT rowid, COALESCE(text_content, '') FROM clipboard_entries`); err != nil {
		return fmt.Errorf("灌入剪贴板全文索引失败: %w", err)
	}
	return nil
}

// syncClipboardIndexRow 增量同步单条剪贴板正文到 FTS（调用方需持 d.mu 写锁）。
// 用 id 查 rowid 再删同 rowid 的索引行，避免整表重建；任一步失败（存量损坏索引）
// 就退回 rebuildClipboardIndex 自愈，不让「保存剪贴板」因索引问题失败。
func (d *Database) syncClipboardIndexRow(id string) error {
	if _, err := d.conn.Exec(
		`DELETE FROM clipboard_fts WHERE rowid IN (SELECT rowid FROM clipboard_entries WHERE id = ?)`, id); err != nil {
		logger.W("[db] 增量更新剪贴板索引失败（删除），退回整表重建: %v", err)
		return d.rebuildClipboardIndex()
	}
	if _, err := d.conn.Exec(
		`INSERT INTO clipboard_fts(rowid, text_content) SELECT rowid, COALESCE(text_content, '') FROM clipboard_entries WHERE id = ?`, id); err != nil {
		logger.W("[db] 增量更新剪贴板索引失败（插入），退回整表重建: %v", err)
		return d.rebuildClipboardIndex()
	}
	return nil
}

// purgeClipboardIndexOrphans 清掉 clipboard_entries 已不存在的索引行（调用方需持 d.mu 写锁）。
// 删除时主表行已经没了，拿不到 rowid，按 NOT IN 批量清理即可；失败退回整表重建。
func (d *Database) purgeClipboardIndexOrphans() error {
	if _, err := d.conn.Exec(
		`DELETE FROM clipboard_fts WHERE rowid NOT IN (SELECT rowid FROM clipboard_entries)`); err != nil {
		logger.W("[db] 清理剪贴板索引残行失败，退回整表重建: %v", err)
		return d.rebuildClipboardIndex()
	}
	return nil
}
