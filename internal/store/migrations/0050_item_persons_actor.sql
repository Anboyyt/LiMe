-- 标记该条关联是否属于演员（Actor / GuestStar）。
-- /Persons 只列演员，避免导演、片商被 NGi 等刮削器当成演员去补头像。
ALTER TABLE item_persons ADD COLUMN is_actor INTEGER NOT NULL DEFAULT 1;
CREATE INDEX IF NOT EXISTS idx_item_persons_actor ON item_persons(name_lower, is_actor);
