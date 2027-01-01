-- SenPlayer 等客户端首页用 SortBy=DateLastContentAdded,DateCreated,SortName 列媒体库内容。
-- 排序表达式是 CASE WHEN type='Series' THEN COALESCE(NULLIF(last_episode_at,0),created_at) ELSE created_at END，
-- 以前没有对应索引：SQLite 只能按 type 取出整个库的候选行、逐行回表再临时排序。
-- 冷缓存下几千行随机回表要几十秒，首页同时打开十几个库时会占满读连接池，连带把
-- /Views、/Items/Counts、Resume/NextUp 和起播前的请求都拖到 10 秒以上。
-- 这里建部分表达式索引（单集走默认集列表排序，不在此列）：按索引顺序直接取前 N 条，
-- 末尾带 type 让过滤不必回表。
CREATE INDEX IF NOT EXISTS idx_items_lib_last_content_sort
ON items(
  library_id,
  (CASE WHEN type = 'Series' THEN COALESCE(NULLIF(last_episode_at, 0), created_at) ELSE created_at END) DESC,
  created_at DESC,
  sort_name DESC,
  type
)
WHERE type <> 'Episode';
