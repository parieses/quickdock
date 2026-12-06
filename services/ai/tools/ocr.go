package aitools

// ocr_image：让内置 AI 直接识别本地图片里的文字，走 internal/ocr 的双引擎，
// 不依赖 ocr-tool 插件（插件删除后这个工具依然可用）。
import (
	"context"

	"quickdock/internal/fsguard"
	mcpsrv "quickdock/internal/mcp"
	"quickdock/internal/ocr"
)

func registerOCR(d Deps) {
	r := registrar{d: d, domain: mcpsrv.CategoryCode}

	r.addCtx(func(ctx context.Context, d Deps, args map[string]any) (any, error) {
		path, err := fsguard.ResolveReadScopedExtra(d.db(), mcpsrv.PathArg(args, "path"),
			mcpsrv.Scope(args), mcpsrv.Allowed(args), false)
		if err != nil {
			return nil, err
		}
		res, err := ocr.Default.Recognize(ctx, path)
		if err != nil {
			return nil, err
		}
		return res, nil
	}, mcpsrv.LevelRead, "ocr_image",
		"识别本地图片里的文字（OCR）。使用环境管理 → OCR 面板里当前选中的引擎："+
			"系统原生（Windows，免下载）或 PaddleOCR ONNX（离线，中英文更准）。"+
			"返回 text（纯文本）、lines（每行文本 + 坐标框 + 置信度）、lineCount、engine。"+
			"图片路径必须在允许读取的目录内；模型未就绪、语言包缺失或路径越界都会明确报错，"+
			"此时如实告诉用户去环境管理页准备，不要凭空编造识别结果。",
		[]string{"path"},
		map[string]any{
			"path": mcpsrv.Str("本地图片路径，如 D:/pic/a.png（png/jpg/bmp/gif）"),
		})
}
