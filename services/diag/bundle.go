package diag

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"quickdock/internal/logger"
	"quickdock/internal/module"
	"quickdock/internal/platform"
	"quickdock/services"
)

// 诊断包的边界。
//
// 刻意定得保守：这是一个「贴到 issue 里」的产物，必须小到能上传、又不至于把
// 用户数据带出去。日志只取尾部——排查问题时真正有用的往往是最后几百行，
// 而不是三个月前那次启动。
const (
	bundleMaxLogDays = 7
	bundleTxtBytes   = 512 << 10 // 单个日志最多带 512KB 尾部
	bundleTxtLines   = 2000
	bundleMaxCrash   = 5
	// bundleMaxHelperLog 诊断包收录的更新 helper 日志份数：只有最近几次更新
	// 的替换/回滚现场有意义，更早的只会占体积。
	bundleMaxHelperLog = 3
)

// BundleResult 导出结果。Path 给前端显示与「打开所在文件夹」用。
type BundleResult struct {
	Path    string   `json:"path"`
	Size    int64    `json:"size"`
	Files   int      `json:"files"`
	Skipped []string `json:"skipped"`
}

// bundleManifest 排查一个桌面应用 issue 需要的最小事实集。
type bundleManifest struct {
	GeneratedAt string           `json:"generatedAt"`
	AppVersion  string           `json:"appVersion"`
	OS          string           `json:"os"`
	Arch        string           `json:"arch"`
	GoVersion   string           `json:"goVersion"`
	WebView2    string           `json:"webView2"`
	DataDir     string           `json:"dataDir"`
	DBPath      string           `json:"dbPath"`
	DBSize      int64            `json:"dbSize"`
	TableRows   map[string]int64 `json:"tableRows"`
	Modules     []moduleRow      `json:"modules"`
	Note        string           `json:"note"`
}

type moduleRow struct {
	ID      string   `json:"id"`
	Enabled bool     `json:"enabled"`
	Network bool     `json:"network"`
	Pages   []string `json:"pages"`
}

// ExportBundle 生成一份诊断包，返回本地 zip 路径。
//
// 不弹保存对话框、不写临时文件：与书签/笔记导出同一分工——后端产出并落到
// 数据目录，前端负责告诉用户在哪。这样即使用户在「导出 → 贴 issue」之间
// 关了应用，文件也还在。
func (s *DiagService) ExportBundle(logDays int) *services.ApiResult {
	if logDays <= 0 {
		logDays = 3
	}
	if logDays > bundleMaxLogDays {
		logDays = bundleMaxLogDays
	}

	dir := filepath.Join(platform.DefaultDataDir(), "diag")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return services.Fail(err)
	}
	name := fmt.Sprintf("quickdock-diag-%s.zip", time.Now().Format("20060102-150405"))
	path := filepath.Join(dir, name)

	f, err := os.Create(path)
	if err != nil {
		return services.Fail(err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	defer zw.Close()

	res := &BundleResult{Path: path}
	addJSON := func(n string, v any) {
		data, mErr := json.MarshalIndent(v, "", "  ")
		if mErr != nil {
			res.Skipped = append(res.Skipped, n+"（序列化失败）")
			return
		}
		if w, cErr := zw.Create(n); cErr == nil {
			_, _ = w.Write(data)
			res.Files++
		}
	}
	addText := func(n, body string) {
		if strings.TrimSpace(body) == "" {
			return
		}
		if w, cErr := zw.Create(n); cErr == nil {
			_, _ = io.WriteString(w, body)
			res.Files++
		}
	}

	addJSON("manifest.json", s.buildManifest())
	addJSON("modules.json", s.moduleRows())
	addJSON("plugins.json", s.pluginRows())
	addJSON("hotkeys.json", s.hotkeyConfig())
	addJSON("settings.keys.json", s.settingKeys())
	addJSON("settings.safe.json", s.safeSettings())
	addJSON("scripts.json", s.scriptRows())

	s.addLogs(res, logDays, addText)
	s.addCrashes(zw, res)
	s.addUpdateHelperLogs(res, addText)

	if err := zw.Close(); err != nil {
		return services.Fail(err)
	}
	if info, sErr := os.Stat(path); sErr == nil {
		res.Size = info.Size()
	}
	logger.I("[diag] 诊断包已生成 path=%s size=%d files=%d", path, res.Size, res.Files)
	return services.Ok(res)
}

// RevealBundleDir 在资源管理器里定位诊断包目录。
//
// 单独一个方法而不是复用 OpenLogsDir：诊断包放在 dataDir/diag，与 logs 不是
// 同一个目录，用日志那个会打开错的地方，用户会以为「导出失败了」。
func (s *DiagService) RevealBundleDir() *services.ApiResult {
	dir := filepath.Join(platform.DefaultDataDir(), "diag")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return services.Fail(err)
	}
	if err := platform.RevealInExplorer(dir); err != nil {
		return services.Fail(fmt.Errorf("RevealBundleDir: %v", err))
	}
	return services.Ok(nil)
}

