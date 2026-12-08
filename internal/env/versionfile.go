package env

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// VersionHint 从项目目录的版本声明文件里探测到的一条版本要求。
// Version 保留原始串（"18" / "^8.1" / ">=3.11"），匹配已装版本交给 MatchInstalledVersion。
type VersionHint struct {
	Runtime Runtime `json:"runtime"`
	Version string  `json:"version"`
	Source  string  `json:"source"` // 来源文件名，如 ".nvmrc"
}

// versionNumRE 从版本声明里抽取数字前缀："^8.1" → "8.1"、">=3.11" → "3.11"、"v18.20.0" → "18.20.0"。
var versionNumRE = regexp.MustCompile(`\d+(?:\.\d+)*`)

// mise.toml [tools] 段一行的键值：key = "value" / key = 'value'（可带行尾 # 注释）。
// RE2 不支持 lookahead，也不支持反向引用，不能写 (["'])…\1 去回引同一种引号，
// 所以单/双引号各用一个独立正则；值用否定字符类 [^"]* / [^']* 收口，避免跨引号误匹配。
// 这两个正则只服务 parseMiseToml；包级 MustCompile 一旦写错会在 init 阶段 panic 且
// go vet 查不出来，故刻意保持最简，只用 ^ $ 定界、捕获组和可选注释组。
var (
	miseToolsDoubleQuotedRE = regexp.MustCompile(`^\s*([A-Za-z0-9_.+-]+)\s*=\s*"([^"]*)"\s*(#.*)?$`)
	miseToolsSingleQuotedRE = regexp.MustCompile(`^\s*([A-Za-z0-9_.+-]+)\s*=\s*'([^']*)'\s*(#.*)?$`)
)

// asdfRuntimes .tool-versions 的插件名 → 本项目的运行时 id。
// asdf 用插件名（nodejs/golang），与运行时 id（node/go）不同，必须显式映射。
var asdfRuntimes = map[string]Runtime{
	"nodejs":   RuntimeNode,
	"node":     RuntimeNode,
	"php":      RuntimePHP,
	"python":   RuntimePython,
	"golang":   RuntimeGo,
	"go":       RuntimeGo,
	"bun":      RuntimeBun,
	"erlang":   RuntimeErlang,
	"composer": RuntimeComposer,
}

// maxAncestorLevels 向上查找版本文件的层数上限。
// 与 nvm/asdf 一致：版本文件允许放在项目上级目录，就近命中；上限只是防病态目录树。
const maxAncestorLevels = 20

