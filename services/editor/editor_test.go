package editor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"quickdock/internal/db"
	"quickdock/services"
)

func newTestService(t *testing.T) *EditorService {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "editor.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return NewService(&services.AppService{DB: d})
}

// codeOf 取业务错误码。断言用码而不是文案：文案会改，码是契约。
func codeOf(t *testing.T, err error) string {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("期望 *editor.Error，实际: %v", err)
	}
	return e.Code
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func gbkBytes(t *testing.T, text string) []byte {
	t.Helper()
	b, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ---- 编码 ----

func TestDecodeTextEncodings(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
		enc  string
	}{
		{"utf8", []byte("hello 世界\n"), "hello 世界\n", EncUTF8},
		{"utf8-bom", append([]byte{0xEF, 0xBB, 0xBF}, []byte("hello\n")...), "hello\n", EncUTF8BOM},
		{"utf16le-bom", encodeUTF16("hi 世界", true), "hi 世界", EncUTF16LE},
		{"utf16be-bom", encodeUTF16("hi", false), "hi", EncUTF16BE},
		{"gbk", gbkBytes(t, "中文内容"), "中文内容", EncGBK},
	}
	for _, c := range cases {
		got, enc, err := decodeText(c.data)
		if err != nil {
			t.Fatalf("%s: 解码失败: %v", c.name, err)
		}
		if enc != c.enc {
			t.Fatalf("%s: 编码判定 = %q，期望 %q", c.name, enc, c.enc)
		}
		if got != c.want {
			t.Fatalf("%s: 内容 = %q，期望 %q", c.name, got, c.want)
		}
	}
}

// GBK 无法表示的字符（emoji）必须报错：静默替换成 ? 等于改用户输入。
func TestEncodeGBKRejectsUnsupportedRune(t *testing.T) {
	if _, err := encodeText("emoji 😀", EncGBK); err == nil {
		t.Fatal("GBK 无法表示的字符应报错")
	}
}

// 带 BOM 编码的往返必须保留 BOM，否则 Windows 记事本打开会按 ANSI 解释。
func TestEncodeRoundTripKeepsBOM(t *testing.T) {
	for _, enc := range []string{EncUTF8BOM, EncUTF16LE, EncUTF16BE} {
		raw, err := encodeText("内容\r\n", enc)
		if err != nil {
			t.Fatalf("%s: 编码失败: %v", enc, err)
		}
		back, got, err := decodeText(raw)
		if err != nil {
			t.Fatalf("%s: 解码失败: %v", enc, err)
		}
		if got != enc || back != "内容\r\n" {
			t.Fatalf("%s: 往返变成 %q/%q", enc, got, back)
		}
	}
}

func TestDetectEOL(t *testing.T) {
	if eol, mixed := detectEOL("a\r\nb\r\nc"); eol != EOLCRLF || mixed {
		t.Fatalf("纯 CRLF 判定错误: %q mixed=%v", eol, mixed)
	}
	if eol, mixed := detectEOL("a\nb\r\nc\nd"); eol != EOLLF || !mixed {
		t.Fatalf("混用判定错误: %q mixed=%v", eol, mixed)
	}
	if eol, _ := detectEOL("没有换行"); eol != EOLLF {
		t.Fatalf("无换行默认应为 LF，实际 %q", eol)
	}
}

func TestNormalizeEOL(t *testing.T) {
	// 混用文件里的单独 \r 也必须被归一，否则保存后残留「看不见的换行」。
	if got := normalizeEOL("a\r\nb\nc\rd", EOLCRLF); got != "a\r\nb\r\nc\r\nd" {
		t.Fatalf("归一结果 = %q", got)
	}
	if got := normalizeEOL("a\r\nb", EOLLF); got != "a\nb" {
		t.Fatalf("归一结果 = %q", got)
	}
}

// ---- 路径与授权 ----

func TestNormalizePathRejectsRelative(t *testing.T) {
	if _, err := normalizePath("foo/bar.txt"); codeOf(t, err) != CodeInvalidInput {
		t.Fatalf("相对路径应被拒绝")
	}
	if _, err := normalizePath("  "); codeOf(t, err) != CodeInvalidInput {
		t.Fatalf("空路径应被拒绝")
	}
}

// 授权目录不能靠字符串前缀扩张：/work/bc 不属于 /work/b。
func TestCoveredByGrantRejectsSiblingPrefix(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "b")
	sibling := filepath.Join(root, "bc")
	for _, d := range []string{sub, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if coveredByGrant([]string{sub}, filepath.Join(sibling, "x.txt")) {
		t.Fatal("兄弟目录被误判为授权范围")
	}
	if !coveredByGrant([]string{sub}, filepath.Join(sub, "x.txt")) {
		t.Fatal("子路径应被授权覆盖")
	}
	if !coveredByGrant([]string{sub}, sub) {
		t.Fatal("目录自身应被授权覆盖")
	}
}