func (s *DiagService) buildManifest() bundleManifest {
	m := bundleManifest{
		GeneratedAt: time.Now().Format(time.RFC3339),
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		GoVersion:   runtime.Version(),
		DataDir:     platform.DefaultDataDir(),
		TableRows:   map[string]int64{},
		Note:        "敏感值已脱敏：设置只带界面偏好，密码库内容不在包内，脚本变量只带键名。",
	}
	if s.App != nil {
		m.AppVersion = s.App.AppVersion
	}
	if s.App != nil && s.App.DSH != nil {
		// 失败不阻断：WebView2 缺失本身就可能是 issue 的原因，写进包里比留空好。
		chk := s.App.DSH.CheckWebView2()
		m.WebView2 = chk.Version
		if !chk.OK {
			m.WebView2 += " (below required " + chk.MinVersion + ")"
		}
	}
	if s.App != nil && s.App.DB != nil {
		m.DBPath = s.App.DB.Path()
		for name, rows := range s.tableCounts() {
			m.TableRows[name] = rows
		}
		if info, err := os.Stat(m.DBPath); err == nil {
			m.DBSize = info.Size()
		}
	}
	return m
}

// tableCounts 各表行数。跳过 FTS 虚表及其影子表：
// 它们的行数与正文表重复，COUNT 还要扫全表，对排查没有增量信息。
func (s *DiagService) tableCounts() map[string]int64 {
	out := map[string]int64{}
	if s.App == nil || s.App.DB == nil {
		return out
	}
	rows, err := s.App.DB.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return out
	}
	for _, r := range rows {
		name, _ := r["name"].(string)
		if name == "" || strings.Contains(name, "_fts") {
			continue
		}
		// 表名来自 sqlite_master，不是用户输入，拼进 SQL 没有注入面。
		got, cErr := s.App.DB.Query(`SELECT COUNT(*) AS n FROM "` + name + `"`)
		if cErr != nil || len(got) == 0 {
			continue
		}
		if n, ok := got[0]["n"].(int64); ok {
			out[name] = n
		}
	}
	return out
}

func (s *DiagService) moduleRows() []moduleRow {
	disabled := map[string]bool{}
	if s.App != nil && s.App.DB != nil {
		if raw, err := s.App.DB.GetSetting(services.ModuleDisabledKey); err == nil && raw != "" {
			var ids []string
			if json.Unmarshal([]byte(raw), &ids) == nil {
				for _, id := range ids {
					disabled[id] = true
				}
			}
		}
	}
	out := make([]moduleRow, 0, 8)
	for _, spec := range module.All() {
		out = append(out, moduleRow{
			ID:      string(spec.ID),
			Enabled: !disabled[string(spec.ID)],
			Network: spec.Network,
			Pages:   spec.Pages,
		})
	}
	return out
}

func (s *DiagService) pluginRows() []map[string]any {
	out := []map[string]any{}
	if s.App == nil || s.App.PluginMgr == nil {
		return out
	}
	for _, p := range s.App.PluginMgr.ListPlugins() {
		// 只带标识与状态，不带描述与作者——那些字段对定位问题没有帮助，
		// 却可能包含用户自己装的第三方内容。
		out = append(out, map[string]any{
			"id":      p.ID,
			"name":    p.Name,
			"version": p.Version,
			"status":  p.Status,
			"runtime": p.Runtime,
		})
	}
	return out
}

func (s *DiagService) hotkeyConfig() any {
	if s.App == nil {
		return map[string]any{}
	}
	if r := s.App.GetHotkeyConfig(); r != nil && r.Code == 0 {
		return r.Data
	}
	return map[string]any{}
}

// settingKeys 所有设置键 + 值长度，**不含值**。
//
// 用「有没有值、多长」就能判断「配置是不是丢了」，而完全不会泄露内容——
// 对一个可能被贴到公开 issue 的文件来说，这是最划算的粒度。
func (s *DiagService) settingKeys() map[string]int {
	out := map[string]int{}
	if s.App == nil || s.App.DB == nil {
		return out
	}
	rows, err := s.App.DB.Query(`SELECT key, LENGTH(value) AS n FROM app_state ORDER BY key`)
	if err != nil {
		return out
	}
	for _, r := range rows {
		k, _ := r["key"].(string)
		if k == "" {
			continue
		}
		if n, ok := r["n"].(int64); ok {
			out[k] = int(n)
		}
	}
	return out
}

// safeSettings 白名单：只带界面偏好，泄露也不敏感的键。
//
// 白名单而不是黑名单：这里漏一个键就等于把 API Key 贴到 issue 里，
// 而漏掉一个白名单键的代价只是「少一条排查线索」。
func (s *DiagService) safeSettings() map[string]string {
	allow := []string{
		"theme", "locale", "uiZoom", "autoStart", "windowBackdrop",
		services.ModuleDisabledKey,
	}
	out := map[string]string{}
	if s.App == nil || s.App.DB == nil {
		return out
	}
	for _, k := range allow {
		// GetSetting 而不是 GetValue：后者是前端绑定通道，非公开键会被静默拒绝，
		// 诊断包会莫名少条目；这里是后端自读，走内部通道（键敏感度由上面的
		// allow 白名单保证，与通道无关）。
		if v, err := s.App.DB.GetSetting(k); err == nil && v != "" {
			out[k] = v
		}
	}
	return out
}

