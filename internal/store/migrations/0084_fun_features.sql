-- v1.25.0 好玩包：观影统计、追剧日历的基础表。
-- 播放记录 playback_history 只保留一周且是事件流水，撑不起年度报告；
-- 观影时长在进度上报时直接累加到这三张聚合表，只增不改。

-- 每人每天看了多少秒、看完了几部。
CREATE TABLE IF NOT EXISTS watch_daily (
    user_id TEXT NOT NULL,
    day     TEXT NOT NULL,              -- 本地日期 YYYY-MM-DD
    seconds INTEGER NOT NULL DEFAULT 0,
    plays   INTEGER NOT NULL DEFAULT 0, -- 当天看完（已播判定通过）的次数
    PRIMARY KEY (user_id, day)
);

-- 每人每年每小时段的观看时长，用于「夜猫子 / 黄金档」类统计。
CREATE TABLE IF NOT EXISTS watch_hourly (
    user_id TEXT NOT NULL,
    year    INTEGER NOT NULL,
    hour    INTEGER NOT NULL,           -- 0-23，本地时间
    seconds INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, year, hour)
);

-- 每人对每个条目累计看了多久，用于类型 / 演员 / 最爱条目聚合。
CREATE TABLE IF NOT EXISTS watch_items (
    user_id  TEXT NOT NULL,
    item_id  TEXT NOT NULL,
    seconds  INTEGER NOT NULL DEFAULT 0,
    plays    INTEGER NOT NULL DEFAULT 0,
    last_at  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, item_id)
);

CREATE INDEX IF NOT EXISTS idx_watch_items_last ON watch_items(user_id, last_at);

-- 追剧日历：剧集在 TMDB 的下一集 / 最新一集信息，刮削时顺带写入。
CREATE TABLE IF NOT EXISTS series_air (
    item_id       TEXT PRIMARY KEY,
    status        TEXT NOT NULL DEFAULT '',
    next_air_date TEXT NOT NULL DEFAULT '',
    next_season   INTEGER NOT NULL DEFAULT 0,
    next_episode  INTEGER NOT NULL DEFAULT 0,
    next_name     TEXT NOT NULL DEFAULT '',
    last_air_date TEXT NOT NULL DEFAULT '',
    last_season   INTEGER NOT NULL DEFAULT 0,
    last_episode  INTEGER NOT NULL DEFAULT 0,
    last_name     TEXT NOT NULL DEFAULT '',
    updated_at    INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_series_air_next ON series_air(next_air_date);
