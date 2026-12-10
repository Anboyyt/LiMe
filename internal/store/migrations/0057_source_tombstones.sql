-- 片源被删除（或最后一个片源消失）时，把条目的播放记录/收藏和本地元数据
-- 快照下来。同名/同云盘文件重新入库时用它把旧状态迁到新条目。
CREATE TABLE IF NOT EXISTS source_tombstones (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    library_id           TEXT NOT NULL DEFAULT '',
    item_id              TEXT NOT NULL,
    item_type            TEXT NOT NULL DEFAULT '',
    strm_path            TEXT NOT NULL DEFAULT '',
    drive_id             TEXT NOT NULL DEFAULT '',
    cloud_file_id        TEXT NOT NULL DEFAULT '',
    sha1_etag            TEXT NOT NULL DEFAULT '',
    name                 TEXT NOT NULL DEFAULT '',
    original_title       TEXT NOT NULL DEFAULT '',
    tmdb_id              TEXT NOT NULL DEFAULT '',
    code                 TEXT NOT NULL DEFAULT '',
    series_id            TEXT NOT NULL DEFAULT '',
    season_id            TEXT NOT NULL DEFAULT '',
    index_number         INTEGER NOT NULL DEFAULT 0,
    parent_index_number  INTEGER NOT NULL DEFAULT 0,
    image_path           TEXT NOT NULL DEFAULT '',
    backdrop_path        TEXT NOT NULL DEFAULT '',
    overview             TEXT NOT NULL DEFAULT '',
    official_rating      TEXT NOT NULL DEFAULT '',
    people               TEXT NOT NULL DEFAULT '',
    genres               TEXT NOT NULL DEFAULT '',
    community_rating     REAL NOT NULL DEFAULT 0,
    production_year      INTEGER NOT NULL DEFAULT 0,
    removed_at           INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_source_tombstones_cloud ON source_tombstones(drive_id, cloud_file_id);
CREATE INDEX IF NOT EXISTS idx_source_tombstones_sha1 ON source_tombstones(sha1_etag);
CREATE INDEX IF NOT EXISTS idx_source_tombstones_item ON source_tombstones(item_id);

CREATE TABLE IF NOT EXISTS tombstone_playstates (
    tombstone_id   INTEGER NOT NULL REFERENCES source_tombstones(id) ON DELETE CASCADE,
    user_id        TEXT NOT NULL,
    position_ticks INTEGER NOT NULL DEFAULT 0,
    played         INTEGER NOT NULL DEFAULT 0,
    is_favorite    INTEGER NOT NULL DEFAULT 0,
    updated_at     INTEGER NOT NULL,
    PRIMARY KEY (tombstone_id, user_id)
);
