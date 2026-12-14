-- 最近活动：带 token 的播放、浏览请求会限频刷新这一列。
-- last_login_at 只在重新认证换 token 时更新；Jellyfin/Emby 客户端登录一次
-- 后长期复用 token，播放不重新登录，面板「最后登录」就会一直停在旧日期。
ALTER TABLE users ADD COLUMN last_active_at INTEGER;

-- 升级时先回填一次，避免用户刚部署完看到的还是旧日期：
-- 取登录、设备最近活跃、7 天内播放记录、当前播放会话里最新的一项。
UPDATE users
   SET last_active_at = NULLIF(MAX(
        COALESCE(last_login_at, 0),
        COALESCE((SELECT MAX(last_seen_at) FROM devices WHERE devices.user_id = users.id), 0),
        COALESCE((SELECT MAX(created_at) FROM playback_history WHERE playback_history.user_id = users.id), 0),
        COALESCE((SELECT MAX(updated_at) FROM playback_sessions WHERE playback_sessions.user_id = users.id), 0)
   ), 0)
 WHERE last_active_at IS NULL;
