-- v1.23.28 的 idx_items_lib_type_ep_order 是全局索引，优化器在剧集/单集列表等
-- 查询上也会误选它再做临时排序（库列表与「最近添加内容」明显变慢）。
-- 改为只覆盖 Movie/Episode 的部分索引：只有默认单集排序查询会命中，
-- 其他查询回到原有索引计划。
DROP INDEX IF EXISTS idx_items_lib_type_ep_order;
CREATE INDEX idx_items_lib_type_ep_order
    ON items(library_id, type, parent_index_number, index_number,
             COALESCE(NULLIF(sort_key, ''), sort_name), id)
    WHERE type IN ('Movie', 'Episode');
