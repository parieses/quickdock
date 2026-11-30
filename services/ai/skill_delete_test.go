package ai

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeleteSkillDir(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join(t.TempDir(), "skills.json")
	if _, err := createSkillAt(root, "demo"); err != nil {
		t.Fatal(err)
	}
	if err := writeSkillManifestAt(manifest, map[string]bool{"demo": true, "other": true}); err != nil {
		t.Fatal(err)
	}
	got, err := deleteSkillDir(root, manifest, "demo", os.RemoveAll)
	if err != nil || got != "demo" {
		t.Fatalf("删除失败: %q / %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "demo")); !os.IsNotExist(err) {
		t.Errorf("技能目录应已移走: %v", err)
	}
	enabled := readSkillManifestAt(manifest)
	if enabled["demo"] || !enabled["other"] {
		t.Errorf("启用清单应只清掉被删技能: %v", enabled)
	}
}

func TestDeleteSkillDirRefusesBuiltinAndTraversal(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join(t.TempDir(), "skills.json")
	if _, err := createSkillAt(root, "skill_creator"); err != nil {
		t.Fatal(err)
	}
	if _, err := deleteSkillDir(root, manifest, "skill_creator", os.RemoveAll); err == nil || !strings.Contains(err.Error(), "内置") {
		t.Errorf("内置技能应拒绝删除，实际 %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "skill_creator")); err != nil {
		t.Errorf("内置技能目录不应被移走: %v", err)
	}
	for _, name := range []string{"../bad", "", "missing"} {
		if _, err := deleteSkillDir(root, manifest, name, os.RemoveAll); err == nil {
			t.Errorf("非法或不存在的技能 %q 应拒绝", name)
		}
	}
}
