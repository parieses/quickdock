package db

import "testing"

// aiJobCols / INSERT / scanAIJob 三处列顺序必须完全一致：
// 新增 label 时漏改任意一处都会让 command/conv_id 静默串到后一个字段。
func TestCreateAIJobLabel(t *testing.T) {
	d := openTestDB(t)
	j := AIJob{ID: "j1", ConvID: "c1", Label: "复核 SA1019 清零", Command: "go vet ./...", Cwd: "D:/work"}
	if err := d.CreateAIJob(j); err != nil {
		t.Fatalf("CreateAIJob 失败: %v", err)
	}
	got, err := d.GetAIJob(j.ID)
	if err != nil {
		t.Fatalf("GetAIJob 失败: %v", err)
	}
	if got == nil || got.Label != j.Label || got.Command != j.Command || got.ConvID != j.ConvID || got.Cwd != j.Cwd {
		t.Fatalf("读回与写入不一致: %+v", got)
	}
}
