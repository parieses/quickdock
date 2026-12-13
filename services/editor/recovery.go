package editor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"quickdock/internal/fsguard"
	"quickdock/internal/platform"
	"quickdock/services"
)

// 未保存内容的热退出恢复。
//
// 为什么需要这一层：关窗只是 hide（windows.go 的 WindowClosing 钩子取消关闭），
// 内容还留在 WebView 里；但托盘退出、更新重启、dev 下 Ctrl+R 刷新这三条路径
// 都不走任何前端收尾——进程直接结束或页面直接重载，脏标签一声不响全丢。
// 恢复文件是唯一能覆盖它们的手段：三条路都到不了「保存」那一步。
//
// 与 session.go 的分工必须说清：会话只记「打开过哪些文件、光标在哪」，正文永远
// 以磁盘为准；这里记的是「磁盘上没有的那部分」。两套数据在语义上分开，恢复出来
// 的内容才不会被误当成磁盘现状——那是把用户往错误方向上推。
const (
	recoveryDirName = "editor-recovery"

	// maxRecoveryBytes 单文件上限。恢复副本的价值是「崩溃时少丢一点」，为它每次
	// debounce 写 8MB 反而会把编辑器拖住；而超过 2MB 的文本本来也改得少。
	maxRecoveryBytes = 2 << 20

	// maxRecoveryFiles 保留条数，按文件最后写入时间淘汰最旧。
	// 20 是一屏内能处理完的量：再多的「未保存文件」用户也不会逐个看。
	maxRecoveryFiles = 20
)

// editorRecoveryMeta 列表用的元数据：不含正文。
//
// 列表必须廉价——启动时立刻要弹「上次有 N 个文件未保存」，此时把 20 个副本的正文
// 全解一遍再送进 WebView 是白等。正文按需走 EditorRecoveryTake 一条一条取。
type editorRecoveryMeta struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// SavedAt 最后一次写入副本的时间（给用户看「什么时候丢的」）
	SavedAt string `json:"savedAt"`
	// Size 是副本正文的字节数，不是磁盘文件大小
	Size int64 `json:"size"`
	// BaseSize / BaseModTime 是开始编辑时磁盘上那份的状态，用来判断「磁盘变了没有」
	BaseSize    int64  `json:"baseSize"`
	BaseModTime string `json:"baseModTime"`
	Encoding    string `json:"encoding"`
	EOL         string `json:"eol"`
	// DiskState same / changed / missing / unknown，由列表时 stat 得出
	DiskState string `json:"diskState"`
}

// editorRecoveryFile 落盘的完整记录（元数据 + 正文 + 基线摘要）。
type editorRecoveryFile struct {
	editorRecoveryMeta
	BaseDigest string `json:"baseDigest"`
	Content    string `json:"content"`
}

// recoveryRoot 恢复目录的父目录。默认跟数据目录走，测试里替换成 t.TempDir——
// 直接写用户真实的数据目录会让 `go test` 产出一堆「用户的未保存文件」。
var recoveryRoot = platform.DefaultDataDir

// recoveryDir 恢复副本目录。
//
// 放在数据目录而不是硬编码 ~/.quickdock：设置页允许改存储位置，硬编码会把
// 副本留在旧盘上，换盘之后用户在「新位置」找不到自己的未保存内容。
func recoveryDir() (string, error) {
	dir := filepath.Join(recoveryRoot(), recoveryDirName)
	// 0700：这里放的是用户未保存的正文，可能含密钥（.env 是常见编辑对象）。
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// recoveryFileName 用路径摘要当文件名。
//
// 不用路径本身转义：Windows 路径带冒号、反斜杠，长路径还会超文件名上限；
// 摘要是定长的，且天然去掉了「同一文件不同写法」的重复副本（normalizePath
// 已经在调用前统一过口径）。
func recoveryFileName(norm string) string {
	sum := sha256.Sum256([]byte(pathKey(norm)))
	return hex.EncodeToString(sum[:8]) + ".json"
}

func recoveryFilePath(norm string) (string, error) {
	dir, err := recoveryDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, recoveryFileName(norm)), nil
}

