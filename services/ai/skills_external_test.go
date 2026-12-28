package ai

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanExternalSkills(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("good/SKILL.md", "---\nname: good\ndescription: 外部技能描述\nentry: scripts/run.py\n---\n# 正文\n")
	write("dup/SKILL.md", "---\nname: local_one\ndescription: 与本地重名\n---\n")
	write("plain/readme.txt", "不是技能目录")
	write(".hidden/SKILL.md", "---\nname: hidden\n---\n")

	got := scanExternalSkills([]string{filepath.Join(root, "missing"), root},
		map[string]bool{"local_one": true}, map[string]bool{"good": true})
	if len(got) != 1 {
		t.Fatalf("期望只扫出 1 个外部技能，得到 %d: %+v", len(got), got)
	}
	sk := got[0]
	if sk.Name != "good" || sk.Description != "外部技能描述" || !sk.Enabled {
		t.Fatalf("外部技能解析不对: %+v", sk)
	}
	if sk.Entry != filepath.Join("scripts", "run.py") || sk.Path != filepath.Join(root, "good", "SKILL.md") {
		t.Fatalf("外部技能路径不对: %+v", sk)
	}
}

func TestExternalSkillRootsCustomDir(t *testing.T) {
	custom := t.TempDir()
	t.Setenv("QUICKDOCK_SKILL_DIRS", custom)
	found := false
	for _, r := range externalSkillRoots() {
		if r == filepath.Clean(custom) {
			found = true
		}
	}
	if !found {
		t.Fatalf("QUICKDOCK_SKILL_DIRS 指定的目录未进入扫描根: %v", externalSkillRoots())
	}
}

func TestBuiltinMinimalChangeSkill(t *testing.T) {
	if !builtinSkillNames()["minimal_change"] {
		t.Fatal("内置技能 minimal_change 未被 embed 收录")
	}
	data, err := builtinSkillsFS.ReadFile("builtin_skills/minimal_change/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	name, desc, _ := parseSkillMeta(string(data), "minimal_change")
	if name != "minimal_change" || desc == "" {
		t.Fatalf("内置技能 front-matter 解析失败: name=%q desc=%q", name, desc)
	}
}
