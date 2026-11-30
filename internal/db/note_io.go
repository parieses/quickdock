package db

// 笔记批量导入 / 导出。
//
// 为什么用「带相对路径的扁平列表」而不是嵌套 JSON 树：
// 开发者最常见的迁移来源是 Obsidian / 一堆 .md 文件，目录层级就是 path。
// 扁平列表既能无损表达树，也能直接被别的工具消费；导入时按 / 逐级
// find-or-create 文件夹，同名文档跳过（不新建也不覆盖），同一份格式导出
// 再导回来结构完全不变（不产生副本，二次导入 created = skipped 之外的 0）。
// 名字里的 / 与 \ 在路径里转义成 %2F / %5C。

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"quickdock/internal/logger"
)

// NoteExport 一条导出项。Path 是用 / 分隔的相对路径，文档带 .md 后缀。
type NoteExport struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Tags    string `json:"tags"`
	Format  string `json:"format"`
}

// NoteImportStats 一次导入的结果：新建与跳过各多少篇。
//
// 同 (父目录, 名称) 已存在的文档一律跳过：既不新建行也不覆盖内容，
// 「导出再导回来」结构完全不变，库里比备份更新的编辑也不会被旧数据冲掉。
// 跳过不区分「同名同内容」与「同名不同内容」，口径见 ImportNoteBatchStats。
type NoteImportStats struct {
	Created int `json:"created"` // 新建的文档数
	Skipped int `json:"skipped"` // 因 (父目录, 名称) 已存在而跳过的篇数
}

