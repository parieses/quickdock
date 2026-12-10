package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/internal/sysutil"
)

// Strata 本地推理引擎（Niko1221/Strata，MIT）。
//
// 与其它运行时的最大差别：它不是一个二进制，而是「控制端 + 引擎 + 模型」三件套。
//
//   - 控制端（`strata` 命令，Python）负责选模型、挑显卡对应的引擎、起服务、看监控。
//     官方发布的 strata-control-*-<platform>.zip 里自带私有 Python 运行时（python/），
//     所以解压即用，不需要用户先装 Python。
//   - 引擎（strata-q4-lite-*-cuda-cuda12 / cuda13 / sycl / metal）与模型是 `strata launch`
//     自己按显卡从同一个签名 feed 下载的（几 GB 到数十 GB）。
//
// 因此本适配器刻意只托管「控制端」，不自己下载引擎变体：同一份 release 里既有 cuda12
// 也有 cuda13/sycl 资产，选哪个取决于驱动版本与显卡，而 Strata 自己已经做了探测 + 签名
// 校验 + 试启动。我们重复选一遍，只会在驱动换代时多一份 1 GB 的错误变体。
//
// 命令契约（官方文档与 control 包内 cli 源码一致，改动时以 `strata launch --help` 为准）：
//
//	strata launch --family qwen --model q2_0 --yes --no-tui --port N   起服务并返回（服务常驻）
//	strata launch --status --output json   → {"schema_version":1,"ok":true,"running":[{"name","state","port","url"}]}
//	strata launch --stop                   收尾并停掉 serve
//	strata launch --show-key               打印当前实例的 API Key
const (
	strataBaseRel = "runtime/strata"
	// strataDefaultPort 与 strata 的 DEFAULT_PORT 一致（strata_cli/settings.py）。
	strataDefaultPort = 8080
	// strataConfName 每实例的启动参数文件（KEY=VALUE，井号开头为注释）。
	// 走文本文件而不是 JSON：与 nginx/ollama 的配置弹窗同一套通用读写（ConfigProvider），
	// 用户可以直接在「配置」里改端口/模型家族，AI 也能经 env_config_write 改。
	strataConfName = "strata.conf"
	// strataFeed latest 发布目录：install-manifest.txt / 各平台 control 包都在这一层。
	strataFeed = "https://github.com/Niko1221/Strata/releases/latest/download"
	// strataReleasesAPI 历史版本反查（control 版本 ≠ release tag，必须查资产名才配得上）。
	strataReleasesAPI = "https://api.github.com/repos/Niko1221/Strata/releases?per_page=100"
)

// strataConfTemplate strata.conf 首次创建的模板。
//
// 端口必须真有值（注释掉就等于回到默认 8080，和「没配」一样），故默认写出来；
// 模型家族不写死成注释：`strata launch --no-tui` 在没有任何选择时会直接报错退出
// （源码里的 fail("`strata launch` with no choices opens screens…")），
// 所以给一个默认家族让「启动」按钮第一次就能跑通。
//
// 但家族**不锁定具体模型**：launch 仍会按本机显卡/内存自己推荐一个，本机不满足它的
// 规则（要求 RTX 20 系及以上）时会拒绝并退出，日志里是
// 「No model fits this computer by Strata's rules」——这时才需要 STRATA_MODEL 点名。
const strataConfTemplate = `# Strata 启动参数（每行 KEY=VALUE，井号开头为注释）。改完需重启服务生效。
#
# 监听端口。Strata 默认 8080；本行留空或删掉也回到 8080。
STRATA_PORT=8080
#
# 模型家族。首次启动会按显卡下载对应引擎与模型（数 GB~数十 GB），只需一次。
# 注意它只限定「家族」，具体型号仍由 Strata 按本机显卡/内存挑；挑不出来（它要求
# RTX 20 系及以上显卡、内存也够）时会直接退出，这时请填下面的 STRATA_MODEL。
STRATA_FAMILY=qwen
#
# 指定具体型号（留空=按家族自动挑）。可用值看 strata launch --help（如 q2_0 / iq3_xxs），
# 也可直接问控制端：python\python.exe strata.py launch --plan --yes --no-tui --family <家族> --model <型号>
# 只做演算、不下载不下单。显卡较弱时官方最小的组合是 inkling-2-mini + SQ-10（约 11 GB）。
# STRATA_MODEL=
#
# 用已存在的模型文件（文件夹或单个 .gguf）。填了就忽略上面两项。
# STRATA_MODEL_PATH=
#
# 上下文长度：8k / 32k / 64k / 128k（越大越吃显存）。
# STRATA_CONTEXT=32k
#
# 谁能访问：local / lan / cloudflare / tailscale。默认只监听本机。
# STRATA_ACCESS=local
#
# 用哪张显卡，例如 0 或 0,1（多卡）。
# STRATA_GPU=
#
# 模型存放目录。留空=Strata 自己的默认目录（与桌面版/命令行共享同一份模型，不会重复下载）。
# STRATA_DATA_DIR=
#
# 已保存的预设名。填了就优先用预设启动，忽略上面的家族/模型。
# STRATA_PRESET=
#
# 额外参数，空格分隔，原样追加到 launch 之后（例如 --parallel 4）。
# STRATA_EXTRA=
`

// reStrataVersion 版本号提取（BUNDLE.json 里的 version 字段同形）。
var reStrataVersion = regexp.MustCompile(`(\d+\.\d+\.\d+)`)

// strataLaunchRow `strata launch --status --output json` 里 running 数组的一行。
// 字段名取自 control 包 strata_cli/launch/cmd.py 的 running_launches()。
type strataLaunchRow struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Port  int    `json:"port"`
	URL   string `json:"url"`
	Host  string `json:"host"`
}

