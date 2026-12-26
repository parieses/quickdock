package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ClipboardPhrase 常用语：剪贴板面板第二页里用户攒的常用文本片段
// （地址、手机号、固定回复这类反复要贴的内容），点一下整段上剪贴板。
//
// 表名刻意不叫 snippets：schema.go 的历史迁移会把 snippets 合并/重命名为 notes，
// 用这个名字会在迁移老库时被误吞。归在 clipboard_ 前缀下也与领域对齐。
type ClipboardPhrase struct {
	ID        string `json:"id"`
	Content   string `json:"content"`
	GroupName string `json:"groupName"` // 空串 = 默认分组
	CopyCount int    `json:"copyCount"`
	CreatedTs int64  `json:"createdTs"`
	UpdatedTs int64  `json:"updatedTs"`
}

const clipPhraseCols = `id, content, group_name, copy_count, created_ts, updated_ts`

func scanClipPhrase(s rowScanner) (ClipboardPhrase, error) {
	var p ClipboardPhrase
	err := s.Scan(&p.ID, &p.Content, &p.GroupName, &p.CopyCount, &p.CreatedTs, &p.UpdatedTs)
	return p, err
}

// clipPhraseMaxLen 单条内容上限。常用语是「整段要贴出去的文本」，比便签短得多；
// 再长的内容该进笔记或置物架，而不是占着快捷列表。
const clipPhraseMaxLen = 5000

