package env

import (
	"path/filepath"
	"strings"
	"testing"
)

// 真实 install-manifest.txt 的前几行（2026-12-10 抓取）。格式：platform version asset sha256 size。
const strataManifestFixture = `linux-x86_64 0.1.78 strata-control-0.1.78-linux-x86_64.tar.gz 5b240a63b304ef15f5d02eb7997ff4a3a58aaa01675b412de74243d9f169eaa8 96682154
windows-x86_64 0.1.78 strata-control-0.1.78-windows-x86_64.zip 012ab7bbba0b38a5f1fec7d7a5bf902e6d3828bca35d6c20148a8f5cfc59ec0d 63667055
macos-arm64 0.1.77 strata-control-0.1.77-macos-arm64.tar.gz 0bc5d71cad5a5a1ec324878bb16538413d9d5725e549c46a070baafdb90f7566 43839840
`

func TestParseStrataManifest(t *testing.T) {
	row, ok := parseStrataManifest([]byte(strataManifestFixture), "windows-x86_64")
	if !ok {
		t.Fatal("没有解析出 windows-x86_64 行")
	}
	if row.Version != "0.1.78" {
		t.Errorf("version = %q, want 0.1.78", row.Version)
	}
	if row.Asset != "strata-control-0.1.78-windows-x86_64.zip" {
		t.Errorf("asset = %q", row.Asset)
	}
	if row.SHA256 != "012ab7bbba0b38a5f1fec7d7a5bf902e6d3828bca35d6c20148a8f5cfc59ec0d" {
		t.Errorf("sha256 = %q", row.SHA256)
	}
	if row.Size != 63667055 {
		t.Errorf("size = %d", row.Size)
	}

	// 平台不在清单里必须如实失败，不能拿别的平台的行凑数（装错架构的包比装不上更糟）。
	if _, ok := parseStrataManifest([]byte(strataManifestFixture), "windows-aarch64"); ok {
		t.Error("windows-aarch64 不应命中任何行")
	}
}

func TestParseStrataControlVersions(t *testing.T) {
	plat := strataPlatform()
	if plat == "" {
		t.Skip("当前平台不在 Strata 发布范围内")
	}
	// 两个 release 里同时带同一版 control 包（0.1.78）——真实发布就是这个形态，
	// 去重后只能出现一次；0.1.79 更新，必须排在前面。
	body := []byte(`[
	  {"tag_name":"v0.2.29","assets":[
	    {"name":"strata-control-0.1.79-` + plat + `.zip"},
	    {"name":"strata-control-0.1.78-` + plat + `.zip"},
	    {"name":"Strata-0.2.29-windows-x64-setup.exe"}
	  ]},
	  {"tag_name":"v0.2.28","assets":[
	    {"name":"strata-control-0.1.78-` + plat + `.zip"}
	  ]}
	]`)
	got := parseStrataControlVersions(body)
	if len(got) != 2 {
		t.Fatalf("版本数 = %d (%v), want 2（去重后）", len(got), got)
	}
	if got[0] != "0.1.79" || got[1] != "0.1.78" {
		t.Errorf("降序结果 = %v, want [0.1.79 0.1.78]", got)
	}
}

func TestStrataRootOf(t *testing.T) {
	// 官方布局 <root>/bin/strata.cmd → 根目录；直接放在 bin 之外的裸启动器则取自身目录。
	root := filepath.Join("data", "runtime", "strata")
	cases := []struct{ in, want string }{
		{filepath.Join(root, "bin", "strata.cmd"), root},
		{filepath.Join("usr", "local", "bin", "strata"), filepath.Join("usr", "local")},
	}
	for _, c := range cases {
		if got := strataRootOf(c.in); got != c.want {
			t.Errorf("strataRootOf(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestStrataFailureText 锁住「哪一行 launch 输出算启动失败」。
// 真实输出（2026-12-10，本机 GTX 960M）走 stderr、单行、`strata: ` 开头、退出码 2。
func TestStrataFailureText(t *testing.T) {
	cases := []struct{ line, want string }{
		// 本次实测的那一行：翻成能照做的中文（必须提到点名模型的绕法）。
		{"strata: No model fits this computer by Strata's rules, and none was chosen. Name one with --model (strata launch --help lists them); a bigger one will run slowly.",
			"本机没有符合 Strata 规则的模型可自动挑选"},
		// 其它错误原样透出，加不加前缀由调用方决定（这里只去掉 `strata: `）。
		{"strata: port 8080 is already in use", "port 8080 is already in use"},
		// 成功那几行带地址，绝不能当成失败。
		{"strata: serving at http://127.0.0.1:8080", ""},
		// 不是 Strata 自己打的提示（例如 Python 告警、空行）。
		{"Traceback (most recent call last):", ""},
		{"", ""},
	}
	for _, c := range cases {
		got := strataFailureText(c.line)
		if c.want == "" {
			if got != "" {
				t.Errorf("strataFailureText(%q) = %q, want 空", c.line, got)
			}
			continue
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("strataFailureText(%q) = %q, want 含 %q", c.line, got, c.want)
		}
	}
}
