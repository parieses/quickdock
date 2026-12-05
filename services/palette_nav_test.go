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
//  2. 白名单里的每一项 → 必须在 registry 里还有对应 id（残留 = 白名单变垃圾，
//     而且哪天有人复用同名 id，会意外放开一个本该重新审的入口）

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

	// 方向二：白名单不能有 registry 里不存在的 id
	for id := range navigablePages {
		if !all[id] {
			t.Errorf("navigablePages 里的 %q 在 registry.ts 里已不存在：白名单残留", id)
		}
	}
}