// UpsertClipboardPhrase 新建（p.ID 为空）或更新常用语，返回落库后的完整行。
// 内容必填；分组名只做首尾去空白，允许任意文案（前端给历史分组做补全）。
func (d *Database) UpsertClipboardPhrase(p *ClipboardPhrase) (*ClipboardPhrase, error) {
	p.Content = strings.TrimSpace(p.Content)
	if p.Content == "" {
		return nil, fmt.Errorf("常用语内容不能为空")
	}
	if len([]rune(p.Content)) > clipPhraseMaxLen {
		return nil, fmt.Errorf("常用语内容过长（上限 %d 字）", clipPhraseMaxLen)
	}
	p.GroupName = strings.TrimSpace(p.GroupName)
	now := time.Now().UnixMilli()
	if p.ID == "" {
		p.ID = newID()
		p.CopyCount = 0
		p.CreatedTs = now
		p.UpdatedTs = now
		d.mu.Lock()
		defer d.mu.Unlock()
		_, err := d.conn.Exec(
			`INSERT INTO clipboard_phrases (id, content, group_name, copy_count, created_ts, updated_ts)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			p.ID, p.Content, p.GroupName, p.CopyCount, p.CreatedTs, p.UpdatedTs,
		)
		if err != nil {
			return nil, err
		}
		return p, nil
	}
	p.UpdatedTs = now
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.conn.Exec(
		`UPDATE clipboard_phrases SET content=?, group_name=?, updated_ts=? WHERE id=?`,
		p.Content, p.GroupName, p.UpdatedTs, p.ID,
	)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("常用语不存在或已被删除")
	}
	return p, nil
}

// ListClipboardPhrases 全部常用语。排序：常用者上浮（copy_count 降序），
// 同次数按最近改动，新加的立刻能在顶部看到。
func (d *Database) ListClipboardPhrases() ([]ClipboardPhrase, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.conn.Query(`SELECT ` + clipPhraseCols + ` FROM clipboard_phrases ORDER BY copy_count DESC, updated_ts DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// 非 nil 空切片：新表没有常用语时返回 [] 而不是 null，
	// 前端不必把「还没有数据」误判成加载失败。
	out := make([]ClipboardPhrase, 0)
	for rows.Next() {
		p, err := scanClipPhrase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteClipboardPhrase 删除常用语
func (d *Database) DeleteClipboardPhrase(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec(`DELETE FROM clipboard_phrases WHERE id = ?`, id)
	return err
}

// TouchClipboardPhrases 批量加一次使用计数（复制/粘贴成功后调用）。
// IN 占位符按 ids 长度现拼，调用方保证 ids 非空且元素来自本表主键。
func (d *Database) TouchClipboardPhrases(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	ph := strings.Repeat("?,", len(ids))
	ph = ph[:len(ph)-1]
	args := make([]interface{}, 0, len(ids)+1)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, time.Now().UnixMilli())
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.conn.Exec(
		`UPDATE clipboard_phrases SET copy_count = copy_count + 1, updated_ts = ? WHERE id IN (`+ph+`)`,
		args...,
	)
	return err
}

// ensure rowScanner 接口与本包既有实现一致（编译期校验）
var _ rowScanner = (*sql.Row)(nil)
var _ rowScanner = (*sql.Rows)(nil)

// ---- 首次安装预置的一批常用语 ----
// 只放通用、不含个人信息的文本片段；地址/手机号这类用「字段名：」占位，
// 用户自己补上真实内容即可（也方便按分组筛选）。

const clipPhraseSeedFlag = "clipboard_phrases_seeded"

type builtinClipPhrase struct {
	Group   string
	Content string
}

var builtinClipPhrases = []builtinClipPhrase{
	// 常用回复
	{"常用回复", "好的，收到，马上处理。"},
	{"常用回复", "已收到，稍后回复您。"},
	{"常用回复", "稍等，我确认一下再答复。"},
	{"常用回复", "没问题，可以按这个方案来。"},
	{"常用回复", "我先看看，有进展第一时间通知你。"},
	{"常用回复", "辛苦了，谢谢！"},
	{"常用回复", "麻烦了，感谢配合～"},
	{"常用回复", "不好意思，刚才没看到消息。"},
	// 工作沟通
	{"工作沟通", "麻烦帮忙看一下～ 谢谢！"},
	{"工作沟通", "请问这个什么时候能确认？"},
	{"工作沟通", "我这边已经处理好了，请查收。"},
	{"工作沟通", "进展同步：目前已完成，等待下一步确认。"},
	{"工作沟通", "会议纪要我整理后发给大家。"},
	{"工作沟通", "这个需求我先排进待办，稍后评估工作量。"},
	// 信息填写
	{"信息填写", "姓名："},
	{"信息填写", "手机号："},
	{"信息填写", "邮箱："},
	{"信息填写", "收货地址："},
	{"信息填写", "备注："},
	{"信息填写", "会议链接："},
	// 礼貌用语
	{"礼貌用语", "早上好～"},
	{"礼貌用语", "打扰一下，方便沟通个问题吗？"},
	{"礼貌用语", "感谢支持，祝工作顺利！"},
	{"礼貌用语", "抱歉打扰，方便时回复即可。"},
	// AI 提问
	{"AI 提问", "请帮我总结这段代码的作用，并指出潜在问题。"},
	{"AI 提问", "请给出可运行的修复方案，尽量保持改动最小。"},
	{"AI 提问", "帮我写一条清晰的 commit message。"},
	{"AI 提问", "请用简洁的要点列出这件事的风险和下一步建议。"},
	// 开发备注
	{"开发备注", "TODO: 待补充"},
	{"开发备注", "FIXME: 需修复"},
	{"开发备注", "仅供参考，以最终版本为准。"},
}

// seedClipboardPhrases 在 migrate() 建表之后调用，已持有 d.mu 写锁，
// 因此直接用 d.conn，不再调用本文件的加锁方法。
//
// 只在「从未 seed 过且表为空」时写一批预设，并把标记落进 app_state：
//   - 老用户库里已有自己攒的常用语，不会被预设污染；
//   - 用户删掉某条预设后，下次启动不会复活；
//   - 时间戳按列表顺序递减，列表默认按 updated_ts 倒序展示时正好保持预设顺序，
//     用户之后新增的常用语时间戳更大，自然排在最前。
func (d *Database) seedClipboardPhrases() error {
	var flag string
	err := d.conn.QueryRow(`SELECT value FROM app_state WHERE key = ?`, clipPhraseSeedFlag).Scan(&flag)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var cnt int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM clipboard_phrases`).Scan(&cnt); err != nil {
		return err
	}

	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if cnt == 0 {
		now := time.Now().UnixMilli()
		for i, p := range builtinClipPhrases {
			ts := now - int64(i)*1000
			if _, err := tx.Exec(
				`INSERT OR IGNORE INTO clipboard_phrases (id, content, group_name, copy_count, created_ts, updated_ts)
				 VALUES (?, ?, ?, 0, ?, ?)`,
				fmt.Sprintf("preset_phrase_%03d", i+1), p.Content, p.Group, ts, ts,
			); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO app_state (key, value) VALUES (?, '1')`, clipPhraseSeedFlag); err != nil {
		return err
	}
	return tx.Commit()
}
