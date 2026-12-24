-- playstates 冗余条目元数据，供 NextUp watched 直接按用户扫描，不再逐条回表 items。
-- 之前 watched 从 playstates 取 2600+ 条记录后要按 id 随机回表 items 拿 series_id/type/library，
-- 冷缓存一次 3.6s；这里加列 + 回填，触发器由 EnsurePlaystatesItemMeta 在 Go 里创建
-- （迁移文件按分号切分，放不下触发器）。
ALTER TABLE playstates ADD COLUMN series_id TEXT NOT NULL DEFAULT '';
ALTER TABLE playstates ADD COLUMN library_id TEXT NOT NULL DEFAULT '';
ALTER TABLE playstates ADD COLUMN item_type TEXT NOT NULL DEFAULT '';

-- 回填已有播放记录（线上约 4 千条）。
UPDATE playstates SET
  series_id = COALESCE((SELECT series_id FROM items WHERE items.id = playstates.item_id), ''),
  library_id = COALESCE((SELECT library_id FROM items WHERE items.id = playstates.item_id), ''),
  item_type = COALESCE((SELECT type FROM items WHERE items.id = playstates.item_id), '');
