-- 按媒体库覆盖的设置（元数据语言、海报语言、自动刮削、单集封面、封面样式、实时监控等）。
-- 通用 key-value 表：没有某个 key 的库完全沿用全局设置，以后加新设置不用再改表结构。
CREATE TABLE IF NOT EXISTS library_settings (
    library_id TEXT NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (library_id, key)
);
