package editor

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"quickdock/internal/fsguard"
	"quickdock/services"
)

// 目录索引与内容搜索的规模上限。
//
// QuickOpen 要的是「整个目录的文件名」，内容搜索要的是「匹配的行」。两者都靠遍历
// 目录实现，但都不能无上限：一个带 node_modules 的目录几十万文件，一次 Ctrl+P
// 就能把前端和 Go 侧一起拖住。上限到了就截断并明确告诉界面「结果不全」——
// 这比「卡死」有用，也比悄悄少几条结果诚实。
const (
	maxIndexFiles  = 20000
	maxSearchFiles = 2000
	maxSearchHits  = 500
	maxFileHits    = 20
	maxScanBytes   = 1 << 20 // 内容搜索单文件上限：再大的文件按命中概率不值得读
	maxPreviewRune = 200
)

// editorFileIndex QuickOpen 的文件名索引。相对路径一律用 / 分隔：
// 前端做模糊匹配和展示时分隔符要统一，Windows 的 \ 会在输入里变成转义符。
type editorFileIndex struct {
	Root      string   `json:"root"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated"`
}

// EditorListFiles 递归列出目录下的文件名（不含内容），供 Ctrl+P 快速打开。
//
// 不读文件内容、不判二进制：QuickOpen 打开的是「已知存在的文件」，真打开时
// EditorRead 还会再判一次二进制与编码。在索引阶段读一遍内容等于把打开成本
// 提前到每次输入文件名的瞬间。
func (s *EditorService) EditorListFiles(root string) *services.ApiResult {
	norm, err := s.prepareRoot(root)
	if err != nil {
		return failErr(err)
	}
	out := editorFileIndex{Root: norm, Files: []string{}}
	// 这里不套 .gitignore：Ctrl+P 要的是「这个目录里有没有这个文件」，
	// 被 gitignore 的配置文件（本地 env、生成物）照样有人要打开。
	werr := walkTree(norm, false, nil, func(p string, _ fs.DirEntry) bool {
		rel, rerr := filepath.Rel(norm, p)
		if rerr != nil {
			return true
		}
		out.Files = append(out.Files, filepath.ToSlash(rel))
		if len(out.Files) >= maxIndexFiles {
			out.Truncated = true
			return false
		}
		return true
	})
	if werr != nil {
		return failErr(wrapErr(CodeReadFailed, "遍历目录失败", werr))
	}
	sort.Slice(out.Files, func(i, j int) bool {
		return strings.ToLower(out.Files[i]) < strings.ToLower(out.Files[j])
	})
	return services.Ok(out)
}

// EditorSearch 在目录内按文本搜索，返回按文件分组的命中行。
//
// 搜索在 Go 侧做有两个原因：一是只把命中的那几行送回前端，不必把整个目录的
// 内容搬进 WebView；二是遍历 + 解码在绑定方法里天然不阻塞界面。
// 正则 / 整词 / glob / .gitignore 过滤都在 search.go，这里只剩遍历与索引。

// prepareRoot 收敛「目录根」：必须是已授权、真实存在的目录。
//
// 与 EditorListDir 的区别只在语义：这两个方法吃的是「树根」，不是任意路径，
// 所以目录判定在这里统一做一次，后面 walk 就不用反复 stat。
func (s *EditorService) prepareRoot(root string) (string, error) {
	norm, err := normalizePath(root)
	if err != nil {
		return "", err
	}
	if err := s.requireGrant(norm); err != nil {
		return "", err
	}
	st, err := os.Stat(norm)
	if err != nil {
		if os.IsNotExist(err) {
			return "", newErr(CodeNotFound, "目录不存在："+root)
		}
		return "", wrapErr(CodeReadFailed, "读取目录失败", err)
	}
	if !st.IsDir() {
		return "", newErr(CodeIsDir, "不是目录："+root)
	}
	return norm, nil
}

// walkTree 遍历目录。fn 返回 false 表示提前结束整棵树。
//
// 隐藏项与 SkipDir（node_modules / .git / dist…）一律不进：树里展开一次就是
// 几万个节点，而编辑器不需要从里面打开文件。filter 为 nil 时行为与加这个参数
// 之前完全一致（filter 是搜索侧的 .gitignore / glob 偏好，不是安全边界）。
func walkTree(root string, includeHidden bool, filter *treeFilter, fn func(path string, d fs.DirEntry) bool) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// 权限不足、断链、并发删除：跳过这一条，不让一行坏条目毁掉整次遍历。
			if d != nil && d.IsDir() && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p == root {
				return nil
			}
			name := d.Name()
			if fsguard.SkipDir(name) || (!includeHidden && strings.HasPrefix(name, ".")) {
				return fs.SkipDir
			}
			if filter.skipDir(relOf(root, p)) {
				return fs.SkipDir
			}
			return nil
		}
		if !includeHidden && strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		// 设备/管道/套接字：编辑器打不开，索引里也不该出现
		if !d.Type().IsRegular() {
			return nil
		}
		if filter.skipFile(relOf(root, p)) {
			return nil
		}
		if !fn(p, d) {
			return fs.SkipAll
		}
		return nil
	})
}

// relOf 取相对根的 slash 路径，供过滤规则匹配。取不到就返回绝对路径：
// 匹配不上任何规则，等价于「不过滤」，不会把文件误剪掉。
func relOf(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(rel)
}
