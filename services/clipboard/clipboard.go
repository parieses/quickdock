package clipboard

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/platform"
	"quickdock/services"
)

// ===== 剪贴板历史 =====

// CopyText 将文本写入系统剪贴板（SSH 终端 / 命令面板等处的显式复制）。
// 直接走 platform 的 Win32 写入，避免 WebView2 中 navigator.clipboard
// 在文档未聚焦时被静默拦截的问题。
//
// 写失败必须让前端看见：这条路径曾是「点了复制没反应」的源头——底层返回 void，
// 上层只能一律报成功，用户拿到的永远是旧剪贴板内容。
//
// 用 SetClipboardTextRecord（不带回环令牌）而不是 SetClipboardText：这是用户显式
// 复制的新内容，要能被剪贴板捕获协程记入历史；否则「提示复制成功、历史里却没有」。
func (a *ClipboardService) CopyText(text string) *services.ApiResult {
	if !services.SetClipboardTextRecord(text) {
		return services.FailMsg("写入剪贴板失败：系统剪贴板可能被其他程序占用，请稍后重试")
	}
	return services.Ok(nil)
}

// ReadText 读系统剪贴板当前的文本，与 CopyText 成对（写/读同走一套锁策略）。
//
// 【为什么必须走 platform.GetClipboardText】
// SSH 终端以前直接用 @wailsio/runtime 的 Clipboard.Text()，那条路调的是 Wails
// 自己的 w32.GetClipboardText：GetClipboardData 对延迟渲染格式会同步等 owner
// 且没有超时，owner 一旦卡住，读线程就一直握着全局剪贴板锁——之后本程序和系统里
// 其它程序的「复制」全部打不开剪贴板。表现就是 SSH 里复制和粘贴一起偶发失灵，
// 而不是只有粘贴坏。platform 的 WithClipboardRead 带 owner 存活探测与打开重试，
// 项目里其它读路径（{clipboard} 变量、插件 host.clipboard.read、捕获协程）都走它。
//
// 空串是正常结果而非错误：剪贴板里可能本来就是图片/文件，或 owner 无响应被
// 主动放弃读取。调用方据此决定重试或提示，不要在这里弹错。
func (a *ClipboardService) ReadText() *services.ApiResult {
	return services.Ok(platform.GetClipboardText())
}

func (a *ClipboardService) ListClipboardEntries(limit int) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	data, err := a.App.DB.ListClipboardEntries(limit)
	return services.Wrap(data, err)
}

// ListClipboardEntriesByType 按类型过滤列出历史（content_type 已在表内，无需新增字段）。
// CountClipboardEntries 历史总条数（不受列表 limit 影响）
func (a *ClipboardService) CountClipboardEntries() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	n, err := a.App.DB.CountClipboardEntries()
	if err != nil {
		return services.Fail(err)
	}
	return services.Ok(n)
}

func (a *ClipboardService) ListClipboardEntriesByType(limit int, contentType string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	data, err := a.App.DB.ListClipboardEntriesByType(limit, contentType)
	return services.Wrap(data, err)
}

// ListClipboardEntriesBySmartType 按文本智能分类（url/email/json/code/phone）过滤列出历史。
// 对应前端的智能分类标签：text_type 在入库时已算好，这里直接下推 SQL，既快又覆盖全量历史。
func (a *ClipboardService) ListClipboardEntriesBySmartType(limit int, smartType string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	data, err := a.App.DB.ListClipboardEntriesBySmartType(limit, smartType)
	return services.Wrap(data, err)
}

// SearchClipboardEntries 全库搜索剪贴板历史（关键词 + 可选类型标签一起下推 SQL）。
// 前端在搜索态额外调它，把「1000 条之外的旧记录」也捞回来，见 DB 层同名方法的说明。
func (a *ClipboardService) SearchClipboardEntries(limit int, query, contentType, smartType string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	data, err := a.App.DB.SearchClipboardEntries(limit, query, contentType, smartType)
	return services.Wrap(data, err)
}

func (a *ClipboardService) InsertClipboardEntry(text, sourceApp string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	data, err := a.App.DB.InsertClipboardEntry(text, sourceApp)
	return services.Wrap(data, err)
}

