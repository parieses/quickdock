package ai

import (
	"strings"
	"testing"
)

// 双层读取的核心：同一个 readMemoryAt 按 root 分别读全局层与项目层，
// 各用各的 cap，互不混内容。这里用两个临时目录模拟，不碰真实数据目录。
func TestReadMemoryAtSeparatesGlobalAndProject(t *testing.T) {
	globalRoot := t.TempDir()
	projectRoot := t.TempDir()

	if err := updateOverallMemory(globalRoot, []memoryEntry{{
		Category: "规则", Text: "全局：用户偏好中文回复",
	}}); err != nil {
		t.Fatal(err)
	}
	if err := updateOverallMemory(projectRoot, []memoryEntry{{
		Category: "事实", Text: "项目：入口在 main.go",
	}}); err != nil {
		t.Fatal(err)
	}

	globalMem := readMemoryAt(globalRoot, globalMemoryCapOverall, globalMemoryCapDaily)
	projectMem := readMemoryAt(projectRoot, memoryCapOverall, memoryCapDaily)

	if !strings.Contains(globalMem, "用户偏好中文回复") {
		t.Errorf("全局层读取缺内容:\n%s", globalMem)
	}
	if strings.Contains(globalMem, "入口在 main.go") {
		t.Errorf("全局层混入项目事实:\n%s", globalMem)
	}
	if !strings.Contains(projectMem, "入口在 main.go") {
		t.Errorf("项目层读取缺内容:\n%s", projectMem)
	}
	if strings.Contains(projectMem, "用户偏好中文回复") {
		t.Errorf("项目层混入全局偏好:\n%s", projectMem)
	}
}
