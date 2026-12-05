package scene

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quickdock/internal/db"
	"quickdock/internal/logger"
	"quickdock/services"
)

// 场景的声明式表示（导出为 quickdock-scene.json，可放进项目仓库随代码走）。
//
// 设计约束：只承载「声明」，不承载「身份」。id / workspaceId / usageCount /
// createdAt / updatedAt / favorite / unbound 一律不导出——它们要么在导入目标端
// 必须重新生成（id 冲突），要么是纯本机统计（usageCount 串味、favorite 是个人偏好）。
//
// 排列顺序单独说明：不导出 sort 字段——数组位置本身就是顺序，多带一个数字只会
// 出现「数字说 3、位置却在 0」的矛盾。数组顺序依赖 db 层默认排序
// （orderByClause 给出的 `ORDER BY sort ASC, created_at ASC`），导入端按数组下标
// 重排 sort，与导出顺序互为逆操作。portable_test.go 的往返用例锁住了这一点。

const (
	scenePackageSchema  = "quickdock/scene@1"
	scenePackageVersion = 1

	// 合并策略只按「名字」取舍：不比较、不覆盖任何字段，避免「两边的描述/图标
	// 谁赢」这种字段级冲突。想要字段级合并的用户应该先导出再手工整理。
	ImportStrategySkip   = "skip"   // 同名实体沿用目标端已有的，跳过包里的同名副本
	ImportStrategyRename = "rename" // 同名实体追加后缀后新建
)

// ScenePackage 一个可导出/导入的场景包。
type ScenePackage struct {
	Schema      string           `json:"$schema"`
	Version     int              `json:"version"`
	ExportedAt  string           `json:"exportedAt"`
	Scene       SceneSpec        `json:"scene"`
	Collections []CollectionSpec `json:"collections"`
}

// SceneSpec 场景自身的声明。
type SceneSpec struct {
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	Description string          `json:"description,omitempty"`
	Icon        string          `json:"icon,omitempty"`
	Color       string          `json:"color,omitempty"`
	Group       string          `json:"group,omitempty"`
	Env         []SceneEnvEntry `json:"env"`
}

// CollectionSpec 集合声明（含其下条目）。
type CollectionSpec struct {
	Name         string     `json:"name"`
	Type         string     `json:"type"`
	Description  string     `json:"description,omitempty"`
	Icon         string     `json:"icon,omitempty"`
	Color        string     `json:"color,omitempty"`
	Group        string     `json:"group,omitempty"`
	OpenStrategy string     `json:"openStrategy,omitempty"`
	Items        []ItemSpec `json:"items"`
}

// ItemSpec 条目声明。字段与 db.CollectionItem 的「声明性字段」一一对应，
// 刻意不含 icon 之外的运行时字段（pluginData 等属于插件私有状态，不跨机器搬）。
type ItemSpec struct {
	Name             string `json:"name"`
	Type             string `json:"type"`
	Value            string `json:"value"`
	WorkingDirectory string `json:"workingDirectory,omitempty"`
	Tool             string `json:"tool,omitempty"`
	Args             string `json:"args,omitempty"`
	Icon             string `json:"icon,omitempty"`
	Color            string `json:"color,omitempty"`
	Remark           string `json:"remark,omitempty"`
}

// SceneImportResult 导入结果摘要，供前端回显「建了多少 / 最终叫什么」。
type SceneImportResult struct {
	SceneID string `json:"sceneId"`
	// SceneName 是 dedupeName 之后真正落库的场景名（重名时带「 (导入)」后缀）。
	SceneName string `json:"sceneName"`
	// FinalName 与 SceneName 同值，显式给 UI 一个「已作为 <最终名> 新建」的字段，
	// 免得调用方误把包里的原始名字当成落库名字。
	FinalName    string   `json:"finalName"`
	Collections  int      `json:"collections"`
	Items        int      `json:"items"`
	SkippedEnv   []string `json:"skippedEnv"`
	Merged       bool     `json:"merged,omitempty"`       // 仅 SceneImportMerge：沿用了目标端已有场景
	SkippedNames []string `json:"skippedNames,omitempty"` // 仅 SceneImportMerge(skip)：未覆盖的同名实体
	RenamedNames []string `json:"renamedNames,omitempty"` // 仅 SceneImportMerge(rename)：改名后新建的实体
}

