-- v1.23.16 性能优化索引。

-- SenPlayer/Emby 库列表 SortBy=DateLastContentAdded,DateCreated,SortName 的排序覆盖索引：
-- 查询先只取 id 排序（不再为全库候选回表读 overview/people 大字段），
-- 再按页内 20 个 id 回表取完整条目。
CREATE INDEX IF NOT EXISTS idx_items_lib_type_sort_cover
    ON items(library_id, type, created_at DESC,
             COALESCE(NULLIF(sort_key, ''), sort_name) DESC, series_id, id);

-- 启动回填 BackfillPinyin 的 sort_key 空值检查：正常库该索引为空，
-- UPDATE 不再全表扫描并长时间占住写锁。
CREATE INDEX IF NOT EXISTS idx_items_empty_sortkey
    ON items(type) WHERE sort_key = '';

-- BackfillRatingScores 只找未映射分级（NR/普遍級等），避免每次启动扫 items 主表。
CREATE INDEX IF NOT EXISTS idx_items_rating_score_zero
    ON items(official_rating) WHERE official_rating <> '' AND rating_score = 0;

-- ReferencedImagePaths 的 logo_path UNION 分支。
CREATE INDEX IF NOT EXISTS idx_items_logo_path
    ON items(logo_path) WHERE logo_path <> '';
