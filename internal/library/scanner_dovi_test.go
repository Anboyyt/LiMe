package library

import (
	"testing"

	"lime/internal/strm"
)

func TestBuildStreamsDoViPlaceholder(t *testing.T) {
	// strm 解析只认 DoVi/DV 标记；文件名里的 DoVi P5 让占位轨直接带上 profile。
	streams := buildStreams(strm.Metadata{
		VideoCodec: "hevc", Width: 3840, Height: 2160, VideoRange: "HDR10",
	}, "Movie.2025.2160p.DoVi.P8.1.HEVC.mkv", "2160p · DoVi · HEVC")
	v := streams[0]
	if v.VideoRange != "DoVi" || v.DvProfile != 8 || v.DvBlSignalCompatibilityID != 1 {
		t.Fatalf("placeholder dovi = %+v", v)
	}
	if v.RpuPresentFlag != 0 || v.BlPresentFlag != 0 {
		t.Fatalf("hint profile must not fake dovi record flags: %+v", v)
	}

	// 没有 DoVi 线索的片源保持原样。
	streams = buildStreams(strm.Metadata{
		VideoCodec: "hevc", Width: 3840, Height: 2160, VideoRange: "HDR10",
	}, "Movie.2025.2160p.HDR10.HEVC.mkv", "2160p · HDR10 · HEVC")
	if streams[0].VideoRange != "HDR10" || streams[0].DvProfile != 0 {
		t.Fatalf("non-dovi placeholder = %+v", streams[0])
	}
}
