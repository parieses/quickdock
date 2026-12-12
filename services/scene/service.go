// Package scene 场景门面服务。
package scene

import (
	"encoding/json"

	"quickdock/internal/logger"
	"quickdock/services"
)

// SceneEnvEntry 场景绑定的单个环境服务（持久化在 scenes.env 的 JSON 数组里）。
type SceneEnvEntry struct {
	Runtime string `json:"runtime"` // 运行时 id，如 mysql / redis
	Version string `json:"version"` // 期望版本；空=跟随当前激活版本
}

// parseSceneEnv 解析 scenes.env 字段；空串/非法 JSON 都视为「未绑定」，不报错。
func parseSceneEnv(raw string) []SceneEnvEntry {
	if raw == "" {
		return nil
	}
	var out []SceneEnvEntry
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		logger.W("QuickDock: 解析场景环境绑定失败: %v", err)
		return nil
	}
	return out
}

// SceneService 场景 CRUD 绑定服务。
type SceneService struct {
	App *services.AppService
}

// NewSceneService 创建 SceneService。
func NewSceneService(app *services.AppService) *SceneService {
	return &SceneService{App: app}
}

func (s *SceneService) dbOK() *services.ApiResult {
	return services.CheckDB(s.App.DB)
}

// ListScenes 列出全部场景。应用只剩一个空间，不再按 workspace 过滤。
func (s *SceneService) ListScenes() *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	data, err := s.App.DB.ListScenes()
	return services.Wrap(data, err)
}

// CreateScene 新建场景（归属由默认空间决定，调用方不传 workspaceID）。
func (s *SceneService) CreateScene(name, sceneType, group string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	data, err := s.App.DB.CreateScene(name, sceneType, group)
	return services.Wrap(data, err)
}

// UpdateScene 更新场景。
func (s *SceneService) UpdateScene(id string, updates map[string]interface{}) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.UpdateScene(id, updates); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// DeleteScene 删除场景。
func (s *SceneService) DeleteScene(id string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.DeleteScene(id); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// ReorderScenes 排序场景。
func (s *SceneService) ReorderScenes(orderedIDs []string) *services.ApiResult {
	if r := s.dbOK(); r != nil {
		return r
	}
	if err := s.App.DB.Reorder("scenes", orderedIDs); err != nil {
		return services.Fail(err)
	}
	return services.Ok(nil)
}

// serviceableRuntimes 返回支持服务启停的运行时 id 集合。
// 无服务能力的运行时（如 Node / Git / Composer）无法启停，场景包导入时按此过滤 env 绑定。
func (s *SceneService) serviceableRuntimes() map[string]bool {
	out := map[string]bool{}
	if s.App.Env == nil {
		return out
	}
	for _, ri := range s.App.Env.List() {
		if ri.HasService {
			out[ri.ID] = true
		}
	}
	return out
}