// DetectVersionHints 探测 dir 及其祖先目录里的版本声明文件，返回按运行时去重的版本要求
// （就近的声明文件优先，与 nvm/asdf 的祖先查找语义一致）。
//
// 只做只读探测：文件不存在、无权限、内容不含版本信息，一律静默跳过，不报错——
// 调用方拿到空列表即"没有可识别的版本声明"，不应当因为探测失败而阻断打开流程。
func DetectVersionHints(dir string) []VersionHint {
	if dir == "" {
		return nil
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	d := dir
	seenRuntime := map[Runtime]bool{}
	out := make([]VersionHint, 0, 4)
	for level := 0; level < maxAncestorLevels; level++ {
		for _, spec := range versionFileSpecs {
			data, err := os.ReadFile(filepath.Join(d, spec.name))
			if err != nil {
				continue
			}
			for _, h := range spec.parse(data) {
				if h.Version == "" || seenRuntime[h.Runtime] {
					continue
				}
				seenRuntime[h.Runtime] = true
				if h.Source == "" {
					h.Source = spec.name
				}
				out = append(out, h)
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			break // 已到根
		}
		d = parent
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Runtime < out[j].Runtime })
	return out
}

// versionFileSpec 一个版本声明文件的解析规则。
// 顺序即优先级：同一层目录里前者先命中，后者的同运行时结果被丢弃。
// mise.toml 刻意排在末尾：它是后加入的声明，不抢占既有文件（.nvmrc/go.mod 等）的优先级。
var versionFileSpecs = []struct {
	name  string
	parse func([]byte) []VersionHint
}{
	{".nvmrc", parsePlain(RuntimeNode)},
	{".node-version", parsePlain(RuntimeNode)},
	{".php-version", parsePlain(RuntimePHP)},
	{".python-version", parsePlain(RuntimePython)},
	{"package.json", parsePackageJSON},
	{"composer.json", parseComposerJSON},
	{"go.mod", parseGoMod},
	{".tool-versions", parseToolVersions},
	{"mise.toml", parseMiseToml},
}

// parsePlain 解析"整个文件就是一个版本串"的声明文件（.nvmrc 等）。
func parsePlain(rt Runtime) func([]byte) []VersionHint {
	return func(b []byte) []VersionHint {
		v := firstVersionLine(string(b))
		if v == "" {
			return nil
		}
		return []VersionHint{{Runtime: rt, Version: v}}
	}
}

// parsePackageJSON 从 package.json 取 node 版本要求。
// 只看 engines.node 会让绝大多数前端项目「检查项目」一条都不出：它们不写 engines，
// 而是用 Volta 钉版本或干脆只留 packageManager（后者不是 node 版本，交给
// DetectProjectDeps 的包管理器字段）。优先级 engines → volta → devEngines。
// 值可以是字符串或 {"version":"..."} 对象（devEngines 的展开写法），用 RawMessage
// 兼容，避免类型不一致导致整份 JSON 解析失败。
func parsePackageJSON(b []byte) []VersionHint {
	var doc struct {
		Engines    map[string]json.RawMessage `json:"engines"`
		Volta      map[string]json.RawMessage `json:"volta"`
		DevEngines map[string]json.RawMessage `json:"devEngines"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	for _, src := range []map[string]json.RawMessage{doc.Engines, doc.Volta, doc.DevEngines} {
		if v := rawVersionString(src["node"]); v != "" {
			return []VersionHint{{Runtime: RuntimeNode, Version: v}}
		}
	}
	return nil
}

// parseComposerJSON 从 composer.json 取 php 版本要求。
// 优先级 require.php → require-dev.php → config.platform.php：前两者是项目约束，
// platform 是 Composer 解析依赖时「假装的」平台版本，只在前两者缺失时兜底
// （不少 Laravel 项目只写 platform 不写 require.php）。
func parseComposerJSON(b []byte) []VersionHint {
	var doc struct {
		Require    map[string]json.RawMessage `json:"require"`
		RequireDev map[string]json.RawMessage `json:"require-dev"`
		Config     struct {
			Platform map[string]json.RawMessage `json:"platform"`
		} `json:"config"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	for _, src := range []map[string]json.RawMessage{doc.Require, doc.RequireDev, doc.Config.Platform} {
		if v := rawVersionString(src["php"]); v != "" {
			return []VersionHint{{Runtime: RuntimePHP, Version: v}}
		}
	}
	return nil
}

// rawVersionString 兼容版本声明的三种 JSON 形态：字符串、{"version":"..."}、null/其它。
func rawVersionString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return strings.TrimSpace(obj.Version)
	}
	return ""
}

// parseGoMod 从 go.mod 取 go 版本：toolchain 指令优先（它是实际构建用的），否则用 go 指令。
// 只匹配行首的 "go " / "toolchain "，require 块里的模块路径（go.uber.org/... 等）不会误命中。
//
// 两个指令都按「最低要求」处理，所以带 >= 前缀：go 1.26 的项目用 1.27 编译是受支持的
// （Go 1.x 向后兼容承诺），toolchain 写的是建议工具链，更高版本同样可用。
// 这里必须显式写成区间——裸 "1.26.0" 在区间语义里是精确版本，会判成「本机没装 1.26.0」。
func parseGoMod(b []byte) []VersionHint {
	var goVer, toolchain string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "toolchain "):
			toolchain = strings.TrimSpace(strings.TrimPrefix(line, "toolchain "))
		case strings.HasPrefix(line, "go "):
			goVer = strings.TrimSpace(strings.TrimPrefix(line, "go "))
		}
	}
	if m := versionNumRE.FindString(toolchain); m != "" {
		return []VersionHint{{Runtime: RuntimeGo, Version: ">=" + m}}
	}
	if m := versionNumRE.FindString(goVer); m != "" {
		return []VersionHint{{Runtime: RuntimeGo, Version: ">=" + m}}
	}
	return nil
}

// parseToolVersions 解析 asdf 风格的 .tool-versions：每行「插件名 版本[ 版本...]」，
// 只取第一个版本（asdf 语义即"首选版本"）。
func parseToolVersions(b []byte) []VersionHint {
	var out []VersionHint
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		rt, ok := asdfRuntimes[strings.ToLower(fields[0])]
		if !ok {
			continue // 有声明但我们不管理该运行时，跳过而不是报错
		}
		if v := stripV(fields[1]); v != "" {
			out = append(out, VersionHint{Runtime: rt, Version: v})
		}
	}
	return out
}

