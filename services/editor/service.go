// Package editor 内置编辑器的文件层。
//
// 定位：服务「独立编辑器窗口」的读写，不服务 AI（AI 走 fsguard 那套白名单），
// 两边互不放行。分层：
//   - 本包          读/写/列举/授权 + 编码与 EOL 保持
//   - services/editor 之外：窗口与前端外壳（EditorPage/EditorPane）
//
// 三条硬约束（缺一条都是数据事故）：
//  1. 编码与 EOL 必须按原样写回。GBK 文件存成 UTF-8、CRLF 存成 LF，用户看不出，
//     但整文件 diff 会在下一次提交里炸出来。
//  2. 写盘只做「摘要相符 + 临时文件 + rename」这一条路。外部改过就报冲突，
//     绝不静默覆盖——与 SFTP 远端编辑同一口径。
//  3. 读到的字节不是文本就拒绝打开，不要试图「尽力而为」地解释二进制。
package editor

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"quickdock/internal/fsguard"
	"quickdock/internal/lock"
	"quickdock/services"
)

// 读取上限与列举上限。
//
// maxReadBytes 不是「不能编辑更大的文件」，而是「不把更大的文件整块塞进 WebView」：
// 超过就只读打开（truncated），保存被拒——保存一段前缀等于删数据，和 SFTP 那条
// READ_LIMIT 是同一个判断。
var (
	maxReadBytes   int64 = 8 << 20
	maxListEntries       = 500
)

// 二进制判定只看前 4KB：真正的文本文件里几乎不会出现 0x00，
// 而 4KB 已经足够覆盖各种文件头（png/exe/zip/pdf 都在头几十字节里露馅）。
const sniffBytes = 4096

// EditorService 编辑器域门面。
type EditorService struct {
	App *services.AppService

	// pendingMu / pending：窗口尚未加载完时攒下的待打开路径（见 EditorTakeOpenRequest）。
	pendingMu sync.Mutex
	pending   []string

	// aiDiffMu / aiDiffPending：AI 写文件后的 diff 队列，窗口没加载完时攒在这里
	// （与 paths 同一套理由，见 EditorTakeAiDiffRequest）。
	aiDiffMu      sync.Mutex
	aiDiffPending []aiDiffRequest

	// searchGen 是「内容搜索」的代号。每来一次 EditorSearch 就把它 +1，
	// 正在遍历的那一趟下次进入回调时发现自己已不是最新，立刻放弃。
	// 前端在输入框上做 280ms 防抖 + 序号丢弃旧结果，但**丢弃结果不等于停掉
	// 遍历**：连着敲五个字符就是五趟 WalkDir 同时在跑，后四趟的结果没人要。
	// 大目录（上限 2000 个文件、每个最多读 1MB）下这是实打实的磁盘 IO 浪费。
	searchGen atomic.Uint64
}

func NewService(app *services.AppService) *EditorService {
	return &EditorService{App: app}
}

// ---- 数据结构（JSON 字段与前端 types 一一对应）----

// editorFile 一次打开的结果。前端据此决定「能不能存、按什么编码存」。
type editorFile struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Encoding  string `json:"encoding"`
	EOL       string `json:"eol"`
	Size      int64  `json:"size"`
	Digest    string `json:"digest"`
	ModTime   string `json:"modTime"`
	ReadOnly  bool   `json:"readOnly"`
	Truncated bool   `json:"truncated"`
	MixedEOL  bool   `json:"mixedEOL"`
	Note      string `json:"note"`
}

// editorSaveResult 保存后的新基线，前端直接替换本地的 digest/modTime。
type editorSaveResult struct {
	Path     string `json:"path"`
	Digest   string `json:"digest"`
	Size     int64  `json:"size"`
	ModTime  string `json:"modTime"`
	Encoding string `json:"encoding"`
	EOL      string `json:"eol"`
}

type editorEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

// ---- 绑定方法 ----

// EditorRead 打开一个本地文本文件。
//
// 未授权一律拒绝：授权只能来自用户的显式动作（EditorGrant），不能因为「界面传了
// 这个路径」就默认放行——那等于把 grants 降级成摆设。
func (s *EditorService) EditorRead(path string) *services.ApiResult {
	f, err := s.readText(path)
	if err != nil {
		return failErr(err)
	}
	return services.Ok(f)
}

