package dovi

import "testing"

func TestParseNameHint(t *testing.T) {
	cases := []struct {
		name     string
		names    []string
		wantDoVi bool
		wantProf int
		wantComp int
	}{
		{"dovi token", []string{"Movie.2025.2160p.DoVi.HEVC.mkv"}, true, 0, 0},
		{"dolby vision", []string{"Movie 2025 Dolby.Vision HDR.mkv"}, true, 0, 0},
		{"dolbyvision", []string{"Movie.2025.DolbyVision.mkv"}, true, 0, 0},
		{"chinese", []string{"电影.2025.2160p.杜比视界.mkv"}, true, 0, 0},
		{"dv p5", []string{"Movie.2025.2160p.DV.P5.HEVC.mkv"}, true, 5, 0},
		{"dovi profile 5", []string{"Movie.2025.DoVi.Profile.5.mkv"}, true, 5, 0},
		{"p8.1", []string{"Movie.2025.2160p.DoVi.P8.1.HDR.HEVC.mkv"}, true, 8, 1},
		{"p8.2", []string{"Movie.2025.2160p.DV.P8.2.mkv"}, true, 8, 2},
		{"p8.4", []string{"Movie.2025.2160p.DoVi.P8.4.mkv"}, true, 8, 4},
		{"p8 without compat is not guessed", []string{"Movie.2025.2160p.DoVi.P8.mkv"}, true, 0, 0},
		{"p7", []string{"Movie.2025.BluRay.DoVi.P7.mkv"}, true, 7, 0},
		{"profile 10.1", []string{"Movie.DV.Profile.10.1.mkv"}, true, 10, 1},
		{"1080p is not profile", []string{"Movie.1080p.DoVi.mkv"}, true, 0, 0},
		{"dvdr", []string{"Movie.2025.DVDRip.x264.mkv"}, false, 0, 0},
		{"adventure", []string{"Movie.Adventure.2025.mkv"}, false, 0, 0},
		{"hdr10 only", []string{"Movie.2025.2160p.HDR10.HEVC.mkv"}, false, 0, 0},
		{"empty", []string{""}, false, 0, 0},
		{"merge names", []string{"renamed.mkv", "Movie.2025.DoVi.P5.mkv"}, true, 5, 0},
		{"profile needs dovi token", []string{"Movie.2025.P5.mkv"}, false, 0, 0},
	}
	for _, c := range cases {
		got := ParseNameHint(c.names...)
		if got.DoVi != c.wantDoVi || got.Profile != c.wantProf || got.Compat != c.wantComp {
			t.Errorf("%s: got %+v, want {%v %d %d}", c.name, got, c.wantDoVi, c.wantProf, c.wantComp)
		}
	}
}

func TestTitle(t *testing.T) {
	cases := []struct {
		profile, compat int
		want            string
	}{
		{0, 0, "Dolby Vision"},
		{5, 0, "Dolby Vision Profile 5"},
		{8, 1, "Dolby Vision Profile 8.1 (HDR10)"},
		{8, 2, "Dolby Vision Profile 8.2 (SDR)"},
		{8, 4, "Dolby Vision Profile 8.4 (HLG)"},
		{7, 0, "Dolby Vision Profile 7"},
	}
	for _, c := range cases {
		if got := Title(c.profile, c.compat); got != c.want {
			t.Errorf("Title(%d,%d) = %q, want %q", c.profile, c.compat, got, c.want)
		}
	}
}
