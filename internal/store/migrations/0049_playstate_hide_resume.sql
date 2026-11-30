-- 「从继续观看移除」标记。只影响 /Items/Resume 列表，
-- 不清播放进度、不动已看/收藏；重新播放上报进度时自动清掉。
ALTER TABLE playstates ADD COLUMN hide_from_resume INTEGER NOT NULL DEFAULT 0;