// EditorSave 保存文本。baseDigest 是打开时拿到的摘要，空串表示不做并发校验
// （另存为 / 新建文件用；本期还没接另存为，先留着这个语义）。
func (s *EditorService) EditorSave(path, content, baseDigest, encoding, eol string) *services.ApiResult {
	res, err := s.saveText(path, content, baseDigest, encoding, eol)
	if err != nil {
		return failErr(err)
	}
	return services.Ok(res)
}

// EditorListDir 列举一层目录（文件树懒加载）。
func (s *EditorService) EditorListDir(path string, includeHidden bool) *services.ApiResult {
	entries, err := s.listDir(path, includeHidden)
	if err != nil {
		return failErr(err)
	}
	return services.Ok(entries)
}

// EditorGrant 授权一个路径（文件或目录）。
//
// 语义是「用户点名了这个路径」：目录只覆盖其自身与子树，不向上扩张。已授权路径
// 重复授时不报错，只把它挪到最近使用的位置（上限 200 条时按这个顺序淘汰）。
//
// 目标还不存在时（新建 / 另存为的目标）也允许授权：记的是这条目标路径本身，
// 不是它的父目录——写一个还不存在的路径，如果顺手把整个目录放行，等于用
// 「另存为一个文件」换到了整个目录的写权限，范围没必要这么大。
func (s *EditorService) EditorGrant(path string) *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return fail(CodeDBUnavailable, "数据库未就绪")
	}
	norm, err := normalizePath(path)
	if err != nil {
		return failErr(err)
	}
	if _, err := os.Stat(norm); err != nil {
		if !os.IsNotExist(err) {
			return fail(CodeNotFound, "路径不存在："+path)
		}
		// 父目录得存在且是目录，否则授权一条根本写不进去的路径没有意义。
		parent := filepath.Dir(norm)
		pst, perr := os.Stat(parent)
		if perr != nil || !pst.IsDir() {
			return fail(CodeNotFound, "目录不存在："+parent)
		}
	}
	grants, err := s.loadGrants()
	if err != nil {
		return failErr(err)
	}
	next, changed := pushGrant(grants, norm)
	if changed {
		if err := s.saveGrants(next); err != nil {
			return failErr(err)
		}
	}
	return services.Ok(map[string]interface{}{"path": norm, "granted": next})
}

// EditorGrants 返回当前授权列表（最近使用在前），设置页展示与前端判重用。
func (s *EditorService) EditorGrants() *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return fail(CodeDBUnavailable, "数据库未就绪")
	}
	grants, err := s.loadGrants()
	if err != nil {
		return failErr(err)
	}
	return services.Ok(grants)
}

// EditorRevokeGrants 清空授权。本期只做「全部撤销」：逐条撤销需要知道每条对应
// 哪个入口，等树与标签都接上再补，先给一个能一键收回的口子。
func (s *EditorService) EditorRevokeGrants() *services.ApiResult {
	if s.App == nil || s.App.DB == nil {
		return fail(CodeDBUnavailable, "数据库未就绪")
	}
	if err := s.saveGrants(nil); err != nil {
		return failErr(err)
	}
	return services.Ok(true)
}

// ---- 读 ----

