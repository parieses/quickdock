package aitools

// doc_write：按统一文档描述生成 Office / PDF / 脑图文件。
//
// 为什么一个工具而不是五个：模型只需学一套 DSL（title + blocks / sheets /
// slides / mind），格式由 path 后缀决定。docgen 是叶子包，本文件只做三件事：
// 路径校验（fsguard）、写前快照（可回滚）、调用生成器。
//
// 与 file_write 的分工：file_write 写文本且上限 2MB；xlsx/docx/pptx/pdf/xmind
// 本质是二进制/zip 容器，必须由库生成，不能把 base64 当文本交给 file_write。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"quickdock/internal/docgen"
	"quickdock/internal/fsguard"
	"quickdock/internal/logger"
	mcpsrv "quickdock/internal/mcp"
)

const docWriteMaxDescRunes = 60000

func registerDoc(d Deps) {
	r := registrar{d, mcpsrv.CategoryCode}
	r.addCtx(docWrite, mcpsrv.LevelWrite, "doc_write",
		"生成 Office / PDF / 脑图文件的唯一入口。输出格式由 path 后缀决定："+
			".xlsx（表格）/ .docx（Word）/ .pptx（演示）/ .pdf / .xmind（脑图）。"+
			"要产出这几类文件时必须用本工具，禁止用 run_command 跑 python-docx / openpyxl / "+
			"reportlab / pandoc 之类的脚本拼装——本机未必装了那些依赖，且脚本生成的文件没有"+
			"写前快照与统一主题。长文（几千字的小说/报告）也直接把整段内容放进 blocks 的 p 段落，"+
			"不要因为「内容长」就绕去写脚本。"+
			"描述是 JSON：{\""+
			"title\":\"标题\",\"subject\":\"主题\",\"author\":\"作者\","+
			"\"blocks\":[{\"type\":\"h1|h2|h3|p|ul|ol|table|quote|code|pagebreak\",\"text\":\"段落文本\",\"items\":[\"列表项\"],\"header\":[\"表头\"],\"rows\":[[\"单元格\"]]}],"+
			"\"sheets\":[{\"name\":\"表名\",\"header\":[\"列\"],\"rows\":[[\"值\"]],\"widths\":[12],\"freeze\":true}],"+
			"\"slides\":[{\"title\":\"页标题\",\"bullets\":[\"要点\"]}],"+
			"\"mind\":{\"id\":\"节点id\",\"title\":\"中心主题\",\"children\":[{\"title\":\"分支\"}]},"+
			"\"font_path\":\"/path/to/font.ttf\","+
			"\"theme\":{\"primary\":\"#RRGGBB\",\"accent\":\"#RRGGBB\",\"font\":\"微软雅黑\"},"+
			"\"charts\":[{\"type\":\"column|bar|line|pie\",\"title\":\"图表标题\",\"sheet\":\"表名\",\"category_col\":0,\"value_cols\":[1],\"anchor\":\"H2\"}]}"+
			"。blocks 用于 docx/pdf，sheets 用于 xlsx（优先），slides 用于 pptx，mind 用于 xmind；"+
			"theme 对 xlsx/docx/pptx/pdf 生效（表头/标题/小标题配色与字体），charts 只对 xlsx 生效；"+
			"编辑已有 xmind：先 doc_read 拿到带 id 的 mind JSON，改完传 overwrite=true 写回；"+
			"pdf 中文会自动探测系统字体，找不到时传 font_path。"+
			"只允许写当前工作目录内；文件已存在默认拒绝，要覆盖传 overwrite=true。"+
			"生成后返回 path，可直接引用或打开。",
		[]string{"path", "content"},
		map[string]any{
			"path":      mcpsrv.Str("输出文件路径（含后缀），绝对路径或相对工作目录"),
			"content":   mcpsrv.Str("文档描述的 JSON 字符串，字段见工具说明"),
			"overwrite": mcpsrv.Bool("目标已存在时是否覆盖，默认 false"),
		},
		withGrantKey(fileDirGrantKey),
		withArgBrief(func(args map[string]any) string {
			p := mcpsrv.PathArg(args, "path")
			if p == "" {
				return ""
			}
			return fmt.Sprintf("%s（%s）", p, strings.ToLower(filepath.Ext(p)))
		}),
	)
}

