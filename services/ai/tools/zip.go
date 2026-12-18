package aitools

// zip_pack：把工作目录里的文件/目录打成 zip。
//
// 为什么要有这个工具：此前让 AI「打包」只能 file_write 写一个脚本，再
// run_command 执行。脚本本身不进写前快照，Windows 上还要猜 PowerShell /
// Python 在不在，路径与编码也全靠模型现编。zip 容器用标准库直接写，
// 和 doc_write 属于同一类「二进制产物必须由库生成」的能力。
//
// 只做打包不做解压：解压的 zip slip / 压缩炸弹是另一套边界问题，
// 放进 AI 工具前需要先有完整的落地策略（现有安装器各自实现，不通用）。

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"quickdock/internal/fsguard"
	"quickdock/internal/logger"
	mcpsrv "quickdock/internal/mcp"
)

const (
	// zipMaxFiles / zipMaxTotalBytes 是兜底线，不是业务限制：
	// 打一个项目包通常几十到几千个文件；超出的多半是模型把 node_modules
	// 或整个盘符当 sources 了，与其让它跑满 5 分钟工具超时，不如早失败。
	zipMaxFiles      = 20000
	zipMaxTotalBytes = int64(2 << 30) // 2 GiB 未压缩总量
	// zipPreviewEntries 结果里回给模型的文件名数量。只看有没有漏文件，
	// 完整清单用户可以自己解压看，塞进上下文纯属浪费。
	zipPreviewEntries = 20
)

func registerZip(d Deps) {
	r := registrar{d: d, domain: mcpsrv.CategoryCode}
	r.addCtx(zipPack, mcpsrv.LevelWrite, "zip_pack",
		"把工作目录里的文件/目录打成 zip 压缩包。要生成 zip 一律用本工具，"+
			"不要写 Python zipfile / PowerShell Compress-Archive 脚本再执行——脚本依赖、路径编码与写前快照都不可控。"+
			"sources 是待打包的文件或目录路径数组（相对工作目录，或工作目录内的绝对路径）；目录会连同目录名一起放进包。"+
			"output 是 .zip 输出路径；已存在时须传 overwrite=true。"+
			"exclude 可给文件名通配（如 *.log）或相对路径前缀（如 node_modules、dist/**），默认不排除任何普通文件。"+
			"默认跳过 .env / *.pem 等凭据文件，确实要连它们一起打包才传 include_secrets=true。"+
			"符号链接一律跳过。只允许在工作目录内读写，输出用临时文件写完后原子替换。",
		[]string{"sources", "output"},
		map[string]any{
			"sources":         mcpsrv.StrArr("待打包的文件或目录路径数组；至少一项"),
			"output":          mcpsrv.Str("输出 .zip 路径，绝对路径或相对工作目录"),
			"exclude":         mcpsrv.StrArr("可选。要跳过的文件名通配或相对路径前缀，如 [\"*.log\",\"node_modules\",\"dist/**\"]"),
			"overwrite":       mcpsrv.Bool("目标已存在时是否覆盖，默认 false"),
			"include_secrets": mcpsrv.Bool("是否把 .env / *.pem 等凭据文件也打进包，默认 false"),
		},
		withGrantKey(zipOutputGrantKey),
		withRiskNote(func(args map[string]any) string {
			return "会在工作目录内生成或覆盖一个 zip 文件；默认跳过凭据文件与符号链接。" +
				"overwrite=true 会替换已有压缩包（写前快照仍会记录）"
		}),
		withArgBrief(func(args map[string]any) string {
			out := mcpsrv.PathArg(args, "output")
			n := len(zipStringList(args["sources"]))
			if out == "" {
				return ""
			}
			return fmt.Sprintf("%s（%d 项）", out, n)
		}),
	)
}

