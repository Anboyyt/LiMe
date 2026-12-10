-- 快速扫描用：STRM 文件的 ctime。
-- 同步工具可能保留 mtime、且替换后的内容大小相同，只比对 mtime/size 会漏掉；
-- ctime 在文件被覆盖或原子替换时一定会变化，用户态也改不回去。
ALTER TABLE media_sources ADD COLUMN strm_ctime INTEGER NOT NULL DEFAULT 0;
