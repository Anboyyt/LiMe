-- 剧集列表批量统计（ItemChildren / WatchProgress）：每页要算每部剧的
-- 季数、集数和已看集数。原来按 series_id 走索引后仍要回表读 type 判断，
-- 200 部剧的列表 warm 就要 300ms+；新增 (series_id, type) 覆盖索引，
-- 只扫索引即可 GROUP BY 计数（季/集统计与总集数）。
CREATE INDEX IF NOT EXISTS idx_items_series_type
    ON items(series_id, type)
    WHERE series_id <> '';
