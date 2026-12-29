package editor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"quickdock/internal/platform"
	"quickdock/services"
)

// 本地历史：每次保存前，把磁盘上那一份留一版。
//
// 和 recovery 的分工必须分清（两套目录、两套语义，不要合并）：
//   - recovery 存的是「内存里还没落盘的脏内容」，一个文件一份、保存即删，救命用；
//   - history  存的是「上一次保存在磁盘上的内容」，一个文件多份、只增不删到上限淘汰，
//     回退用。回收站救误删，历史救「存完才发现改坏了」——而且不要求文件在 git 仓库里。
//
// 快照放在 saveText 里 atomicWrite 成功之后抓：那时 cur 还是覆盖前的原始字节，
// 且「保存真的成功了」才留痕。失败时不留，免得历史里躺着一版和磁盘毫无关系的旧内容。
const (
	historyDirName = "editor-history"
	// maxHistoryPerFile 单文件保留版数。12 版足够覆盖「连存十几次才发现改坏」，
	// 再多的版本用户也不会逐个翻；按文件淘汰，一个热门文件不会挤掉别人的历史。
	maxHistoryPerFile = 12
	// 单版上限与编辑器读取上限对齐：超过 8MB 的文件本来就是截断只读，留半截历史没意义。
	maxHistoryBytes = 8 << 20
)

// historyRoot 历史目录的父目录，默认跟数据目录走；测试里换成 t.TempDir，
// 避免 `go test` 在用户真实 QuickDock 里留下一堆历史版本。
var historyRoot = platform.DefaultDataDir

// historySeq 为同纳秒生成的快照 ID 提供严格递增后缀。
var historySeq atomic.Uint64

// editorHistoryEntry 落盘的一版。Content 存解码后的正文 + 编码/EOL，
// 恢复时走 EditorSave 原样写回（不另开「恢复即覆盖」的旁路）。
type editorHistoryEntry struct {
	ID       string `json:"id"`
	SavedAt  string `json:"savedAt"`
	Size     int64  `json:"size"`
	Digest   string `json:"digest"`
	Encoding string `json:"encoding"`
	EOL      string `json:"eol"`
	Content  string `json:"content"`
}

// editorHistoryMeta 列表用，不含正文——启动/打开面板时不想把 12 版正文全搬进 WebView。
type editorHistoryMeta struct {
	ID       string `json:"id"`
	SavedAt  string `json:"savedAt"`
	Size     int64  `json:"size"`
	Digest   string `json:"digest"`
	Encoding string `json:"encoding"`
	EOL      string `json:"eol"`
}

// historyDir 历史根目录，0700：正文可能含密钥（.env 是常见编辑对象）。
func historyDir() (string, error) {
	dir := filepath.Join(historyRoot(), historyDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// historyFilePrefix 用路径摘要当文件名前缀，避免 Windows 路径里的冒号/反斜杠
// 进文件名；同一文件（大小写折叠后）共用一份前缀，和 recoveryFileName 同口径。
func historyFilePrefix(norm string) string {
	sum := sha256.Sum256([]byte(pathKey(norm)))
	return hex.EncodeToString(sum[:8])
}

func historyFilePath(norm, id string) (string, error) {
	dir, err := historyDir()
	if err != nil {
		return "", err
	}
	// id 由后端生成（纳秒+序号），这里仍做一次清洗，杜绝任何路径穿越的可能。
	id = strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(id)
	return filepath.Join(dir, historyFilePrefix(norm)+"-"+id+".json"), nil
}

// snapshotHistory 留一版旧内容。失败一律静默：历史是「额外的退路」，
// 不该因为目录不可写就让用户已经成功的保存变成报错。
func snapshotHistory(norm string, cur []byte, encoding, eol string) {
	if len(cur) > maxHistoryBytes {
		return
	}
	text, enc, err := decodeText(cur)
	if err != nil {
		return
	}
	if encoding == "" {
		encoding = enc
	}
	if eol == "" {
		eol, _ = detectEOL(text)
	}
	// 纳秒主导 + 定宽原子序号兜底：Windows 同纳秒不碰撞，且字典序仍是时间序
	// （listHistory / pruneHistory 依赖这一契约按 ID 排序）。
	id := fmt.Sprintf("%d-%016d", time.Now().UnixNano(), historySeq.Add(1))
	entry := editorHistoryEntry{
		ID:       id,
		SavedAt:  time.Now().Format(time.RFC3339Nano),
		Size:     int64(len(cur)),
		Digest:   digestOf(cur),
		Encoding: encoding,
		EOL:      eol,
		Content:  text,
	}
	b, merr := json.Marshal(&entry)
	if merr != nil {
		return
	}
	target, perr := historyFilePath(norm, id)
	if perr != nil {
		return
	}
	if werr := atomicWrite(target, b, 0o600); werr != nil {
		return
	}
	pruneHistory(filepath.Dir(target), historyFilePrefix(norm))
}

// EditorHistoryList 列某文件的历史版本（新→旧，不含正文）。
func (s *EditorService) EditorHistoryList(path string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	items := listHistory(norm)
	return services.Ok(map[string]interface{}{"items": items, "path": norm})
}

// EditorHistoryContent 取一版正文（对比 / 恢复到编辑器用）。
// 不校验 grants：和历史快照一样，保护的是「这个文件曾经长什么样」，
// 绑在会过期的授权上等于在最需要时失效。
func (s *EditorService) EditorHistoryContent(path, id string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	target, err := historyFilePath(norm, id)
	if err != nil {
		return failErr(wrapErr(CodeInternal, "准备历史目录失败", err))
	}
	raw, rerr := os.ReadFile(target)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return fail(CodeNotFound, "没有这一版历史")
		}
		return failErr(wrapErr(CodeReadFailed, "读取历史版本失败", rerr))
	}
	var entry editorHistoryEntry
	if uerr := json.Unmarshal(raw, &entry); uerr != nil {
		return failErr(wrapErr(CodeReadFailed, "历史版本已损坏", uerr))
	}
	return services.Ok(&entry)
}