func (a *ClipboardService) DeleteExpiredClipboardEntries() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	days, _ := a.App.DB.GetClipboardRetentionDays()
	// 图片文件必须跟着条目一起删：只删库里的行会在图片目录留下永远无人引用的 PNG。
	// 先删库（拿到路径），再删文件；文件删失败只记日志，不影响清理结果。
	count, imgs, err := a.App.DB.DeleteExpiredClipboardEntries(days)
	if err == nil {
		// 缩略图是同目录的独立文件，必须跟着一起删，否则会留下永远无人引用的
		// *.thumb.png 把图片目录撑大。
		services.RemoveClipboardThumbs(imgs)
		services.RemoveClipboardImages(imgs)
	}
	return services.Wrap(count, err)
}

// writeEntryToClipboard 将一条剪贴板条目写入系统剪贴板（image/file/text 三分支）。
func (a *ClipboardService) writeEntryToClipboard(entry *db.ClipboardEntry, hwnd uintptr) error {
	switch {
	case entry.ContentType == "image" && entry.ImagePath != "":
		// 回环防护的哈希必须在写入剪贴板之前登记：写入成功到登记之间，剪贴板
		// 工作协程可能已经把这次变更抓走，导致「从历史复制图片」被误记成一次新复制。
		// 该哈希口径与 processImage 的 DIB→PNG MD5 一致（PNG 文件经 DIB 往返后重编码字节确定性相同）。
		imageData, readErr := os.ReadFile(entry.ImagePath)
		if readErr == nil {
			services.SetLastClipboardImageHash(platform.MD5Hash(imageData))
		}
		err := a.writeImageEntryToClipboard(entry, hwnd, readErr)
		if err != nil {
			// 没写进剪贴板就不能留下这枚「通行证」，否则用户下次真正复制这张图会被误吞。
			services.SetLastClipboardImageHash("")
			return err
		}
	case entry.ContentType == "file" && entry.TextContent != "":
		if err := platform.SetClipboardFiles(hwnd, strings.Split(entry.TextContent, "\n")); err != nil {
			return fmt.Errorf("文件写入剪贴板失败: %v", err)
		}
	default:
		if !services.SetClipboardText(entry.TextContent) {
			return fmt.Errorf("文本写入剪贴板失败（剪贴板可能被其他程序占用）")
		}
	}
	return nil
}

// writeImageEntryToClipboard 图片条目的回写。
//
// 图片条目有两种来源，必须分开处理：
//   - 纯图片（截图/网页图片）：只写 CF_DIB；后台 OCR 写回的文字虽然也在
//     text_content 里，但 text_type=ocr 标记了它不是用户复制的东西；
//   - 「复制的图片文件」：条目上还带着文件路径，需要一次会话里同时写
//     CF_HDROP(文件) + CF_DIB(图片)。旧实现先写文件再写图片，两次 EmptyClipboard
//     把文件格式冲掉了，粘到资源管理器没有任何反应。
//
// 图片文件缺失（历史清理/被手动删除）时退化为只写文件路径，而不是整条失败。
func (a *ClipboardService) writeImageEntryToClipboard(entry *db.ClipboardEntry, hwnd uintptr, readErr error) error {
	// 图片条目的 text_content 有两种来源：用户复制的文件路径，和后台 OCR 识别出的
	// 文字。后者只是搜索/展示用的副产品，绝不能在这里被当成文件路径写进剪贴板，
	// 否则「点一下截图」会把识别文字贴到目标程序里。
	paths := []string(nil)
	if entry.TextType != db.ClipboardTextTypeOCR && entry.TextContent != "" {
		paths = strings.Split(entry.TextContent, "\n")
	}
	if readErr != nil || entry.ImagePath == "" {
		if len(paths) > 0 {
			if err := platform.SetClipboardFiles(hwnd, paths); err != nil {
				return fmt.Errorf("文件写入剪贴板失败: %v", err)
			}
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("读取图片失败: %v", readErr)
		}
		return fmt.Errorf("该条目没有可复制的内容")
	}
	if len(paths) > 0 {
		if err := platform.SetClipboardFilesAndImage(hwnd, paths, entry.ImagePath); err == nil {
			return nil
		}
		// 文件+图片合并写入失败（图片损坏等）时，至少把文件路径写进去。
		if err := platform.SetClipboardFiles(hwnd, paths); err != nil {
			return fmt.Errorf("文件写入剪贴板失败: %v", err)
		}
		return nil
	}
	if err := platform.SetClipboardImage(hwnd, entry.ImagePath); err != nil {
		return fmt.Errorf("图片写入剪贴板失败: %v", err)
	}
	return nil
}
func (a *ClipboardService) CopyClipboardEntry(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	entry, err := a.App.DB.GetClipboardEntry(id)
	if err != nil {
		return services.Fail(fmt.Errorf("获取剪贴板条目失败: %v", err))
	}
	hwnd := platform.ClipboardWindowHandle()
	if err := a.writeEntryToClipboard(entry, hwnd); err != nil {
		return services.Fail(err)
	}
	if err := a.App.DB.IncrementClipboardCopyCount(id); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

func (a *ClipboardService) GetClipboardRetentionDays() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	days, err := a.App.DB.GetClipboardRetentionDays()
	return services.Wrap(days, err)
}

