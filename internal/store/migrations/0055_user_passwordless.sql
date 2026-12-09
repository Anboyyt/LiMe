-- 按账号开启的无密码登录：1=仅允许 IPv4 局域网、无需密码。
-- 默认 0，已有账号行为完全不变。
ALTER TABLE users ADD COLUMN passwordless INTEGER NOT NULL DEFAULT 0;
