-- 客户端版本：登录时的 Authorization Version，用于会话卡片展示（SenPlayer 6.4.1）。
ALTER TABLE devices ADD COLUMN app_version TEXT NOT NULL DEFAULT '';
