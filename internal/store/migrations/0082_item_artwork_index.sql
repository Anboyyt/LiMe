-- 面板「封面管理」只筛已加锁的少量条目：局部索引避免大库全表扫描。
CREATE INDEX IF NOT EXISTS idx_items_artwork_locked
    ON items(updated_at DESC, id)
    WHERE poster_locked = 1 OR backdrop_locked = 1;