// buildScenePackage 把库里某场景组装成可序列化的包。
func (s *SceneService) buildScenePackage(sceneID string) (*ScenePackage, error) {
	sc, err := s.App.DB.GetScene(sceneID)
	if err != nil {
		return nil, err
	}
	colls, err := s.App.DB.ListCollections(sceneID)
	if err != nil {
		return nil, err
	}
	pkg := &ScenePackage{
		Schema:      scenePackageSchema,
		Version:     scenePackageVersion,
		ExportedAt:  time.Now().Format(time.RFC3339),
		Scene:       SceneSpec{Name: sc.Name, Type: sc.Type, Description: sc.Description, Icon: sc.Icon, Color: sc.Color, Group: sc.GroupName, Env: parseSceneEnv(sc.Env)},
		Collections: make([]CollectionSpec, 0, len(colls)),
	}
	if pkg.Scene.Env == nil {
		pkg.Scene.Env = []SceneEnvEntry{} // 回传空数组而非 null，便于手写/对比
	}
	// ListCollections / ListItems 已由 db 层默认按 sort 升序返回，此处不再重复排序。
	for _, c := range colls {
		items, err := s.App.DB.ListItems(c.ID)
		if err != nil {
			return nil, err
		}
		cs := CollectionSpec{
			Name: c.Name, Type: c.Type, Description: c.Description,
			Icon: c.Icon, Color: c.Color, Group: c.GroupName, OpenStrategy: c.OpenStrategy,
			Items: make([]ItemSpec, 0, len(items)),
		}
		for _, it := range items {
			cs.Items = append(cs.Items, ItemSpec{
				Name: it.Name, Type: it.Type, Value: it.Value,
				WorkingDirectory: it.WorkingDirectory, Tool: it.Tool, Args: it.Args,
				Icon: it.Icon, Color: it.Color, Remark: it.Remark,
			})
		}
		pkg.Collections = append(pkg.Collections, cs)
	}
	return pkg, nil
}

// SceneExport 把场景导出为 JSON 文件到 path（由前端的保存对话框提供）。
func (s *SceneService) SceneExport(sceneID, path string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if path == "" {
		return services.FailMsg("导出路径为空")
	}
	pkg, err := s.buildScenePackage(sceneID)
	if err != nil {
		return services.Fail(err)
	}
	data, err := json.MarshalIndent(pkg, "", "  ")
	if err != nil {
		return services.Fail(err)
	}
	data = append(data, '\n')
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return services.FailMsg("创建导出目录失败: " + err.Error())
		}
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		return services.FailMsg("写入文件失败: " + err.Error())
	}
	items := 0
	for _, c := range pkg.Collections {
		items += len(c.Items)
	}
	logger.I("[scene] 导出场景 %s → %s (集合 %d / 条目 %d)", sceneID, path, len(pkg.Collections), items)
	return services.Ok(map[string]interface{}{
		"path":        path,
		"collections": len(pkg.Collections),
		"items":       items,
	})
}

// ---- 导入共用管道 ----

// loadScenePackage 读文件、校验版本与必填字段。两个导入入口共用，
// 避免一条路径补了校验、另一条漏掉。
func (s *SceneService) loadScenePackage(path string) (*ScenePackage, error) {
	if path == "" {
		return nil, fmt.Errorf("导入路径为空")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取文件失败: %w", err)
	}
	var pkg ScenePackage
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return nil, fmt.Errorf("不是有效的场景文件: %w", err)
	}
	if pkg.Version > scenePackageVersion {
		return nil, fmt.Errorf("场景文件版本 %d 高于当前支持的 %d，请升级 QuickDock", pkg.Version, scenePackageVersion)
	}
	if strings.TrimSpace(pkg.Scene.Name) == "" {
		return nil, fmt.Errorf("场景文件缺少场景名称")
	}
	return &pkg, nil
}

