package editor

import (
	"bytes"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// 编码标识。前端只做展示与透传，不做转码判定——判定必须与写回用同一份逻辑，
// 分两处实现迟早会出现「按 GBK 打开、按 UTF-8 存」。
const (
	EncUTF8    = "utf-8"
	EncUTF8BOM = "utf-8-bom"
	EncUTF16LE = "utf-16le"
	EncUTF16BE = "utf-16be"
	EncGBK     = "gbk"
)

var (
	bomUTF8    = []byte{0xEF, 0xBB, 0xBF}
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

func isKnownEncoding(enc string) bool {
	switch enc {
	case EncUTF8, EncUTF8BOM, EncUTF16LE, EncUTF16BE, EncGBK:
		return true
	}
	return false
}

// decodeText 探测编码并解码，返回文本与编码标识。
//
// 顺序不能换：BOM 最优先（它比任何启发式都可靠）；其次 UTF-8 有效性校验
// （GBK 文本极少是合法 UTF-8，反过来 UTF-8 文本几乎总能被 GBK 解成乱码，
// 先试 GBK 会把中文 UTF-8 文件全解坏）；最后才按 GBK 兜底。
func decodeText(data []byte) (string, string, error) {
	switch {
	case bytes.HasPrefix(data, bomUTF8):
		return string(data[len(bomUTF8):]), EncUTF8BOM, nil
	case bytes.HasPrefix(data, bomUTF16LE):
		return decodeUTF16(data[len(bomUTF16LE):], true)
	case bytes.HasPrefix(data, bomUTF16BE):
		return decodeUTF16(data[len(bomUTF16BE):], false)
	}
	if utf8.Valid(data) {
		return string(data), EncUTF8, nil
	}
	// 无 BOM 的 UTF-16（Windows 记事本的「Unicode」另存偶尔会掉 BOM）：
	// 特征是每隔一个字节一个 0x00。
	if le, ok := sniffUTF16NoBOM(data); ok {
		return decodeUTF16(data, le)
	}
	if out, err := simplifiedchinese.GBK.NewDecoder().Bytes(data); err == nil {
		return string(out), EncGBK, nil
	}
	return "", "", newErr(CodeBinary, "无法按文本解码")
}

func decodeUTF16(raw []byte, littleEndian bool) (string, string, error) {
	enc := EncUTF16BE
	if littleEndian {
		enc = EncUTF16LE
	}
	// 奇数字节（截断在多字节边界）直接丢最后一个字节，而不是判定成坏文件。
	if len(raw)%2 != 0 {
		raw = raw[:len(raw)-1]
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		lo, hi := raw[2*i], raw[2*i+1]
		if littleEndian {
			units[i] = uint16(lo) | uint16(hi)<<8
		} else {
			units[i] = uint16(hi) | uint16(lo)<<8
		}
	}
	return string(utf16.Decode(units)), enc, nil
}

// sniffUTF16NoBOM 用「零字节分布」判断无 BOM 的 UTF-16。
//
// 只在对 UTF-8 校验失败之后调用：合法 UTF-8 文本里也会有零星的 0x00（极少），
// 但连续交替出现才是 UTF-16 的特征。
func sniffUTF16NoBOM(data []byte) (littleEndian bool, ok bool) {
	n := len(data)
	if n < 8 {
		return false, false
	}
	if n > 512 {
		n = 512
	}
	evenZero, oddZero := 0, 0
	for i := 0; i < n; i++ {
		if data[i] != 0 {
			continue
		}
		if i%2 == 0 {
			evenZero++
		} else {
			oddZero++
		}
	}
	half := n / 2
	// 小端：低字节在前，零主要落在奇数位（ASCII 字符的高字节）。
	if oddZero > half/2 && evenZero < half/8 {
		return true, true
	}
	if evenZero > half/2 && oddZero < half/8 {
		return false, true
	}
	return false, false
}

// encodeText 按读取时的编码写回。
//
// GBK 无法表示的字符（emoji、生僻字）必须报错而不是替换成「?」：静默替换等于
// 把用户输入的字改掉，而且保存后看不出是哪一步丢的。
func encodeText(text, enc string) ([]byte, error) {
	switch enc {
	case EncUTF8, "":
		return []byte(text), nil
	case EncUTF8BOM:
		out := make([]byte, 0, len(bomUTF8)+len(text))
		out = append(out, bomUTF8...)
		return append(out, text...), nil
	case EncUTF16LE:
		return encodeUTF16(text, true), nil
	case EncUTF16BE:
		return encodeUTF16(text, false), nil
	case EncGBK:
		return simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	}
	return nil, newErr(CodeInvalidInput, "未知编码："+enc)
}

func encodeUTF16(text string, littleEndian bool) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 0, len(units)*2+2)
	if littleEndian {
		out = append(out, bomUTF16LE...)
	} else {
		out = append(out, bomUTF16BE...)
	}
	for _, u := range units {
		lo, hi := byte(u), byte(u>>8)
		if littleEndian {
			out = append(out, lo, hi)
		} else {
			out = append(out, hi, lo)
		}
	}
	return out
}

// 换行符标识。CR 单独成行（老 Mac）只在读的时候认，写回时不提供这个选项。
const (
	EOLLF   = "lf"
	EOLCRLF = "crlf"
	EOLCR   = "cr"
)

func isKnownEOL(eol string) bool {
	switch eol {
	case EOLLF, EOLCRLF, EOLCR:
		return true
	}
	return false
}

// detectEOL 取多数派，并报告是否混用。
//
// 混用时按多数派写回，但要把这件事告诉用户（状态栏一句话）：不提示的话，
// 「保存后 git 显示整个文件都改了」永远查不到原因。
func detectEOL(text string) (eol string, mixed bool) {
	var crlf, lf, cr int
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				crlf++
				i++
			} else {
				cr++
			}
		case '\n':
			lf++
		}
	}
	total := crlf + lf + cr
	if total == 0 {
		return EOLLF, false
	}
	mixed = (crlf > 0 && lf > 0) || (cr > 0 && (lf > 0 || crlf > 0))
	switch {
	case crlf >= lf && crlf >= cr:
		return EOLCRLF, mixed
	case cr > lf:
		return EOLCR, mixed
	default:
		return EOLLF, mixed
	}
}

// normalizeEOL 先把所有换行归一成 LF，再按目标展开。
//
// 必须两步：直接 ReplaceAll("\r\n", target) 会把混用文件里单独的 \r 留下来，
// 保存后文件里就多出几行「看不见的旧换行」。
func normalizeEOL(text, eol string) string {
	flat := strings.ReplaceAll(text, "\r\n", "\n")
	flat = strings.ReplaceAll(flat, "\r", "\n")
	switch eol {
	case EOLCRLF:
		return strings.ReplaceAll(flat, "\n", "\r\n")
	case EOLCR:
		return strings.ReplaceAll(flat, "\n", "\r")
	default:
		return flat
	}
}