// EditorHistoryClear 清空某文件的全部历史。删除文件时会调——留着历史，
// 下次打开同名文件会看到一堆不属于它的旧版本。
func (s *EditorService) EditorHistoryClear(path string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	if err := clearHistory(norm); err != nil {
		return failErr(wrapErr(CodeWriteFailed, "清空历史失败", err))
	}
	return services.Ok(true)
}

// ---- 内部 ----

func listHistory(norm string) []editorHistoryMeta {
	dir, err := historyDir()
	if err != nil {
		return []editorHistoryMeta{}
	}
	prefix := historyFilePrefix(norm) + "-"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []editorHistoryMeta{}
	}
	items := make([]editorHistoryMeta, 0, 8)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		var entry editorHistoryEntry
		if json.Unmarshal(raw, &entry) != nil || entry.ID == "" {
			continue
		}
		items = append(items, editorHistoryMeta{
			ID: entry.ID, SavedAt: entry.SavedAt, Size: entry.Size,
			Digest: entry.Digest, Encoding: entry.Encoding, EOL: entry.EOL,
		})
	}
	// ID 是纳秒时间戳字符串，字典序即时间序；倒过来就是新→旧。
	sort.Slice(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	return items
}

// pruneHistory 只淘汰同一文件前缀下的最旧版本，不碰别的文件。
func pruneHistory(dir, prefix string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		path string
		id   string
	}
	list := make([]item, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix+"-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		list = append(list, item{path: filepath.Join(dir, e.Name()), id: e.Name()})
	}
	if len(list) <= maxHistoryPerFile {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].id < list[j].id })
	for _, it := range list[:len(list)-maxHistoryPerFile] {
		_ = os.Remove(it.path)
	}
}

func clearHistory(norm string) error {
	return clearHistoryPrefixes([]string{historyFilePrefix(norm) + "-"})
}

// clearHistoryUnder 删掉 target 及其子树下所有文件的历史（目录删除时用）。
// 历史文件按路径摘要命名、内容里没有原路径，所以先在删除前把子树里的路径枚举一遍，
// 攒出各自的摘要前缀再逐个清——删除后路径就没了，事后没法反推。
func clearHistoryUnder(target string) {
	dir, err := historyDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefixes := make([]string, 0, 8)
	_ = filepath.WalkDir(target, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		prefixes = append(prefixes, historyFilePrefix(p)+"-")
		return nil
	})
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(e.Name(), prefix) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
				break
			}
		}
	}
}

func clearHistoryPrefixes(prefixes []string) error {
	dir, err := historyDir()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(e.Name(), prefix) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
				break
			}
		}
	}
	return nil
}

// migrateHistoryPrefix 文件改名/移动后把历史跟着迁过去。
// 和 migrateRecoveryPrefix 同样的理由：不迁的话，改名后打开只剩空白历史，
// 用户明明记得「这个文件有历史」，看起来就是功能坏了。
func migrateHistoryPrefix(from, to string) {
	dir, err := historyDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	oldPrefix := historyFilePrefix(from)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), oldPrefix+"-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		raw, rerr := os.ReadFile(full)
		if rerr != nil {
			continue
		}
		var entry editorHistoryEntry
		if json.Unmarshal(raw, &entry) != nil || entry.ID == "" {
			continue
		}
		// 历史内容与路径无关（正文 + 编码 + EOL），改名只需把文件名前缀从旧摘要换成新摘要。
		suffix := strings.TrimPrefix(e.Name(), oldPrefix)
		target := filepath.Join(dir, historyFilePrefix(to)+suffix)
		if werr := os.WriteFile(target, raw, 0o600); werr != nil {
			continue
		}
		if pathKey(target) != pathKey(full) {
			_ = os.Remove(full)
		}
	}
}
