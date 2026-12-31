-- items.probed_at 记录最近一次片源探测成功写入的时间。
-- Emby 系客户端（SenPlayer 等）用条目的 DateModified 判断是否需要刷新缓存；
-- 以前探测完成只更新 media_sources / media_streams，条目修改时间不变，
-- 客户端会一直显示扫描时按文件名解析的基础轨道（只有视频 + 音频两条）。
ALTER TABLE items ADD COLUMN probed_at INTEGER NOT NULL DEFAULT 0;

-- 存量回填：已探测完成的条目取各片源最近一次状态时间（探测成功时会写 updated_at），
-- 升级后客户端感知到 DateModified 变化，重新拉取完整轨道信息。
UPDATE items SET probed_at = COALESCE((
  SELECT MAX(updated_at) FROM media_sources
  WHERE media_sources.item_id = items.id AND media_sources.probe_status = 'done'
), 0);