// StrataRuntime 托管 Strata 控制端 + 服务启停 + 状态探测。
//
// 多版本语义：不起用。control 包只有 60 MB，但一份 python 运行时足够跑所有模型，
// 版本并存只会让「启动」按钮不知道该用哪个；装新版即原地覆盖（保留 strata.conf 与日志）。
type StrataRuntime struct {
	baseDir string

	// statusMu/foreignAt/foreign 缓存「终端里自己起的实例」的 CLI 状态查询结果。
	// 前端每 3 秒轮询一次状态，而 `strata launch --status` 要拉起 Python（~1s）：
	// 只在「本机端口没监听」时才问它，且 10 秒内不重复问。
	statusMu  sync.Mutex
	foreignAt time.Time
	foreign   []strataLaunchRow

	// keyMu/keyVal/keyAt API Key 缓存（--show-key 也是拉起 Python，按需取一次）。
	keyMu  sync.Mutex
	keyVal string
	keyAt  time.Time
}

func NewStrataRuntime() *StrataRuntime {
	return &StrataRuntime{baseDir: filepath.Join(platform.DefaultDataDir(), strataBaseRel)}
}

// ---- RuntimeAdapter 契约 ----

func (s *StrataRuntime) Kind() Runtime                { return RuntimeStrata }
func (s *StrataRuntime) DisplayName() string          { return DisplayName(RuntimeStrata) }
func (s *StrataRuntime) SupportedPlatforms() []string { return []string{"windows", "darwin", "linux"} }
func (s *StrataRuntime) Recommended() []string        { return Versions(RuntimeStrata) }

// DetectArgs 返回 nil：strata 不支持 `--version`（argparse 子命令式，未知参数直接报错），
// 版本一律读包内的 BUNDLE.json，不 spawn Python——环境页每 3 秒轮询状态，探测不能拉进程。
func (s *StrataRuntime) DetectArgs() []string { return nil }

func (s *StrataRuntime) ParseVersion(string) (string, error) {
	return "", fmt.Errorf("%s 的版本取自包内 BUNDLE.json，不支持命令行探测导入", DisplayName(RuntimeStrata))
}

// versionDir 单版本语义：忽略 version，目录恒为 runtime/strata。
func (s *StrataRuntime) versionDir(string) string { return s.baseDir }

// ExeFor 返回控制端启动器。Windows 是 bin\strata.cmd（官方发布就是 cmd 包装器，
// 它自己找 python/ 下的私有解释器），其它平台是 bin/strata 脚本。
func (s *StrataRuntime) ExeFor(string) string {
	name := "strata"
	if runtime.GOOS == "windows" {
		name = "strata.cmd"
	}
	return filepath.Join(s.baseDir, "bin", name)
}

// LogPath 宿主重定向写入的运行日志（launch 的 stdout/stderr，含引擎/模型下载进度）。
// Strata 自己的服务日志在它的 state 目录里，路径随平台与 XDG 变量变化，不在这里猜。
func (s *StrataRuntime) LogPath(version string) string {
	return filepath.Join(s.versionDir(version), "strata.log")
}

// confPath 该实例的启动参数文件。
func (s *StrataRuntime) confPath(version string) string {
	return filepath.Join(s.versionDir(version), strataConfName)
}

// ConfigPath 实现 ConfigProvider：首次访问落一份带默认值的模板，
// 避免前端「配置」弹窗打开时文件不存在。
func (s *StrataRuntime) ConfigPath(version string) string {
	p := s.confPath(version)
	if _, err := os.Stat(p); err != nil {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
			_ = os.WriteFile(p, []byte(strataConfTemplate), 0o644)
		}
	}
	return p
}

// LogGet 读取运行日志尾部（实现 LogProvider）。
func (s *StrataRuntime) LogGet(version string) (string, error) {
	return readLogTail(s.LogPath(version))
}

// ---- 探测 ----

// strataLauncherExists 判断某 bin 目录里有没有控制端启动器。
func strataLauncherExists(dir string) bool {
	for _, n := range []string{"strata.cmd", "strata.exe", "strata"} {
		if fileExists(filepath.Join(dir, n)) {
			return true
		}
	}
	return false
}

// strataRootOf 从启动器全路径反推控制端根目录（含 strata.py / BUNDLE.json 的那层）。
// 官方布局恒为 <root>/bin/strata.cmd。
func strataRootOf(exe string) string {
	dir := filepath.Dir(exe)
	if strings.EqualFold(filepath.Base(dir), "bin") {
		return filepath.Dir(dir)
	}
	return dir
}

// strataBundleVersion 读包内 BUNDLE.json 的 version（control 包版本，如 0.1.78）。
// 读不到返回空串；调用方决定是否回退 "unknown"。
func strataBundleVersion(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "BUNDLE.json"))
	if err != nil {
		return ""
	}
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return ""
	}
	if m := reStrataVersion.FindStringSubmatch(doc.Version); m != nil {
		return m[1]
	}
	return ""
}

