-- 缺图回填的检查记录：art_checked_at 控制重试冷却，art_missing=1 表示
-- TMDB 图片列表里确实没有可用的图，待处理里不再反复展示。
ALTER TABLE items ADD COLUMN art_checked_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN art_missing INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_items_missing_art ON items(type, art_missing, art_checked_at);