func (s *EditorService) readText(path string) (*editorFile, error) {
	norm, err := normalizePath(path)
	if err != nil {
		return nil, err
	}
	if err := s.requireGrant(norm); err != nil {
		return nil, err
	}

	st, err := os.Stat(norm)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, newErr(CodeNotFound, "文件不存在："+path)
		}
		return nil, wrapErr(CodeReadFailed, "读取文件失败", err)
	}
	if st.IsDir() {
		return nil, newErr(CodeIsDir, "这是一个目录，不能当文件打开")
	}
	if !st.Mode().IsRegular() {
		return nil, newErr(CodeNotRegular, "不是普通文件（设备/管道/套接字不支持编辑）")
	}

	f, err := os.Open(norm)
	if err != nil {
		return nil, wrapErr(CodeReadFailed, "打开文件失败", err)
	}
	defer f.Close()

	// 多读一个字节用来判断「是不是刚好到上限」。
	raw, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	if err != nil {
		return nil, wrapErr(CodeReadFailed, "读取文件失败", err)
	}
	truncated := int64(len(raw)) > maxReadBytes
	if truncated {
		raw = raw[:maxReadBytes]
	}

	if looksBinary(raw) {
		return nil, newErr(CodeBinary, "这是二进制文件，编辑器只处理文本；请用系统默认程序打开")
	}

	text, enc, err := decodeText(raw)
	if err != nil && truncated {
		// 截断可能切在一个多字节字符中间。砍掉尾巴重试几次，而不是判定成二进制：
		// 用户看到的是「大文件打开失败」，实际只差最后 1–3 个字节。
		for i := 1; i <= 4 && i < len(raw); i++ {
			if t, e, e2 := decodeText(raw[:len(raw)-i]); e2 == nil {
				text, enc, err = t, e, nil
				break
			}
		}
	}
	if err != nil {
		return nil, newErr(CodeBinary, "无法按文本解码（既不是 UTF-8 也不是 GBK）")
	}

	eol, mixed := detectEOL(text)
	out := &editorFile{
		Path:      norm,
		Content:   text,
		Encoding:  enc,
		EOL:       eol,
		Size:      st.Size(),
		ModTime:   formatTime(st.ModTime()),
		Truncated: truncated,
		MixedEOL:  mixed,
	}
	// 截断时不给摘要：这份内容不是文件的全部，拿它当 baseDigest 保存会把后半截抹掉。
	if !truncated {
		out.Digest = digestOf(raw)
	}
	out.ReadOnly = truncated
	out.Note = readNote(norm, out)
	return out, nil
}

// readNote 把「用户看不见但会影响保存」的事写进状态栏一句话。
//
// 编码是最容易踩的：GBK 文件按 UTF-8 显示成乱码时，用户的第一反应是「文件坏了」，
// 而实际上保存仍然是 GBK 写回。说清楚比让他去猜要省一次事故。
func readNote(path string, f *editorFile) string {
	var parts []string
	if f.Truncated {
		parts = append(parts, "文件超过 8MB，只读打开")
	}
	if f.Encoding != EncUTF8 {
		parts = append(parts, "以 "+f.Encoding+" 打开，保存仍按该编码写回")
	}
	if f.MixedEOL {
		parts = append(parts, "文件中混用了 CRLF 与 LF，保存将统一为 "+strings.ToUpper(f.EOL))
	}
	if fsguard.SecretFile(path) {
		parts = append(parts, "含疑似凭据，注意不要外传")
	}
	return strings.Join(parts, "；")
}

// ---- 写 ----

