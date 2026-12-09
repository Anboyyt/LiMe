-- 快速扫描用：同目录本地元数据/图片的签名。
-- STRM 本身没变但 NFO/海报后到时，靠它触发重新解析。
ALTER TABLE media_sources ADD COLUMN meta_sig TEXT NOT NULL DEFAULT '';
