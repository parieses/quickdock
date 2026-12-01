package ai

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSkillEntry(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want string
	}{
		{"正常", "---\nname: x\nentry: scripts/run.py\n---\n# x", filepath.Join("scripts", "run.py")},
		{"带引号", "---\nentry: \"scripts/run.py\"\n---\n", filepath.Join("scripts", "run.py")},
		{"无 frontmatter", "# x\nentry: scripts/run.py", ""},
		{"绝对路径", "---\nentry: /etc/passwd\n---\n", ""},
		{"逃逸", "---\nentry: ../outside.py\n---\n", ""},
		{"空值", "---\nentry: \"\"\n---\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseSkillEntry(c.md); got != c.want {
				t.Fatalf("parseSkillEntry = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSkillEntryPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "scripts", "run.py")
	if err := os.WriteFile(script, []byte("print(1)"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := skillEntryPath(aiSkill{Dir: dir, Entry: "scripts/run.py"}); got != script {
		t.Fatalf("存在的脚本应返回绝对路径，得到 %q", got)
	}
	if got := skillEntryPath(aiSkill{Dir: dir, Entry: "scripts/missing.py"}); got != "" {
		t.Fatalf("不存在的脚本应返回空，得到 %q", got)
	}
	if got := skillEntryPath(aiSkill{Dir: dir, Entry: "../outside.py"}); got != "" {
		t.Fatalf("越界路径应返回空，得到 %q", got)
	}
}

func TestRenderSkillsPromptWithEntry(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "run.py")
	if err := os.WriteFile(script, []byte("print(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	sk := aiSkill{
		Name: "test", Description: "测试技能",
		Path: filepath.Join(dir, "SKILL.md"), Dir: dir, Entry: "run.py",
	}
	prompt := renderSkillsPrompt([]aiSkill{sk}, false)
	if !strings.Contains(prompt, script) {
		t.Fatalf("提示应注入脚本绝对路径，得到: %s", prompt)
	}
	if !strings.Contains(prompt, "run_command") {
		t.Fatalf("提示应说明用 run_command 执行，得到: %s", prompt)
	}
}