// EditorRecoverySave 写一份脏内容副本。前端在停止输入 2 秒、切换标签、关闭标签时调。
//
// 不校验 grants：授权表有 200 条上限，长期使用会把旧文件挤出去，而「正在编辑的
// 文件」恰恰最需要保护——把保护动作绑在会过期的授权上，等于在最不该失效的时候失效。
// 路径仍要 normalize，否则同一文件会有两份副本。
func (s *EditorService) EditorRecoverySave(path, content, baseDigest string, baseSize int64, baseModTime, encoding, eol string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	if len(content) > maxRecoveryBytes {
		// 静默跳过而不是报错：这是「保护不了」而不是「用户做错了」，
		// 弹一个提示只会让人以为保存失败。
		return services.Ok(false)
	}

	target, err := recoveryFilePath(norm)
	if err != nil {
		return failErr(wrapErr(CodeInternal, "准备恢复目录失败", err))
	}

	rec := editorRecoveryFile{
		editorRecoveryMeta: editorRecoveryMeta{
			Path:        norm,
			Name:        filepath.Base(norm),
			SavedAt:     time.Now().Format(time.RFC3339Nano),
			Size:        int64(len(content)),
			BaseSize:    baseSize,
			BaseModTime: baseModTime,
			Encoding:    encoding,
			EOL:         eol,
		},
		BaseDigest: baseDigest,
		Content:    content,
	}
	b, merr := json.Marshal(&rec)
	if merr != nil {
		return failErr(wrapErr(CodeInternal, "序列化恢复副本失败", merr))
	}
	// 与保存文件同一条写盘路径：临时文件 + rename。写一半崩溃留下半个 JSON，
	// 下次启动解析失败就当没有——但绝不能让它覆盖掉上一份完整的副本。
	if err := atomicWrite(target, b, 0o600); err != nil {
		return failErr(wrapErr(CodeWriteFailed, "写入恢复副本失败", err))
	}
	// 淘汰放写入之后：清理失败不影响本次副本，最多多留几个文件。
	pruneRecovery(filepath.Dir(target))
	return services.Ok(true)
}

// EditorRecoveryList 列出所有恢复副本的元数据。没有副本时回空列表，不是错误。
func (s *EditorService) EditorRecoveryList() *services.ApiResult {
	dir, err := recoveryDir()
	if err != nil {
		return failErr(wrapErr(CodeInternal, "准备恢复目录失败", err))
	}
	items := listRecovery(dir)
	return services.Ok(map[string]interface{}{"dir": dir, "items": items})
}

// EditorRecoveryTake 取一条副本的正文（含编码与基线摘要）。
//
// 恢复时不直接写盘：写盘要经过 EditorSave 的编码归一、原子替换与摘要校验，
// 在这里另开一条「恢复即覆盖」的路径等于绕过保存的全部保护。
func (s *EditorService) EditorRecoveryTake(path string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	target, err := recoveryFilePath(norm)
	if err != nil {
		return failErr(wrapErr(CodeInternal, "准备恢复目录失败", err))
	}
	raw, rerr := os.ReadFile(target)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return fail(CodeNotFound, "没有该文件的恢复副本")
		}
		return failErr(wrapErr(CodeReadFailed, "读取恢复副本失败", rerr))
	}
	var rec editorRecoveryFile
	if uerr := json.Unmarshal(raw, &rec); uerr != nil {
		return failErr(wrapErr(CodeReadFailed, "恢复副本已损坏", uerr))
	}
	rec.DiskState = diskStateOf(&rec)
	return services.Ok(&rec)
}

// EditorRecoveryDrop 丢弃一条副本。文件不存在也算成功——调用方（用户点「丢弃」、
// 恢复完成、保存成功）只关心「以后别再弹它」。
func (s *EditorService) EditorRecoveryDrop(path string) *services.ApiResult {
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	if rerr := removeRecovery(norm); rerr != nil {
		return failErr(wrapErr(CodeWriteFailed, "删除恢复副本失败", rerr))
	}
	return services.Ok(true)
}

// EditorRecoveryDropAll 丢弃全部副本。
func (s *EditorService) EditorRecoveryDropAll() *services.ApiResult {
	dir, err := recoveryDir()
	if err != nil {
		return failErr(wrapErr(CodeInternal, "准备恢复目录失败", err))
	}
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		return failErr(wrapErr(CodeReadFailed, "读取恢复目录失败", rerr))
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
	return services.Ok(true)
}

// ---- 内部 ----

// listRecovery 逐条解析副本。
//
// 每条都要 Unmarshal 整个文件（正文也在里面，JSON 没法只读一半），但处理完立刻
// 丢掉正文，内存里不会同时压着 20 份。启动时真实读到的量通常只有几十 KB——
// 只有「20 个文件都没保存」这种极端情况才会接近上限，而那时用户本来就要处理弹层。
func listRecovery(dir string) []editorRecoveryMeta {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []editorRecoveryMeta{}
	}
	// 排序键用文件的 ModTime 而不是 SavedAt：SavedAt 是写进 JSON 的字符串，
	// 同一秒内连写几份就分不出先后（而「最近丢的那份排最前」正是这里唯一的要求）。
	type item struct {
		meta editorRecoveryMeta
		mod  time.Time
	}
	list := make([]item, 0, 4)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		var rec editorRecoveryFile
		if json.Unmarshal(raw, &rec) != nil || rec.Path == "" {
			// 坏副本直接跳过：宁可这次不提示，也不要让一条脏数据把弹层做成一片红字。
			continue
		}
		rec.Size = int64(len(rec.Content))
		rec.DiskState = diskStateOf(&rec)
		list = append(list, item{meta: rec.editorRecoveryMeta, mod: info.ModTime()})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	out := make([]editorRecoveryMeta, 0, len(list))
	for _, it := range list {
		out = append(out, it.meta)
	}
	return out
}

