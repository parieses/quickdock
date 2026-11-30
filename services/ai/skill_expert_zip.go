package ai

// 兼容 WorkBuddy 专家包 zip：.codebuddy-plugin/plugin.json + agents/*.md + avatars/*。
// 这种包没有 SKILL.md，直接按技能目录解会报「找不到 SKILL.md」。
// 这里在临时目录里把它转成标准技能 zip（name/SKILL.md + name/icon.*），
// 再走原来的安装器，安全校验只有一份。

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type expertPluginMeta struct {
	Name               string            `json:"name"`
	AgentName          string            `json:"agentName"`
	Description        string            `json:"description"`
	DisplayDescription map[string]string `json:"displayDescription"`
	Avatar             string            `json:"avatar"`
	Agents             []string          `json:"agents"`
}

func expertDescription(m expertPluginMeta) string {
	for _, s := range []string{m.DisplayDescription["zh"], m.DisplayDescription["en"], m.Description} {
		if s = strings.TrimSpace(s); s != "" {
			return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
		}
	}
	return "导入的专家技能"
}

// stripFrontMatter 去掉 agent md 的 YAML 头，正文原样留给 SKILL.md。
func stripFrontMatter(md string) string {
	s := strings.TrimLeft(md, " \t\r\n")
	if !strings.HasPrefix(s, "---") {
		return strings.TrimSpace(md)
	}
	s = s[3:]
	if i := strings.Index(s, "\n---"); i >= 0 {
		return strings.TrimSpace(s[i+4:])
	}
	return strings.TrimSpace(md)
}

func readZipEntry(f *zip.File, max int64) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("包内文件过大: %s", f.Name)
	}
	return data, nil
}

var expertAssetExt = map[string]bool{
	".md": true, ".txt": true, ".json": true, ".yaml": true, ".yml": true,
	".py": true, ".js": true, ".ts": true, ".sh": true, ".html": true, ".css": true,
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".svg": true,
}

// convertExpertZipToSkillZip 把专家包改写成标准技能 zip，返回推荐技能名。
func convertExpertZipToSkillZip(src, dst string) (string, error) {
	r, err := zip.OpenReader(src)
	if err != nil {
		return "", err
	}
	defer r.Close()
	files := map[string]*zip.File{}
	for _, f := range r.File {
		if !f.FileInfo().IsDir() {
			files[cleanZipName(f.Name)] = f
		}
	}
	metaFile := files[".codebuddy-plugin/plugin.json"]
	if metaFile == nil {
		return "", fmt.Errorf("专家包缺少 .codebuddy-plugin/plugin.json")
	}
	raw, err := readZipEntry(metaFile, 1<<20)
	if err != nil {
		return "", err
	}
	var meta expertPluginMeta
	// 实测包带 UTF-8 BOM，json.Unmarshal 不认，先剥掉。
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\ufeff")), &meta); err != nil {
		return "", fmt.Errorf("解析 plugin.json 失败: %w", err)
	}
	name, err := validSkillName(meta.Name)
	if err != nil {
		name, err = validSkillName(meta.AgentName)
		if err != nil {
			return "", err
		}
	}

	agentPath := ""
	for _, p := range meta.Agents {
		if p = cleanZipName(strings.TrimSpace(p)); strings.HasSuffix(strings.ToLower(p), ".md") && files[p] != nil {
			agentPath = p
			break
		}
	}
	if agentPath == "" {
		for p := range files {
			if strings.HasPrefix(p, "agents/") && strings.HasSuffix(strings.ToLower(p), ".md") {
				agentPath = p
				break
			}
		}
	}
	if agentPath == "" {
		return "", fmt.Errorf("专家包里找不到 agents/*.md")
	}
	agentData, err := readZipEntry(files[agentPath], skillImportFileMax)
	if err != nil {
		return "", err
	}
	skillMD := fmt.Sprintf("---\nname: %s\ndescription: %s\nallowed-tools: \"\"\n---\n\n%s\n",
		name, expertDescription(meta), stripFrontMatter(string(agentData)))

	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(out)
	write := func(p string, data []byte) error {
		w, err := zw.Create(p)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	if err := write(name+"/SKILL.md", []byte(skillMD)); err != nil {
		_ = zw.Close()
		_ = out.Close()
		return "", err
	}
	// 头像转成 icon.*，技能卡片就能直接显示。
	if avatar := cleanZipName(meta.Avatar); avatar != "" && files[avatar] != nil {
		ext := strings.ToLower(filepath.Ext(avatar))
		if expertAssetExt[ext] && (ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".svg") {
			if data, err := readZipEntry(files[avatar], skillIconMaxBytes); err == nil {
				_ = write(name+"/icon"+ext, data)
			}
		}
	}
	// 其它资源照搬（references/、scripts/ 等），只收常见文本与图片后缀。
	for p, f := range files {
		if strings.HasPrefix(p, ".codebuddy-plugin/") || strings.HasPrefix(p, "agents/") || strings.HasPrefix(p, "avatars/") {
			continue
		}
		if !expertAssetExt[strings.ToLower(filepath.Ext(p))] {
			continue
		}
		data, err := readZipEntry(f, skillImportFileMax)
		if err != nil {
			continue
		}
		_ = write(name+"/"+p, data)
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return "", err
	}
	return name, out.Close()
}
