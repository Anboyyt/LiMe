-- 管理员手工上传（自定义）的电影/剧集封面、背景图加锁：
-- 刮削、手动识别、本地海报重扫、海报/背景图回填都不再覆盖它们；
-- 恢复默认封面时解锁并重新按 TMDB 下载。
ALTER TABLE items ADD COLUMN poster_locked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE items ADD COLUMN backdrop_locked INTEGER NOT NULL DEFAULT 0;