func registerDocRead(d Deps) {
	r := registrar{d, mcpsrv.CategoryCode}
	r.addCtx(docRead, mcpsrv.LevelRead, "doc_read",
		"读取已有 xmind 脑图，返回统一文档描述（JSON 字符串），用于「读 → 改 → doc_write 写回」。\n"+
			"返回内容里的 mind 树带原始节点 id，改完标题/结构后把整份 JSON 原样作为 doc_write 的 content，"+
			"并传 overwrite=true 写回；不改的节点保留 id 即可。多画布脑图不支持，会明确报错。"+
			"只允许读当前工作目录内的文件。",
		[]string{"path"},
		map[string]any{
			"path": mcpsrv.Str("已有 .xmind 文件的路径，绝对路径或相对工作目录"),
		},
	)
}

func docRead(ctx context.Context, d Deps, args map[string]any) (any, error) {
	path, err := fsguard.ResolveRead(d.db(), mcpsrv.PathArg(args, "path"), mcpsrv.Cwd(args), true)
	if err != nil {
		return nil, err
	}
	doc, err := docgen.Read(path)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	logger.I("[mcp] doc_read %s", path)
	return map[string]any{
		"path":    path,
		"content": string(b),
		"tip":     "把 content 作为 doc_write 的 content 参数，改完节点后传 overwrite=true 写回；保留原节点 id",
	}, nil
}

func docWrite(ctx context.Context, d Deps, args map[string]any) (any, error) {
	path, err := fsguard.ResolveWriteExtra(d.db(), mcpsrv.PathArg(args, "path"), mcpsrv.Cwd(args), mcpsrv.Allowed(args)...)
	if err != nil {
		return nil, err
	}
	if !docgen.IsSupported(path) {
		return nil, fmt.Errorf("%w: %s（支持 %s）", docgen.ErrUnsupported,
			filepath.Ext(path), strings.Join(docgen.SupportedExt(), "/"))
	}
	raw, ok := args["content"]
	if !ok {
		return nil, errors.New("缺少参数 content（文档描述的 JSON 字符串）")
	}
	desc, _ := raw.(string)
	if len([]rune(desc)) > docWriteMaxDescRunes {
		return nil, fmt.Errorf("文档描述有 %d 字，超过 %d 字上限", len([]rune(desc)), docWriteMaxDescRunes)
	}
	doc, err := docgen.Parse([]byte(desc))
	if err != nil {
		return nil, err
	}

	existed := false
	if fi, serr := os.Stat(path); serr == nil {
		if fi.IsDir() {
			return nil, fmt.Errorf("%s 是目录，不是文件", path)
		}
		existed = true
		if !mcpsrv.ArgBool(args, "overwrite") {
			return nil, fmt.Errorf("%s 已存在（%d 字节），本次未覆盖；确实要重新生成请传 overwrite=true", path, fi.Size())
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("创建目录失败: %w", err)
	}
	if err := snapshotBeforeWrite(ctx, "doc_write", path); err != nil {
		return nil, err
	}

	size, err := docgen.Generate(doc, path)
	if err != nil {
		// PDF 中文字体缺失是常见情况，给可操作提示。
		if errors.Is(err, docgen.ErrNoCJKFont) {
			return nil, fmt.Errorf("%v", err)
		}
		return nil, fmt.Errorf("生成 %s 失败: %w", filepath.Ext(path), err)
	}

	verb := "新建"
	if existed {
		verb = "覆盖"
	}
	logger.I("[mcp] doc_write %s %s %d 字节", path, verb, size)
	res := map[string]any{
		"path":    path,
		"format":  strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."),
		"created": !existed,
		"bytes":   size,
		"tip":     "文件已生成。xlsx/docx/pptx/pdf/xmind 是二进制格式，请用系统程序打开；要改内容请重新生成本文件并传 overwrite=true",
	}
	attachHooks(res, d, mcpsrv.Cwd(args), "afterEdit", map[string]string{"file": path})
	return res, nil
}
