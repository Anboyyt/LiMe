-- 单集在季详情里找不到匹配（TMDB 这一季没有这一集）时的检查时间。
-- 记录后按冷却期复查（新剧 7 天、老剧 30 天），避免每晚重复拉同一批季详情。
ALTER TABLE items ADD COLUMN episode_checked_at INTEGER NOT NULL DEFAULT 0;