// systemExeCandidates 外部安装（官方 install.ps1 / install.sh）的控制端位置：
// 先看 PATH，再按官方脚本的固定落点兜底（用户 PATH 被清理过时仍能认出已安装）。
func (s *StrataRuntime) systemExeCandidates() []string {
	var out []string
	for _, name := range []string{"strata", "strata.cmd", "strata.exe"} {
		if p, err := exec.LookPath(name); err == nil {
			out = append(out, p)
		}
	}
	if runtime.GOOS == "windows" {
		if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
			// 官方安装器用 junction 把 terminal\current 指向 terminal\<version>。
			p := filepath.Join(lad, "Strata", "terminal", "current", "bin", "strata.cmd")
			dup := false
			for _, q := range out {
				if strings.EqualFold(q, p) {
					dup = true
					break
				}
			}
			if !dup && fileExists(p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func (s *StrataRuntime) InstalledVersions() []Install {
	var out []Install
	dirs := managedDirs{}

	if fileExists(s.ExeFor("")) {
		v := strataBundleVersion(s.baseDir)
		if v == "" {
			v = "unknown"
		}
		out = append(out, Install{Version: v, Scope: "portable", Path: s.baseDir})
		dirs.record(filepath.Dir(s.ExeFor("")))
	}

	for _, p := range s.systemExeCandidates() {
		if p == "" || dirs.dedupeByDir(p) {
			continue // 已由托管目录登记（我们自己把它写进了 PATH）
		}
		v := strataBundleVersion(strataRootOf(p))
		if v == "" {
			v = "unknown"
		}
		out = append(out, Install{Version: v, Scope: "system", Path: p})
	}
	return out
}

// ---- 安装 ----

// strataPlatform 当前平台的 release manifest 键（与 install-manifest.txt 的第一列一致）。
func strataPlatform() string {
	switch runtime.GOOS {
	case "windows":
		if runtime.GOARCH == "amd64" {
			return "windows-x86_64"
		}
	case "linux":
		switch runtime.GOARCH {
		case "amd64":
			return "linux-x86_64"
		case "arm64":
			return "linux-aarch64"
		}
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "macos-arm64"
		}
	}
	return ""
}

// strataAssetExt 官方 control 包：Windows 是 zip，Linux/macOS 是 tar.gz。
func strataAssetExt(platformKey string) string {
	if strings.HasPrefix(platformKey, "windows") {
		return "zip"
	}
	return "tar.gz"
}

// strataManifestRow install-manifest.txt 的一行：platform version asset sha256 size。
type strataManifestRow struct {
	Version string
	Asset   string
	SHA256  string
	Size    int64
}

// parseStrataManifest 解析 install-manifest.txt，只取目标平台那一行。
func parseStrataManifest(body []byte, platformKey string) (strataManifestRow, bool) {
	for _, line := range strings.Split(string(body), "\n") {
		f := strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "\ufeff")))
		if len(f) < 5 || !strings.EqualFold(f[0], platformKey) {
			continue
		}
		size, _ := strconv.ParseInt(f[4], 10, 64)
		return strataManifestRow{Version: f[1], Asset: f[2], SHA256: strings.ToLower(f[3]), Size: size}, true
	}
	return strataManifestRow{}, false
}

// fetchStrataManifest 拉 latest 的 install-manifest.txt。
// 这份文件是安装器的唯一真相：版本号、资产名、sha256 都在里面，不再另维护一份常量。
func fetchStrataManifest(ctx context.Context, platformKey string) (strataManifestRow, error) {
	body, code, err := fetchURLCode(strataFeed + "/install-manifest.txt")
	if err != nil {
		if code != 0 {
			return strataManifestRow{}, fmt.Errorf("获取 Strata 发布清单失败（HTTP %d）: %w", code, err)
		}
		return strataManifestRow{}, fmt.Errorf("获取 Strata 发布清单失败: %w", err)
	}
	row, ok := parseStrataManifest(body, platformKey)
	if !ok {
		return strataManifestRow{}, fmt.Errorf("Strata 该版本没有 %s 平台的控制端", platformKey)
	}
	return row, nil
}

// strataRelease GitHub Release API 的裁剪视图。
type strataRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// resolveStrataAsset 决定「装哪个版本、从哪儿下、期望的 sha256」。
//
// 版本为空或等于 latest 清单里的版本时走 latest/download 短链（不需要知道 tag）；
// 指定历史版本时才去翻 Releases API 找它所在的 tag——control 包版本（0.1.78）与
// release tag（v0.2.29）不是同一个号，没有别的办法对上。
func resolveStrataAsset(ctx context.Context, version, platformKey string) (strataManifestRow, string, error) {
	latest, lerr := fetchStrataManifest(ctx, platformKey)
	ext := strataAssetExt(platformKey)

	if lerr == nil && (version == "" || version == "latest" || version == latest.Version) {
		return latest, strataFeed + "/" + latest.Asset, nil
	}

	body, code, err := fetchURLCode(strataReleasesAPI)
	if err != nil {
		if lerr != nil {
			return strataManifestRow{}, "", fmt.Errorf("无法确认 Strata %s 的发布位置：发布清单与 Releases API 都不可达（%v / %w）", version, lerr, err)
		}
		// 清单能拉到、只是版本不是 latest：至少给出清单里的最新版，别把安装卡死。
		logger.W("[env][strata] Releases API 不可达，退回 latest %s: %v code=%d", latest.Version, err, code)
		return latest, strataFeed + "/" + latest.Asset, nil
	}

	want := fmt.Sprintf("strata-control-%s-%s.%s", version, platformKey, ext)
	var rels []strataRelease
	if err := json.Unmarshal(body, &rels); err != nil {
		return strataManifestRow{}, "", fmt.Errorf("解析 Strata 发布列表失败: %w", err)
	}
	for _, rel := range rels {
		for _, a := range rel.Assets {
			if a.Name != want {
				continue
			}
			sha := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(a.Digest)), "sha256:")
			if sha == "" {
				// 老 Release 没补 digest：退到该 release 的 SHA256SUMS.txt。
				sha = strataSumsDigest(ctx, rel.TagName, want)
			}
			return strataManifestRow{Version: version, Asset: want, SHA256: sha},
				"https://github.com/Niko1221/Strata/releases/download/" + rel.TagName + "/" + want, nil
		}
	}
	return strataManifestRow{}, "", fmt.Errorf("Strata 发布里找不到 %s（该版本可能只对齐了部分平台）", want)
}

