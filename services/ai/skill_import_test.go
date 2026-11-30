package ai

import (
	"archive/zip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeSkillZip(t *testing.T, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "skill.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

const testSkillMD = "---\nname: demo\ndescription: 测试技能\n---\n\n# demo\n"

func TestInstallSkillZipInto(t *testing.T) {
	root := t.TempDir()
	z := makeSkillZip(t, map[string]string{
		"demo/SKILL.md": testSkillMD,
		"demo/ref.txt":  "参考内容",
	})
	name, err := installSkillZipInto(root, z)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if name != "demo" {
		t.Errorf("技能名应取 front-matter，实际 %q", name)
	}
	for _, p := range []string{"demo/SKILL.md", "demo/ref.txt"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("缺少 %s: %v", p, err)
		}
	}
	other := makeSkillZip(t, map[string]string{
		"demo/SKILL.md": testSkillMD,
		"other/readme":  "不属于这个技能",
	})
	if _, err := installSkillZipInto(t.TempDir(), other); err == nil {
		t.Error("夹带其它技能目录的 zip 应拒绝")
	}
	if _, err := installSkillZipInto(root, z); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Errorf("重复导入应拒绝，实际 %v", err)
	}
}

func TestInstallSkillZipRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	z := makeSkillZip(t, map[string]string{
		"demo/SKILL.md": testSkillMD,
		"../evil.md":    "越界",
	})
	if _, err := installSkillZipInto(root, z); err == nil {
		t.Fatal("zip slip 应被拒绝")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil.md")); !os.IsNotExist(err) {
		t.Errorf("不应在技能目录外写文件")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("失败后不应留下半成品目录: %v", entries)
	}
}

func TestInstallSkillZipRequiresSkillFile(t *testing.T) {
	root := t.TempDir()
	z := makeSkillZip(t, map[string]string{"demo/readme.md": "没有 SKILL.md"})
	if _, err := installSkillZipInto(root, z); err == nil || !strings.Contains(err.Error(), "SKILL.md") {
		t.Errorf("缺 SKILL.md 应报错，实际 %v", err)
	}
}

func TestCreateSkillAt(t *testing.T) {
	root := t.TempDir()
	name, err := createSkillAt(root, "  my-skill  ")
	if err != nil || name != "my-skill" {
		t.Fatalf("新建失败: %q / %v", name, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "my-skill", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	gotName, _, _ := parseSkillMeta(string(data), "my-skill")
	if gotName != "my-skill" {
		t.Errorf("模板 front-matter 名字不对: %q", gotName)
	}
	if _, err := createSkillAt(root, "my-skill"); err == nil {
		t.Error("同名技能应拒绝覆盖")
	}
	if _, err := createSkillAt(root, "../bad"); err == nil {
		t.Error("路径穿越应拒绝")
	}
}

func TestDownloadSkillZip(t *testing.T) {
	z := makeSkillZip(t, map[string]string{"demo/SKILL.md": testSkillMD})
	data, err := os.ReadFile(z)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	tmp, err := downloadSkillZip(srv.URL + "/skill.zip")
	if err != nil {
		t.Fatalf("下载失败: %v", err)
	}
	defer os.Remove(tmp)
	name, err := installSkillZipInto(t.TempDir(), tmp)
	if err != nil || name != "demo" {
		t.Fatalf("下载的 zip 应能导入: %q / %v", name, err)
	}
	if _, err := downloadSkillZip("file:///etc/passwd"); err == nil {
		t.Error("非 http(s) 协议应拒绝")
	}
}

func TestInstallExpertZip(t *testing.T) {
	root := t.TempDir()
	meta := `{"name":"labor-law-expert","agentName":"labor-law-expert","displayDescription":{"zh":"劳动法顾问"},"avatar":"avatars/expert.png","agents":["./agents/expert.md"]}`
	agent := "---\nname: labor-law-expert\ndescription: old\n---\n\n# 劳动法顾问\n\n正文\n"
	z := makeSkillZip(t, map[string]string{
		".codebuddy-plugin/plugin.json": meta,
		"agents/expert.md":              agent,
		"avatars/expert.png":            "\x89PNG\r\n\x1a\n",
		"README.md":                     "说明",
	})
	name, err := installSkillZipInto(root, z)
	if err != nil {
		t.Fatalf("专家包导入失败: %v", err)
	}
	if name != "labor-law-expert" {
		t.Errorf("技能名应取 plugin.json，实际 %q", name)
	}
	data, err := os.ReadFile(filepath.Join(root, name, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# 劳动法顾问") || !strings.Contains(string(data), "description: 劳动法顾问") {
		t.Errorf("SKILL.md 转换不对: %s", data)
	}
	if _, err := os.Stat(filepath.Join(root, name, "README.md")); err != nil {
		t.Errorf("附带资源应保留: %v", err)
	}
}