func (a *ClipboardService) SetClipboardRetentionDays(days int) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if err := a.App.DB.SetClipboardRetentionDays(days); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// clipboardImageAbsPath 校验条目图片路径必须落在图片目录内，返回绝对路径。
//
// 两个取图入口（原图 / 缩略图）共用同一道防线：路径来自数据库也要校验，
// 否则一条写坏的记录就能让前端读到任意文件。
func (a *ClipboardService) clipboardImageAbsPath(entry *db.ClipboardEntry) (string, error) {
	if entry.ContentType != "image" || entry.ImagePath == "" {
		return "", fmt.Errorf("该条目不是图片")
	}
	allowedDir := filepath.Join(platform.DefaultDataDir(), "images") + string(filepath.Separator)
	absPath, err := filepath.Abs(entry.ImagePath)
	if err != nil {
		return "", fmt.Errorf("路径解析失败: %v", err)
	}
	if !strings.HasPrefix(absPath, allowedDir) {
		return "", fmt.Errorf("不允许读取该路径下的文件")
	}
	return absPath, nil
}

// GetClipboardImageBase64 获取剪贴板图片的 base64 数据 URI
func (a *ClipboardService) GetClipboardImageBase64(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	entry, err := a.App.DB.GetClipboardEntry(id)
	if err != nil {
		return services.Fail(fmt.Errorf("获取条目失败: %v", err))
	}
	absPath, err := a.clipboardImageAbsPath(entry)
	if err != nil {
		return services.FailMsg(err.Error())
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return services.Fail(fmt.Errorf("读取图片失败: %v", err))
	}
	return services.Ok(base64.StdEncoding.EncodeToString(data))
}

// GetClipboardThumbnailBase64 列表用的缩略图（长边 ≤400px）。
//
// 列表只调这一个：原图动辄几 MB，60 张同时挂上去会把前端内存吃满。
// 老记录没有 <name>.thumb.png 时按需生成一次（不迁移数据库）；
// 原图已被清理则返回错误，前端照旧显示「加载失败 + 重试」。
func (a *ClipboardService) GetClipboardThumbnailBase64(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	entry, err := a.App.DB.GetClipboardEntry(id)
	if err != nil {
		return services.Fail(fmt.Errorf("获取条目失败: %v", err))
	}
	absPath, err := a.clipboardImageAbsPath(entry)
	if err != nil {
		return services.FailMsg(err.Error())
	}
	thumbPath, terr := services.EnsureClipboardThumb(absPath)
	if terr != nil {
		return services.Fail(fmt.Errorf("生成缩略图失败: %v", terr))
	}
	data, err := os.ReadFile(thumbPath)
	if err != nil {
		return services.Fail(fmt.Errorf("读取缩略图失败: %v", err))
	}
	return services.Ok(base64.StdEncoding.EncodeToString(data))
}