// diskStateOf 判断磁盘上那份还是不是「用户开始编辑时的那个」。
//
// 用 size + modTime 而不是重算摘要：列表要快，算摘要得把每个文件整读一遍。
// size/mtime 一致也可能内容变了（同长度改字符），这时恢复出的内容会撞上保存时的
// 摘要校验，仍然会被拦一次——两层判断，宽松的那层放在这里就够。
func diskStateOf(rec *editorRecoveryFile) string {
	st, err := os.Stat(rec.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return "missing"
		}
		return "unknown"
	}
	if st.IsDir() {
		return "changed"
	}
	// 新建文件（baseSize=0 且没有 modTime）本不该存在于磁盘；存在就是被人占了同名。
	if rec.BaseModTime == "" && rec.BaseSize == 0 {
		return "changed"
	}
	if st.Size() != rec.BaseSize || formatTime(st.ModTime()) != rec.BaseModTime {
		return "changed"
	}
	return "same"
}

// removeRecovery 删一条副本。不存在不算错。
func removeRecovery(norm string) error {
	target, err := recoveryFilePath(norm)
	if err != nil {
		return err
	}
	if rerr := os.Remove(target); rerr != nil && !os.IsNotExist(rerr) {
		return rerr
	}
	return nil
}

// pruneRecovery 超出上限时按文件时间删最旧。任何失败都静默：清理是卫生工作，
// 不值得为它回滚一次已经成功的副本写入。
func pruneRecovery(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		path string
		mod  time.Time
	}
	list := make([]item, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		list = append(list, item{path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
	}
	if len(list) <= maxRecoveryFiles {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.Before(list[j].mod) })
	for _, it := range list[:len(list)-maxRecoveryFiles] {
		_ = os.Remove(it.path)
	}
}

// readRecoveryAt 读一条副本；坏文件返回 nil（调用方跳过即可）。
func readRecoveryAt(full string) *editorRecoveryFile {
	raw, err := os.ReadFile(full)
	if err != nil {
		return nil
	}
	var rec editorRecoveryFile
	if json.Unmarshal(raw, &rec) != nil || rec.Path == "" {
		return nil
	}
	return &rec
}

// migrateRecoveryPrefix 把恢复副本里的旧路径改成新路径。
//
// 不是简单的 os.Rename：副本文件名是路径摘要（recoveryFileName），路径一变
// 文件名就得跟着变，所以是「读 JSON → 改 Path → 写新名字 → 删旧文件」。
//
// 不迁的后果很具体：用户移动/改名了一个改到一半的文件，重启后弹「恢复 xxx」，
// 而 xxx 已经不在那个位置了；点恢复只能另存为，用户得自己回忆这份内容原本属于谁。
func migrateRecoveryPrefix(from, to string) {
	dir, err := recoveryDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		rec := readRecoveryAt(full)
		if rec == nil {
			continue
		}
		np, ok := replacePathPrefix(rec.Path, from, to)
		if !ok {
			continue
		}
		rec.Path = np
		rec.Name = filepath.Base(np)
		// 基线（BaseDigest/BaseSize/BaseModTime）不跟着改：它描述的是「磁盘上那份
		// 开始编辑时的样子」，移动不改变内容，基线仍然有效。
		b, merr := json.Marshal(rec)
		if merr != nil {
			continue
		}
		target := filepath.Join(dir, recoveryFileName(np))
		if werr := os.WriteFile(target, b, 0o600); werr != nil {
			continue
		}
		// 只改大小写时（Windows）新旧摘要文件名会折叠成同一个，此时不能删。
		if pathKey(target) != pathKey(full) {
			_ = os.Remove(full)
		}
	}
}

// removeRecoveryUnder 删掉 target 及其子树下所有文件的恢复副本。
//
// 删除之后必须清：留着副本，下次启动会为一个已经不存在的文件弹「恢复」——
// 用户点恢复只能另存为，而他刚刚才明确表达过「这个文件我不要了」。
func removeRecoveryUnder(target string) {
	dir, err := recoveryDir()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		rec := readRecoveryAt(full)
		if rec == nil {
			continue
		}
		if samePath(rec.Path, target) || fsguard.IsWithin(rec.Path, target) {
			_ = os.Remove(full)
		}
	}
}