// zipOutputGrantKey 审批「以后都允许」的粒度：输出文件所在目录。
// 与 fileDirGrantKey 同一层抽象，但参数名是 output 而不是 path。
func zipOutputGrantKey(args map[string]any) (string, bool) {
	p := mcpsrv.PathArg(args, "output")
	if p == "" {
		return "", false
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return "path:" + filepath.Dir(filepath.Clean(p)), true
}

// zipEntry 一个待写入 zip 的文件（目录条目不单独写，由路径隐含）。
type zipEntry struct {
	abs     string
	name    string // zip 内的斜杠路径
	size    int64
	mode    os.FileMode
	modTime time.Time
}

// zipSkipCounts 被有意跳过的东西。回给模型，避免它以为漏打包了。
type zipSkipCounts struct {
	Secrets  int `json:"secrets"`
	Excluded int `json:"excluded"`
	Links    int `json:"symlinks"`
	Special  int `json:"special"`
	Output   int `json:"output"`
}

type zipCollectResult struct {
	entries []zipEntry
	bytes   int64
	skipped zipSkipCounts
}

func zipPack(ctx context.Context, d Deps, args map[string]any) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cwd := mcpsrv.Cwd(args)
	scope := mcpsrv.Scope(args)
	if scope == "" {
		scope = cwd
	}
	sources := zipStringList(args["sources"])
	if len(sources) == 0 {
		return nil, errors.New("缺少参数 sources：至少给一个要打包的文件或目录")
	}
	outputRaw := strings.TrimSpace(mcpsrv.Arg(args, "output"))
	if outputRaw == "" {
		return nil, errors.New("缺少参数 output（输出的 .zip 路径）")
	}
	if !strings.EqualFold(filepath.Ext(outputRaw), ".zip") {
		return nil, fmt.Errorf("输出文件必须是 .zip 后缀，收到 %q", filepath.Ext(outputRaw))
	}
	output, err := fsguard.ResolveWriteExtra(d.db(), mcpsrv.PathArg(args, "output"), cwd, mcpsrv.Allowed(args)...)
	if err != nil {
		return nil, err
	}
	if err := guardWritableFile(output); err != nil {
		return nil, err
	}

	existed := false
	if fi, serr := os.Stat(output); serr == nil {
		if fi.IsDir() {
			return nil, fmt.Errorf("%s 是目录，不是压缩包文件", output)
		}
		existed = true
		if !mcpsrv.ArgBool(args, "overwrite") {
			return nil, fmt.Errorf("%s 已存在（%d 字节），本次未覆盖。确实要重新打包请传 overwrite=true", output, fi.Size())
		}
	} else if !os.IsNotExist(serr) {
		return nil, fmt.Errorf("无法检查输出文件 %s：%v", output, serr)
	}

	collected, err := zipCollect(ctx, d, sources, output, scope,
		zipStringList(args["exclude"]), mcpsrv.ArgBool(args, "include_secrets"))
	if err != nil {
		return nil, err
	}
	if len(collected.entries) == 0 {
		return nil, fmt.Errorf("没有可打包的文件：%d 个来源全部被跳过（凭据 %d、排除 %d、链接 %d、特殊文件 %d、输出文件 %d）",
			len(sources), collected.skipped.Secrets, collected.skipped.Excluded,
			collected.skipped.Links, collected.skipped.Special, collected.skipped.Output)
	}

	// 快照要在真正写盘之前；新建文件也记，否则回滚时会留下一个「回滚了却多出 zip」的状态。
	if err := snapshotBeforeWrite(ctx, "zip_pack", output); err != nil {
		return nil, err
	}
	outDir := filepath.Dir(output)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建输出目录 %s 失败：%v", outDir, err)
	}
	tmp, err := os.CreateTemp(outDir, ".qd-zip-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时压缩包失败：%v", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	zw := zip.NewWriter(tmp)

	for _, e := range collected.entries {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			cleanup()
			return nil, err
		}
		in, oerr := os.Open(e.abs)
		if oerr != nil {
			_ = zw.Close()
			cleanup()
			return nil, fmt.Errorf("读取 %s 失败：%v", e.abs, oerr)
		}
		hdr := &zip.FileHeader{
			Name:     e.name,
			Method:   zip.Deflate,
			Modified: e.modTime,
		}
		hdr.SetMode(e.mode)
		w, cerr := zw.CreateHeader(hdr)
		if cerr == nil {
			_, cerr = io.Copy(w, in)
		}
		_ = in.Close()
		if cerr != nil {
			_ = zw.Close()
			cleanup()
			return nil, fmt.Errorf("压缩 %s 失败：%v", e.name, cerr)
		}
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return nil, fmt.Errorf("结束压缩包写入失败：%v", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, fmt.Errorf("关闭压缩包失败：%v", err)
	}

	if err := zipInstall(tmpName, output, existed); err != nil {
		_ = os.Remove(tmpName)
		return nil, err
	}
	fi, serr := os.Stat(output)
	if serr != nil {
		return nil, fmt.Errorf("压缩包已写入但无法读取大小：%v", serr)
	}
	preview := make([]string, 0, zipPreviewEntries)
	for i, e := range collected.entries {
		if i >= zipPreviewEntries {
			break
		}
		preview = append(preview, e.name)
	}
	res := map[string]any{
		"path":           output,
		"files":          len(collected.entries),
		"bytes":          collected.bytes,
		"zipBytes":       fi.Size(),
		"sources":        len(sources),
		"skipped":        collected.skipped,
		"entriesPreview": preview,
		"includeSecrets": mcpsrv.ArgBool(args, "include_secrets"),
	}
	if len(collected.entries) > len(preview) {
		res["entriesTruncated"] = len(collected.entries) - len(preview)
	}
	logger.I("[mcp] zip_pack %s %d 文件 %.1f MiB → %.1f MiB", output,
		len(collected.entries), float64(collected.bytes)/(1<<20), float64(fi.Size())/(1<<20))
	attachHooks(res, d, cwd, "afterEdit", map[string]string{"file": output})
	return res, nil
}

