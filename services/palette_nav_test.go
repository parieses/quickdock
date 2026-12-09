package services

// 导航白名单与前端页面注册表的对账。
//
// 两处清单分属不同语言，没法共享定义，只能靠测试兜住。漏一项的症状很难查：
// Ctrl+K 能搜到页面名（前端从 registry 自动生成候选），回车却毫无反应——
// 后端 NavigateMainWindow 返回「未知的导航页面」，面板把错误吃掉了。
// bookmarks / download / netdisk / credentials 就这么静默失效过。
//
// 两个方向都要查：
//  1. registry 里的内容页 → 必须在白名单里（漏项 = 能搜到打不开）
//  2. 白名单里的每一项 → registry 里还得有对应 id，或者 PAGE_REDIRECTS 里有
//     承接（重定向 = 旧页面并进别的页面后仍要能从面板/深链直达，如 feed →
//     bookmarks + 订阅 tab）。两头都断的 id 才算残留：白名单变垃圾，而且哪天
//     有人复用同名 id，会意外放开一个本该重新审的入口

import (
	"os"
	"regexp"
	"testing"
)

// registryEntryRe 抽出所有条目的 id（内容页与 activate 入口都算）。
// 条目形如 { id: 'notes', labelKey: ..., icon: ..., component: XxxPage }。
var registryEntryRe = regexp.MustCompile(`\{ id: '([a-z]+)'`)

// registryContentRe 只取「带 component 的内容页」：ssh / dsh 是 activate 入口，
// 没有 component。用 [^}]*? 把匹配限制在同一条目内部，避免跨条目误吃。
var registryContentRe = regexp.MustCompile(`(?s)\{ id: '([a-z]+)'[^}]*?component:`)

// redirectEntryRe 抽 PAGE_REDIRECTS 表里的「旧 id → 目标页」。旧页面并进别的页面后，
// 命令面板仍会产出旧 id（useCommandSearch 里有显式候选，如订阅的 feed），后端白名单
// 因此要留旧 id，由前端 setPage 按这张表翻译到目标页 + 页内 tab。白名单残留检查对
// 这类 id 放行——但放行的前提是这条重定向真的存在于 registry.ts，且目标页仍存在。
var redirectEntryRe = regexp.MustCompile(`(?m)^\s*([a-z]+):\s*\{\s*page:\s*'([a-z]+)'`)
var redirectBlockRe = regexp.MustCompile(`(?s)PAGE_REDIRECTS[^=]*= \{(.*?)\n\}`)

// parseRedirects 从 registry.ts 抽出 PAGE_REDIRECTS：旧 id → 目标页。
// 表不存在或一条都解析不出来时报错：正则失效比放行残留更危险。
func parseRedirects(t *testing.T, src string) map[string]string {
	t.Helper()
	block := redirectBlockRe.FindStringSubmatch(src)
	if block == nil {
		t.Fatalf("registry.ts 里找不到 PAGE_REDIRECTS 表，正则可能已失效")
	}
	out := map[string]string{}
	for _, m := range redirectEntryRe.FindAllStringSubmatch(block[1], -1) {
		out[m[1]] = m[2]
	}
	if len(out) == 0 {
		t.Fatalf("PAGE_REDIRECTS 表里没解析出任何条目，正则可能已失效")
	}
	return out
}

func TestNavigablePagesMatchRegistry(t *testing.T) {
	raw, err := os.ReadFile("../frontend/src/pages/registry.ts")
	if err != nil {
		t.Skipf("读不到前端注册表（单包测试时会这样），跳过：%v", err)
	}
	src := string(raw)

	all := map[string]bool{}
	for _, m := range registryEntryRe.FindAllStringSubmatch(src, -1) {
		if all[m[1]] {
			t.Errorf("registry 里出现重复 id %q：侧栏与命令面板会渲染出两条同源项", m[1])
		}
		all[m[1]] = true
	}
	if len(all) == 0 {
		t.Fatalf("没从 registry.ts 解析出任何条目，正则可能已失效")
	}

	content := registryContentRe.FindAllStringSubmatch(src, -1)
	if len(content) == 0 {
		t.Fatalf("没从 registry.ts 解析出任何内容页，正则可能已失效")
	}

	// 方向一：内容页必须在白名单里
	for _, m := range content {
		if !navigablePages[m[1]] {
			t.Errorf("内容页 %q 不在 navigablePages 里：Ctrl+K 能搜到但回车打不开", m[1])
		}
	}

	// 方向二：白名单不能有 registry 里已消失且没有重定向承接的 id。
	// feed 并进 bookmarks 后仍留在白名单：命令面板的显式候选还在产出这个 id，
	// 靠 PAGE_REDIRECTS 翻译。放行条件是重定向表里有它、且目标页真的存在——
	// 两头都断了的 id 才是真正的残留。
	redirects := parseRedirects(t, src)
	for id := range navigablePages {
		if all[id] {
			continue
		}
		if target, ok := redirects[id]; ok {
			if !all[target] {
				t.Errorf("navigablePages 里的 %q 走 PAGE_REDIRECTS，但目标页 %q 在 registry.ts 里已不存在", id, target)
			}
			continue
		}
		t.Errorf("navigablePages 里的 %q 在 registry.ts 里已不存在且无重定向承接：白名单残留", id)
	}
}
