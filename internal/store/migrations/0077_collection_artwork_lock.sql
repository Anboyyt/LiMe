-- 客户端（封面生成器）上传合集自定义封面后加锁，TMDB 回填/重刮不再覆盖。
ALTER TABLE collections ADD COLUMN poster_locked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE collections ADD COLUMN backdrop_locked INTEGER NOT NULL DEFAULT 0;
