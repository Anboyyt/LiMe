-- 手动识别过的 TMDB ID 不再被重扫时目录名里的 {tmdb-xxx} 覆盖。
-- 手动识别会把剧集、季、单集一起加锁。
ALTER TABLE items ADD COLUMN tmdb_locked INTEGER NOT NULL DEFAULT 0;
