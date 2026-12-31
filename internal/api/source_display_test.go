package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"lime/internal/store"
)

func TestSourceDisplayNameIncludesPlatformAndGroup(t *testing.T) {
	s := &store.MediaSource{
		FileName: "Netflix.WEB-DL.H.264.8bit.AAC2.0-MWeb.mkv",
		Size:     598_000_000,
	}
	streams := []*store.MediaStream{{
		Type: "Video", Height: 1080, VideoRange: "SDR", FrameRate: 29,
	}}
	got := sourceDisplayName(s, streams, 5_119_000)
	want := "SDR · 1080p · 29fps · 598MB · 5.1 Mbps · Netflix · MWeb"
	if got != want {
		t.Fatalf("name = %q, want %q", got, want)
	}

	s.FileName = "Viu.WEB-DL.H.264.8bit.AAC2.0-CHDWEB.mkv"
	got = sourceDisplayName(s, streams, 1_874_000)
	if !strings.HasSuffix(got, " · Viu · CHDWEB") {
		t.Fatalf("viu name = %q", got)
	}
}

// 裁掉黑边的片源探测高度偏小，标签要用文件名/版本名的标称分辨率。
func TestSourceDisplayNamePrefersNominalResolution(t *testing.T) {
	s := &store.MediaSource{
		FileName: "哈利·波特.Harry.Potter.2026.S01E01.2160p.24fps.HMAX.WEB-DL.Dovi.P8.HDR10.H.265.10bit.mkv",
		Size:     4_053_225_742,
	}
	streams := []*store.MediaStream{{Type: "Video", Height: 1740, VideoRange: "DoVi", FrameRate: 23.976}}
	got := sourceDisplayName(s, streams, 5_000_000)
	if !strings.Contains(got, "2160p") || strings.Contains(got, "1080p") {
		t.Fatalf("2160p cropped name = %q", got)
	}

	s.FileName = "哈利·波特.Harry.Potter.2026.S01E01.1080p.24fps.HMAX.WEB-DL.SDR.H.265.10bit.mkv"
	streams = []*store.MediaStream{{Type: "Video", Height: 874, VideoRange: "SDR", FrameRate: 23.976}}
	got = sourceDisplayName(s, streams, 3_600_000)
	if !strings.Contains(got, "1080p") || strings.Contains(got, "720p") {
		t.Fatalf("1080p cropped name = %q", got)
	}

	// 文件名没有分辨率时用 VersionName 的标称分辨率。
	s = &store.MediaSource{FileName: "movie.mkv", VersionName: "2160p · DoVi · HEVC · 5.6GB"}
	got = sourceDisplayName(s, streams, 5_000_000)
	if !strings.Contains(got, "2160p") {
		t.Fatalf("version name nominal = %q", got)
	}

	// 两者都没有才回退探测高度。
	s = &store.MediaSource{FileName: "movie.mkv"}
	got = sourceDisplayName(s, streams, 5_000_000)
	if !strings.Contains(got, "720p") {
		t.Fatalf("probe height fallback = %q", got)
	}
}

func TestSourceDisplayNameWithoutLabelsKeepsOldFormat(t *testing.T) {
	s := &store.MediaSource{FileName: "Movie.2024.1080p.mkv", Size: 598_000_000}
	streams := []*store.MediaStream{{
		Type: "Video", Height: 1080, VideoRange: "SDR", FrameRate: 29,
	}}
	got := sourceDisplayName(s, streams, 5_119_000)
	want := "SDR · 1080p · 29fps · 598MB · 5.1 Mbps"
	if got != want {
		t.Fatalf("name = %q, want %q", got, want)
	}
}

func TestSourceDisplayNameUsesYAMLPatterns(t *testing.T) {
	s := &store.MediaSource{
		FileName: "剧名.2024.S01E01.1080p.WEB-DL.B-Global.H.264.AAC2.0-Amor压制组.mkv",
		Size:     598_000_000,
	}
	streams := []*store.MediaStream{{
		Type: "Video", Height: 1080, VideoRange: "SDR",
	}}
	got := sourceDisplayName(s, streams, 5_119_000)
	if !strings.Contains(got, "B-Global") || !strings.HasSuffix(got, " · B-Global · Amor压制组") {
		t.Fatalf("name = %q", got)
	}
}

func TestSourceDisplayNameWithoutProbeKeepsFileName(t *testing.T) {
	s := &store.MediaSource{
		FileName: "Netflix.WEB-DL.H.264.8bit.AAC2.0-MWeb.mkv",
		Size:     598_000_000,
	}
	got := sourceDisplayName(s, nil, 0)
	want := "Netflix.WEB-DL.H.264.8bit.AAC2.0-MWeb.mkv · Netflix · MWeb"
	if got != want {
		t.Fatalf("name = %q, want %q", got, want)
	}
}

func TestFormatSourceNameCustomCompact(t *testing.T) {
	s := &store.MediaSource{
		FileName: "Netflix.WEB-DL.H.264.8bit.AAC2.0-MWeb.mkv",
		Size:     598_000_000,
	}
	streams := []*store.MediaStream{{
		Type: "Video", Height: 1080, VideoRange: "SDR", FrameRate: 29,
	}}
	f := normalizeSourceNameFormat(sourceNameFormat{
		Fields:    []string{"resolution", "range", "bitrate", "platform", "group"},
		Separator: " | ",
		Compact:   true,
	})
	got := formatSourceName(f, s, streams, 5_119_000)
	want := "1080p | SDR | 5.1M | Netflix | MWeb"
	if got != want {
		t.Fatalf("name = %q, want %q", got, want)
	}
}

func TestSourceNameFormatAPI(t *testing.T) {
	f := newUserFixture(t)
	lib, err := f.env.db.UpsertLibrary(context.Background(), "电影", "/strm", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertItem(context.Background(), &store.Item{
		ID: "m1", LibraryID: lib.ID, ParentID: lib.ID, Type: store.TypeMovie,
		Name: "电影", SortName: "电影",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.UpsertMediaSource(context.Background(), &store.MediaSource{
		ID: "src1", ItemID: "m1", StrmPath: "/strm/m1.strm", URL: "http://x/m1",
		Container: "mkv", FileName: "Netflix.WEB-DL.H.264.8bit.AAC2.0-MWeb.mkv",
		Size: 598_000_000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.env.db.SaveProbeSuccess(context.Background(), "src1", "m1", []store.MediaStream{
		{Index: 0, Type: "Video", Codec: "h264", Height: 1080, VideoRange: "SDR", FrameRate: 29},
	}, 0); err != nil {
		t.Fatal(err)
	}

	rr := f.do(http.MethodPut, "/web/api/source-name-format", map[string]any{
		"Format": map[string]any{
			"Fields":    []string{"resolution", "range", "platform", "group"},
			"Separator": " | ",
			"Compact":   true,
		},
	}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("put = %d: %s", rr.Code, rr.Body.String())
	}

	rr = f.do(http.MethodPost, "/Items/m1/PlaybackInfo", map[string]any{}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("playback = %d: %s", rr.Code, rr.Body.String())
	}
	var info struct {
		MediaSources []struct {
			Name string `json:"Name"`
		} `json:"MediaSources"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 1 || info.MediaSources[0].Name != "1080p | SDR | Netflix | MWeb" {
		t.Fatalf("name = %+v", info.MediaSources)
	}
}
