-- v1.23.23 性能优化索引。

-- ResolveTombstones 按 sha1_etag 找重新入库的片源；此前没有索引，
-- 每条 tombstone 都要全表扫 media_sources（30 万行 × 17 条 ≈ 4s），
-- 每个库扫描收尾和每次实时入库都会触发。
CREATE INDEX IF NOT EXISTS idx_media_sources_sha1
    ON media_sources(sha1_etag) WHERE sha1_etag <> '';