// dedupeName 返回 taken 里未被占用的名字：重名时依次尝试「名称 (导入)」
// 「名称 (导入 2)」…一个文件重复导入多次也不会失败。
func dedupeName(base string, taken map[string]bool) (string, error) {
	base = strings.TrimSpace(base)
	if !taken[base] {
		return base, nil
	}
	first := base + " (导入)"
	if !taken[first] {
		return first, nil
	}
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s (导入 %d)", base, i)
		if !taken[cand] {
			return cand, nil
		}
	}
	return "", fmt.Errorf("同名实体过多，无法生成唯一名称")
}

// takenNames 把一组实体名收成去重用的集合。
func takenNames(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

// uniqueSceneName 是 dedupeName 的场景专用入口（保留给既有调用方/测试）。
func (s *SceneService) uniqueSceneName(base string) (string, error) {
	list, err := s.App.DB.ListScenes()
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(list))
	for _, sc := range list {
		names = append(names, sc.Name)
	}
	return dedupeName(base, takenNames(names))
}

// envKeep 只保留目标端确实支持服务的运行时，其余记入 skipped 回显——
// 跨机器导入时目标端没装某个运行时是常态，不该让整包失败。
func (s *SceneService) envKeep(entries []SceneEnvEntry) ([]SceneEnvEntry, []string) {
	skipped := []string{}
	keep := make([]SceneEnvEntry, 0, len(entries))
	known := s.serviceableRuntimes()
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Runtime == "" || seen[e.Runtime] {
			continue
		}
		if !known[e.Runtime] {
			skipped = append(skipped, e.Runtime)
			continue
		}
		seen[e.Runtime] = true
		keep = append(keep, e)
	}
	return keep, skipped
}

// createScene 建场景并补齐声明字段 + 环境绑定。
func (s *SceneService) createScene(name string, spec SceneSpec, env []SceneEnvEntry) (*db.Scene, error) {
	sceneType := strings.TrimSpace(spec.Type)
	if sceneType == "" {
		sceneType = "通用"
	}
	sc, err := s.App.DB.CreateScene(name, sceneType, spec.Group)
	if err != nil {
		return nil, err
	}
	envRaw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	if err := s.App.DB.UpdateScene(sc.ID, map[string]interface{}{
		"description": spec.Description,
		"icon":        spec.Icon,
		"color":       spec.Color,
		"env":         string(envRaw),
	}); err != nil {
		return nil, err
	}
	return sc, nil
}

// createCollection 建集合并补齐声明字段。附加字段失败只记日志：
// 集合本体已建好，不该因为一个可选字段把整个包中断。
func (s *SceneService) createCollection(sceneID, name string, ci int, cs CollectionSpec) (*db.Collection, error) {
	collType := strings.TrimSpace(cs.Type)
	if collType == "" {
		collType = "目录集合"
	}
	c, err := s.App.DB.CreateCollection(sceneID, name, collType, cs.OpenStrategy, cs.Group)
	if err != nil {
		return nil, err
	}
	if err := s.App.DB.UpdateCollection(c.ID, map[string]interface{}{
		"description": cs.Description, "icon": cs.Icon, "color": cs.Color, "sort": ci,
	}); err != nil {
		logger.W("QuickDock: 导入集合 %q 附加字段失败: %v", name, err)
	}
	return c, nil
}