// escapeNotePathSegment / unescapeNotePathSegment —— 导出路径里单段的转义。
//
// 路径用 / 分隔层级，但笔记与文件夹名本身可以含 /（标题里写「读/写」很常见）。
// 不转义时这个词在导入侧会被拆成两级目录，往返一次结构就变了。
// 先转 % 再转分隔符，保证反转义可逆：反过来（先转 /）会把 %2F 里的 % 二次转义。
// 反斜杠也要转，因为导入前会把 \ 统一成 /（Windows 用户手写的路径）。
func escapeNotePathSegment(s string) string {
	s = strings.ReplaceAll(s, "%", "%25")
	s = strings.ReplaceAll(s, "/", "%2F")
	return strings.ReplaceAll(s, `\`, "%5C")
}

func unescapeNotePathSegment(s string) string {
	s = strings.ReplaceAll(s, "%2F", "/")
	s = strings.ReplaceAll(s, "%5C", `\`)
	return strings.ReplaceAll(s, "%25", "%")
}

// trimNoteMarkdownExt 只剥一层 .md（大小写不敏感）。
//
// 导出侧**无条件**追加 .md，所以这里也只能剥一层：名字本身就带 .md 的笔记
// （foo.md → 导出 foo.md.md）才能原样导回来，否则每往返一次标题就少一截。
func trimNoteMarkdownExt(name string) string {
	if len(name) >= 3 && strings.EqualFold(name[len(name)-3:], ".md") {
		return strings.TrimSpace(name[:len(name)-3])
	}
	return name
}

// noteFrontMatter 单篇 Markdown 导出时写在正文前的元数据块。
type noteFrontMatter struct {
	Title  string
	Tags   string // JSON 数组字符串
	Format string
}

// parseNoteFrontMatter 解析 YAML front-matter，返回元数据与剥掉元数据后的正文。
//
// 只认 title / tags / format（本应用导出的就是这三个键），别的键连同整块一起丢掉——
// 保留一块不认识的 YAML 在正文里反而会被 markdown 渲染成一条水平线加几行文字。
// 判定严格：`---` 必须出现在**首行**且能找到闭合行；正文里以 --- 开头的普通内容
// （分隔线）不会被误当元数据，没有闭合块时整段按正文处理。
func parseNoteFrontMatter(content string) (noteFrontMatter, string) {
	var fm noteFrontMatter
	s := strings.TrimPrefix(content, "\ufeff")
	lines := strings.Split(s, "\n")
	if len(lines) < 2 || strings.TrimSpace(strings.TrimRight(lines[0], "\r")) != "---" {
		return fm, content
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		t := strings.TrimSpace(strings.TrimRight(lines[i], "\r"))
		if t == "---" || t == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return fm, content
	}
	for _, line := range lines[1:end] {
		key, val, ok := splitFrontMatterLine(line)
		if !ok {
			continue
		}
		switch key {
		case "title":
			fm.Title = val
		case "tags":
			fm.Tags = normalizeFrontMatterTags(val)
		case "format":
			fm.Format = val
		}
	}
	body := strings.Join(lines[end+1:], "\n")
	// 闭合行后面的第一个空行是分隔用的，不算正文
	body = strings.TrimPrefix(body, "\n")
	return fm, body
}

// splitFrontMatterLine 拆一行 key: value，去掉值两侧的引号。
func splitFrontMatterLine(line string) (key, val string, ok bool) {
	line = strings.TrimSpace(strings.TrimRight(line, "\r"))
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	i := strings.Index(line, ":")
	if i <= 0 {
		return "", "", false
	}
	key = strings.ToLower(strings.TrimSpace(line[:i]))
	val = strings.TrimSpace(line[i+1:])
	if len(val) >= 2 && val[0] == '"' {
		// 导出侧写的是 JSON 字符串（JSON 是 YAML 1.2 的子集），直接用 JSON 解转义
		var out string
		if err := json.Unmarshal([]byte(val), &out); err == nil {
			val = out
		}
	} else if len(val) >= 2 && val[0] == '\'' {
		if j := strings.LastIndex(val, "'"); j > 0 {
			val = val[1:j]
		}
	}
	return key, val, true
}

// normalizeFrontMatterTags 把 front-matter 里的标签写法归一成 JSON 数组字符串。
//
// 支持 [a, b]（本应用导出）与 a, b（手写）两种；解析不出来就给空数组，
// 不让一次格式小错把整篇导入搞失败。
func normalizeFrontMatterTags(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "[]"
	}
	if strings.HasPrefix(v, "[") {
		var arr []string
		if err := json.Unmarshal([]byte(v), &arr); err == nil {
			if b, e := json.Marshal(arr); e == nil {
				return string(b)
			}
		}
		v = strings.Trim(v, "[]")
	}
	out := make([]string, 0, 4)
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(strings.Trim(p, `"'`)); p != "" {
			out = append(out, p)
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// ExportNoteBatch 导出全部笔记文档（不含文件夹节点本身，层级体现在 Path）。
func (d *Database) ExportNoteBatch() ([]NoteExport, error) {
	// 导出必须带正文，而树查询（ListNotesTree）为了性能只取轻量字段，
	// 所以这里走带正文的变体，别换回 ListNotesTree。
	nodes, err := d.ListNotesTreeWithContent()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]Note, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var pathOf func(n Note) string
	pathOf = func(n Note) string {
		// 层级不深，但历史脏数据可能把 parent_id 指成一个环，
		// 用深度上限兜住，别让一次导出把 UI 线程卡死。
		name := n.Name
		if name == "" {
			name = n.Keyword
		}
		cur, depth := n, 0
		parts := []string{escapeNotePathSegment(name)}
		for cur.ParentID != "" && depth < 32 {
			p, ok := byID[cur.ParentID]
			if !ok || p.ID == cur.ID {
				break
			}
			pn := p.Name
			if pn == "" {
				pn = p.Keyword
			}
			parts = append([]string{escapeNotePathSegment(pn)}, parts...)
			cur, depth = p, depth+1
		}
		return strings.Join(parts, "/")
	}

	out := make([]NoteExport, 0, len(nodes))
	for _, n := range nodes {
		if n.IsFolder || n.Keyword == NoteQuickKeyword {
			continue
		}
		// 无条件追加 .md：条件追加（名字已带 .md 就不加）在导入侧必须无条件
		// TrimSuffix，于是名为「foo.md」的笔记往返一次就变成「foo」。多一层后缀
		// 只是备份文件看着别扭，丢名字字符却是真丢数据。
		path := pathOf(n) + ".md"
		out = append(out, NoteExport{
			Path:    path,
			Content: n.Content,
			Tags:    n.Tags,
			Format:  n.Format,
		})
	}
	return out, nil
}

// ImportNoteBatch 导入一批笔记，返回新建的文档数。
//
// payload 有两种形态：
//  1. NoteExport 数组的 JSON（本工具导出的备份）；
//  2. 纯 Markdown 文本（前端选中一个 .md 文件时直接把内容传进来，
//     用 fallbackName 当标题）。
//
// 靠首个非空白字符是否是 '[' 来分流，比先 Unmarshal 再猜更省一次大字符串拷贝。
// ImportNoteBatch 的返回值用命名参数，是为了让 defer 里的索引重建能把错误带出去。
//
// 保留「只回 created」的旧签名给既有绑定用；需要区分新建/跳过的调用方走
// ImportNoteBatchStats（前端目前用「总条数 - created」推算非新建数，见 NoteManagerPage）。
func (d *Database) ImportNoteBatch(payload, parentID, fallbackName string) (created int, err error) {
	stats, err := d.ImportNoteBatchStats(payload, parentID, fallbackName)
	if stats != nil {
		created = stats.Created
	}
	return created, err
}

// importNoteTitle 从单篇导入的 fallbackName 里取出笔记标题。
//
// 调用方可能直接传完整路径（拖一个 .md 进来时前端常带上打开对话框的路径），
// 直接 TrimSuffix(".md") 会把目录层级留在标题里，而标题同时是 notes.name
// 与 FTS 索引列，标题带路径会让搜索与显示一起变脏。所以先取最后一段，
// 再大小写不敏感地剥掉 .md / .markdown（Windows 上常见 .MD 大写）。
func importNoteTitle(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = strings.TrimSpace(name[i+1:])
	}
	lower := strings.ToLower(name)
	for _, ext := range []string{".markdown", ".md"} {
		if strings.HasSuffix(lower, ext) {
			return strings.TrimSpace(name[:len(name)-len(ext)])
		}
	}
	return name
}

