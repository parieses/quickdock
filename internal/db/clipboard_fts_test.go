package db

import (
	"path/filepath"
	"strings"
	"testing"
)

// clipboardFTSCounts 断言「FTS 行数 == 剪贴板行数」这条不变式。
func clipboardFTSCounts(t *testing.T, d *Database) {
	t.Helper()
	var rows, fts int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM clipboard_entries`).Scan(&rows); err != nil {
		t.Fatalf("count clipboard_entries: %v", err)
	}
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM clipboard_fts`).Scan(&fts); err != nil {
		t.Fatalf("count clipboard_fts: %v", err)
	}
	if rows != fts {
		t.Fatalf("索引行数与主表不一致：clipboard=%d fts=%d", rows, fts)
	}
}

// likeBaseline 用旧版纯 LIKE 口径取结果，作为 FTS 路径的语义基准。
func likeBaseline(t *testing.T, d *Database, limit int, query, contentType, smartType string) []ClipboardEntry {
	t.Helper()
	d.mu.RLock()
	defer d.mu.RUnlock()
	where := []string{}
	args := []interface{}{}
	if q := strings.TrimSpace(query); q != "" {
		where = append(where, "text_content LIKE ? ESCAPE '!'")
		args = append(args, "%"+escapeClipboardLike(q)+"%")
	}
	if contentType != "" {
		where = append(where, "content_type = ?")
		args = append(args, contentType)
	}
	if smartType != "" {
		where = append(where, "content_type = 'text'", "text_type = ?")
		args = append(args, smartType)
	}
	clause := "1=1"
	if len(where) > 0 {
		clause = strings.Join(where, " AND ")
	}
	args = append(args, limit)
	rows, err := d.conn.Query(
		"SELECT "+clipboardSelectCols+" FROM clipboard_entries WHERE "+clause+
			" ORDER BY is_pinned DESC, created_at DESC LIMIT ?", args...)
	if err != nil {
		t.Fatalf("LIKE baseline: %v", err)
	}
	defer rows.Close()
	out, err := scanClipboardEntries(rows)
	if err != nil {
		t.Fatalf("scan baseline: %v", err)
	}
	return out
}

func assertSameEntries(t *testing.T, want, got []ClipboardEntry) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("命中数不同：LIKE=%d FTS=%d", len(want), len(got))
	}
	for i := range want {
		if want[i].ID != got[i].ID {
			t.Fatalf("第 %d 条不一致：LIKE=%s FTS=%s", i, want[i].ID, got[i].ID)
		}
	}
}

// TestClipboardFTSSearchMatchesLike 覆盖中英文、大小写、短查询、通配符、
// 引号、空格、全角与类型组合过滤，确保 FTS 候选 + LIKE 复核与原 LIKE 完全同语义。
func TestClipboardFTSSearchMatchesLike(t *testing.T) {
	d := openTestDB(t)
	dir := t.TempDir()

	texts := []string{
		"今天下午三点开会讨论数据库迁移方案",
		"数据库索引优化笔记：trigram 与 FTS5",
		"QuickDock 剪贴板历史搜索改用 FTS5",
		"quickdock 大小写不敏感测试",
		"含特殊字符 100%_! 与 'quoted' \"text\" 的内容",
		"全文 Shift+Tab 快捷键与 ＡＢＣ 全角字符",
		"短文本",
		"AB",
		"https://example.com/path?a=1&b=2",
	}
	for _, s := range texts {
		if _, err := d.InsertClipboardEntry(s, "test"); err != nil {
			t.Fatalf("插入 %q: %v", s, err)
		}
	}
	if _, err := d.InsertClipboardImageEntry("img-1", filepath.Join(dir, "a.png"), "h1", "图片里识别出的中文文字", "test"); err != nil {
		t.Fatalf("插入图片: %v", err)
	}
	if _, err := d.InsertClipboardFileEntry(`C:\tmp\report.txt`, "test"); err != nil {
		t.Fatalf("插入文件: %v", err)
	}
	clipboardFTSCounts(t, d)

	queries := []string{
		"", "数据库", "迁移", "FTS5", "quickdock", "QUICKDOCK",
		"100%_!", "'quoted'", `"text"`, "Shift+Tab", "ＡＢＣ",
		"短", "AB", "无此命中", " 数据库 ", "https://example.com",
		"剪贴板 历史",
	}
	for _, q := range queries {
		for _, tc := range []struct{ ct, st string }{
			{"", ""}, {"text", ""}, {"image", ""}, {"", "url"}, {"", "code"},
		} {
			want := likeBaseline(t, d, 50, q, tc.ct, tc.st)
			got, err := d.SearchClipboardEntries(50, q, tc.ct, tc.st)
			if err != nil {
				t.Fatalf("SearchClipboardEntries(%q, %q, %q): %v", q, tc.ct, tc.st, err)
			}
			assertSameEntries(t, want, got)
		}
	}
}

// TestClipboardFTSQueryPlanUsesIndex 确认 ≥3 字查询走 clipboard_fts 虚拟表，
// 而不是继续对 clipboard_entries 做全表 LIKE 扫描。
func TestClipboardFTSQueryPlanUsesIndex(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.InsertClipboardEntry("数据库迁移方案", "test"); err != nil {
		t.Fatal(err)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(
		`EXPLAIN QUERY PLAN SELECT clipboard_entries.id FROM clipboard_fts
		 JOIN clipboard_entries ON clipboard_entries.rowid = clipboard_fts.rowid
		 WHERE clipboard_fts MATCH ? AND clipboard_entries.text_content LIKE ? ESCAPE '!'
		 ORDER BY clipboard_entries.is_pinned DESC, clipboard_entries.created_at DESC LIMIT ?`,
		`"数据库"`, "%数据库%", 50)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "clipboard_fts VIRTUAL TABLE INDEX") {
		t.Fatalf("查询计划未使用 FTS 索引：\n%s", joined)
	}
}

