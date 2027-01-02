-- 观影年报按年归属：watch_items 只存每个条目的累计值，同一部片跨年观看时，
-- 新一年的报告会把往年时长一起算进去。新增按 (用户, 年份, 条目) 聚合的表，
-- AddWatchTime 同步写入；历史数据按 last_at 的本地年份近似回填。
CREATE TABLE IF NOT EXISTS watch_item_years (
    user_id TEXT NOT NULL,
    year    INTEGER NOT NULL,
    item_id TEXT NOT NULL,
    seconds INTEGER NOT NULL DEFAULT 0,
    plays   INTEGER NOT NULL DEFAULT 0,
    last_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, year, item_id)
);

CREATE INDEX IF NOT EXISTS idx_watch_item_years_last ON watch_item_years(user_id, year, last_at);

INSERT OR IGNORE INTO watch_item_years (user_id, year, item_id, seconds, plays, last_at)
SELECT user_id,
       CAST(strftime('%Y', last_at, 'unixepoch', 'localtime') AS INTEGER),
       item_id, seconds, plays, last_at
FROM watch_items
WHERE last_at > 0;