// parseMiseToml 手写轻量解析 mise.toml 的 [tools] 段：逐行扫描，遇到任意 [section]
// 标题就切换状态，只在 [tools] 段内收集键值，因此 [env] / [tasks] 段里的同名 key
// 不会误当成工具版本。键名走现有 asdfRuntimes 映射（与 .tool-versions 同一张表）：
// java / task 等本项目未纳管的键没有映射，按 parseToolVersions 的语义静默跳过。
func parseMiseToml(b []byte) []VersionHint {
	var out []VersionHint
	inTools := false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inTools = strings.TrimSpace(line[1:len(line)-1]) == "tools"
			continue
		}
		if !inTools || line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := parseMiseToolKV(line)
		if !ok {
			continue // 数组值 / 裸值 / 引号未闭合等格式错误，静默跳过
		}
		rt, ok := asdfRuntimes[strings.ToLower(key)]
		if !ok {
			continue
		}
		if v := stripV(val); v != "" {
			out = append(out, VersionHint{Runtime: rt, Version: v})
		}
	}
	return out
}

// parseMiseToolKV 取 key = "value" / key = 'value'（可带行尾 # 注释）里的键值。
func parseMiseToolKV(line string) (key, val string, ok bool) {
	if m := miseToolsDoubleQuotedRE.FindStringSubmatch(line); m != nil {
		return m[1], m[2], true
	}
	if m := miseToolsSingleQuotedRE.FindStringSubmatch(line); m != nil {
		return m[1], m[2], true
	}
	return "", "", false
}

// firstVersionLine 取文本首个非空、非注释行，并剥掉前缀 v。
func firstVersionLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return stripV(line)
	}
	return ""
}

// stripV 去掉版本串的 "v" 前缀与尾部空白。
func stripV(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1 && (s[0] == 'v' || s[0] == 'V') && s[1] >= '0' && s[1] <= '9' {
		return s[1:]
	}
	return s
}

// MatchInstalledVersion 把版本声明（"18" / "^8.1" / ">=3.11" / "1.23.2"）匹配到已安装版本列表里
// 语义最贴近的一个，返回 "" 表示没有可用的已装版本。
//
// 规则（按优先级）：
//  1. 声明串去 v 后与某已装版本完全相等 → 直接命中；
//  2. 按区间语义（= > >= < <= ^ ~ 与 x/* 通配、空格与 || 组合）筛出满足声明的已装版本，取最高者。
//
// 第 2 条是「高版本能不能兜」的唯一依据：`>=18` 装 22 算满足，`^18`（意即 <19）装 22 不算。
// 不要用「装了个更高的就当满足」这种全局猜测——Go 的 1.x 承诺向后兼容，Node/PHP/Python
// 都不是，兼容与否写在声明的范围算子里，工具应当尊重声明而不是替作者假设。
//
// 也不做「数字前缀逐段回退」：那会让声明 8.1.0 命中已装的 8.3.4（跨次版本），
// 让精确声明失去意义。解析不了的范围（lts/* 等）由 atomSatisfies 直接放行。
func MatchInstalledVersion(spec string, installed []string) string {
	spec = stripV(spec)
	if spec == "" || len(installed) == 0 {
		return ""
	}
	for _, v := range installed {
		if v == spec {
			return v
		}
	}
	return highestSatisfying(spec, installed)
}

// highestSatisfying 返回满足 spec 的最高版本，没有命中返回 ""。
func highestSatisfying(spec string, candidates []string) string {
	best := ""
	for _, v := range candidates {
		if !VersionSatisfies(spec, v) {
			continue
		}
		if best == "" || compareVersions(stripV(v), stripV(best)) > 0 {
			best = v
		}
	}
	return best
}

// ResolveSpecVersion 在候选版本（上游可下载列表，可能带 v 前缀）里挑满足声明 spec 的最高版本。
//
// 一个都满足不了时，只有当声明本身写全了三段（"^20.11.0" → "20.11.0"）才返回该精确版本，
// 供调用方「按声明装」；像 "^20" 这种只知道到主版本的声明返回 ""——上游没有、声明又不精确，
// 只能让用户自己选，猜一个三段版本去拼下载地址必然是 404。
func ResolveSpecVersion(spec string, candidates []string) (version, from string) {
	if v := highestSatisfying(spec, candidates); v != "" {
		return v, "upstream"
	}
	nums := versionNumRE.FindString(stripV(spec))
	if nums == "" {
		return "", ""
	}
	if len(strings.Split(nums, ".")) < 3 {
		return "", ""
	}
	return nums, "spec"
}

// VersionSatisfies 判断一个具体版本是否满足版本声明。
//
// 支持 npm / Composer 的常见写法：精确版本、裸版本（"20" 视作 20.x）、
// ^ ~ > >= < <= =、x/X/* 通配、空格或逗号分隔的多段约束（">=18 <21"）、
// 以及 "||" 连接的备选范围。无法判定的声明（"lts/*"、"latest"、"*"）一律视为满足：
// 体检里把「不知道」报成「缺版本」会诱导用户装错版本，比不报更糟。
func VersionSatisfies(spec, version string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" || version == "" {
		return true
	}
	v := stripV(version)
	for _, alt := range strings.Split(spec, "||") {
		if rangeSatisfies(strings.TrimSpace(alt), v) {
			return true
		}
	}
	return false
}

