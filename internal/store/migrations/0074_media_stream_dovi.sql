-- 杜比视界元数据：ffprobe 的 DOVI configuration record 给出 profile/level/各 flag，
-- 用来按 Jellyfin 的 GetVideoColorRange 规则输出 VideoRangeType（DOVIWithHDR10 等）、
-- VideoDoViTitle 和 Dv* 字段。dv_profile：0 = 旧探测记录（待回填重探）、-1 = 已探测但无 DOVI 记录。
ALTER TABLE media_streams ADD COLUMN dv_version_major INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN dv_version_minor INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN dv_profile INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN dv_level INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN rpu_present_flag INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN el_present_flag INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN bl_present_flag INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN dv_bl_signal_compatibility_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_streams ADD COLUMN hdr10_plus_present INTEGER NOT NULL DEFAULT 0;