// strataSumsDigest 从某个 release 的 SHA256SUMS.txt 里取指定资产的 sha256。
// 取不到返回空串——调用方按「无可校验哈希」处理，只记日志不阻断。
func strataSumsDigest(ctx context.Context, tag, asset string) string {
	u := "https://github.com/Niko1221/Strata/releases/download/" + tag + "/SHA256SUMS.txt"
	body, _, err := fetchURLCode(u)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(body), "\n") {
		f := strings.Fields(strings.TrimSpace(line))
		if len(f) < 2 {
			continue
		}
		name := strings.TrimPrefix(f[1], "*")
		if name == asset {
			return strings.ToLower(f[0])
		}
	}
	return ""
}

// strataRootIn 在解压暂存区里定位控制端根目录：官方包是「包根一层」，
// 但历史上有过「外面再套一层目录」的形态，两种都要认。
func strataRootIn(dir string) string {
	if strataLauncherExists(filepath.Join(dir, "bin")) {
		return dir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if strataLauncherExists(filepath.Join(sub, "bin")) {
			return sub
		}
	}
	return ""
}

// Install 便携安装控制端（不碰引擎与模型，那些由 strata launch 自己按显卡下载）。
func (s *StrataRuntime) Install(ctx context.Context, version string, cb InstallCallback) error {
	platformKey := strataPlatform()
	if platformKey == "" {
		return fmt.Errorf("Strata 暂不支持当前平台（%s/%s）", runtime.GOOS, runtime.GOARCH)
	}

	installed := strataBundleVersion(s.baseDir)
	if installed != "" && (version == "" || version == "latest" || installed == version) {
		if cb.OnLog != nil {
			cb.OnLog("Strata 控制端 " + installed + " 已是目标版本，无需安装")
		}
		return nil
	}

	if cb.OnStage != nil {
		cb.OnStage("check", "正在读取 Strata 发布清单…")
	}
	rel, url, err := resolveStrataAsset(ctx, version, platformKey)
	if err != nil {
		return err
	}
	sizeHint := ""
	if rel.Size > 0 {
		const mib = int64(1) << 20
		sizeHint = fmt.Sprintf("（约 %d MB）", (rel.Size+mib-1)/mib)
	}

	archive := filepath.Join(os.TempDir(), "quickdock-strata-"+rel.Version+"-"+platformKey+"."+strataAssetExt(platformKey))
	if cb.OnStage != nil {
		cb.OnStage("download", "正在下载 Strata 控制端 "+rel.Version+sizeHint+"…")
	}
	if cb.OnLog != nil {
		cb.OnLog("下载 " + filepath.Base(url) + sizeHint + "…")
	}
	if err := Download(ctx, archive, []string{url}, cb.OnProgress); err != nil {
		return fmt.Errorf("下载 Strata 控制端失败: %w", err)
	}
	defer os.Remove(archive)

	if rel.SHA256 != "" {
		got, herr := fileSHA256(archive)
		if herr != nil {
			return fmt.Errorf("计算下载文件哈希失败: %w", herr)
		}
		if !strings.EqualFold(got, rel.SHA256) {
			return fmt.Errorf("下载内容与发布清单的 sha256 不一致（可能被镜像替换或下载被截断）：期望 %s，实际 %s", rel.SHA256, got)
		}
		if cb.OnLog != nil {
			cb.OnLog("sha256 校验通过")
		}
	} else {
		// 拿不到官方哈希时不阻断：离线/内网镜像场景下会让「安装」永久不可用。
		// 但必须留痕，让诊断包里看得到这次装的东西没被校验过。
		logger.W("[env][strata] %s 无官方 sha256，跳过校验", rel.Asset)
		if cb.OnLog != nil {
			cb.OnLog("警告：该版本没有可用的 sha256，已跳过校验")
		}
	}

	// 暂存目录放 baseDir 同级（同卷，os.Rename 不跨卷）。
	// 父目录可能还不存在（全新安装的第一个运行时），先建出来，否则 MkdirTemp 直接失败。
	if err := os.MkdirAll(filepath.Dir(s.baseDir), 0o755); err != nil {
		return fmt.Errorf("创建运行目录失败: %w", err)
	}
	staging, err := os.MkdirTemp(filepath.Dir(s.baseDir), ".strata-staging-*")
	if err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(staging)

	if cb.OnStage != nil {
		cb.OnStage("extract", "正在解压 Strata 控制端…")
	}
	if err := Extract(ctx, archive, staging); err != nil {
		return fmt.Errorf("解压 Strata 控制端失败: %w（当前版本未受影响）", err)
	}
	root := strataRootIn(staging)
	if root == "" {
		return fmt.Errorf("解压完成但未找到 bin/strata.cmd，归档结构可能已变，请反馈")
	}

	if cb.OnStage != nil {
		cb.OnStage("install", "正在写入运行目录…")
	}
	// 运行中的 python.exe 在 Windows 上既删不掉也改不了名，整体替换会失败。
	// 放在「解压已成功」之后：下载/解压失败时不动用户正在跑的服务。
	if st := s.Status(""); st.Running {
		if cb.OnLog != nil {
			cb.OnLog("Strata 正在运行，先停止再替换程序文件…")
		}
		_ = s.Stop("")
		if port := s.port(""); isPortOpen(port) && !waitPortClosed(port, 15*time.Second) {
			return fmt.Errorf("Strata 仍在运行（端口 %d 未释放），请先手动停止后重试（当前版本未受影响）", port)
		}
	}
	// 整体替换：strata.conf 与日志由 switchRuntimeDir 从旧目录搬进新目录，不丢配置。
	aside := filepath.Join(filepath.Dir(s.baseDir), ".strata-old-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	if err := switchRuntimeDir(root, s.baseDir, aside); err != nil {
		return fmt.Errorf("写入运行目录失败: %w（已回滚到原版本）", err)
	}
	_ = os.WriteFile(filepath.Join(s.baseDir, "VERSION"), []byte(rel.Version), 0o644)

	if cb.OnLog != nil {
		if installed != "" && installed != rel.Version {
			cb.OnLog("Strata 控制端已从 " + installed + " 更新到 " + rel.Version + "，配置已保留")
		} else {
			cb.OnLog("Strata 控制端 " + rel.Version + " 安装完成")
		}
		cb.OnLog("引擎与模型不在这里下载：首次「启动」时由 strata launch 按显卡自动选择并校验（数 GB，只需一次）")
	}
	return nil
}

