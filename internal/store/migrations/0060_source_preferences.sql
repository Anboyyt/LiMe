-- 片源优先顺序：global 默认、user 覆盖；device 预留。
-- prefs 存 JSON（RangeOrder/Resolution/MaxHeight），便于以后扩展而不加列。
CREATE TABLE IF NOT EXISTS source_preferences (
    scope      TEXT NOT NULL,
    scope_id   TEXT NOT NULL DEFAULT '',
    prefs      TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (scope, scope_id)
);
