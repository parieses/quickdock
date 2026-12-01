package ai

// 技能导入：本地 zip / 网址下载 zip / 新建空白技能。
//
// 技能只是 skills/<名字>/SKILL.md 的一份文本说明，导入 = 把一个目录安全地放进
// skills/。与插件安装不同，这里没有签名、没有权限声明——所以校验集中在两件事：
// 别让压缩包写到技能目录之外（zip slip），别把同名技能悄悄覆盖掉。

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	envengine "quickdock/internal/env"
	"quickdock/services"
)

const (
	skillImportZipMax        = 20 << 20 // 压缩包本身
	skillImportTotalMax      = 60 << 20 // 解压后总量，挡 zip bomb
	skillImportFileMax       = 5 << 20  // 单个文件（SKILL.md 远小于此）
	skillImportFilesMax      = 300
	skillImportNameMax       = 64
	skillImportTimeout       = 45 * time.Second
	skillTemplateFrontmatter = "---\nname: %s\ndescription: 一句话说明什么时候用这个技能\nallowed-tools: \"\"\nentry: \"\" # 可选：脚本相对路径，如 scripts/run.py\n---\n\n" +
		"# %s\n\n" +
		"## 适用场景\n\n" +
		"什么情况下该挑这个技能。\n\n" +
		"## 步骤\n\n" +
		"1. 第一步\n2. 第二步\n"
)

