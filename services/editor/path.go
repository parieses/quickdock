package editor

import (
	"path/filepath"
	"runtime"
	"strings"

	"quickdock/internal/fsguard"
)

// normalizePath 把用户/界面传进来的路径收敛成「与授权列表同一口径」的绝对路径。
//
// 三步都必须做，缺一步就会出现「同一文件两条授权」：
//  1. filepath.Abs：相对路径在编辑器里没有意义（进程 cwd 不是用户的目录）；
//  2. ResolveExisting：软链与 Windows 8.3 短名先解引用，否则 /a/link 与 /a/real
//     会各自授权一次，而它们其实是同一个文件；
//  3. Clean：去掉 ./ 与多余的斜杠。
//
// 不要求路径存在（另存为要能指向还不存在的文件），存在性由调用方各自校验。
func normalizePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", newErr(CodeInvalidInput, "路径不能为空")
	}
	if strings.ContainsRune(p, '\x00') {
		return "", newErr(CodeInvalidInput, "路径包含非法字符")
	}
	if !filepath.IsAbs(p) {
		return "", newErr(CodeInvalidInput, "只接受绝对路径："+p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", wrapErr(CodeInvalidInput, "路径无效", err)
	}
	return filepath.Clean(fsguard.ResolveExisting(abs)), nil
}

// pathKey 用于授权比较：Windows 上路径不区分大小写，Linux/macOS 上区分。
//
// 只在比较时折叠，不改变存储值——授权列表里保留用户看到的原始大小写，
// 设置页展示才不会是全小写。
func pathKey(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return pathKey(filepath.Clean(a)) == pathKey(filepath.Clean(b))
}

// coveredByGrant 判断 target 是否落在某个授权项之下。
//
// 用 fsguard.IsWithin 而不是 strings.HasPrefix：前缀会把 /work/bc 算成 /work/b 的
// 子路径，那是「授权一个目录等于授权一批无关目录」。
func coveredByGrant(grants []string, target string) bool {
	for _, g := range grants {
		if g == "" {
			continue
		}
		if samePath(g, target) {
			return true
		}
		if fsguard.IsWithin(target, g) {
			return true
		}
	}
	return false
}
