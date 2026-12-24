-- 全库范围（无 ParentId / LibraryId）的 Movie/Series 按名称排序列表。
-- 以前没有可用顺序索引，需要读整行（含 overview/people 大字段）再临时排序，
-- 大库冷请求几十毫秒到秒级；这里建只含排序键和 id 的小部分索引，
-- 查询先按索引顺序取一页 id 再回表，覆盖库列表与首页全局列表。
CREATE INDEX IF NOT EXISTS idx_items_movie_series_sort
    ON items(type, COALESCE(NULLIF(sort_key, ''), sort_name), name, id)
    WHERE type IN ('Movie', 'Series');