// ImportNoteBatchStats 导入一批笔记，返回新建/跳过的篇数。
//
// 同 (父目录, 名称) 已存在文档时**跳过**：不新建行、不覆盖正文、不留修订。
// 旧实现无条件 createNoteDocLocked，导致「导出再导回来」结构翻倍、
// 二次导入 created 恒等于总篇数；上一版改为原地覆盖，但备份往往比库里的
// 编辑旧，覆盖会用旧数据冲掉新改动，所以最终收敛为跳过。
// 同名但内容不同也按跳过处理：导入的目标是「不克隆、不破坏现状」，
// 真想用备份内容还原某篇，走修订历史或单篇导出，而不是整批导入。
func (d *Database) ImportNoteBatchStats(payload, parentID, fallbackName string) (stats *NoteImportStats, err error) {
	if strings.TrimSpace(payload) == "" {
		return nil, fmt.Errorf("导入内容为空")
	}
	stats = &NoteImportStats{}
	var items []NoteExport
	if strings.HasPrefix(strings.TrimSpace(payload), "[") {
		if err := json.Unmarshal([]byte(payload), &items); err != nil {
			return nil, fmt.Errorf("导入文件格式不是有效的笔记 JSON: %w", err)
		}
	} else {
		// 单篇 Markdown 可能带导出时写入的 front-matter：标题/标签/格式以它为准，
		// 否则「单篇导出 → 再导入」会丢掉标签与 text 格式。
		name := importNoteTitle(fallbackName)
		fm, body := parseNoteFrontMatter(payload)
		title := strings.TrimSpace(fm.Title)
		if title == "" {
			title = name
		}
		if title == "" {
			title = "导入的笔记"
		}
		format := fm.Format
		if format != "text" {
			format = "markdown"
		}
		tags := fm.Tags
		if tags == "" {
			tags = "[]"
		}
		// 标题可能含 / 或 \，拼进 path 前必须转义，否则会被当成目录层级拆开
		items = []NoteExport{{
			Path:    escapeNotePathSegment(title) + ".md",
			Content: body,
			Format:  format,
			Tags:    tags,
		}}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("导入文件里没有笔记")
	}
	if len(items) > 2000 {
		return nil, fmt.Errorf("一次最多导入 2000 篇，当前 %d 篇", len(items))
	}

	// 正文里的 [[...]] 是派生数据的真源，但 createNoteDocLocked 走 *Locked 变体
	// 刻意不碰 wiki 出边（service 层的 syncWikiLinks 也进不来）。攒下来整批结束
	// 再统一重建：那时所有笔记都已落库，跨文档的 [[标题]] 也能解析到 id。
	// 声明在 defer 之前，让中途失败的部分导入也能把已写入笔记的出边补齐。
	imported := make([]struct{ id, content string }, 0, len(items))

	// 整批只持一次写锁：内部全走 *Locked 变体（不自行加锁、不逐篇重建索引），
	// 末尾统一重建一次。否则 2000 篇导入会触发上千次全表重建（O(N²)），而且
	// 旧写法里 findOrCreateNoteFolder 带 RLock、CreateNoteDoc 带 Lock，
	// 与这里的外层写锁会 RWMutex 重入死锁。
	// 用 defer 而非在末尾直接重建：中途 return 时可能已经写进去一部分行，
	// 索引也必须跟着重建，保持与正文一致。重建放在 Unlock 之前，仍持锁。
	d.mu.Lock()
	defer func() {
		if rerr := d.rebuildNoteIndex(); rerr != nil && err == nil {
			err = rerr
		}
		// 中途 return 时可能已经写进去一部分行，这些笔记的 wiki 出边也要补齐；
		// 仍在同一把写锁内、直接走 d.conn，不调带锁的 SyncNoteWikiLinks（会重入死锁）。
		// 派生数据失败只记日志，不覆盖真正的导入错误。
		for _, n := range imported {
			if e := rebuildNoteWikiLinks(d.conn, n.id, n.content); e != nil {
				logger.W("[note] 批量导入重建 wiki 出边失败 id=%s: %v", n.id, e)
			}
		}
		d.mu.Unlock()
	}()

	// 同一次导入里复用已建的文件夹，避免 10 篇同目录笔记建出 10 个同名文件夹。
	folders := map[string]string{"": parentID}
	for _, item := range items {
		path := strings.TrimSpace(strings.ReplaceAll(item.Path, "\\", "/"))
		if path == "" {
			path = "未命名笔记.md"
		}
		segs := strings.Split(path, "/")
		for i := range segs {
			// 分段先反转义再 Trim：导出侧把名字里的 / 存成 %2F，
			// 这里还原回来才是真正的名字（含空格的名字导出时不会被转义）。
			segs[i] = strings.TrimSpace(unescapeNotePathSegment(segs[i]))
		}
		parent := parentID
		key := ""
		for _, dir := range segs[:len(segs)-1] {
			if dir == "" || dir == "." || dir == ".." {
				continue // 挡掉 ../ 之类的路径穿越，笔记路径不该能逃出树
			}
			key += dir + "/"
			if id, ok := folders[key]; ok {
				parent = id
				continue
			}
			id, e := d.findOrCreateNoteFolderLocked(parent, dir)
			if e != nil {
				return stats, e
			}
			folders[key] = id
			parent = id
		}
		name := trimNoteMarkdownExt(segs[len(segs)-1])
		if name == "" {
			name = "未命名笔记"
		}
		// 先按 (父目录 + name) 查重：命中就整篇跳过，不新建行、不覆盖内容、
		// 不动 updated_at。同名但内容不同同样跳过——库里那份可能比备份新。
		existingID, e := d.findNoteDocIDLocked(parent, name)
		if e != nil {
			return stats, e
		}
		if existingID != "" {
			stats.Skipped++
			continue
		}

		format := item.Format
		if format != "text" {
			format = "markdown"
		}
		tags := item.Tags
		if tags == "" {
			tags = "[]"
		}

		n, e := d.createNoteDocLocked(parent, name, item.Content, format)
		if e != nil {
			return stats, e
		}
		imported = append(imported, struct{ id, content string }{n.ID, item.Content})
		// createNoteDocLocked 把 tags 固定成 []，这里补写导入文件里带的标签。
		// 用 UpdateNoteTags 会额外留一条修订，导入本身就是一次明确的离散动作，
		// 留痕合理；但为了不让每篇导入都产生「空标签」垃圾修订，只在真有标签时写。
		if tags != "[]" {
			if e := d.updateNoteTagsByNameLocked(parent, name, tags); e != nil {
				return stats, e
			}
		}
		stats.Created++
	}
	return stats, nil
}

