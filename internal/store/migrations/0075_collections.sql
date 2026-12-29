-- 合集（BoxSet）：TMDB 自动系列合集 + 手动合集。
-- 合集不进 items 表：items.library_id 绑定单一媒体库，而合集跨库；
-- 这里的表只存合集自身与成员映射，API 层按需合成 BoxSet 条目。
CREATE TABLE IF NOT EXISTS collections (
    id               TEXT PRIMARY KEY,
    tmdb_id          TEXT NOT NULL DEFAULT '',
    name             TEXT NOT NULL,
    sort_name        TEXT NOT NULL DEFAULT '',
    sort_key         TEXT NOT NULL DEFAULT '',
    overview         TEXT NOT NULL DEFAULT '',
    poster_path      TEXT NOT NULL DEFAULT '',
    backdrop_path    TEXT NOT NULL DEFAULT '',
    source           TEXT NOT NULL DEFAULT 'tmdb',
    hidden           INTEGER NOT NULL DEFAULT 0,
    metadata_checked INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);

-- 同一个 TMDB 合集只保留一条记录；手动合集 tmdb_id 为空不受限制。
CREATE UNIQUE INDEX IF NOT EXISTS idx_collections_tmdb
    ON collections(tmdb_id) WHERE tmdb_id <> '';
CREATE INDEX IF NOT EXISTS idx_collections_source ON collections(source, hidden);

-- 成员映射：source=tmdb 由刮削维护，source=manual 由用户手动增删。
CREATE TABLE IF NOT EXISTS item_collections (
    item_id       TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    collection_id TEXT NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    source        TEXT NOT NULL DEFAULT 'tmdb',
    added_at      INTEGER NOT NULL,
    PRIMARY KEY (item_id, collection_id)
);

CREATE INDEX IF NOT EXISTS idx_item_collections_collection ON item_collections(collection_id, item_id);

-- 已回填过合集归属的电影（tmdb_id 变化/重置刮削时会清掉重查）。
CREATE TABLE IF NOT EXISTS item_collection_checks (
    item_id    TEXT PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    checked_at INTEGER NOT NULL
);