// createItem 建条目并补齐声明字段；失败语义同 createCollection。
func (s *SceneService) createItem(collectionID, name string, ii int, it ItemSpec) error {
	created, err := s.App.DB.CreateItem(collectionID, name, it.Type, it.Value)
	if err != nil {
		return err
	}
	extra := map[string]interface{}{"sort": ii}
	if it.WorkingDirectory != "" {
		extra["working_directory"] = it.WorkingDirectory
	}
	if it.Tool != "" {
		extra["tool"] = it.Tool
	}
	if it.Args != "" {
		extra["args"] = it.Args
	}
	if it.Icon != "" {
		extra["icon"] = it.Icon
	}
	if it.Color != "" {
		extra["color"] = it.Color
	}
	if it.Remark != "" {
		extra["remark"] = it.Remark
	}
	if err := s.App.DB.UpdateItem(created.ID, extra); err != nil {
		logger.W("QuickDock: 导入条目 %q 附加字段失败: %v", name, err)
	}
	return nil
}

// collectionName / itemName 处理空名字：集合按序号补名，条目空名直接跳过。
func collectionName(cs CollectionSpec, ci int) string {
	if n := strings.TrimSpace(cs.Name); n != "" {
		return n
	}
	return fmt.Sprintf("集合 %d", ci+1)
}

// SceneImport 从 JSON 文件导入场景到指定工作空间。
//
// 语义：总是新建，不做合并。理由——合并需要「按名字匹配 + 逐字段取舍」的冲突
// 策略，而条目 name 在集合内唯一，用户改过名就对不上，静默合并比新建更危险。
// 需要按名字复用已有实体时用 SceneImportMerge，策略由调用方显式指定。
// 同名场景/集合由 dedupeName 追加后缀，导入永远不会因重名失败；返回的
// FinalName 就是落库的最终名，UI 直接回显即可。
func (s *SceneService) SceneImport(path string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	pkg, err := s.loadScenePackage(path)
	if err != nil {
		return services.Fail(err)
	}
	name, err := s.uniqueSceneName(pkg.Scene.Name)
	if err != nil {
		return services.Fail(err)
	}
	env, skipped := s.envKeep(pkg.Scene.Env)
	sc, err := s.createScene(name, pkg.Scene, env)
	if err != nil {
		return services.Fail(err)
	}

	collCount, itemCount := 0, 0
	for ci, cs := range pkg.Collections {
		collName := collectionName(cs, ci)
		c, err := s.createCollection(sc.ID, collName, ci, cs)
		if err != nil {
			logger.W("QuickDock: 导入集合 %q 失败，跳过: %v", collName, err)
			continue
		}
		collCount++
		for ii, it := range cs.Items {
			itName := strings.TrimSpace(it.Name)
			if itName == "" || it.Type == "" {
				continue
			}
			if err := s.createItem(c.ID, itName, ii, it); err != nil {
				logger.W("QuickDock: 导入条目 %q 失败，跳过: %v", itName, err)
				continue
			}
			itemCount++
		}
	}
	logger.I("[scene] 导入场景 %q (集合 %d / 条目 %d / 跳过环境 %v)", name, collCount, itemCount, skipped)
	return services.Ok(SceneImportResult{
		SceneID: sc.ID, SceneName: name, FinalName: name,
		Collections: collCount, Items: itemCount, SkippedEnv: skipped,
	})
}

