package db

import (
	"database/sql"
	"fmt"

	"quickdock/internal/logger"
)

func (d *Database) ListCollections(sceneID string) ([]Collection, error) {
	rows, err := d.ListTableWhere("collections", "scene_id = ?", sceneID)
	if err != nil {
		return nil, err
	}
	return mapSlice(rows, mapToCollection), nil
}

// CreateCollection 新建集合；workspace_id 由唯一默认空间决定，调用方不再传。
func (d *Database) CreateCollection(sceneID, name, collType, openStrategy, group string) (*Collection, error) {
	name = validateName(name)
	if name == "" {
		return nil, fmt.Errorf("集合名称不能为空")
	}
	if sceneID == "" {
		return nil, fmt.Errorf("场景 ID 不能为空")
	}
	workspaceID, err := d.defaultWorkspaceID()
	if err != nil {
		return nil, err
	}

	exists, err := d.nameExists("collections", "scene_id = ? AND name = ?", sceneID, name)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, fmt.Errorf("名称已存在")
	}

	c := &Collection{
		ID:           newID(),
		WorkspaceID:  workspaceID,
		SceneID:      sceneID,
		Name:         name,
		Type:         collType,
		GroupName:    group,
		OpenStrategy: openStrategy,
		CreatedAt:    now(),
		UpdatedAt:    now(),
	}
	err = d.BulkInsert("collections", []map[string]interface{}{structToMap(c)})
	return c, err
}

func (d *Database) UpdateCollection(id string, updates map[string]interface{}) error {
	if id == "" {
		return fmt.Errorf("id 不能为空")
	}
	if name, ok := updates["name"]; ok {
		if s, ok2 := name.(string); ok2 && validateName(s) == "" {
			return fmt.Errorf("集合名称不能为空")
		}
	}
	updates["updated_at"] = now()
	return d.updateByID("collections", id, updates)
}

func (d *Database) DeleteCollection(id string) error {
	// 级联删除 items。先在同一事务里把集合与其全部条目拍成墓碑，
	// 任一捕获失败整体回滚——不留下「删了一半」的中间态。
	return d.Transaction(func(tx *sql.Tx) error {
		colRows, err := captureRows(tx, "collections", "id = ?", id)
		if err != nil {
			return err
		}
		if len(colRows) == 0 {
			return nil
		}
		itemRows, err := captureRows(tx, "items", "collection_id = ?", id)
		if err != nil {
			return err
		}
		if err := writeTombstone(tx, "collections", id, rowLabel(colRows[0]),
			map[string][]map[string]interface{}{"collections": colRows, "items": itemRows}); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM items WHERE collection_id = ?", id); err != nil {
			logger.W("QuickDock: 删除 items 失败 (collection=%s): %v", id, err)
		}
		_, err = tx.Exec("DELETE FROM collections WHERE id = ?", id)
		return err
	})
}
