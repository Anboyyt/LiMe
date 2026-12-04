-- 媒体库 → 演员的物化映射。NGi 等第三方刮削器按 ParentId 分页拉 /Persons，
-- 原实现每页都要从全量 persons 表做相关子查询，大库单页就要几秒。
-- 这张表按库预聚合，/Persons?ParentId= 变成普通索引分页。
-- 触发器在 Go 里单独创建（EnsureLibraryPersonsIndex），随 item_persons 增删改增量维护。
CREATE TABLE IF NOT EXISTS library_persons (
    library_id TEXT NOT NULL,
    name_lower TEXT NOT NULL,
    name       TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (library_id, name_lower)
);
CREATE INDEX IF NOT EXISTS idx_library_persons_name
    ON library_persons(library_id, name COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_library_persons_lower
    ON library_persons(name_lower);
-- 已有数据一次性回填；迁移记录写入前中断会重跑，INSERT OR REPLACE 幂等。
INSERT OR REPLACE INTO library_persons (library_id, name_lower, name, created_at)
SELECT i.library_id,
       ip.name_lower,
       MIN(ip.name),
       MIN(i.created_at)
FROM item_persons ip
JOIN items i ON i.id = ip.item_id
WHERE ip.is_actor = 1
GROUP BY i.library_id, ip.name_lower;
