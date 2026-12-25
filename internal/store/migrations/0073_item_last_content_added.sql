-- 剧集「最近添加内容」排序（DateLastContentAdded）不再每次按库聚合全部 Episode。
-- Series 行维护 last_episode_at（其 Episode 的最大 created_at，没有单集为 0），
-- 查询直接 COALESCE(NULLIF(last_episode_at, 0), created_at)；触发器由
-- EnsureItemLastContentAdded 在 Go 里创建（迁移文件按分号切分，放不下触发器）。
ALTER TABLE items ADD COLUMN last_episode_at INTEGER NOT NULL DEFAULT 0;

-- 回填线上约 7 千部剧集；idx_items_series_created(series_id, created_at) 覆盖。
UPDATE items SET last_episode_at = COALESCE((
  SELECT MAX(e.created_at) FROM items e
  WHERE e.type = 'Episode' AND e.series_id = items.id
), 0)
WHERE type = 'Series';
