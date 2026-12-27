package db

import (
	"fmt"
	"strings"
	"time"
)

// FeedSource 一个订阅源。etag / last_modified 用于条件请求，避免每轮把整份 feed 拉回来。
type FeedSource struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	Kind         string `json:"kind"` // auto | rss | atom
	Enabled      bool   `json:"enabled"`
	IntervalMin  int    `json:"intervalMin"`
	Keywords     string `json:"keywords"`
	LastFetchAt  string `json:"lastFetchAt"`
	LastFetchTS  int64  `json:"lastFetchTs"`
	ETag         string `json:"etag"`
	LastModified string `json:"lastModified"`
	LastError    string `json:"lastError"`
	Sort         int    `json:"sort"`
	CreatedAt    string `json:"createdAt"`
}

// FeedEntry 一条抓下来的文章。guid 来自 feed 自身，没有时用 link+title 兜底，
// 去重靠 (source_id, guid) 唯一索引。
type FeedEntry struct {
	ID          string `json:"id"`
	SourceID    string `json:"sourceId"`
	GUID        string `json:"guid"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Summary     string `json:"summary"`
	PublishedAt string `json:"publishedAt"`
	FetchedAt   string `json:"fetchedAt"`
	Read        bool   `json:"read"`
	Starred     bool   `json:"starred"`
}

const feedSourceCols = `id, name, url, kind, enabled, interval_min, keywords,
	last_fetch_at, last_fetch_ts, etag, last_modified, last_error, sort, created_at`

const feedEntryCols = `id, source_id, guid, title, url, summary, published_at, fetched_at, read, starred`

func feedSourceFromMap(m map[string]interface{}) FeedSource {
	return FeedSource{
		ID: str(m["id"]), Name: str(m["name"]), URL: str(m["url"]),
		Kind: str(m["kind"]), Enabled: integer(m["enabled"]) != 0,
		IntervalMin: integer(m["interval_min"]), Keywords: str(m["keywords"]),
		LastFetchAt: str(m["last_fetch_at"]), LastFetchTS: int64(integer(m["last_fetch_ts"])),
		ETag: str(m["etag"]), LastModified: str(m["last_modified"]),
		LastError: str(m["last_error"]), Sort: integer(m["sort"]), CreatedAt: str(m["created_at"]),
	}
}

func feedEntryFromMap(m map[string]interface{}) FeedEntry {
	return FeedEntry{
		ID: str(m["id"]), SourceID: str(m["source_id"]), GUID: str(m["guid"]),
		Title: str(m["title"]), URL: str(m["url"]), Summary: str(m["summary"]),
		PublishedAt: str(m["published_at"]), FetchedAt: str(m["fetched_at"]),
		Read: integer(m["read"]) != 0, Starred: integer(m["starred"]) != 0,
	}
}

func (d *Database) ListFeedSources() ([]FeedSource, error) {
	rows, err := d.Query(`SELECT ` + feedSourceCols + ` FROM feed_sources ORDER BY sort ASC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	out := make([]FeedSource, 0, len(rows))
	for _, r := range rows {
		out = append(out, feedSourceFromMap(r))
	}
	return out, nil
}

func (d *Database) GetFeedSource(id string) (*FeedSource, error) {
	row, err := d.QueryOne(`SELECT `+feedSourceCols+` FROM feed_sources WHERE id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	s := feedSourceFromMap(row)
	return &s, nil
}

// UpsertFeedSource 新建或更新订阅源。运行态字段（etag / last_fetch_* / last_error）
// 不由此方法写入，避免用户在界面改个名字就把条件请求基线清掉。
func (d *Database) UpsertFeedSource(s *FeedSource) error {
	s.Name = strings.TrimSpace(s.Name)
	s.URL = strings.TrimSpace(s.URL)
	if s.Name == "" || s.URL == "" {
		return fmt.Errorf("订阅源名称与地址不能为空")
	}
	if s.IntervalMin < 5 {
		s.IntervalMin = 60
	}
	if s.Kind == "" {
		s.Kind = "auto"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if s.ID == "" {
		var maxSort int
		_ = d.conn.QueryRow("SELECT COALESCE(MAX(sort), 0) FROM feed_sources").Scan(&maxSort)
		s.ID = newID()
		s.Sort = maxSort + 1
		s.CreatedAt = time.Now().Format(time.RFC3339)
		_, err := d.conn.Exec(`INSERT INTO feed_sources (`+feedSourceCols+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', 0, '', '', '', ?, ?)`,
			s.ID, s.Name, s.URL, s.Kind, b2i(s.Enabled), s.IntervalMin, s.Keywords, s.Sort, s.CreatedAt)
		return err
	}
	_, err := d.conn.Exec(`UPDATE feed_sources SET
		name = ?, url = ?, kind = ?, enabled = ?, interval_min = ?, keywords = ?
		WHERE id = ?`,
		s.Name, s.URL, s.Kind, b2i(s.Enabled), s.IntervalMin, s.Keywords, s.ID)
	return err
}