// ListPinnedClipboardEntries 收藏（is_pinned=1）分页，供「收藏」标签逐页加载。
//
// 以前收藏走 limit=0（后端兜底 5000 条）把每条全文都读进内存，历史一大整页就卡。
// db 层没有 is_pinned 过滤参数（本次不动 schema 与 db 包），但列表 SQL 是
// 「置顶优先 + 时间倒序」，收藏项必然是结果的前缀，因此取 offset+limit 条
// 再切出 [offset, offset+limit) 就够，不需要全表。
func (a *ClipboardService) ListPinnedClipboardEntries(offset, limit int) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := a.App.DB.ListClipboardEntries(offset + limit)
	if err != nil {
		return services.Fail(err)
	}
	pinned := make([]db.ClipboardEntry, 0, limit)
	for _, e := range rows {
		if e.IsPinned == 1 {
			pinned = append(pinned, e)
		}
	}
	if offset >= len(pinned) {
		return services.Ok([]db.ClipboardEntry{})
	}
	end := offset + limit
	if end > len(pinned) {
		end = len(pinned)
	}
	return services.Ok(pinned[offset:end])
}

func (a *ClipboardService) CleanupClipboardNow() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	days, _ := a.App.DB.GetClipboardRetentionDays()
	count, imgs, err := a.App.DB.DeleteExpiredClipboardEntries(days)
	if err == nil {
		// 缩略图是同目录的独立文件，必须跟着一起删，否则会留下永远无人引用的
		// *.thumb.png 把图片目录撑大。
		services.RemoveClipboardThumbs(imgs)
		services.RemoveClipboardImages(imgs)
	}
	return services.Wrap(count, err)
}

func (a *ClipboardService) TogglePinClipboardEntry(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	pinned, err := a.App.DB.TogglePinClipboardEntry(id)
	return services.Wrap(pinned, err)
}

func (a *ClipboardService) DeleteClipboardEntry(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	imgPath, err := a.App.DB.DeleteClipboardEntry(id)
	if err != nil {
		return services.Fail(err)
	}
	services.RemoveClipboardThumbs([]string{imgPath})
	services.RemoveClipboardImages([]string{imgPath})
	return services.Ok(nil)
}