func TestPushGrantMovesToFrontAndDedupes(t *testing.T) {
	list := pushGrantTest([]string{"/a", "/b"}, "/b")
	if len(list) != 2 || list[0] != "/b" {
		t.Fatalf("最近使用未前置: %v", list)
	}
	if next, changed := pushGrant([]string{"/b", "/a"}, "/b"); changed || len(next) != 2 {
		t.Fatalf("重复授权不应产生写入: changed=%v list=%v", changed, next)
	}
}

// pushGrantTest 在非 Windows 上大小写敏感，测试里直接给绝对串即可；
// 这里单独包一层只是为了让上面那条断言读起来更清楚。
func pushGrantTest(list []string, p string) []string {
	out, _ := pushGrant(list, p)
	return out
}

// ---- 读 ----

func TestReadRequiresGrant(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, []byte("hi"))

	if _, err := s.readText(path); codeOf(t, err) != CodeNotGranted {
		t.Fatal("未授权路径应被拒绝")
	}
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}
	f, err := s.readText(path)
	if err != nil {
		t.Fatalf("授权后读取失败: %v", err)
	}
	if f.Content != "hi" || f.Encoding != EncUTF8 || f.Digest == "" || f.ReadOnly {
		t.Fatalf("读取结果异常: %+v", f)
	}
}

func TestReadBinaryRejected(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.png")
	writeFile(t, path, []byte{0x89, 'P', 'N', 'G', 0x00, 0x1A})
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.readText(path); codeOf(t, err) != CodeBinary {
		t.Fatal("二进制文件应被拒绝")
	}
}

// 超过上限的只读打开：内容不完整，所以不给摘要——拿这段前缀去保存会把后半截抹掉。
func TestReadTruncatedHasNoDigest(t *testing.T) {
	old := maxReadBytes
	maxReadBytes = 16
	t.Cleanup(func() { maxReadBytes = old })

	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "big.txt")
	writeFile(t, path, []byte(strings.Repeat("a", 64)))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}
	f, err := s.readText(path)
	if err != nil {
		t.Fatal(err)
	}
	if !f.Truncated || !f.ReadOnly || f.Digest != "" {
		t.Fatalf("截断标记异常: %+v", f)
	}
	if f.Size != 64 {
		t.Fatalf("size 应为磁盘真实大小，实际 %d", f.Size)
	}
}

// ---- 写 ----

// GBK + CRLF 的文件读进来再存回去，必须还是 GBK + CRLF。
// 这条是整份改动的核心：编码/EOL 变了用户看不见，但下次提交整文件 diff。
func TestSaveKeepsEncodingAndEOL(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "gbk.txt")
	writeFile(t, path, gbkBytes(t, "第一行\r\n第二行\r\n"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}

	f, err := s.readText(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Encoding != EncGBK || f.EOL != EOLCRLF {
		t.Fatalf("读取编码/EOL 判定错误: %+v", f)
	}

	// 前端编辑器统一给 \n（CM6 内部就是 LF），写回时按原 EOL 展开。
	res, err := s.saveText(path, "第一行\n第二行\n第三行\n", f.Digest, "", "")
	if err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if res.Encoding != EncGBK || res.EOL != EOLCRLF {
		t.Fatalf("保存编码/EOL 漂移: %+v", res)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(gbkBytes(t, "第一行\r\n第二行\r\n第三行\r\n")) {
		t.Fatalf("写回字节不是 GBK+CRLF: %q", raw)
	}
	// 临时文件必须清理干净，否则目录里会堆一堆 .qd-edit-*
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".qd-edit-") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

// 外部改过文件：摘要不符必须报冲突，并把磁盘上的新摘要带回去。
func TestSaveDetectsExternalChange(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, []byte("v1"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}
	f, err := s.readText(path)
	if err != nil {
		t.Fatal(err)
	}

	// 模拟别的程序改了文件（时间戳也变，避免只比 mtime 的实现误判）。
	writeFile(t, path, []byte("v2 by other"))
	now := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}

	_, err = s.saveText(path, "my edit", f.Digest, "", "")
	if codeOf(t, err) != CodeChanged {
		t.Fatalf("应报摘要冲突，实际: %v", err)
	}
	var e *Error
	errors.As(err, &e)
	if e.Data["digest"] == "" || e.Data["digest"] == f.Digest {
		t.Fatalf("冲突应带回磁盘上的新摘要: %+v", e.Data)
	}

	// 覆盖：用新摘要重试即可。
	newDigest, _ := e.Data["digest"].(string)
	if _, err := s.saveText(path, "my edit", newDigest, "", ""); err != nil {
		t.Fatalf("用新摘要重试仍失败: %v", err)
	}
	back, _ := os.ReadFile(path)
	if string(back) != "my edit" {
		t.Fatalf("覆盖后内容 = %q", back)
	}
}

func TestSaveMissingFileSemantics(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "exists.txt"), []byte("x"))
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone.txt")

	// 带 baseDigest = 「保存一个已有文件」。文件已被删掉时不能悄悄重建一份，
	// 否则「文件没了」会被伪装成「保存成功」。
	if _, err := s.saveText(gone, "x", digestOf([]byte("x")), "", ""); codeOf(t, err) != CodeNotFound {
		t.Fatal("带摘要保存不存在的文件应报 not found")
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatal("带摘要保存不应创建文件")
	}

	// 空 baseDigest = 显式新建 / 另存为：父目录已授权就允许创建。
	res, err := s.saveText(gone, "hello", "", "", "")
	if err != nil {
		t.Fatalf("新建文件失败: %v", err)
	}
	if res.Encoding != EncUTF8 || res.EOL != EOLLF {
		t.Fatalf("新建默认编码/EOL = %q/%q，期望 utf-8/lf", res.Encoding, res.EOL)
	}
	back, err := os.ReadFile(gone)
	if err != nil || string(back) != "hello" {
		t.Fatalf("新建后内容 = %q, err = %v", back, err)
	}
	if _, err := s.saveText(dir, "x", "", "", ""); codeOf(t, err) != CodeIsDir {
		t.Fatal("目录应报 is dir")
	}
}

