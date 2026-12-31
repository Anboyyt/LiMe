package store

import "context"

// EnsureItemSimFlags 创建维护 items.sim_has_image / sim_has_overview 的触发器。
// 和 item_genres 一样每次启动重建，覆盖所有写入路径（刮削、本地图、缺图清理）；
// 只在标记真正变化时回写，正常入库不产生额外写入。相似推荐的部分覆盖索引
// idx_items_sim_cover 依赖这两列，查询才能只读索引不回主表。
func (d *DB) EnsureItemSimFlags(ctx context.Context) error {
	stmts := []string{
		`DROP TRIGGER IF EXISTS items_sim_flags_ai`,
		`CREATE TRIGGER items_sim_flags_ai AFTER INSERT ON items
WHEN (CASE WHEN new.image_path <> '' THEN 1 ELSE 0 END) <> new.sim_has_image
  OR (CASE WHEN new.overview <> '' THEN 1 ELSE 0 END) <> new.sim_has_overview
BEGIN
    UPDATE items SET
      sim_has_image = CASE WHEN new.image_path <> '' THEN 1 ELSE 0 END,
      sim_has_overview = CASE WHEN new.overview <> '' THEN 1 ELSE 0 END
    WHERE id = new.id;
END`,
		`DROP TRIGGER IF EXISTS items_sim_flags_au`,
		`CREATE TRIGGER items_sim_flags_au AFTER UPDATE OF image_path, overview ON items
WHEN (CASE WHEN new.image_path <> '' THEN 1 ELSE 0 END) <> old.sim_has_image
  OR (CASE WHEN new.overview <> '' THEN 1 ELSE 0 END) <> old.sim_has_overview
BEGIN
    UPDATE items SET
      sim_has_image = CASE WHEN new.image_path <> '' THEN 1 ELSE 0 END,
      sim_has_overview = CASE WHEN new.overview <> '' THEN 1 ELSE 0 END
    WHERE id = new.id;
END`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}
