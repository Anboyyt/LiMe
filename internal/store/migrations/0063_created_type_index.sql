-- 首页「最近添加」和 /Items/Latest 常见的多类型查询
-- （type IN (...) ORDER BY created_at DESC LIMIT N）没有合适索引时，
-- SQLite 会选 idx_items_missing_art 过滤类型再临时排序并逐行回表；
-- 大库冷缓存实测 4–7 秒。(created_at DESC, type) 按时间倒序扫描时
-- 直接从索引判断类型，只回表命中的前 N 条。
CREATE INDEX IF NOT EXISTS idx_items_created_type
    ON items(created_at DESC, type);

-- 剧集库首页「最新」：按入库时间倒序扫最近的单集，同一部剧只取第一次
-- 出现，凑够 N 部就停；覆盖索引不回表，不用 GROUP BY 整库单集。
CREATE INDEX IF NOT EXISTS idx_items_lib_type_created
    ON items(library_id, type, created_at DESC, series_id);