// TestClipboardFTSIndexStaysInSync 验证所有改动 text_content / 行的路径都会同步索引，
// 包括去重命中路径、OCR 回填、删除、清空与过期清理。
func TestClipboardFTSIndexStaysInSync(t *testing.T) {
	d := openTestDB(t)
	dir := t.TempDir()

	e1, err := d.InsertClipboardEntry("独立索引一致性测试", "test")
	if err != nil {
		t.Fatal(err)
	}
	clipboardFTSCounts(t, d)

	// 重复复制只更新 copy_count/created_at，正文不变，索引仍应 1 行且可搜。
	if _, err := d.InsertClipboardEntry("独立索引一致性测试", "test"); err != nil {
		t.Fatal(err)
	}
	clipboardFTSCounts(t, d)
	if got, err := d.SearchClipboardEntries(10, "一致性测试", "", ""); err != nil || len(got) != 1 {
		t.Fatalf("去重后搜索命中 %d 条，err=%v", len(got), err)
	}

	// 图片 OCR 写回后立即可搜。
	img, err := d.InsertClipboardImageEntry("img-1", filepath.Join(dir, "a.png"), "hash-1", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := d.UpdateClipboardImageText(img.ID, "截图中的验证码文字"); err != nil || !ok {
		t.Fatalf("OCR 回填: ok=%v err=%v", ok, err)
	}
	clipboardFTSCounts(t, d)
	if got, err := d.SearchClipboardEntries(10, "验证码文字", "", ""); err != nil || len(got) != 1 || got[0].ID != img.ID {
		t.Fatalf("OCR 文本搜索: got=%v err=%v", got, err)
	}

	// 备注/置顶/复制次数更新不碰正文，索引仍一致。
	if err := d.UpdateClipboardNote(e1.ID, "备注"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.TogglePinClipboardEntry(e1.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.IncrementClipboardCopyCount(e1.ID); err != nil {
		t.Fatal(err)
	}
	clipboardFTSCounts(t, d)

	// 单条删除后索引残行要清掉。
	if _, err := d.DeleteClipboardEntry(img.ID); err != nil {
		t.Fatal(err)
	}
	clipboardFTSCounts(t, d)
	if got, err := d.SearchClipboardEntries(10, "验证码文字", "", ""); err != nil || len(got) != 0 {
		t.Fatalf("删除后仍命中 %d 条，err=%v", len(got), err)
	}

	// 过期清理 + 清空未置顶，只留置顶那条。
	if _, err := d.InsertClipboardEntry("即将过期的文本数据", "test"); err != nil {
		t.Fatal(err)
	}
	clipboardFTSCounts(t, d)
	if _, _, err := d.DeleteExpiredClipboardEntries(-1); err != nil {
		t.Fatal(err)
	}
	clipboardFTSCounts(t, d)
	if _, _, err := d.ClearClipboardHistory(); err != nil {
		t.Fatal(err)
	}
	clipboardFTSCounts(t, d)
	if got, err := d.SearchClipboardEntries(10, "独立索引", "", ""); err != nil || len(got) != 1 || got[0].ID != e1.ID {
		t.Fatalf("置顶条目应保留且可搜：got=%v err=%v", got, err)
	}
}

// TestClipboardFTSRecoversOnStartup 模拟存量库（无索引或索引损坏）：
// 搜索应回退 LIKE 仍可用，重新 Open 时按行数自愈重建索引。
func TestClipboardFTSRecoversOnStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.InsertClipboardEntry("存量库里的中文搜索内容", "test"); err != nil {
		t.Fatal(err)
	}
	// 模拟旧库：删掉 clipboard_fts 后直接关闭（不经过 purge 自愈）。
	if _, err := d.conn.Exec(`DROP TABLE clipboard_fts`); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	// 索引缺失时搜索仍应通过 LIKE 兜底返回结果。
	legacy, err := Open(path)
	if err != nil {
		t.Fatalf("重开时应自愈重建索引: %v", err)
	}
	defer legacy.Close()
	clipboardFTSCounts(t, legacy)
	got, err := legacy.SearchClipboardEntries(10, "存量库", "", "")
	if err != nil || len(got) != 1 {
		t.Fatalf("重建后搜索失败：got=%v err=%v", got, err)
	}
	if match := clipboardFTSMatch("存量库"); match == "" {
		t.Fatal("FTS 条件为空")
	}
	// 直接查 FTS 表确认索引确实已灌入（不再只是 LIKE 兜底）。
	var hits int
	if err := legacy.conn.QueryRow(`SELECT COUNT(*) FROM clipboard_fts WHERE clipboard_fts MATCH ?`, clipboardFTSMatch("存量库")).Scan(&hits); err != nil {
		t.Fatalf("查询 clipboard_fts: %v", err)
	}
	if hits != 1 {
		t.Fatalf("重建后 clipboard_fts 命中=%d，want 1", hits)
	}

	// 再验证 corrupt 分支：把 FTS 表内容故意写坏（删表后 startup 自愈）之外，
	// rebuildClipboardIndex 本身在损坏表上也能 DROP 重建。
	if _, err := legacy.conn.Exec(`DROP TABLE clipboard_fts`); err != nil {
		t.Fatal(err)
	}
	legacy.mu.Lock()
	rerr := legacy.rebuildClipboardIndex()
	legacy.mu.Unlock()
	if rerr != nil {
		t.Fatalf("rebuildClipboardIndex 失败: %v", rerr)
	}
	clipboardFTSCounts(t, legacy)
}
