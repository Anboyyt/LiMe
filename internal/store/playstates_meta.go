package store

import "context"

// EnsurePlaystatesItemMeta 创建 playstates 冗余元数据的同步触发器：
//   - 新写入播放记录时从 items 填 series_id / library_id / item_type；
//   - 条目元数据真正变化时同步已有播放记录（重扫相同 SET 不触发）。
//
// 触发器不能放迁移文件里（迁移按分号切分）。每次 Migrate 重建，覆盖所有写入路径。
func (d *DB) EnsurePlaystatesItemMeta(ctx context.Context) error {
	stmts := []string{
		`DROP TRIGGER IF EXISTS playstates_sync_item_ai`,
		`CREATE TRIGGER playstates_sync_item_ai
AFTER INSERT ON playstates
BEGIN
  UPDATE playstates SET
    series_id = COALESCE((SELECT series_id FROM items WHERE id = NEW.item_id), ''),
    library_id = COALESCE((SELECT library_id FROM items WHERE id = NEW.item_id), ''),
    item_type = COALESCE((SELECT type FROM items WHERE id = NEW.item_id), '')
  WHERE user_id = NEW.user_id AND item_id = NEW.item_id;
END`,
		`DROP TRIGGER IF EXISTS items_sync_playstates_au`,
		`CREATE TRIGGER items_sync_playstates_au
AFTER UPDATE OF series_id, type, library_id ON items
WHEN OLD.series_id IS NOT NEW.series_id OR OLD.type IS NOT NEW.type OR OLD.library_id IS NOT NEW.library_id
BEGIN
  UPDATE playstates SET
    series_id = COALESCE(NEW.series_id, ''),
    library_id = NEW.library_id,
    item_type = NEW.type
  WHERE item_id = NEW.id;
END`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}
