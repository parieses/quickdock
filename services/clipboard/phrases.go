package clipboard

import (
	"strings"

	"quickdock/internal/db"
	"quickdock/services"
)

// 本文件是「常用语」的面向前端的门面：剪贴板面板第二页，用户攒的常用文本片段
// （地址 / 手机号 / 固定回复），点一下整段上剪贴板，浮窗里直接贴到上一个窗口。
// CRUD 全走 DB 层（internal/db/clipboard_phrase.go），这里只做参数校验与复制链路。

// phraseJoinedMaxLen 多选合并后的上限：单条 5000 × 上百条已远超任何粘贴场景，
// 拦一道避免一次 SimulatePaste 往目标程序灌几 MB 文本。
const phraseJoinedMaxLen = 200000

// ListClipboardPhrases 全部常用语（已按使用频次排序）
func (a *ClipboardService) ListClipboardPhrases() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	list, err := a.App.DB.ListClipboardPhrases()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(list)
}

// SaveClipboardPhrase 新建（id 为空）或更新常用语，返回落库后的完整行。
func (a *ClipboardService) SaveClipboardPhrase(id, content, groupName string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	p, err := a.App.DB.UpsertClipboardPhrase(&db.ClipboardPhrase{
		ID:        id,
		Content:   content,
		GroupName: groupName,
	})
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(p)
}

// DeleteClipboardPhrase 删除常用语
func (a *ClipboardService) DeleteClipboardPhrase(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if err := a.App.DB.DeleteClipboardPhrase(id); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// CopyClipboardPhrases 复制一条或多条常用语到系统剪贴板。
//
// paste=false（主窗口）：只写剪贴板 + 计数，前端自行 toast；
// paste=true（浮窗）：写完走 pasteAndHide 贴到上一个窗口并收起浮窗——
// 用户唤起浮窗就是为了把这段话塞进当前正在打的输入框，多按一次 Ctrl+V
// 都是负担。写内容走 SetClipboardTextRecord（显式复制的新内容，要进历史），
// 与 CopyText 同一口径：提示复制成功、历史里却没有曾经是「点了没反应」家族。
func (a *ClipboardService) CopyClipboardPhrases(ids []string, paste bool) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if len(ids) == 0 {
		return services.FailMsg("没有选中常用语")
	}
	list, err := a.App.DB.ListClipboardPhrases()
	if err != nil {
		return services.Fail(err)
	}
	byID := make(map[string]string, len(list))
	for _, p := range list {
		byID[p.ID] = p.Content
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		c, ok := byID[id]
		if !ok {
			continue
		}
		parts = append(parts, c)
	}
	if len(parts) == 0 {
		return services.FailMsg("常用语不存在或已被删除")
	}
	text := strings.Join(parts, "\n")
	if len([]rune(text)) > phraseJoinedMaxLen {
		return services.FailMsg("选中内容过长，请减少同时选用的条数")
	}
	if !services.SetClipboardTextRecord(text) {
		return services.FailMsg("写入剪贴板失败：系统剪贴板可能被其他程序占用，请稍后重试")
	}
	if paste {
		// 计数在粘贴动作发出后再落库：浮窗随即隐藏，落库慢一点也不影响体感。
		a.pasteAndHide(func() {
			_ = a.App.DB.TouchClipboardPhrases(ids)
		})
		return services.Ok(nil)
	}
	// 主窗口只复制：不能走 pasteAndHide —— 它会模拟 Ctrl+V，把内容贴进
	// QuickDock 自己的输入框（与「粘贴为…」主窗口入口先 HideWindow 同理）。
	_ = a.App.DB.TouchClipboardPhrases(ids)
	return services.Ok(nil)
}