// zipInstall 把临时包搬到目标位置。
//
// 覆盖时先把旧包挪到备份名：MoveFile/rename 失败后还能把原文件放回去。
// 直接删目标再改名的话，改名失败（目标被占用、跨盘等）用户就损失了旧包。
func zipInstall(tmp, output string, existed bool) error {
	if !existed {
		return os.Rename(tmp, output)
	}
	backup := fmt.Sprintf("%s.qd-zip-backup-%d", output, time.Now().UnixNano())
	if err := os.Rename(output, backup); err != nil {
		return fmt.Errorf("备份已有压缩包失败：%v", err)
	}
	if err := os.Rename(tmp, output); err != nil {
		_ = os.Rename(backup, output)
		return fmt.Errorf("替换已有压缩包失败（旧包已恢复）：%v", err)
	}
	_ = os.Remove(backup)
	return nil
}

// zipCollect 校验来源、遍历目录、生成 zip 条目名。
func zipCollect(ctx context.Context, d Deps, sources []string, output, scope string, excludes []string, includeSecrets bool) (zipCollectResult, error) {
	var res zipCollectResult
	seen := map[string]bool{}
	for _, raw := range sources {
		abs, err := zipResolveSource(d, raw, scope)
		if err != nil {
			return res, err
		}
		info, err := os.Lstat(abs)
		if err != nil {
			return res, fmt.Errorf("无法访问来源 %s：%v", raw, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			res.skipped.Links++
			continue
		}
		if info.IsDir() {
			base := filepath.Base(abs)
			err = filepath.WalkDir(abs, func(p string, de os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				rel, rerr := filepath.Rel(abs, p)
				if rerr != nil {
					return rerr
				}
				name := base
				if rel != "." {
					name = path.Join(base, filepath.ToSlash(rel))
				}
				if de.IsDir() {
					if zipExcluded(excludes, name) {
						res.skipped.Excluded++
						return filepath.SkipDir
					}
					return nil
				}
				// 符号链接在 WalkDir 里是「不跟随的条目」，但 os.Open 会跟随，
				// 直接打进去等于把工作目录外的文件偷渡进包。
				if de.Type()&os.ModeSymlink != 0 {
					res.skipped.Links++
					return nil
				}
				if !de.Type().IsRegular() {
					res.skipped.Special++
					return nil
				}
				if zipShouldSkip(p, name, output, excludes, includeSecrets, &res.skipped) {
					return nil
				}
				fi, ierr := de.Info()
				if ierr != nil {
					return ierr
				}
				return zipAdd(&res, seen, p, name, fi)
			})
			if err != nil {
				return res, fmt.Errorf("遍历 %s 失败：%v", abs, err)
			}
			continue
		}
		name := filepath.Base(abs)
		if !info.Mode().IsRegular() {
			res.skipped.Special++
			continue
		}
		if zipShouldSkip(abs, name, output, excludes, includeSecrets, &res.skipped) {
			continue
		}
		if err := zipAdd(&res, seen, abs, name, info); err != nil {
			return res, err
		}
	}
	return res, nil
}

func zipResolveSource(d Deps, raw, scope string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("sources 里有一项是空路径")
	}
	if strings.TrimSpace(scope) == "" {
		return fsguard.ResolveRead(d.db(), raw, "", false)
	}
	return fsguard.ResolveReadScoped(d.db(), raw, scope, false)
}

