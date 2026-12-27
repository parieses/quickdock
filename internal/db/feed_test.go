package db

import (
	"fmt"
	"path/filepath"
	"testing"
)

func feedEntryCount(t *testing.T, d *Database, sourceID string) int {
	t.Helper()
	var n int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM feed_entries WHERE source_id = ?`, sourceID).Scan(&n); err != nil {
		t.Fatalf("count feed_entries: %v", err)
	}
	return n
}

// TestFeedEntriesRetention 验证单源条目上限、重复 guid 幂等与星标保护。
func TestFeedEntriesRetention(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "feed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	const extra = 40
	total := maxFeedEntriesPerSource + extra
	for i := 0; i < total; i++ {
		ok, err := d.InsertFeedEntry(&FeedEntry{
			SourceID:  "src-1",
			GUID:      fmt.Sprintf("guid-%03d", i),
			Title:     fmt.Sprintf("文章 %d", i),
			FetchedAt: fmt.Sprintf("2026-01-01 %02d:%02d:%02d", i/3600, (i%3600)/60, i%60),
		})
		if err != nil || !ok {
			t.Fatalf("插入第 %d 条失败: ok=%v err=%v", i, ok, err)
		}
	}
	if got := feedEntryCount(t, d, "src-1"); got != maxFeedEntriesPerSource {
		t.Fatalf("裁剪后条数=%d，want %d", got, maxFeedEntriesPerSource)
	}
	// 保留的应是最近 500 条（extra..total-1），旧条目被清掉。
	row, err := d.QueryOne(`SELECT guid FROM feed_entries WHERE source_id = 'src-1' ORDER BY fetched_at DESC LIMIT 1`)
	if err != nil || row == nil || str(row["guid"]) != fmt.Sprintf("guid-%03d", total-1) {
		t.Fatalf("最新条目应保留: row=%v err=%v", row, err)
	}
	row, err = d.QueryOne(`SELECT guid FROM feed_entries WHERE source_id = 'src-1' ORDER BY fetched_at ASC LIMIT 1`)
	if err != nil || row == nil || str(row["guid"]) != fmt.Sprintf("guid-%03d", extra) {
		t.Fatalf("最早已裁剪条目应被删除，当前最早=%v err=%v", row, err)
	}

	// 重复 guid（即使换一条 fetched_at）不应新增计数。
	ok, err := d.InsertFeedEntry(&FeedEntry{
		SourceID: "src-1", GUID: fmt.Sprintf("guid-%03d", total-1), FetchedAt: "2026-12-31 00:00:00",
	})
	if err != nil || ok {
		t.Fatalf("重复 guid 应被忽略: ok=%v err=%v", ok, err)
	}
	if got := feedEntryCount(t, d, "src-1"); got != maxFeedEntriesPerSource {
		t.Fatalf("重复 guid 后条数=%d，want %d", got, maxFeedEntriesPerSource)
	}

	// 另一源不受影响。
	ok, err = d.InsertFeedEntry(&FeedEntry{SourceID: "src-2", GUID: "other-1", FetchedAt: "2026-01-01 00:00:00"})
	if err != nil || !ok {
		t.Fatalf("插入 src-2 失败: ok=%v err=%v", ok, err)
	}
	if got := feedEntryCount(t, d, "src-2"); got != 1 {
		t.Fatalf("src-2 条数=%d，want 1", got)
	}
}

// TestFeedEntriesRetentionKeepsStarred 验证用户加星标的旧文章不会被裁剪。
func TestFeedEntriesRetentionKeepsStarred(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "feed-starred.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	const extra = 20
	total := maxFeedEntriesPerSource + extra
	for i := 0; i < total; i++ {
		starred := i == 0
		if _, err := d.InsertFeedEntry(&FeedEntry{
			SourceID: "src-1", GUID: fmt.Sprintf("guid-%03d", i),
			FetchedAt: fmt.Sprintf("2026-01-01 %02d:%02d:%02d", i/3600, (i%3600)/60, i%60),
			Starred:   starred,
		}); err != nil {
			t.Fatalf("插入第 %d 条失败: %v", i, err)
		}
	}
	// 500 条最近 + 1 条旧星标。
	if got := feedEntryCount(t, d, "src-1"); got != maxFeedEntriesPerSource+1 {
		t.Fatalf("星标条目应保留，当前条数=%d，want %d", got, maxFeedEntriesPerSource+1)
	}
	row, err := d.QueryOne(`SELECT guid, starred FROM feed_entries WHERE guid = 'guid-000'`)
	if err != nil || row == nil || integer(row["starred"]) != 1 {
		t.Fatalf("星标老条目应仍在: row=%v err=%v", row, err)
	}
}
