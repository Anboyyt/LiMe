-- 合集（BoxSet）收藏：合集不在 items 表，playstates 的外键指向 items 存不下，
-- 单独建表保存「用户-合集」收藏关系。取消收藏直接删行。
CREATE TABLE IF NOT EXISTS collection_favorites (
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    collection_id TEXT NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    created_at    INTEGER NOT NULL,
    PRIMARY KEY (user_id, collection_id)
);

CREATE INDEX IF NOT EXISTS idx_collection_favorites_collection
    ON collection_favorites(collection_id);