// exportClipboardItem 导出单条剪贴板条目（文本内联、图片附 base64）
type exportClipboardItem struct {
	ID          string `json:"id"`
	ContentType string `json:"contentType"`
	Text        string `json:"text,omitempty"`
	ImageBase64 string `json:"imageBase64,omitempty"`
	SourceApp   string `json:"sourceApp,omitempty"`
	IsPinned    int    `json:"isPinned"`
	CopyCount   int    `json:"copyCount"`
	Note        string `json:"note,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
}

// ExportClipboard 导出全部剪贴板历史为 JSON 数组（图片条目含 base64，前端可下载为文件）
func (a *ClipboardService) ExportClipboard() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	// 走无 LIMIT 的专用方法：导出是备份手段，被 5000 条静默截断的备份等于没备份。
	entries, err := a.App.DB.ListAllClipboardEntries()
	if err != nil {
		return services.Fail(err)
	}
	out := make([]exportClipboardItem, 0, len(entries))
	for _, e := range entries {
		item := exportClipboardItem{
			ID:          e.ID,
			ContentType: e.ContentType,
			Text:        e.TextContent,
			SourceApp:   e.SourceApp,
			IsPinned:    e.IsPinned,
			CopyCount:   e.CopyCount,
			// 备注是用户手写的唯一信息，丢了就再也找不回来
			Note:      e.Note,
			CreatedAt: e.CreatedAt,
		}
		if e.ContentType == "image" && e.ImagePath != "" {
			if data, rerr := os.ReadFile(e.ImagePath); rerr == nil {
				item.ImageBase64 = base64.StdEncoding.EncodeToString(data)
			}
		}
		out = append(out, item)
	}
	return services.Ok(out)
}

// ClearClipboardHistory 清空剪贴板历史（保留固定的条目）
func (a *ClipboardService) ClearClipboardHistory() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	n, imgs, err := a.App.DB.ClearClipboardHistory()
	if err != nil {
		return services.Fail(err)
	}
	services.RemoveClipboardThumbs(imgs)
	services.RemoveClipboardImages(imgs)
	return services.Ok(map[string]interface{}{"deleted": n})
}

// pasteAndHide 把「已写入系统剪贴板」的内容贴到刚才的前台窗口：
// 隐藏浮窗 → 等焦点切回去 → 模拟 Ctrl+V。
//
// 延迟不能省：Hide 之后目标窗口需要时间重新拿到焦点，立刻发 Ctrl+V 会丢；
// 连续粘贴时这个间隔还要再叠加一层（由前端队列控制两次调用之间的间隔）。
// 抽成公共链路是因为 PasteClipboardEntry 与「粘贴为…」都走它，各自复制一遍
// 很容易出现「一处调了间隔、另一处漏掉」。
func (a *ClipboardService) pasteAndHide(afterPaste func()) {
	a.HideClipboardWindow()
	go func() {
		defer logger.RecoverPanic("clipboard paste")
		time.Sleep(80 * time.Millisecond)
		platform.SimulatePaste()
		if afterPaste != nil {
			afterPaste()
		}
	}()
}

// PasteClipboardEntry 复制剪贴板条目并模拟 Ctrl+V 粘贴
func (a *ClipboardService) PasteClipboardEntry(id string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	entry, err := a.App.DB.GetClipboardEntry(id)
	if err != nil {
		return services.Fail(fmt.Errorf("获取剪贴板条目失败: %v", err))
	}
	hwnd := platform.ClipboardWindowHandle()
	if err := a.writeEntryToClipboard(entry, hwnd); err != nil {
		return services.Fail(err)
	}
	a.pasteAndHide(func() { _ = a.App.DB.IncrementClipboardCopyCount(id) })
	return services.Ok(nil)
}

// PasteClipboardText 把「转换后的文本」写入系统剪贴板并贴到上一个窗口。
//
// 复用 PasteClipboardEntry 的 pasteAndHide 链路（Hide + 延迟 + Ctrl+V），只是内容
// 来自前端的格式转换（纯文本 / Markdown 格式化 / JSON 美化），不再从库里取原条目，
// 因此也不递增 copy_count。写文本走 SetClipboardText 登记回环令牌，转换结果不会被
// 捕获协程当成一次新复制记进历史。
//
// 「粘贴为…」是显式要贴到别的程序的动作：主窗口入口由前端先调 HideWindow 让出焦点，
// 否则 Ctrl+V 会落到 QuickDock 自己的搜索框（handleCopy 在主窗口只复制不模拟粘贴，
// 正是为了避免这个后果）。
func (a *ClipboardService) PasteClipboardText(text string) *services.ApiResult {
	if !services.SetClipboardText(text) {
		return services.FailMsg("写入剪贴板失败：系统剪贴板可能被其他程序占用，请稍后重试")
	}
	a.pasteAndHide(nil)
	return services.Ok(nil)
}

// ===== 窗口隐藏 / 热键控制 =====
//
// 这一组此前全部无返回值：窗口没藏住、热键没挂上时前端拿不到任何信号，
// 只能静默失败。按 R11 统一改成 *services.ApiResult，调用方至少能判断成败。

// HideWindow 隐藏主窗口
func (a *ClipboardService) HideWindow() *services.ApiResult {
	a.App.Flags.Clipboard.Store(false)
	a.App.Flags.Main.Store(false)
	if win := a.App.MainWindow; win != nil {
		win.Hide()
	}
	return services.Ok(nil)
}

// HideClipboardWindow 隐藏剪贴板独立窗口
func (a *ClipboardService) HideClipboardWindow() *services.ApiResult {
	a.App.Flags.Clipboard.Store(false)
	if fn := a.App.GetClipboardWindow; fn != nil {
		if win := fn(); win != nil {
			win.Hide()
		}
	}
	return services.Ok(nil)
}

// HideNoteWindow 隐藏快捷笔记独立窗口（并复位置 noteMode 标志，保证热键开关正确）
func (a *ClipboardService) HideNoteWindow() *services.ApiResult {
	a.App.Flags.Note.Store(false)
	if fn := a.App.GetNoteWindow; fn != nil {
		if win := fn(); win != nil {
			win.Hide()
		}
	}
	return services.Ok(nil)
}

// SuspendHotkeys 暂停全局热键（如编辑热键时避免与输入框抢按键）
func (a *ClipboardService) SuspendHotkeys() *services.ApiResult {
	if a.App.SuspendHotkeysFn != nil {
		a.App.SuspendHotkeysFn()
	}
	return services.Ok(nil)
}

// ResumeHotkeys 恢复全局热键
func (a *ClipboardService) ResumeHotkeys() *services.ApiResult {
	if a.App.ResumeHotkeysFn != nil {
		a.App.ResumeHotkeysFn()
	}
	return services.Ok(nil)
}

// UpdateClipboardNote 更新剪贴板条目的备注
func (a *ClipboardService) UpdateClipboardNote(id, note string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if err := a.App.DB.UpdateClipboardNote(id, note); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// ===== 忽略来源 / 暂停捕获 =====
//
// 这组设置只回答「这次复制采不采」，不改内容、不做脱敏或加密
// （internal/cliprule 的产品决定不变）。键名唯一定义在宿主 services 包，
// 因为捕获协程（services 包）与这里的门面（services/clipboard 包）都要读，
// 各写一份字面量迟早漂移。
//
// 持久化复用 app_state 的 GetSetting/SetSetting：与规则总开关、热键等同表，
// 不新增列、不需要迁移，导出/快照也不用单独照顾。

// GetClipboardCaptureSettings 读设置。pauseUntil：<0=直到恢复，>0=到期毫秒，0=未暂停。
func (a *ClipboardService) GetClipboardCaptureSettings() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	ignored := []string{}
	if raw, err := a.App.DB.GetSetting(services.ClipboardIgnoredAppsKey); err == nil && raw != "" {
		if json.Unmarshal([]byte(raw), &ignored) != nil || ignored == nil {
			ignored = []string{}
		}
	}
	var until int64
	if raw, err := a.App.DB.GetSetting(services.ClipboardPauseUntilKey); err == nil && raw != "" {
		_, _ = fmt.Sscanf(raw, "%d", &until)
	}
	paused := until < 0 || until > time.Now().UnixMilli()
	if !paused {
		until = 0
	}
	return services.Ok(map[string]any{
		"ignoredApps": ignored,
		"paused":      paused,
		"pauseUntil":  until,
	})
}

// SetClipboardIgnoredApps 保存忽略列表。参数是 JSON 字符串数组：列表本身是结构化数据，
// 用 JSON 而不是换行分隔，避免用户输入的来源名里带换行被悄悄拆成两条。
// 这里顺手去空白、去空项、去重，让捕获侧读到的就是可直接比对的关键字。
func (a *ClipboardService) SetClipboardIgnoredApps(appsJson string) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	var apps []string
	if err := json.Unmarshal([]byte(appsJson), &apps); err != nil {
		return services.FailMsg("忽略列表格式错误")
	}
	seen := make(map[string]bool, len(apps))
	clean := make([]string, 0, len(apps))
	for _, s := range apps {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			clean = append(clean, s)
		}
	}
	b, _ := json.Marshal(clean)
	if err := a.App.DB.SetSetting(services.ClipboardIgnoredAppsKey, string(b)); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// PauseClipboardCapture 暂停捕获：minutes>0 暂停 N 分钟，minutes<=0 直到手动恢复。
// 到期时间用绝对毫秒而不是「剩余秒数」：设置页重开、应用重启后都能正确判断是否过期，
// 也不需要后台跑一个倒计时的常驻协程。
func (a *ClipboardService) PauseClipboardCapture(minutes int) *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	until := int64(-1)
	if minutes > 0 {
		until = time.Now().UnixMilli() + int64(minutes)*60_000
	}
	if err := a.App.DB.SetSetting(services.ClipboardPauseUntilKey, fmt.Sprintf("%d", until)); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// ResumeClipboardCapture 立即恢复捕获（清掉暂停窗口）。
func (a *ClipboardService) ResumeClipboardCapture() *services.ApiResult {
	if r := a.dbOK(); r != nil {
		return r
	}
	if err := a.App.DB.SetSetting(services.ClipboardPauseUntilKey, "0"); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}