// scriptRows 脚本清单：只带元信息与键名，**不带脚本正文与变量值**。
//
// 脚本正文里常写死 token，变量值更是直接就是密钥。排查「脚本没跑」不需要
// 看正文——看它存不存在、有没有开外部触发就够了。
func (s *DiagService) scriptRows() []map[string]any {
	out := []map[string]any{}
	if s.App == nil || s.App.DB == nil {
		return out
	}
	list, err := s.App.DB.ListScripts()
	if err != nil {
		return out
	}
	for _, sc := range list {
		keys := []string{}
		if envs, eErr := s.App.DB.ListScriptEnvs(sc.ID); eErr == nil {
			for _, e := range envs {
				// 只带键名：值可能是 Cookie / API Key。
				keys = append(keys, e.Key)
			}
		}
		out = append(out, map[string]any{
			"id":           sc.ID,
			"name":         sc.Name,
			"lang":         sc.Lang,
			"entry":        sc.Entry,
			"mcpAllowed":   sc.MCPAllowed,
			"httpAllowed":  sc.HTTPAllowed,
			"watchEnabled": sc.WatchEnabled,
			"lastStatus":   sc.LastStatus,
			"lastRun":      sc.LastRun,
			"failCount":    sc.FailCount,
			"envKeys":      keys,
		})
	}
	return out
}

// addLogs 最近 N 天的日志尾部。单文件截断，避免一个大日志把包撑到几十兆。
func (s *DiagService) addLogs(res *BundleResult, logDays int, addText func(string, string)) {
	dir := logDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		res.Skipped = append(res.Skipped, "logs/（日志目录不可读）")
		return
	}
	cutoff := time.Now().AddDate(0, 0, -logDays)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil || info.ModTime().Before(cutoff) {
			continue
		}
		body, tErr := tailOfFile(filepath.Join(dir, e.Name()), bundleTxtLines)
		if tErr != nil {
			res.Skipped = append(res.Skipped, "logs/"+e.Name())
			continue
		}
		addText("logs/"+e.Name(), body)
	}
}

// addCrashes 最近几条崩溃记录，整份附上（单个体积本来就小）。
func (s *DiagService) addCrashes(zw *zip.Writer, res *BundleResult) {
	dir := logger.CrashDir()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		name string
		mod  time.Time
	}
	items := make([]item, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, iErr := e.Info(); iErr == nil {
			items = append(items, item{name: e.Name(), mod: info.ModTime()})
		}
	}
	// 新的在前：最近一次崩溃几乎总是最相关的那份。
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			if items[j].mod.After(items[i].mod) {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	if len(items) > bundleMaxCrash {
		items = items[:bundleMaxCrash]
	}
	for _, it := range items {
		body, tErr := tailOfFile(filepath.Join(dir, it.name), bundleTxtLines)
		if tErr != nil {
			res.Skipped = append(res.Skipped, "crash/"+it.name)
			continue
		}
		if w, cErr := zw.Create("crash/" + it.name); cErr == nil {
			_, _ = io.WriteString(w, body)
			res.Files++
		}
	}
}

// addUpdateHelperLogs 收录就地替换更新的 helper 日志（%TEMP%/wails-update-*.log）。
//
// 为什么要在包里：更新替换的回滚由 wails 的 helper 进程执行（备份 → 交换 →
// 校验 → 启动失败自动还原旧版），整个过程只写在它自己的临时日志里，本进程的
// 日志看不到。用户报「更新后出问题」时，这份日志是唯一的现场：它记录了替换
// 是否发生、启动是否失败、有没有回滚、回滚是否成功（helper 退出码 12~20）。
// helper 用完即删自己的一份 ready 标记但日志保留，取最近 bundleMaxHelperLog
// 份（按修改时间，旧的没意义）。
func (s *DiagService) addUpdateHelperLogs(res *BundleResult, addText func(string, string)) {
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		return
	}
	type item struct {
		name string
		mod  time.Time
	}
	var items []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "wails-update-") || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		if info, iErr := e.Info(); iErr == nil {
			items = append(items, item{name: e.Name(), mod: info.ModTime()})
		}
	}
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			if items[j].mod.After(items[i].mod) {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	if len(items) > bundleMaxHelperLog {
		items = items[:bundleMaxHelperLog]
	}
	for _, it := range items {
		body, tErr := tailOfFile(filepath.Join(os.TempDir(), it.name), bundleTxtLines)
		if tErr != nil {
			res.Skipped = append(res.Skipped, "update/"+it.name)
			continue
		}
		addText("update/"+it.name, body)
	}
}

// tailOfFile 读文件尾部：先按字节截断，再按行截断。
//
// 两级都要：按行截断能保证不会把一行 JSON 从中间切断导致看不懂，
// 按字节截断则防止某个日志一行就有几兆（比如把二进制打进 stdout）。
func tailOfFile(path string, maxLines int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if st.Size() > bundleTxtBytes {
		if _, err := f.Seek(st.Size()-bundleTxtBytes, io.SeekStart); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n"), nil
}
