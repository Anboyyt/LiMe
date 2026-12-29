-- 管理员在面板改过自动合集名称后，TMDB 回填/重刮不再覆盖该名称。
ALTER TABLE collections ADD COLUMN name_locked INTEGER NOT NULL DEFAULT 0;