// DeleteVersion 删除控制端程序文件。模型与引擎在 Strata 自己的数据目录里
// （默认 %LOCALAPPDATA%\Strata），与桌面版/命令行共享，绝不在这里删。
func (s *StrataRuntime) DeleteVersion(string) error {
	if _, err := os.Stat(s.baseDir); err != nil {
		return fmt.Errorf("未安装 Strata")
	}
	if st := s.Status(""); st.Running {
		return fmt.Errorf("Strata 正在运行，请先停止再删除")
	}
	if err := os.RemoveAll(s.baseDir); err != nil {
		return fmt.Errorf("删除失败（可能进程仍占用文件）: %w", err)
	}
	return nil
}

// ---- 配置（ConfigProvider / ConfigPortsProvider）----

// strataConf 读 strata.conf 的 KEY=VALUE（注释与空行由 readConfLines 剔除）。
func (s *StrataRuntime) strataConf(version string) map[string]string {
	out := map[string]string{}
	for _, line := range readConfLines(s.confPath(version)) {
		i := strings.IndexByte(line, '=')
		if i <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:i])
		v := strings.TrimSpace(line[i+1:])
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// port 返回监听端口：配置里没有就回默认 8080。
func (s *StrataRuntime) port(version string) int {
	if raw, ok := s.strataConf(version)["STRATA_PORT"]; ok {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return strataDefaultPort
}

// DefaultPort 实现 ServiceController。
func (s *StrataRuntime) DefaultPort() int { return strataDefaultPort }

// ConfiguredPorts 把配置里的端口回显到状态列（与 ollama 同一做法：
// 用户改了 strata.conf 的端口，状态表里立刻显示新端口，而不是写死的默认值）。
func (s *StrataRuntime) ConfiguredPorts(version string) []int {
	return []int{s.port(version)}
}

// launchArgs 把 strata.conf 翻译成 launch 参数。
//
// 只组装用户显式配置过的项：缺省值一律交给 Strata 自己决定（它会按显卡判断上下文、
// 并行槽位等）。`--yes` 表示不提问，`--no-tui` 表示不起终端界面、起完服务打印地址就返回。
func (s *StrataRuntime) launchArgs(port int, conf map[string]string) []string {
	args := []string{"launch", "--yes", "--no-tui", "--port", strconv.Itoa(port)}
	if preset := conf["STRATA_PRESET"]; preset != "" {
		// 用预设时不能再叠家族/模型，否则 Strata 会认为「选择冲突」而拒绝启动。
		args = append(args, "--preset", preset)
		return append(args, strings.Fields(conf["STRATA_EXTRA"])...)
	}
	for _, pair := range [][2]string{
		{"--family", "STRATA_FAMILY"},
		{"--model", "STRATA_MODEL"},
		{"--model-path", "STRATA_MODEL_PATH"},
		{"--context", "STRATA_CONTEXT"},
		{"--access", "STRATA_ACCESS"},
		{"--gpu", "STRATA_GPU"},
		{"--data-dir", "STRATA_DATA_DIR"},
	} {
		if v := conf[pair[1]]; v != "" {
			args = append(args, pair[0], v)
		}
	}
	return append(args, strings.Fields(conf["STRATA_EXTRA"])...)
}

// ---- 命令组装 ----

// cliCommand 组装「怎么跑 strata 命令」。
//
// control 包自带私有 Python（<root>/python/python.exe）与入口 <root>/strata.py，
// 有它就直接调 python.exe：参数按数组传，不经 cmd.exe 重新解析（cmd 会把 & | < > ^
// 当元字符，路径里有空格时更麻烦）。只有 PATH 上的旧式安装才退到 cmd /c strata.cmd。
func (s *StrataRuntime) cliCommand(version string) (name string, base []string, wd string, ok bool) {
	exe, root := "", ""
	if fileExists(s.ExeFor("")) {
		exe, root = s.ExeFor(""), s.baseDir
	} else {
		for _, p := range s.systemExeCandidates() {
			if p != "" && fileExists(p) {
				exe, root = p, strataRootOf(p)
				break
			}
		}
	}
	if exe == "" {
		return "", nil, "", false
	}
	wd = root
	if py := filepath.Join(root, "python", "python.exe"); runtime.GOOS == "windows" && fileExists(py) {
		if entry := filepath.Join(root, "strata.py"); fileExists(entry) {
			return py, []string{entry}, wd, true
		}
	}
	if py := filepath.Join(root, "python", "bin", "python3"); runtime.GOOS != "windows" && fileExists(py) {
		if entry := filepath.Join(root, "strata.py"); fileExists(entry) {
			return py, []string{entry}, wd, true
		}
	}
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(exe), ".cmd") {
		return "cmd.exe", []string{"/c", exe}, wd, true
	}
	// 自带 python 不存在的裸脚本：交给系统解释器（与官方 strata.cmd 的兜底顺序一致）。
	return exe, nil, wd, true
}