func validSkillName(raw string) (string, error) {
	n := strings.TrimSpace(raw)
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `/\`) || strings.ContainsRune(n, 0) {
		return "", fmt.Errorf("技能名不合法：不能为空，也不能包含路径分隔符")
	}
	if len([]rune(n)) > skillImportNameMax {
		return "", fmt.Errorf("技能名过长（最多 %d 字）", skillImportNameMax)
	}
	return n, nil
}

func skillsPayload() map[string]any {
	return map[string]any{"dir": skillsRoot(), "skills": scanSkills()}
}

// cleanZipName 统一 Windows / Unix 分隔符并去掉 ./ 前缀，返回相对路径。
// 绝对路径与 .. 由调用方拒绝，这里只做归一化。
func cleanZipName(name string) string {
	s := strings.ReplaceAll(name, `\`, "/")
	s = strings.TrimPrefix(s, "./")
	return path.Clean(s)
}

// installSkillZipInto 把 zip 里的单个技能解到 root 下。root 由调用方给出，便于测试隔离。
func installSkillZipInto(root, zipPath string) (string, error) {
	info, err := os.Stat(zipPath)
	if err != nil {
		return "", fmt.Errorf("读取压缩包失败: %w", err)
	}
	if info.Size() > skillImportZipMax {
		return "", fmt.Errorf("压缩包超过 %d MB", skillImportZipMax>>20)
	}
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("不是有效的 zip: %w", err)
	}
	defer r.Close()

	// WorkBuddy 专家包没有 SKILL.md：先转成标准技能 zip，再走下面同一套校验与落盘。
	for _, f := range r.File {
		if cleanZipName(f.Name) != ".codebuddy-plugin/plugin.json" {
			continue
		}
		tmp, err := os.CreateTemp("", "qd-expert-skill-*.zip")
		if err != nil {
			return "", err
		}
		converted := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(converted)
		if _, err := convertExpertZipToSkillZip(zipPath, converted); err != nil {
			return "", err
		}
		return installSkillZipInto(root, converted)
	}

	// 只认一份 SKILL.md：多份说明包往往是把好几个技能打在一起，
	// 猜一个装进去会让用户以为全装好了。
	var skillDir string
	var skillFile *zip.File
	found := false
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		n := cleanZipName(f.Name)
		if path.Base(n) != "SKILL.md" {
			continue
		}
		d := path.Dir(n)
		if d == "." {
			d = ""
		}
		if found && d != skillDir {
			return "", fmt.Errorf("压缩包里有多个技能的 SKILL.md，请一次导入一个")
		}
		skillDir, skillFile, found = d, f, true
	}
	if !found {
		return "", fmt.Errorf("压缩包里找不到 SKILL.md")
	}
	if len(skillFile.FileHeader.Name) > skillImportFileMax {
		return "", fmt.Errorf("SKILL.md 过大")
	}
	fr, err := skillFile.Open()
	if err != nil {
		return "", err
	}
	meta, err := io.ReadAll(io.LimitReader(fr, skillImportFileMax+1))
	_ = fr.Close()
	if err != nil {
		return "", err
	}
	if len(meta) > skillImportFileMax {
		return "", fmt.Errorf("SKILL.md 过大")
	}
	dirGuess := skillDir
	if dirGuess == "" {
		dirGuess = strings.TrimSuffix(filepath.Base(zipPath), filepath.Ext(zipPath))
	}
	name, _, _ := parseSkillMeta(string(meta), dirGuess)
	name, err = validSkillName(name)
	if err != nil {
		return "", err
	}

	target := filepath.Join(root, name)
	if _, err := os.Lstat(target); err == nil {
		return "", fmt.Errorf("技能 %s 已存在，未覆盖", name)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tmp, err := os.MkdirTemp(root, ".skill-import-")
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(tmp)
		}
	}()

	prefix := ""
	if skillDir != "" {
		prefix = skillDir + "/"
	}
	total := int64(0)
	count := 0
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("压缩包内有符号链接，出于安全考虑不导入")
		}
		if count >= skillImportFilesMax {
			return "", fmt.Errorf("压缩包内文件过多（最多 %d 个）", skillImportFilesMax)
		}
		n := cleanZipName(f.Name)
		if strings.HasPrefix(n, "/") || n == ".." || strings.HasPrefix(n, "../") {
			return "", fmt.Errorf("压缩包内有非法路径: %s", f.Name)
		}
		rel := n
		if prefix != "" && !strings.HasPrefix(n, prefix) {
			if path.Dir(n) != "." {
				return "", fmt.Errorf("压缩包含不属于这个技能的目录: %s", f.Name)
			}
			// 根目录的 LICENSE / README 之类可随技能一起带上。
		} else if prefix != "" {
			rel = strings.TrimPrefix(n, prefix)
		}
		if rel == "" || rel == "." {
			continue
		}
		dst := filepath.Join(tmp, filepath.FromSlash(rel))
		relCheck, err := filepath.Rel(tmp, dst)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
			return "", fmt.Errorf("压缩包内路径越界: %s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		src, err := f.Open()
		if err != nil {
			return "", err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = src.Close()
			return "", err
		}
		written, err := io.Copy(out, io.LimitReader(src, skillImportFileMax+1))
		cerr := out.Close()
		_ = src.Close()
		if err != nil {
			return "", err
		}
		if cerr != nil {
			return "", cerr
		}
		if written > skillImportFileMax {
			return "", fmt.Errorf("压缩包内文件过大: %s", f.Name)
		}
		total += written
		if total > skillImportTotalMax {
			return "", fmt.Errorf("解压后内容超过 %d MB", skillImportTotalMax>>20)
		}
		count++
	}
	skillPath := filepath.Join(tmp, "SKILL.md")
	data, err := os.ReadFile(skillPath)
	if err != nil {
		return "", fmt.Errorf("解压后缺少 SKILL.md")
	}
	if err := os.WriteFile(skillPath, []byte(strings.ReplaceAll(string(data), "\r\n", "\n")), 0o644); err != nil {
		return "", err
	}
	// 声明了 entry 就得真有这个文件，否则 AI 拿到路径也执行不了。
	// 用与扫描时同一套校验，避免两处口径漂移。
	if entry := parseSkillEntry(string(data)); entry != "" {
		probe := aiSkill{Dir: tmp, Entry: entry}
		if skillEntryPath(probe) == "" {
			return "", fmt.Errorf("SKILL.md 声明的脚本入口 %q 不在压缩包里", entry)
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		return "", fmt.Errorf("安装技能失败: %w", err)
	}
	committed = true
	return name, nil
}

// downloadSkillZip 下载到临时文件，返回路径；调用方负责删除。
func downloadSkillZip(rawURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("请输入有效的 http(s) 网址")
	}
	f, err := os.CreateTemp("", "qd-skill-*.zip")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_ = f.Close()

	// 复用环境模块的下载器：代理穿透、重定向安全（公网→私网拦截）、
	// 4xx 不重试、zip 魔数校验都已就位，别在这里再写一份弱版。
	ctx, cancel := context.WithTimeout(context.Background(), skillImportTimeout)
	defer cancel()
	if err := envengine.Download(ctx, tmp, []string{u.String()}, nil); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("下载失败: %w", err)
	}
	info, err := os.Stat(tmp)
	if err != nil || info.Size() > skillImportZipMax {
		_ = os.Remove(tmp)
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("压缩包超过 %d MB", skillImportZipMax>>20)
	}
	return tmp, nil
}

// createSkillAt 建一份可直接编辑的空白技能模板。root 参数便于测试隔离。
func createSkillAt(root, rawName string) (string, error) {
	name, err := validSkillName(rawName)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, name)
	if _, err := os.Lstat(dir); err == nil {
		return "", fmt.Errorf("技能 %s 已存在", name)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	content := fmt.Sprintf(skillTemplateFrontmatter, name, name)
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return name, nil
}

// AIImportSkillZip 从本地 zip 导入一个技能，成功后返回完整技能清单。
func (a *AIService) AIImportSkillZip(zipPath string) *services.ApiResult {
	if strings.TrimSpace(zipPath) == "" {
		return services.FailMsg("请先选择 zip 文件")
	}
	skillInstallMu.Lock()
	_, err := installSkillZipInto(skillsRoot(), zipPath)
	skillInstallMu.Unlock()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(skillsPayload())
}

// AIImportSkillFromURL 下载 zip 并导入，成功后返回完整技能清单。
func (a *AIService) AIImportSkillFromURL(rawURL string) *services.ApiResult {
	tmp, err := downloadSkillZip(rawURL)
	if err != nil {
		return services.Fail(err)
	}
	defer os.Remove(tmp)
	skillInstallMu.Lock()
	_, err = installSkillZipInto(skillsRoot(), tmp)
	skillInstallMu.Unlock()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(skillsPayload())
}

// AICreateSkill 新建空白技能，成功后返回完整技能清单。
func (a *AIService) AICreateSkill(name string) *services.ApiResult {
	skillInstallMu.Lock()
	_, err := createSkillAt(skillsRoot(), name)
	skillInstallMu.Unlock()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(skillsPayload())
}