// findNoteDocIDLocked 按 (父目录 + 名称) 取同名文档 id，没有返回空串
// （调用方需持 d.mu）。同名多条时取最后一条，与 updateNoteTagsByNameLocked 口径一致。
func (d *Database) findNoteDocIDLocked(parentID, name string) (string, error) {
	var id string
	err := d.conn.QueryRow(`SELECT id FROM notes
		WHERE parent_id = ? AND name = ? AND is_folder = 0 ORDER BY rowid DESC LIMIT 1`,
		parentID, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// findOrCreateNoteFolderLocked 按 (parent, name) 复用已有文件夹，没有才建
// （调用方需持 d.mu；不自行加锁、不重建索引，专供 ImportNoteBatch 批量写）。
func (d *Database) findOrCreateNoteFolderLocked(parentID, name string) (string, error) {
	var id string
	err := d.conn.QueryRow(`SELECT id FROM notes
		WHERE parent_id = ? AND name = ? AND is_folder = 1 ORDER BY sort ASC LIMIT 1`, parentID, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err // 真故障别靠「再建一个文件夹」掩盖
	}
	n, err := d.createNoteFolderLocked(parentID, name)
	if err != nil {
		return "", err
	}
	return n.ID, nil
}

// updateNoteTagsByNameLocked 补标签（调用方需持 d.mu；不自行加锁、不重建索引）。
func (d *Database) updateNoteTagsByNameLocked(parentID, name, tags string) error {
	_, err := d.conn.Exec(`UPDATE notes SET tags = ?, updated_at = ?
		WHERE id = (SELECT id FROM notes WHERE parent_id = ? AND name = ? AND is_folder = 0
		            ORDER BY rowid DESC LIMIT 1)`,
		tags, time.Now().Format(time.RFC3339), parentID, name)
	return err
}

// UpdateNoteTagsByName 给刚导入/剪藏的文档补标签（按 parent+name 取最后一条）。
// 网页剪藏 ClipNote（services/note）会直接调它，所以保留公开的加锁版 + 同步索引；
// 批量导入走上面的 *Locked 变体，末尾统一刷一次。
func (d *Database) UpdateNoteTagsByName(parentID, name, tags string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.updateNoteTagsByNameLocked(parentID, name, tags); err != nil {
		return err
	}
	// 只重刷这一行：整表重建在这个入口上纯粹是浪费（剪藏一篇就 O(N) 重 tokenize）。
	return d.syncNoteIndexWhere(`id = (SELECT id FROM notes WHERE parent_id = ? AND name = ? AND is_folder = 0
		ORDER BY rowid DESC LIMIT 1)`, parentID, name)
}
