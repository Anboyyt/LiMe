-- 默认排序（parent_index_number, index_number, sort_key）的库级单集列表覆盖索引。
-- 无 SortBy 的 Movie+Episode 递归列表之前走 idx_items_lib_type_created 后整行回表
-- 再做临时排序，大库冷盘 8–28 秒；现在先按覆盖索引取一页 id 再回表。
CREATE INDEX IF NOT EXISTS idx_items_lib_type_ep_order
    ON items(library_id, type, parent_index_number, index_number,
             COALESCE(NULLIF(sort_key, ''), sort_name), id);