// rangeSatisfies 一段（不含 ||）的约束：空格/逗号分隔的原子必须全部满足。
func rangeSatisfies(expr, v string) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return true
	}
	atoms := strings.FieldsFunc(expr, func(r rune) bool { return r == ',' || r == ' ' })
	for _, a := range atoms {
		if !atomSatisfies(a, v) {
			return false
		}
	}
	return true
}

// atomSatisfies 单个约束原子，如 ">=18" / "^20.11.0" / "20.x" / "18"。
func atomSatisfies(atom, v string) bool {
	atom = strings.TrimSpace(atom)
	if atom == "" {
		return true
	}
	lower := strings.ToLower(atom)
	if lower == "*" || lower == "x" || lower == "latest" || lower == "lts" || lower == "lts/*" {
		return true
	}
	// 含通配但整串没有数字（"lts/*" 等）：无法判定，按满足处理。
	if strings.ContainsAny(atom, "*xX") && versionNumRE.FindString(atom) == "" {
		return true
	}

	op := ""
	rest := atom
	for _, o := range []string{">=", "<=", ">", "<", "=", "^", "~"} {
		if strings.HasPrefix(rest, o) {
			op = o
			rest = strings.TrimSpace(rest[len(o):])
			break
		}
	}
	rest = stripV(rest)

	// 取通配之前的数字段："20.x" → [20]，"20.11.*" → [20.11]。
	segs := strings.Split(rest, ".")
	prefix := make([]string, 0, len(segs))
	wildcard := false
	for _, s := range segs {
		if s == "x" || s == "X" || s == "*" {
			wildcard = true
			break
		}
		prefix = append(prefix, s)
	}
	if len(prefix) == 0 {
		return true
	}
	at := strings.Join(prefix, ".")

	switch op {
	case "^":
		return compareVersions(v, at) >= 0 && compareVersions(v, caretUpper(prefix)) < 0
	case "~":
		return compareVersions(v, at) >= 0 && compareVersions(v, tildeUpper(prefix)) < 0
	case ">=":
		return compareVersions(v, at) >= 0
	case ">":
		return compareVersions(v, at) > 0
	case "<=":
		return compareVersions(v, at) <= 0
	case "<":
		return compareVersions(v, at) < 0
	case "=":
		if wildcard || len(prefix) < 3 {
			return hasPrefixSegs(v, prefix)
		}
		return compareVersions(v, at) == 0
	default:
		// 裸版本：写全三段是精确版本；只到 1~2 段是「这条线」，语义同 nvm。
		if wildcard || len(prefix) < 3 {
			return hasPrefixSegs(v, prefix)
		}
		return compareVersions(v, at) == 0
	}
}

// caretUpper ^ 的上界：^20.11.0 → 21.0.0；^0.11.0 → 0.12.0；^0.0.3 → 0.0.4。
func caretUpper(p []string) string {
	major := atoiOr(p[0], 0)
	if major > 0 {
		return fmt.Sprintf("%d.0.0", major+1)
	}
	if len(p) == 1 {
		return "1.0.0"
	}
	minor := atoiOr(p[1], 0)
	if minor > 0 || len(p) == 2 {
		return fmt.Sprintf("0.%d.0", minor+1)
	}
	return fmt.Sprintf("0.0.%d", atoiOr(p[2], 0)+1)
}

// tildeUpper ~ 的上界：~20.11.0 → 20.12.0；~20 → 21.0.0。
func tildeUpper(p []string) string {
	if len(p) == 1 {
		return fmt.Sprintf("%d.0.0", atoiOr(p[0], 0)+1)
	}
	return fmt.Sprintf("%s.%d.0", p[0], atoiOr(p[1], 0)+1)
}

func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// hasPrefixSegs v 的前 len(prefix) 段是否逐段相等。
func hasPrefixSegs(v string, prefix []string) bool {
	vs := strings.Split(stripV(v), ".")
	if len(vs) < len(prefix) {
		return false
	}
	for i, p := range prefix {
		if vs[i] != p {
			return false
		}
	}
	return true
}

// compareVersions 按数字段比较版本号（"8.1.10" > "8.1.2"），非数字段退化为字符串比较。
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		if i >= len(as) {
			return -1
		}
		if i >= len(bs) {
			return 1
		}
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		if aerr == nil && berr == nil {
			if an != bn {
				if an < bn {
					return -1
				}
				return 1
			}
			continue
		}
		if as[i] != bs[i] {
			if as[i] < bs[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}
