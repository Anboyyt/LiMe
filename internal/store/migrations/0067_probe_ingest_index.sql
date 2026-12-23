-- 夜间探测「最近入库」分支和入库探测兜底按 ingested_at 范围取待探测片源。
-- 只索引 probe_status='none' 且 ingested_at>0 的行，升级前的存量行（ingested_at=0）不进入索引。
CREATE INDEX IF NOT EXISTS idx_media_sources_ingested_pending
    ON media_sources(ingested_at)
    WHERE probe_status = 'none' AND ingested_at > 0;
