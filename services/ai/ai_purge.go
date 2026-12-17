package ai

// 彻底删除任务时的磁盘产物清理。
//
// DB 的删除语句只管行：任务目录（AI 自己写文件的地方）、隔离工作区、外置工具
// 结果、回滚点快照都在数据目录里，删行带不走它们。此前只有「过期 / 体积超限」
// 两条兜底，用户的真实体感是「删了几十条任务，磁盘一点没释放」。
//
// 只挂在「彻底删除」的三条路径上（回收站单条 / 清空回收站 / 墓碑过期），
// 绝不挂软删除：软删是进回收站，那一刻任务还能恢复——产物先删掉的话，恢复
// 出来的对话里图片、回滚点全是残的。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/internal/platform"
	aitools "quickdock/services/ai/tools"
)

// aiOrphanImageKeepDays 孤儿图片的保留天数。
//
// 不能一发现没人引用就删：刚写盘、消息还没落库的那几秒里它看起来就是「无人
// 引用」；删会话之后 7 天内又可能从回收站恢复，恢复出来的消息还指着同一批文件。
// 7 天足够错开这两件事，同时让这个此前完全没有清理的目录不再无限增长。
const aiOrphanImageKeepDays = 7

// purgeConvArtifacts 清掉一条任务在数据目录里的全部产物（库行由调用方删）。
//
// 由回收站的「彻底删除 / 清空 / 过期」触发（见 AppService.PurgeAIConversationFn）：
// 目录布局只有本包知道，所以逻辑留在这里、入口注入给宿主。
func (a *AIService) purgeConvArtifacts(convID string) {
	convID = strings.TrimSpace(convID)
	// 这里要做的是「按 id 删目录」，id 里出现分隔符就等于把删除范围交出去了。
	// 正常来源是 DB 里的 UUID，但这条路径删的是真文件，宁可多一行判断。
	if convID == "" || convID == "." || convID == ".." || strings.ContainsAny(convID, `/\`) {
		if convID != "" {
			logger.W("[ai] 非法会话 id，跳过产物清理 id=%q", convID)
		}
		return
	}
	// 先停掉还在跑的那一轮：否则它接着往这些目录里写，删完又被建出来。
	// 回收站里的任务多半早就停了，这里更多是防御（删一个正在回答的任务）。
	a.requestStop(convID)

	// 1) 任务目录：只删系统按 convID 分配的那一个（见 taskDirOf 的说明）。
	if dir := taskDirOf(convID); dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			logger.W("[ai] 清理任务目录失败 conv=%s dir=%s: %v", convID, dir, err)
		}
	}

	// 2) 隔离工作区：先让 git 摘掉登记项，否则 .git/worktrees 下会留下永久孤儿，
	//    之后同名路径再建工作区会被拒。
	//
	//    必须在**主工作区**发起：在要被删的那个工作区里执行，git 会以
	//    "cannot remove working tree" 拒绝（与 AIWorktreeRemove 同一个坑）。
	//    主仓库位置从 worktree 列表里取（第一项即主工作树）。
	if wt := aiWorktreePath(convID); wt != "" {
		if st, err := os.Stat(wt); err == nil && st.IsDir() {
			from := wt
			if paths, perr := aitools.GitWorktreePaths(a.aiGitDeps(), wt); perr == nil && len(paths) > 0 {
				if main := filepath.Clean(paths[0]); !strings.EqualFold(main, filepath.Clean(wt)) {
					from = main
				}
			}
			if err := aitools.GitWorktreeRemove(a.aiGitDeps(), from, wt, true); err != nil {
				logger.W("[ai] 摘除工作区登记失败 conv=%s path=%s: %v", convID, wt, err)
			}
			if err := os.RemoveAll(wt); err != nil {
				logger.W("[ai] 删除工作区目录失败 conv=%s path=%s: %v", convID, wt, err)
			}
		}
	}

	// 3) 外置工具结果：目录名是 convID 的哈希，唯一确定。
	//    专门在这里清，而不是只在保留期到点后清——那条保留期是给「忘了删」兜底的。
	aitools.PurgeToolResultsForConv(convID)

	// 4) 回滚点快照：一个会话一个父目录，整棵删。
	if root := checkpointRoot(); root != "" {
		if err := os.RemoveAll(filepath.Join(root, convID)); err != nil {
			logger.W("[ai] 清理回滚点快照失败 conv=%s: %v", convID, err)
		}
	}

	// 5) 进程内缓存：这一会话的实测水位、压缩统计、摘要失败冷却与网关会话名。
	//    不在这里删的话，这些 map 会随着「建了又删」的任务一路长下去
	//    （会话 id 不复用，条目永远不会被后续写入覆盖）。
	forgetRequestSize(convID)
	forgetCompaction(convID)
	clearSummaryFailure(convID)
	sessionNames.Delete(convID)

	logger.I("[ai] 已清理任务产物 conv=%s", convID)
}

// uploadImageNameRe 只认聊天附图的文件名（saveAIImageBytes 产出的 uuid + 扩展名）。
//
// 为什么不能见文件就清：同一目录下还有 AI 截图（shot- 前缀），它们由
// tools/computer.go 的 cleanupOldShots 滚动清理，而且引用写在消息正文/wire 的
// image_ref 里、不在 ai_messages.images 列。按「images 列没人引用」去判，
// 会把历史回放还要用的截图误删。截图自己那套清理已经有归属，这里不碰。
var uploadImageNameRe = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.(?:png|jpg|jpeg|webp|gif)$`)

// purgeOrphanAIImages 清掉 ai/images 下已经没人引用的聊天附图。
//
// 附图是 uuid 命名、与会话没有目录级归属（同一张图还可能被分叉出来的会话共用），
// 所以只能反查 ai_messages.images：把出现过的文件名收成一个集合，目录里不在
// 集合内、且超过保留期的文件才删。一次读一列、一次扫一遍目录，够用也不贵。
func purgeOrphanAIImages(database *db.Database) {
	if database == nil {
		return
	}
	// 先看目录：从没贴过图/截过图的用户连这次全表查询都不该付。
	dir := platform.AIImageDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	raws, err := database.AllAIMessageImageJSON()
	if err != nil {
		logger.W("[ai-image] 读取图片引用失败，跳过本次清理: %v", err)
		return
	}
	live := make(map[string]struct{}, len(raws))
	for _, raw := range raws {
		for _, name := range imageBasenamesOf(raw) {
			live[name] = struct{}{}
		}
	}
	cutoff := time.Now().AddDate(0, 0, -aiOrphanImageKeepDays)
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !uploadImageNameRe.MatchString(e.Name()) {
			continue
		}
		if _, ok := live[e.Name()]; ok {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.ModTime().After(cutoff) {
			continue
		}
		if rerr := os.Remove(filepath.Join(dir, e.Name())); rerr == nil {
			removed++
		}
	}
	if removed > 0 {
		logger.I("[ai-image] 已清理 %d 张无人引用的聊天图片", removed)
	}
}

// imageBasenamesOf 从一条消息的 images JSON 里取出引用到的文件名。
//
// 新旧两种布局（ai-images/ 与 ai/images/）只差目录，取文件名即可；同时认
// 正反斜杠——库里的路径在 Windows 上是反斜杠，换机器/换版本可能是正斜杠。
func imageBasenamesOf(raw string) []string {
	var items []struct {
		Kind string `json:"kind"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		// 只按「有没有 path」判，不认死 kind=="file"：老数据里 kind 可能缺省，
		// 而这里判错的代价是把还要用的图删掉——宁可多留一张，不可误删。
		if it.Kind == "url" {
			continue
		}
		name := strings.TrimSpace(it.Path)
		if name == "" {
			continue
		}
		name = strings.ReplaceAll(name, "\\", "/")
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}