func (s *EditorService) saveText(path, content, baseDigest, encoding, eol string) (*editorSaveResult, error) {
	if lock.IsLocked() {
		return nil, newErr(CodeLocked, "应用已锁定，不能写文件")
	}
	norm, err := normalizePath(path)
	if err != nil {
		return nil, err
	}
	if err := s.requireGrant(norm); err != nil {
		return nil, err
	}

	st, err := os.Stat(norm)
	creating := false
	if err != nil {
		if os.IsNotExist(err) {
			// 新建 / 另存为：目标还不存在。只允许显式的新建语义（baseDigest 为空）。
			// 带 digest 说明这是「保存一个已有文件」，文件被删了就如实报错，
			// 不能悄悄在原地写一份新的——那会把「文件没了」伪装成保存成功。
			if baseDigest != "" {
				return nil, newErr(CodeNotFound, "文件已不存在，可能被移动或删除")
			}
			// 父目录必须存在：否则 atomicWrite 的 CreateTemp 会在半路报一个
			// 与「路径打错了」毫无关系的错误。
			if parent := filepath.Dir(norm); parent != "" {
				pst, perr := os.Stat(parent)
				if perr != nil || !pst.IsDir() {
					return nil, newErr(CodeNotFound, "目录不存在："+parent)
				}
			}
			creating = true
		} else {
			return nil, wrapErr(CodeReadFailed, "读取文件状态失败", err)
		}
	} else if st.IsDir() {
		return nil, newErr(CodeIsDir, "目标是目录，不能写入")
	}

	var perm os.FileMode = 0o644
	// cur 留到 atomicWrite 之后用：覆盖前那一份字节就是本地历史的素材。
	// 提到 if 外是为了让「保存真的成功了」成为留痕的前提——写失败不该留下历史。
	var cur []byte
	var rerr error
	if !creating {
		// 现有内容用来兜底两件事：没传编码/EOL 时按磁盘上的实际格式写回。
		cur, rerr = os.ReadFile(norm)
		if rerr != nil {
			return nil, wrapErr(CodeReadFailed, "读取文件失败", rerr)
		}
		curDigest := digestOf(cur)

		if baseDigest != "" && !strings.EqualFold(baseDigest, curDigest) {
			return nil, &Error{
				Code: CodeChanged,
				Msg:  "文件已被外部修改，未保存（请选择重载或覆盖）",
				Data: map[string]interface{}{
					"digest":  curDigest,
					"modTime": formatTime(st.ModTime()),
					"size":    st.Size(),
				},
			}
		}
		var curText, curEnc string
		curText, curEnc, err = decodeText(cur)
		if err != nil {
			// 磁盘上已经是二进制/不可解码，按「外部改动」处理：不要拿编辑器里的文本
			// 覆盖一个我们读不懂的文件。
			return nil, newErr(CodeChanged, "磁盘上的文件已不是文本，未保存")
		}
		if encoding == "" {
			encoding = curEnc
		}
		if eol == "" {
			eol, _ = detectEOL(curText)
		}
		perm = st.Mode().Perm()
	}
	if encoding == "" {
		// 新建文件没有「原编码」可继承：默认 UTF-8（跨平台最不容易出问题）。
		encoding = EncUTF8
	}
	if !isKnownEncoding(encoding) {
		return nil, newErr(CodeInvalidInput, "未知编码："+encoding)
	}
	if eol == "" {
		// 新建默认 LF：代码仓库里 LF 才是常态，用 CRLF 会在 git diff 里
		// 显示成整文件变更，用户还得回头改一次。
		eol = EOLLF
	}
	if !isKnownEOL(eol) {
		return nil, newErr(CodeInvalidInput, "未知换行符："+eol)
	}

	body, err := encodeText(normalizeEOL(content, eol), encoding)
	if err != nil {
		return nil, newErr(CodeInvalidInput, "当前编码（"+encoding+"）无法表示部分字符，请另存为 UTF-8")
	}

	if err := atomicWrite(norm, body, perm); err != nil {
		return nil, wrapErr(CodeWriteFailed, "保存失败", err)
	}

	// 保存成功后留一版旧内容。只在真覆盖了旧文件、且内容确实变了时才留：
	// 单纯切编码/EOL（正文没变）不该堆版本；新建文件本来就没有「上一版」。
	// 编码/EOL 传空串，让 snapshotHistory 自己从旧字节检测——那才是旧版自身的格式。
	if !creating && len(cur) > 0 && !bytes.Equal(cur, body) {
		snapshotHistory(norm, cur, "", "")
	}

	nst, err := os.Stat(norm)
	if err != nil {
		return nil, wrapErr(CodeWriteFailed, "保存后读取状态失败", err)
	}
	// 保存成功 = 磁盘上已经有这份内容，恢复副本没有继续留着的意义。
	// 放在这里而不是只靠前端调 Drop：前端漏调一次，用户下次启动就会被「已经保存过的
	// 文件」弹一次未保存提示——这种假提示出现两次，真提示就没人信了。
	_ = removeRecovery(norm)
	return &editorSaveResult{
		Path:     norm,
		Digest:   digestOf(body),
		Size:     nst.Size(),
		ModTime:  formatTime(nst.ModTime()),
		Encoding: encoding,
		EOL:      eol,
	}, nil
}

// atomicWrite 同目录临时文件 + rename。
//
// 直接 O_TRUNC 写原文件的风险不是「写一半断掉」，而是「写到一半用户看到的是半个
// 文件」并且崩溃后不可恢复。临时文件放在同一目录是为了让 rename 保持原子性
// （跨卷 rename 会退化成复制）。
func atomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".qd-edit-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		// rename 成功后这个 Remove 是空操作；失败时必须清掉，否则目录里会堆积
		// 一堆 .qd-edit-*，用户看不出它们是什么、也不会去删。
		_ = os.Remove(tmpName)
	}()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// 权限沿用原文件：编辑器顺手把 0644 改成 0600 会破坏共享目录/部署脚本的预期。
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// ---- 目录列举 ----

