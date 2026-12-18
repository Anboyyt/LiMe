-- 外部片头片尾库（TheIntroDB）查询结果缓存。
-- 每个条目只记一次查询状态和过期时间：found 按设置的天数刷新（0=永久），
-- none 负缓存 7 天，error 退避 1 小时，避免重复打外部 API。
CREATE TABLE IF NOT EXISTS segment_external_checks (
  item_id    TEXT NOT NULL,
  provider   TEXT NOT NULL,
  status     TEXT NOT NULL,        -- found / none / error
  checked_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (item_id, provider)
);
