package streamrank

import "testing"

func ids(cands []Candidate) []string {
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.ID)
	}
	return out
}

func assertOrder(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestSortDefaultQualityFirst(t *testing.T) {
	cands := []Candidate{
		{ID: "sd", Height: 1080, VideoRange: "SDR"},
		{ID: "dv4k", Height: 2160, VideoRange: "DoVi"},
		{ID: "hdr4k", Height: 2160, VideoRange: "HDR10"},
	}
	Sort(cands, Policy{RangeOrder: DefaultOrder, Resolution: "first"})
	assertOrder(t, ids(cands), []string{"dv4k", "hdr4k", "sd"})
}

func TestSortCustomSDRFirst(t *testing.T) {
	cands := []Candidate{
		{ID: "dv", Height: 2160, VideoRange: "DoVi"},
		{ID: "sdr", Height: 1080, VideoRange: "SDR"},
		{ID: "hdr", Height: 2160, VideoRange: "HDR10"},
	}
	Sort(cands, Policy{
		RangeOrder: []string{"sdr", "hdr", "hdr10", "hlg", "hdr10+", "dv"},
		Resolution: "range",
	})
	assertOrder(t, ids(cands), []string{"sdr", "hdr", "dv"})
}

func TestSortDVFirstRangeModeBeatsResolution(t *testing.T) {
	cands := []Candidate{
		{ID: "sdr4k", Height: 2160, VideoRange: "SDR"},
		{ID: "dv1080", Height: 1080, VideoRange: "DoVi"},
	}
	Sort(cands, Policy{
		RangeOrder: []string{"dv", "hdr10+", "hdr10", "hlg", "hdr", "sdr"},
		Resolution: "range",
	})
	assertOrder(t, ids(cands), []string{"dv1080", "sdr4k"})

	Sort(cands, Policy{
		RangeOrder: []string{"dv", "hdr10+", "hdr10", "hlg", "hdr", "sdr"},
		Resolution: "first",
	})
	assertOrder(t, ids(cands), []string{"sdr4k", "dv1080"})
}

func TestSortMaxHeightPenalizesButKeeps(t *testing.T) {
	cands := []Candidate{
		{ID: "sdr4k", Height: 2160, VideoRange: "SDR", BitRate: 20_000_000},
		{ID: "hdr1080", Height: 1080, VideoRange: "HDR10", BitRate: 8_000_000},
	}
	Sort(cands, Policy{
		RangeOrder: DefaultOrder,
		Resolution: "first",
		MaxHeight:  1080,
	})
	assertOrder(t, ids(cands), []string{"hdr1080", "sdr4k"})
}

func TestSortUnknownRangeLast(t *testing.T) {
	cands := []Candidate{
		{ID: "unknown", Height: 1080},
		{ID: "sdr", Height: 1080, VideoRange: "SDR"},
		{ID: "dv", Height: 1080, VideoRange: "DV"},
	}
	Sort(cands, Policy{
		RangeOrder: []string{"sdr", "hdr", "hdr10", "hlg", "hdr10+", "dv"},
		Resolution: "range",
	})
	assertOrder(t, ids(cands), []string{"sdr", "dv", "unknown"})
}

func TestSortTieBreakByBitrateThenSize(t *testing.T) {
	cands := []Candidate{
		{ID: "small", Height: 1080, VideoRange: "SDR", BitRate: 5_000_000, Size: 3 << 30},
		{ID: "big", Height: 1080, VideoRange: "SDR", BitRate: 9_000_000, Size: 6 << 30},
	}
	Sort(cands, Policy{RangeOrder: DefaultOrder, Resolution: "first"})
	assertOrder(t, ids(cands), []string{"big", "small"})
}

func TestSortMaxHeightUnknownResolutionDoesNotJumpQueue(t *testing.T) {
	cands := []Candidate{
		{ID: "unknown", VideoRange: "SDR"},
		{ID: "sdr4k", Height: 2160, VideoRange: "SDR"},
		{ID: "sdr1080", Height: 1080, VideoRange: "SDR"},
	}
	Sort(cands, Policy{RangeOrder: DefaultOrder, Resolution: "first", MaxHeight: 1080})
	assertOrder(t, ids(cands), []string{"sdr1080", "sdr4k", "unknown"})
}