func (s *EditorService) listDir(path string, includeHidden bool) ([]editorEntry, error) {
	norm, err := normalizePath(path)
	if err != nil {
		return nil, err
	}
	if err := s.requireGrant(norm); err != nil {
		return nil, err
	}

	st, err := os.Stat(norm)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, newErr(CodeNotFound, "目录不存在")
		}
		return nil, wrapErr(CodeReadFailed, "读取目录失败", err)
	}
	if !st.IsDir() {
		return nil, newErr(CodeIsDir, "不是目录")
	}

	list, err := os.ReadDir(norm)
	if err != nil {
		return nil, wrapErr(CodeReadFailed, "读取目录失败", err)
	}

	out := make([]editorEntry, 0, len(list))
	for _, e := range list {
		name := e.Name()
		if !includeHidden && strings.HasPrefix(name, ".") {
			continue
		}
		// 目录永远跳过构建产物/依赖（node_modules/.git 之类）：
		// 树里展开一次就是几万个节点，而编辑器永远不需要从里面打开文件。
		if e.IsDir() && fsguard.SkipDir(name) {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue // 读不到元数据的条目直接跳过，不让一行坏条目毁掉整棵树
		}
		out = append(out, editorEntry{
			Name:    name,
			Path:    filepath.Join(norm, name),
			IsDir:   e.IsDir(),
			Size:    info.Size(),
			ModTime: formatTime(info.ModTime()),
		})
		if len(out) >= maxListEntries {
			break
		}
	}

	// 目录在前、同组按名字：和资源管理器一致，否则一屏里目录文件混排找东西很慢。
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// ---- 授权 ----

// requireGrant 判断路径是否落在某个已授权路径下。
//
// 判据用「授权项是否为目录」而不是字符串前缀：前缀会把 /a/bc 算成 /a/b 的子路径。
func (s *EditorService) requireGrant(path string) error {
	if s.App == nil || s.App.DB == nil {
		return newErr(CodeDBUnavailable, "数据库未就绪")
	}
	grants, err := s.loadGrants()
	if err != nil {
		return err
	}
	if !coveredByGrant(grants, path) {
		return newErr(CodeNotGranted, "该路径未授权：请从文件搜索/打开方式里显式打开一次")
	}
	return nil
}

func (s *EditorService) loadGrants() ([]string, error) {
	if s.App == nil || s.App.DB == nil {
		return nil, newErr(CodeDBUnavailable, "数据库未就绪")
	}
	raw, err := s.App.DB.GetSetting(grantsKey)
	if err != nil {
		// 没这个键是常态（第一次用编辑器）：GetSetting 对 miss 返回 sql.ErrNoRows，
		// 当成「空授权表」而不是环境错误，否则新用户第一次打开文件会看到「数据库未就绪」。
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, wrapErr(CodeDBUnavailable, "读取授权列表失败", err)
		}
		return nil, nil
	}
	return parseGrants(raw), nil
}

func (s *EditorService) saveGrants(list []string) error {
	raw, err := marshalGrants(list)
	if err != nil {
		return wrapErr(CodeInternal, "序列化授权列表失败", err)
	}
	if err := s.App.DB.SetSetting(grantsKey, raw); err != nil {
		return wrapErr(CodeInternal, "保存授权列表失败", err)
	}
	return nil
}

// 摘要统一小写 hex，比较时用 EqualFold：大小写不影响语义，但少一个大小写坑。
func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func formatTime(t time.Time) string { return t.Format(time.RFC3339) }

// looksBinary 只看前缀：0x00 在文本里几乎从不出现，出现即是二进制
// （UTF-16 例外，它有 0x00，但编码探测在判定二进制之后，所以这里必须先放过 BOM）。
func looksBinary(data []byte) bool {
	if len(data) > sniffBytes {
		data = data[:sniffBytes]
	}
	if !bytesHasNul(data) {
		return false
	}
	// 带 UTF-16 BOM 的文件整篇都是 0x00 夹杂，不能当二进制。
	if len(data) >= 2 {
		if (data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF) {
			return false
		}
	}
	return true
}

func bytesHasNul(data []byte) bool {
	for _, b := range data {
		if b == 0 {
			return true
		}
	}
	return false
}