// SceneImportMerge 从 JSON 文件合并场景到指定工作空间。
//
// 与 SceneImport 的唯一区别是按「名字」复用已有实体：同名实体在 strategy=skip
// 时沿用目标端那份（包里的字段一律不覆盖），在 strategy=strategyRename 时
// 追加后缀新建。只按名字取舍，不引入任何字段级冲突处理。
//
// strategy 只接受 skip / rename，空串也拒绝——这是显式选择的入口，
// 不应该悄悄退化成某一种语义。
func (s *SceneService) SceneImportMerge(path, strategy string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if strategy != ImportStrategySkip && strategy != ImportStrategyRename {
		return services.FailMsg("合并策略只能是 skip 或 rename")
	}
	pkg, err := s.loadScenePackage(path)
	if err != nil {
		return services.Fail(err)
	}

	env, skipped := s.envKeep(pkg.Scene.Env)
	res := SceneImportResult{SkippedEnv: skipped}
	baseName := strings.TrimSpace(pkg.Scene.Name)

	// 场景层：skip 复用同名场景（连字段和环境都不动）；rename 走 dedupeName 新建。
	scenes, err := s.App.DB.ListScenes()
	if err != nil {
		return services.Fail(err)
	}
	sceneNames := make([]string, 0, len(scenes))
	var existing, sc *db.Scene
	for i := range scenes {
		sceneNames = append(sceneNames, scenes[i].Name)
		if scenes[i].Name == baseName && existing == nil {
			existing = &scenes[i]
		}
	}
	if existing != nil && strategy == ImportStrategySkip {
		sc = existing
		res.Merged = true
		res.SkippedNames = append(res.SkippedNames, baseName)
	} else {
		name := baseName
		if existing != nil {
			name, err = dedupeName(baseName, takenNames(sceneNames))
			if err != nil {
				return services.Fail(err)
			}
			res.RenamedNames = append(res.RenamedNames, name)
		}
		sc, err = s.createScene(name, pkg.Scene, env)
		if err != nil {
			return services.Fail(err)
		}
	}
	res.SceneID, res.SceneName, res.FinalName = sc.ID, sc.Name, sc.Name

	// 集合 / 条目层：在选定的场景里按名字复用同名容器，再把不冲突的声明补进去。
	colls, err := s.App.DB.ListCollections(sc.ID)
	if err != nil {
		return services.Fail(err)
	}
	collByName := map[string]*db.Collection{}
	for i := range colls {
		collByName[colls[i].Name] = &colls[i]
	}
	for ci, cs := range pkg.Collections {
		collName := collectionName(cs, ci)
		coll := collByName[collName]
		if coll != nil && strategy == ImportStrategySkip {
			res.SkippedNames = append(res.SkippedNames, collName)
		} else {
			if coll != nil {
				names := make([]string, 0, len(collByName))
				for n := range collByName {
					names = append(names, n)
				}
				collName, err = dedupeName(collName, takenNames(names))
				if err != nil {
					return services.Fail(err)
				}
				res.RenamedNames = append(res.RenamedNames, collName)
			}
			coll, err = s.createCollection(sc.ID, collName, ci, cs)
			if err != nil {
				logger.W("QuickDock: 合并集合 %q 失败，跳过: %v", collName, err)
				continue
			}
			collByName[collName] = coll
		}
		res.Collections++

		items, err := s.App.DB.ListItems(coll.ID)
		if err != nil {
			return services.Fail(err)
		}
		itemByName := map[string]bool{}
		for _, it := range items {
			itemByName[it.Name] = true
		}
		for ii, it := range cs.Items {
			itName := strings.TrimSpace(it.Name)
			if itName == "" || it.Type == "" {
				continue
			}
			if itemByName[itName] && strategy == ImportStrategySkip {
				res.SkippedNames = append(res.SkippedNames, itName)
				continue
			}
			if itemByName[itName] {
				names := make([]string, 0, len(itemByName))
				for n := range itemByName {
					names = append(names, n)
				}
				itName, err = dedupeName(itName, takenNames(names))
				if err != nil {
					return services.Fail(err)
				}
				res.RenamedNames = append(res.RenamedNames, itName)
			}
			if err := s.createItem(coll.ID, itName, ii, it); err != nil {
				logger.W("QuickDock: 合并条目 %q 失败，跳过: %v", itName, err)
				continue
			}
			itemByName[itName] = true
			res.Items++
		}
	}
	logger.I("[scene] 合并场景 %q (策略 %s / 集合 %d / 条目 %d / 跳过 %v / 改名 %v)",
		res.FinalName, strategy, res.Collections, res.Items, res.SkippedNames, res.RenamedNames)
	return services.Ok(res)
}
