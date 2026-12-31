package store

import "context"

// EnsureItemLastContentAdded 创建维护 items.last_episode_at 的触发器：
// Series 行的 last_episode_at 等于其 Episode 的最大 created_at（没有单集时为 0），
// 供 DateLastContentAdded 排序直接读取，不再每次查询聚合一整库 Episode。
//
// 触发器不能放迁移文件里（迁移按分号切分）。每次 Migrate 重建，覆盖所有写入路径。
func (d *DB) EnsureItemLastContentAdded(ctx context.Context) error {
	stmts := []string{
		`DROP TRIGGER IF EXISTS items_series_last_content_ai`,
		`CREATE TRIGGER items_series_last_content_ai
AFTER INSERT ON items
WHEN NEW.type = 'Series'
BEGIN
  UPDATE items SET last_episode_at = COALESCE((
    SELECT MAX(created_at) FROM items WHERE type = 'Episode' AND series_id = NEW.id
  ), 0)
  WHERE id = NEW.id AND type = 'Series';
END`,
		`DROP TRIGGER IF EXISTS items_episode_last_content_ai`,
		`CREATE TRIGGER items_episode_last_content_ai
AFTER INSERT ON items
WHEN NEW.type = 'Episode' AND NEW.series_id <> ''
BEGIN
  UPDATE items SET last_episode_at = NEW.created_at
  WHERE id = NEW.series_id AND type = 'Series' AND last_episode_at < NEW.created_at;
END`,
		`DROP TRIGGER IF EXISTS items_episode_last_content_ad`,
		`CREATE TRIGGER items_episode_last_content_ad
AFTER DELETE ON items
WHEN OLD.type = 'Episode' AND OLD.series_id <> ''
BEGIN
  UPDATE items SET last_episode_at = COALESCE((
    SELECT MAX(created_at) FROM items WHERE type = 'Episode' AND series_id = OLD.series_id
  ), 0)
  WHERE id = OLD.series_id AND type = 'Series' AND last_episode_at = OLD.created_at;
END`,
		`DROP TRIGGER IF EXISTS items_last_content_au`,
		`CREATE TRIGGER items_last_content_au
AFTER UPDATE OF created_at, series_id, type ON items
WHEN (
    (OLD.type = 'Episode' AND OLD.series_id <> '')
    OR (NEW.type = 'Episode' AND NEW.series_id <> '')
    OR NEW.type = 'Series'
  )
  AND (OLD.created_at IS NOT NEW.created_at
    OR OLD.series_id IS NOT NEW.series_id
    OR OLD.type IS NOT NEW.type)
BEGIN
  -- 旧所属剧集：单集改时间、换系列或不再算单集
  UPDATE items SET last_episode_at = COALESCE((
    SELECT MAX(created_at) FROM items WHERE type = 'Episode' AND series_id = OLD.series_id
  ), 0)
  WHERE OLD.type = 'Episode' AND OLD.series_id <> ''
    AND id = OLD.series_id AND type = 'Series';

  -- 新所属剧集：单集时间变化或换到新系列
  UPDATE items SET last_episode_at = COALESCE((
    SELECT MAX(created_at) FROM items WHERE type = 'Episode' AND series_id = NEW.series_id
  ), 0)
  WHERE NEW.type = 'Episode' AND NEW.series_id <> ''
    AND id = NEW.series_id AND type = 'Series';

  -- 剧集行自身：created_at 变化或由其他类型改成 Series
  UPDATE items SET last_episode_at = COALESCE((
    SELECT MAX(created_at) FROM items WHERE type = 'Episode' AND series_id = NEW.id
  ), 0)
  WHERE NEW.type = 'Series' AND id = NEW.id AND type = 'Series';
END`,
	}
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}
