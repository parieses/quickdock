//go:build !windows

package kb

// 非 Windows：老 Word 转换走 LibreOffice 的无头模式（soffice 探测到就用）。
// 没装则返回 errNoWordEngine，上层如实告知。

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// convertLegacyWord 把 path（.doc/.wps）转成 .docx，返回 docx 路径。
func convertLegacyWord(path string) (string, error) {
	var bin string
	for _, name := range []string{"soffice", "libreoffice"} {
		if p, err := exec.LookPath(name); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return "", errNoWordEngine
	}

	dir, err := os.MkdirTemp("", "quickdock-docconv-")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// soffice --convert-to docx 输出名 = 源文件名换后缀，固定 --outdir 收敛。
	cmd := exec.CommandContext(ctx, bin, "--headless", "--convert-to", "docx", "--outdir", dir, path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		os.RemoveAll(dir)
		return "", fmt.Errorf("%s", strings.TrimSpace(stderr.String()))
	}
	dst := filepath.Join(dir, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))+".docx")
	if _, err := os.Stat(dst); err != nil {
		os.RemoveAll(dir)
		return "", fmt.Errorf("转换产物未生成")
	}
	return dst, nil
}
