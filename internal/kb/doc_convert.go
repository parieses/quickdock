package kb

// 老版 Word 文档（.doc / .wps）的解析：自己不写 OLE2 二进制解析器——
// 那是一整本书的工作量，而且 Word/WPS 的兼容怪癖只有厂商自己处理得动。
// 正确姿势是「用本机已装的本地工具转换」：机器上有 Word 或 WPS（国内
// 几乎必装其一），借它的 COM/命令行把文档另存为 .docx，再走现成的
// parseDocx。转换是用户机器上的本地操作，文档不出本机。
//
// 没有装任何可用工具时返回 errNoWordEngine，上层把「请另存为 docx」的
// 原提示带上原因一起说清楚，而不是一句「不支持」让人摸不着头脑。

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// errNoWordEngine 本机找不到能转换老 Word 的工具（Word / WPS / LibreOffice 都没有）。
var errNoWordEngine = errors.New("本机没有可用的 Word / WPS / LibreOffice")

// parseLegacyWord 把 .doc/.wps 转成 docx 后解析。
// 转换产物放在临时目录，解析完连目录一起删。
func parseLegacyWord(path, ext string) (*Document, error) {
	docx, err := convertLegacyWord(path)
	if err != nil {
		hint := modernExt(ext)
		if errors.Is(err, errNoWordEngine) {
			return nil, fmt.Errorf("%w: %s 老格式需要安装 Word / WPS 才能自动转换，请另存为 %s 后重试",
				ErrUnsupported, ext, hint)
		}
		return nil, fmt.Errorf("%w: %s 本地转换失败（%v），请用 Office 打开另存为 %s 后重试",
			ErrUnsupported, ext, err, hint)
	}
	defer os.RemoveAll(filepath.Dir(docx))
	return parseDocx(docx)
}
