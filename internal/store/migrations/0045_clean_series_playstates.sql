-- 剧/季本身没有播放进度。历史版本接收了客户端把 Series 当播放项
-- 上报的数据，这些记录会混进续播和未看统计，清掉进度。
-- 注意：is_favorite 是用户数据，不能跟着进度一起删。
UPDATE playstates
SET position_ticks = 0, played = 0
WHERE is_favorite = 1
  AND item_id IN (SELECT id FROM items WHERE type IN ('Series', 'Season'));

DELETE FROM playstates
WHERE is_favorite = 0
  AND item_id IN (SELECT id FROM items WHERE type IN ('Series', 'Season'));
