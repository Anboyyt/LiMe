-- 按媒体库覆盖片头片尾规则。没有这一行的库完全沿用全局设置。
-- 规则只影响自动提取和返回给客户端的结果，不删除已有 media_segments。
CREATE TABLE IF NOT EXISTS library_segment_settings (
    library_id             TEXT PRIMARY KEY REFERENCES libraries(id) ON DELETE CASCADE,
    extract_enabled        INTEGER,              -- NULL=跟随全局，0=不参与自动提取，1=参与
    intro_mode             TEXT NOT NULL DEFAULT 'auto', -- auto / fixed / off
    intro_start_offset_sec INTEGER NOT NULL DEFAULT 0,
    intro_end_offset_sec   INTEGER NOT NULL DEFAULT 0,
    intro_fixed_start_sec  INTEGER NOT NULL DEFAULT 0,
    intro_fixed_end_sec    INTEGER NOT NULL DEFAULT 0,
    outro_mode             TEXT NOT NULL DEFAULT 'auto',
    outro_start_offset_sec INTEGER NOT NULL DEFAULT 0,
    outro_end_offset_sec   INTEGER NOT NULL DEFAULT 0,
    outro_fixed_sec        INTEGER NOT NULL DEFAULT 0,
    updated_at             INTEGER NOT NULL
);
