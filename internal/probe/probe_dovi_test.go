package probe

import (
	"encoding/json"
	"testing"
)

func mustFFProbe(t *testing.T, raw string) *ffprobeResult {
	t.Helper()
	var res ffprobeResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatal(err)
	}
	return &res
}

const pqVideoJSON = `{"streams":[{"index":0,"codec_type":"video","codec_name":"hevc",
  "width":3840,"height":2160,"pix_fmt":"yuv420p10le","profile":"Main 10",
  "color_transfer":"smpte2084","color_primaries":"bt2020","color_space":"bt2020nc"}]}`

func TestConvertDoViNameHint(t *testing.T) {
	// 文件名写着 DoVi、ffprobe 没给 DOVI 配置记录：保留 DoVi 标记，不降级成 HDR10。
	res := mustFFProbe(t, pqVideoJSON)
	v := convert(res, "Movie.2025.2160p.DoVi.HEVC.mkv")[0]
	if v.VideoRange != "DoVi" || v.DvProfile != -1 {
		t.Fatalf("dovi hint no profile = range %q profile %d, want DoVi / -1", v.VideoRange, v.DvProfile)
	}
	if v.ColorTransfer != "smpte2084" {
		t.Fatalf("color transfer = %q", v.ColorTransfer)
	}

	// 文件名明确写 P5：记录 profile，但 flags 保持 0（表示来自文件名）。
	v = convert(mustFFProbe(t, pqVideoJSON), "Movie.2025.2160p.DoVi.Profile.5.HEVC.mkv")[0]
	if v.VideoRange != "DoVi" || v.DvProfile != 5 || v.RpuPresentFlag != 0 || v.BlPresentFlag != 0 {
		t.Fatalf("dovi hint p5 = %+v", v)
	}

	// 8.1 带兼容层。
	v = convert(mustFFProbe(t, pqVideoJSON), "Movie.2025.2160p.DV.P8.1.HDR.HEVC.mkv")[0]
	if v.VideoRange != "DoVi" || v.DvProfile != 8 || v.DvBlSignalCompatibilityID != 1 {
		t.Fatalf("dovi hint p8.1 = %+v", v)
	}

	// 只写 P8 不猜兼容层。
	v = convert(mustFFProbe(t, pqVideoJSON), "Movie.2025.2160p.DoVi.P8.HEVC.mkv")[0]
	if v.VideoRange != "DoVi" || v.DvProfile != -1 || v.DvBlSignalCompatibilityID != 0 {
		t.Fatalf("dovi hint p8 = %+v", v)
	}

	// 文件名没写杜比视界的 PQ 片源保持 HDR10。
	v = convert(mustFFProbe(t, pqVideoJSON), "Movie.2025.2160p.HDR10.HEVC.mkv")[0]
	if v.VideoRange != "HDR10" || v.DvProfile != 0 {
		t.Fatalf("hdr10 no hint = range %q profile %d", v.VideoRange, v.DvProfile)
	}

	// DVDRip 里的 "DV" 不能当成杜比视界。
	v = convert(mustFFProbe(t, pqVideoJSON), "Movie.2025.DVDRip.x264.mkv")[0]
	if v.VideoRange != "HDR10" || v.DvProfile != 0 {
		t.Fatalf("dvdr should not be dovi: range %q profile %d", v.VideoRange, v.DvProfile)
	}
}

func TestConvertDoViRecordWinsOverName(t *testing.T) {
	raw := `{"streams":[{"index":0,"codec_type":"video","codec_name":"hevc",
	  "width":3840,"height":2160,"pix_fmt":"yuv420p10le",
	  "color_transfer":"smpte2084","color_primaries":"bt2020","color_space":"bt2020nc",
	  "side_data_list":[{"side_data_type":"DOVI configuration record","dv_version_major":1,"dv_version_minor":0,
	  "dv_profile":8,"dv_level":6,"rpu_present_flag":1,"el_present_flag":0,"bl_present_flag":1,
	  "dv_bl_signal_compatibility_id":1}]}]}`
	// 文件名误写 P5，真实 DOVI 记录是 P8.1：以 ffprobe 记录为准。
	v := convert(mustFFProbe(t, raw), "Movie.2025.DoVi.P5.mkv")[0]
	if v.VideoRange != "DoVi" || v.DvProfile != 8 || v.DvBlSignalCompatibilityID != 1 || v.RpuPresentFlag != 1 {
		t.Fatalf("dovi record should win = %+v", v)
	}
}