func TestSaveAsRejectsUngrantedDir(t *testing.T) {
	s := newTestService(t)
	path := filepath.Join(t.TempDir(), "new.txt")
	// 未授权目录下的新文件：即便 baseDigest 为空也必须拒绝，否则「新建文件」
	// 就成了任意路径写盘的入口。
	if _, err := s.saveText(path, "x", "", "", ""); codeOf(t, err) != CodeNotGranted {
		t.Fatal("未授权目录下的新建应报 not granted")
	}
}

func TestGrantAllowsMissingTargetOnly(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "new.txt")

	// 另存为的目标还不存在，授权应成功
	if res := s.EditorGrant(target); res.Code != 0 {
		t.Fatalf("授权不存在的新目标失败: %s", res.Msg)
	}
	grants, err := s.loadGrants()
	if err != nil {
		t.Fatal(err)
	}
	if !coveredByGrant(grants, target) {
		t.Fatal("目标自身应被授权")
	}
	// 只授权目标本身，不能顺带把整个目录放行
	if coveredByGrant(grants, filepath.Join(dir, "sibling.txt")) {
		t.Fatal("不应授权父目录下的其它文件")
	}
	// 授权后就能写出来
	if _, err := s.saveText(target, "hi", "", "", ""); err != nil {
		t.Fatalf("授权后写新文件失败: %v", err)
	}
	// 父目录都不存在的路径仍然拒绝
	if res := s.EditorGrant(filepath.Join(dir, "nope", "x.txt")); res.Code == 0 {
		t.Fatal("父目录不存在时应拒绝授权")
	}
}

func TestSaveRejectsUngranted(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, []byte("x"))
	if _, err := s.saveText(path, "y", "", "", ""); codeOf(t, err) != CodeNotGranted {
		t.Fatal("未授权路径不应能写")
	}
}

// ---- 目录 ----

func TestListDirSortsAndSkips(t *testing.T) {
	s := newTestService(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "b.txt"), []byte("1"))
	writeFile(t, filepath.Join(dir, "A.txt"), []byte("1"))
	writeFile(t, filepath.Join(dir, ".hidden"), []byte("1"))
	for _, d := range []string{"sub", "node_modules"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.saveGrants([]string{dir}); err != nil {
		t.Fatal(err)
	}

	list, err := s.listDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name)
	}
	joined := strings.Join(names, ",")
	if joined != "sub,A.txt,b.txt" {
		t.Fatalf("目录在前 + 名字排序（忽略大小写）+ 跳过 node_modules/隐藏项，实际: %s", joined)
	}

	list, err = s.listDir(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range list {
		if e.Name == ".hidden" {
			found = true
		}
	}
	if !found {
		t.Fatal("includeHidden=true 时应包含隐藏项")
	}
}

// 打开文件夹的授权只记目录本身：不能顺手把父目录放行（否则右键打开一个目录
// 等于开放了它所在的一整层兄弟项目）。
func TestGrantForOpenRootsOnlyGrantsItself(t *testing.T) {
	s := newTestService(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.grantForOpenRoots([]string{dir}); err != nil {
		t.Fatalf("授权目录失败: %v", err)
	}
	grants, err := s.loadGrants()
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || !samePath(grants[0], dir) {
		t.Fatalf("应只授权目录本身，got %v", grants)
	}
}