// zipShouldSkip 判定一个文件是否不进包，并累加对应计数。
func zipShouldSkip(abs, name, output string, excludes []string, includeSecrets bool, skipped *zipSkipCounts) bool {
	if zipSamePath(abs, output) {
		skipped.Output++
		return true
	}
	if !includeSecrets && fsguard.SecretFile(abs) {
		skipped.Secrets++
		return true
	}
	if zipExcluded(excludes, name) {
		skipped.Excluded++
		return true
	}
	return false
}

func zipAdd(res *zipCollectResult, seen map[string]bool, abs, name string, info os.FileInfo) error {
	if !zipSafeName(name) {
		return fmt.Errorf("条目名 %q 不安全，已跳过打包", name)
	}
	if seen[name] {
		return fmt.Errorf("两个来源在压缩包里重名：%s。请给来源换个目录名，或分批打包", name)
	}
	if res.bytes+info.Size() > zipMaxTotalBytes {
		return fmt.Errorf("打包内容超过 %d MiB 上限，请缩小 sources 或用 exclude 排除大目录", zipMaxTotalBytes>>20)
	}
	if len(res.entries) >= zipMaxFiles {
		return fmt.Errorf("文件数超过 %d 个上限，请缩小 sources 或用 exclude 排除大目录", zipMaxFiles)
	}
	seen[name] = true
	res.entries = append(res.entries, zipEntry{
		abs: abs, name: name, size: info.Size(), mode: info.Mode(), modTime: info.ModTime(),
	})
	res.bytes += info.Size()
	return nil
}

// zipSafeName 确认条目名不会在解压端越出目标目录。
// 用自己的工具生成时按理不会出现，但来源路径经过模型之手，做一次收口。
func zipSafeName(name string) bool {
	if name == "" || path.IsAbs(name) || strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// zipExcluded 判断条目是否被 exclude 命中。
//
// 规则刻意只支持两种形态，避免模型写出自己都解释不清的正则：
//   - 不含斜杠：匹配任意一层文件或目录名（*.log / node_modules）
//   - 含斜杠：匹配完整相对路径，或作为目录前缀（dist/** / .cache/data）
func zipExcluded(patterns []string, name string) bool {
	name = strings.TrimPrefix(filepath.ToSlash(name), "./")
	for _, raw := range patterns {
		p := strings.TrimPrefix(strings.TrimSpace(filepath.ToSlash(raw)), "./")
		if p == "" {
			continue
		}
		if strings.HasSuffix(p, "/**") {
			base := strings.TrimSuffix(p, "/**")
			if base == "" {
				continue
			}
			if strings.Contains(base, "/") {
				if name == base || strings.HasPrefix(name, base+"/") {
					return true
				}
				continue
			}
			// dist/** 按目录名匹配：来源自带一层根目录时，条目名是 src/dist/...，
			// 只按完整前缀比会漏掉整个 dist。
			for _, seg := range strings.Split(name, "/") {
				if seg == base {
					return true
				}
			}
			continue
		}

		if strings.Contains(p, "/") {
			if hit, _ := path.Match(p, name); hit {
				return true
			}
			if strings.HasPrefix(name, strings.TrimSuffix(p, "/")+"/") {
				return true
			}
			continue
		}
		for _, seg := range strings.Split(name, "/") {
			if hit, _ := path.Match(p, seg); hit {
				return true
			}
		}
	}
	return false
}

func zipSamePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// zipStringList 容忍模型把数组写成单字符串；其余类型按空处理，让调用方报「缺少参数」。
func zipStringList(raw any) []string {
	var out []string
	switch v := raw.(type) {
	case []string:
		out = append(out, v...)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	case string:
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	res := make([]string, 0, len(out))
	for _, s := range out {
		if s = strings.TrimSpace(s); s != "" {
			res = append(res, s)
		}
	}
	sort.Strings(res)
	return res
}