func (d *Database) DeleteFeedSource(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.conn.Exec("DELETE FROM feed_entries WHERE source_id = ?", id); err != nil {
		return err
	}
	_, err := d.conn.Exec("DELETE FROM feed_sources WHERE id = ?", id)
	return err
}

func (d *Database) SetFeedSourceEnabled(id string, enabled bool) error {
	return d.ExecuteParams("UPDATE feed_sources SET enabled = ? WHERE id = ?", []interface{}{b2i(enabled), id})
}

// UpdateFeedFetch 记录一次抓取结果。lastErr 为空表示成功。
func (d *Database) UpdateFeedFetch(id, fetchedAt, etag, lastModified, lastErr string) error {
	return d.ExecuteParams(`UPDATE feed_sources SET
		last_fetch_at = ?, last_fetch_ts = ?, etag = ?, last_modified = ?, last_error = ?
		WHERE id = ?`, []interface{}{
		fetchedAt, time.Now().Unix(), etag, lastModified, lastErr, id,
	})
}

// maxFeedEntriesPerSource 每个订阅源保留的最近条目数。订阅条目只增不减会让库
// 随订阅年限无限膨胀（单条 summary 可达数 KB），按抓取时间保留最近一批即可；
// 用户加星标（starred=1）的条目视为收藏，永不自动清理。
const maxFeedEntriesPerSource = 500

// pruneFeedEntriesLocked 裁剪单个源的旧条目。调用方需持 d.mu.Lock。
func (d *Database) pruneFeedEntriesLocked(sourceID string) error {
	var total int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM feed_entries WHERE source_id = ?`, sourceID).Scan(&total); err != nil {
		return err
	}
	// 未超限时跳过 DELETE，避免每抓一条新文章都对该源做一次 NOT IN 扫描。
	if total <= maxFeedEntriesPerSource {
		return nil
	}
	_, err := d.conn.Exec(`DELETE FROM feed_entries
		WHERE source_id = ? AND starred = 0 AND id NOT IN (
			SELECT id FROM feed_entries WHERE source_id = ?
			ORDER BY fetched_at DESC, id DESC LIMIT ?
		)`, sourceID, sourceID, maxFeedEntriesPerSource)
	return err
}

// InsertFeedEntry 插入一条新条目；重复 guid 返回 false，不算错误。
// 实际写入新行后按源裁剪旧条目，保证数据不会只增不减。
func (d *Database) InsertFeedEntry(e *FeedEntry) (bool, error) {
	if e.GUID == "" {
		return false, fmt.Errorf("条目缺少 guid")
	}
	e.ID = newID()
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.conn.Exec(`INSERT OR IGNORE INTO feed_entries (`+feedEntryCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.SourceID, e.GUID, e.Title, e.URL, e.Summary,
		e.PublishedAt, e.FetchedAt, b2i(e.Read), b2i(e.Starred))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		if err := d.pruneFeedEntriesLocked(e.SourceID); err != nil {
			return true, err
		}
	}
	return n > 0, nil
}

func (d *Database) ListFeedEntries(sourceID string, unreadOnly bool, limit int) ([]FeedEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := `SELECT ` + feedEntryCols + ` FROM feed_entries WHERE 1=1`
	var args []interface{}
	if sourceID != "" {
		q += ` AND source_id = ?`
		args = append(args, sourceID)
	}
	if unreadOnly {
		q += ` AND read = 0`
	}
	q += ` ORDER BY fetched_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	out := make([]FeedEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, feedEntryFromMap(r))
	}
	return out, nil
}

func (d *Database) SetFeedEntryFlag(id, column string, value bool) error {
	// 列名不接受调用方拼接：只有这两个白名单值能进 SQL。
	if column != "read" && column != "starred" {
		return fmt.Errorf("非法字段: %s", column)
	}
	return d.ExecuteParams("UPDATE feed_entries SET "+column+" = ? WHERE id = ?", []interface{}{b2i(value), id})
}

func (d *Database) UnreadFeedCount() int {
	row, err := d.QueryOne("SELECT COUNT(*) AS c FROM feed_entries WHERE read = 0")
	if err != nil || row == nil {
		return 0
	}
	return integer(row["c"])
}
