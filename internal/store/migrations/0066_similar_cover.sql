-- v1.23.23 相似推荐覆盖索引。
-- 相似推荐打分要读评分/年份/是否有海报/是否有简介；Movie/Series 只有 2 万多条，
-- 单独维护两个 0/1 列并建部分覆盖索引，候选打分阶段完全走索引不回表
-- （冷盘随机回表几千行是之前 2-4 秒慢请求的根因）。
-- 两列由 EnsureItemSimFlags 的触发器同步（迁移文件按分号切分，放不下触发器）。
ALTER TABLE items ADD COLUMN sim_has_image INTEGER NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN sim_has_overview INTEGER NOT NULL DEFAULT 0;
UPDATE items SET
  sim_has_image = CASE WHEN image_path <> '' THEN 1 ELSE 0 END,
  sim_has_overview = CASE WHEN overview <> '' THEN 1 ELSE 0 END
WHERE type IN ('Movie', 'Series');
CREATE INDEX IF NOT EXISTS idx_items_sim_cover
    ON items(type, id, community_rating, production_year, created_at, sim_has_image, sim_has_overview)
    WHERE type IN ('Movie', 'Series');