// runCLI 同步执行一次 strata 命令，带超时。
func (s *StrataRuntime) runCLI(timeout time.Duration, args ...string) ([]byte, error) {
	name, base, wd, ok := s.cliCommand("")
	if !ok {
		return nil, fmt.Errorf("未找到 strata 控制端，请先安装")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := sysutil.CommandContext(ctx, name, append(base, args...)...)
	cmd.Dir = wd
	env := mergeEnv(os.Environ(), []string{"PYTHONUTF8=1"})
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return platform.DecodeConsoleBytes(out), err
}

// runPython 用控制端自带的私有 Python 跑一段脚本。
//
// 只用于向控制端问它自己的规则（典型是「数据目录在哪」）：那套判定写在 Python 里
// （settings 里改过的位置 → 桌面版目录 → 含模型的 Documents/Strata → 安装旁默认），
// 在 Go 侧重算一份必然与它漂移。没有自带 Python 的裸安装（PATH 上的 strata.cmd）
// 返回错误，由调用方给出「显式设置 STRATA_DATA_DIR」的替代方案。
func (s *StrataRuntime) runPython(timeout time.Duration, code string) ([]byte, error) {
	name, _, wd, ok := s.cliCommand("")
	if !ok {
		return nil, fmt.Errorf("未找到 strata 控制端，请先安装")
	}
	if !strings.Contains(strings.ToLower(filepath.Base(name)), "python") {
		return nil, fmt.Errorf("该 Strata 安装没有自带 Python")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := sysutil.CommandContext(ctx, name, "-c", code)
	cmd.Dir = wd
	cmd.Env = mergeEnv(os.Environ(), []string{"PYTHONUTF8=1"})
	out, err := cmd.CombinedOutput()
	return platform.DecodeConsoleBytes(out), err
}

// ---- ServiceController ----

// Start 拉起 Strata 服务。
//
// 这里刻意用 svcMgr 跟踪 launch 进程本身：`strata launch --no-tui` 起完服务会打印地址
// 然后返回，进程生命周期与 serve 不一致。跟踪它有两个好处：
//  1. 首次启动要下载引擎与模型（数 GB~数十 GB），期间端口还没监听，状态面需要靠
//     「launch 进程还活着」如实显示「启动中」，而不是「已停止」让用户反复点启动；
//  2. 日志（下载进度、地址、报错）都由宿主接管写进 strata.log，用户点「日志」就能看。
func (s *StrataRuntime) Start(ctx context.Context, version string, onLog func(string)) error {
	name, base, wd, ok := s.cliCommand(version)
	if !ok {
		return fmt.Errorf("未找到 strata 控制端，请先安装")
	}
	// 先确保 strata.conf 存在：launch 在「一个选择都没给」时会直接报错退出
	// （`--no-tui` 不会进交互界面），模板里的默认家族就是这次启动的选择。
	// 同时它决定端口，必须先于状态判断落盘。
	s.ConfigPath(version)
	port := s.port(version)
	if st := s.Status(version); st.Running {
		return fmt.Errorf("Strata 已在运行（端口 %d），请先停止再启动", st.Port)
	}
	args := append(base, s.launchArgs(port, s.strataConf(version))...)
	if onLog != nil {
		onLog(fmt.Sprintf("启动 Strata（端口 %d）…首次启动会下载引擎与模型，耗时取决于网速", port))
	}
	// PYTHONUTF8=1 与官方 strata.cmd 一致：不设的话中文路径在 Python 里会按系统代码页
	// 解码成乱码，模型目录直接找不到。
	err := svcMgr.startWithEnv(RuntimeStrata, version, name, wd, args, s.LogPath(version), onLog,
		mergeEnv(os.Environ(), []string{"PYTHONUTF8=1"}))
	if err == nil {
		// 刚拉起就把「外部实例」缓存清掉：否则最多 60 秒内状态面还在用启动前那次
		// 「本机没有实例」的结论，用户会以为启动没生效。
		s.statusMu.Lock()
		s.foreignAt = time.Time{}
		s.statusMu.Unlock()
		if msg := s.confirmStarted(version, port); msg != "" {
			// 进程已经退出，留着的跟踪记录会让状态面一直显示「启动中」：清掉它，
			// 让状态回到「已停止」，同时把原因抛给调用方（前端弹错误，而不是静默）。
			svcMgr.forget(RuntimeStrata)
			return errors.New(msg)
		}
	}
	return err
}

// strataStartConfirm 是启动后的确认窗口。
//
// Strata 的硬失败是「打一行说明然后退出」（例如本机没有按它规则能跑的模型），端口
// 永远不会起来。不确认就直接返回 nil，用户看到的是「启动中/未就绪」闪一下回到
// 「已停止」，真正原因只躺在日志里。首次启动要下数 GB 引擎与模型，那段时间进程活着、
// 端口不通，属于正常的「启动中」——窗口用完就交回状态面显示 pending，不判定失败。
const strataStartConfirm = 6 * time.Second

// confirmStarted 在启动后短暂确认服务是否真的起来了。
// 返回空串表示「没问题，或还没到能下结论的时候」；非空串是要抛给用户的原因。
func (s *StrataRuntime) confirmStarted(version string, port int) string {
	deadline := time.Now().Add(strataStartConfirm)
	for time.Now().Before(deadline) {
		if strataProbeStatus(port).OK {
			return ""
		}
		if !svcMgr.running(RuntimeStrata) {
			// 父进程退出有两种可能：serve 已被拉起来接管（正常），或启动失败。
			// 再给两秒把端口监听起来，仍不通才去日志里找原因。
			if strataReady(port, 2*time.Second) {
				return ""
			}
			lines := tailLogLines(s.LogPath(version), 8)
			for i := len(lines) - 1; i >= 0; i-- {
				if msg := strataFailureText(lines[i]); msg != "" {
					return msg
				}
			}
			return ""
		}
		time.Sleep(200 * time.Millisecond)
	}
	return ""
}

// strataReady 在期限内轮询 /v1/status，端口给出 Strata 的应答就返回 true。
func strataReady(port int, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if strataProbeStatus(port).OK {
			return true
		}
	}
	return false
}

// strataFailureText 把 launch 自己打印的一行错误翻成「用户能照做」的说法。
//
// Strata 的提示统一以 `strata: ` 开头；成功那几行带地址（http），不能当成失败。
// 最常见的一种是「本机没有符合规则的模型」——它要求 RTX 20 系及以上显卡、内存也够，
// 否则拒绝自动挑模型直接退出。原文是英文且不带下一步，这里补一句怎么绕过去。
func strataFailureText(line string) string {
	line = strings.TrimSpace(line)
	const prefix = "strata: "
	if !strings.HasPrefix(line, prefix) || strings.Contains(line, "http") {
		return ""
	}
	msg := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if msg == "" {
		return ""
	}
	if strings.Contains(msg, "No model fits this computer") {
		return "本机没有符合 Strata 规则的模型可自动挑选（它要求 RTX 20 系及以上显卡和足够内存）。" +
			"想硬跑就在 strata.conf 里点名一套，例如 STRATA_FAMILY=inkling-2-mini + STRATA_MODEL=SQ-10，" +
			"会明显变慢；详情看日志。"
	}
	return msg
}

// Stop 停服务：优先让 strata 自己收尾（它会停 serve、释放端口、留好状态），
// 再兜底清掉我们跟踪的 launch 进程与仍占着端口的实例。
func (s *StrataRuntime) Stop(version string) error {
	port := s.port(version)
	logger.I("[env][strata] Stop port=%d", port)
	if _, err := s.runCLI(200*time.Second, "launch", "--stop"); err != nil {
		// 没装 / 没有运行中的实例都会走到这里，属正常情况，只记日志不打扰用户。
		logger.I("[env][strata] launch --stop 返回: %v", err)
	}
	svcMgr.killTracked(RuntimeStrata)
	svcMgr.forget(RuntimeStrata)
	if isPortOpen(port) && !waitPortClosed(port, 5*time.Second) {
		// strata 已经收尾但端口没释放：多半是外部启动的实例（不是我们拉起的 launch）。
		// 只按端口清，且要求进程镜像名对得上，避免误杀占用同端口的其它程序。
		stopByPort(port, "python.exe")
		stopByPort(port, "python3")
	}
	return nil
}

// strataProbe `/v1/status` 的探测结论。
type strataProbe struct {
	OK    bool
	Model string
	// Authorized false 表示端口上确实有 Strata（路径存在）但返回 401：
	// 这也是「在跑」的证据，只是拿不到模型名。
	Authorized bool
}

// probeStatus 探本机端口上是不是 Strata 服务（800ms 超时）。
//
// 为什么不用 `strata launch --status`：那要拉起 Python（约 1s），而前端每 3 秒轮询一次。
// /v1/status 是 Strata 自己文档里给「前端轮询用的」端点（serve/server.py 的 v1_status），
// 返回 {"service":"strata","model":…}，比解析 CLI 文案稳。需要鉴权时返回 401——
// 同样是「有服务」的证据，只是模型名未知。
func strataProbeStatus(port int) strataProbe {
	if port <= 0 {
		return strataProbe{}
	}
	client := &http.Client{
		Timeout: 800 * time.Millisecond,
		// 显式不用代理：本机回环经系统代理会绕一圈甚至直接不通。
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/status", port))
	if err != nil {
		return strataProbe{}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return strataProbe{OK: true}
	}
	if resp.StatusCode != http.StatusOK {
		return strataProbe{}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return strataProbe{OK: true}
	}
	var doc struct {
		Service string `json:"service"`
		Model   string `json:"model"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return strataProbe{}
	}
	// service 字段是 Strata 的自我标识；老版本可能没有，退一步看有没有 model 字段。
	if !strings.EqualFold(doc.Service, "strata") && doc.Model == "" {
		return strataProbe{}
	}
	return strataProbe{OK: true, Model: doc.Model, Authorized: true}
}

// foreignLaunch 问一次 `strata launch --status --output json`，取本机由终端/桌面版
// 起着的实例（端口可能与我们的配置不同）。结果缓存 60 秒。
//
// 为什么给 60 秒：这个查询要拉起一次 Python（约 1 秒），而环境页会对每个「有服务能力」
// 的运行时轮询状态。缓存太短（例如 10 秒）等于在页面开着的时候常驻一个 10% 的核；
// 60 秒足够让「终端里刚起的实例」在半分钟内被认领，代价可以忽略。
func (s *StrataRuntime) foreignLaunch() (strataLaunchRow, bool) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if !s.foreignAt.IsZero() && time.Since(s.foreignAt) < 60*time.Second {
		if len(s.foreign) > 0 {
			return s.foreign[0], true
		}
		return strataLaunchRow{}, false
	}
	s.foreignAt = time.Now()
	s.foreign = nil

	out, err := s.runCLI(8*time.Second, "launch", "--status", "--output", "json")
	if err != nil {
		logger.I("[env][strata] launch --status 失败: %v", err)
		return strataLaunchRow{}, false
	}
	// 输出里可能混着 Python 的告警行，取最后一个 JSON 对象那一段。
	start := strings.Index(string(out), "{")
	end := strings.LastIndex(string(out), "}")
	if start < 0 || end <= start {
		return strataLaunchRow{}, false
	}
	var doc struct {
		Running []strataLaunchRow `json:"running"`
	}
	if json.Unmarshal(out[start:end+1], &doc) != nil {
		return strataLaunchRow{}, false
	}
	s.foreign = doc.Running
	if len(doc.Running) == 0 {
		return strataLaunchRow{}, false
	}
	return doc.Running[0], true
}

// Status 汇总运行状态。
//
// 判定顺序（从最确定到最兜底）：
//  1. 配置端口上 /v1/status 有应答 → 在跑（能拿到模型名）；
//  2. 本会话拉起的 launch 进程还活着 → 在跑但端口未监听（首次下载引擎/模型），health=pending；
//  3. 问一次 CLI 状态，认领终端里自己起的实例（用户常见的既有安装形态）。
func (s *StrataRuntime) Status(version string) ServiceStatus {
	port := s.port(version)
	st := ServiceStatus{Port: port}
	if pr := strataProbeStatus(port); pr.OK {
		st.Running = true
		st.Version = s.uiVersion(version)
		st.PID = findListenPID(port)
		st.Health = "ok"
		st.Ports = []int{port}
		if pr.Model != "" {
			st.HealthDetail = pr.Model
		}
		return st
	}
	if v, _ := svcMgr.info(RuntimeStrata); v != "" {
		st.Running = true
		st.Version = v
		st.PID = svcMgr.pid(RuntimeStrata)
		st.Health = "pending"
		st.HealthDetail = "启动中：首次需下载引擎与模型，端口尚未监听"
		return st
	}
	if row, ok := s.foreignLaunch(); ok && row.Port > 0 {
		if pr := strataProbeStatus(row.Port); pr.OK {
			st.Running = true
			st.Version = s.uiVersion(version)
			st.Port = row.Port
			st.Ports = []int{row.Port}
			st.PID = findListenPID(row.Port)
			st.Health = "ok"
			st.HealthDetail = row.URL
			if pr.Model != "" {
				st.HealthDetail = pr.Model + " · " + row.URL
			}
		}
	}
	return st
}

// uiVersion 状态栏展示用的版本号：调用方给空（页面没选中具体版本）时回读包内版本，
// 否则用户会在「已运行」旁边看到一片空白。
func (s *StrataRuntime) uiVersion(version string) string {
	if version != "" {
		return version
	}
	if v := strataBundleVersion(s.baseDir); v != "" {
		return v
	}
	return "unknown"
}

// ---- AI 接入（自动注册） ----

// Endpoint 返回可直接填进 AI 档案的 OpenAI 兼容入口。
//
// 只在本机服务确实在跑时返回 ok=true：把「没起来」也注册成档案，用户会得到一个
// 永远连接失败的模型选项，比没有更糟。
func (s *StrataRuntime) Endpoint(version string) (baseURL, model, apiKey string, ok bool) {
	st := s.Status(version)
	if !st.Running {
		return "", "", "", false
	}
	port := st.Port
	if port <= 0 {
		port = strataDefaultPort
	}
	baseURL = fmt.Sprintf("http://127.0.0.1:%d/v1", port)
	model = "strata" // launch_info 在拿不到配置时的同款兜底
	pr := strataProbeStatus(port)
	if pr.OK && pr.Model != "" {
		model = pr.Model
	}
	if pr.OK && !pr.Authorized {
		// 实例开了鉴权（/v1/status 401），档案里必须带上同一把 Key，否则每次请求都 401。
		apiKey = s.apiKey(version)
	}
	return baseURL, model, apiKey, true
}

// apiKey 取当前实例的 API Key（`strata launch --show-key`），缓存 5 分钟。
// 只有 /v1/status 返回 401（说明实例开了鉴权）时才会被调用，
// 默认证下留空即可——本地回环的 AI 档案不需要 Key。
func (s *StrataRuntime) apiKey(version string) string {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if !s.keyAt.IsZero() && time.Since(s.keyAt) < 5*time.Minute {
		return s.keyVal
	}
	out, err := s.runCLI(15*time.Second, "launch", "--show-key")
	s.keyAt = time.Now()
	if err != nil {
		logger.I("[env][strata] launch --show-key 失败: %v", err)
		return ""
	}
	s.keyVal = strings.TrimSpace(strings.Split(string(out), "\n")[0])
	return s.keyVal
}

// ---- 版本列表（上游）----

// parseStrataControlVersions 从 Releases API 的返回里抽 control 包版本。
//
// 为什么不用 release tag：control 包版本（0.1.78）与 release tag（v0.2.29）不是同一个号，
// 一个 tag 会连发多个 control 小版本。用户能装的单位是 control 包，所以按资产名取版本。
// 同一版本在多份 release 里重复出现时去重，按数值降序。
func parseStrataControlVersions(body []byte) []string {
	platformKey := strataPlatform()
	if platformKey == "" {
		return nil
	}
	var rels []strataRelease
	if err := json.Unmarshal(body, &rels); err != nil {
		return nil
	}
	re := regexp.MustCompile(`^strata-control-(\d+\.\d+\.\d+)-` + regexp.QuoteMeta(platformKey) + `\.`)
	seen := map[string]bool{}
	var out []string
	for _, rel := range rels {
		for _, a := range rel.Assets {
			m := re.FindStringSubmatch(a.Name)
			if m == nil || seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Slice(out, func(i, j int) bool { return semverLess(out[j], out[i]) })
	return out
}

// StrataEndpoint 门面：把「本机 Strata 的 OpenAI 兼容入口」交给上层（环境服务据此
// 自动注册 AI 接入）。走门面而不是让调用方拿适配器，是因为适配器表会被
// RebuildAdapters 整表替换，缓存下来的指针会在数据目录迁移后指向旧目录。
func (m *Manager) StrataEndpoint() (baseURL, model, apiKey string, ok bool) {
	a, err := m.adapter(RuntimeStrata)
	if err != nil {
		return "", "", "", false
	}
	s, isStrata := a.(*StrataRuntime)
	if !isStrata {
		return "", "", "", false
	}
	return s.Endpoint("")
}

// ---- 编译期接口断言 ----
//
// 可选能力靠 method set 隐式满足，改坏签名只会在运行时静默失去按钮，这里让编译器守着。
var (
	_ RuntimeAdapter      = (*StrataRuntime)(nil)
	_ ServiceController   = (*StrataRuntime)(nil)
	_ LogProvider         = (*StrataRuntime)(nil)
	_ ConfigProvider      = (*StrataRuntime)(nil)
	_ ConfigPortsProvider = (*StrataRuntime)(nil)
)
