package api

import "testing"

func TestVersionNewer(t *testing.T) {
	cases := []struct {
		current, latest string
		want            bool
	}{
		{"v1.6.3", "v1.6.5", true},
		{"v1.6.3", "v1.6.3", false},
		{"v1.6.10", "v1.6.9", false},
		{"v1.6.9", "v1.6.10", true},
		{"v1.10.0", "v1.9.9", false},
		{"dev", "v9.9.9", false},
		{"", "v1.0.0", false},
		{"v1.6.3", "garbage", false},
		{"v1.6.3-rc1", "v1.6.3", false},
	}
	for _, c := range cases {
		if got := versionNewer(c.current, c.latest); got != c.want {
			t.Errorf("versionNewer(%q, %q) = %v, want %v", c.current, c.latest, got, c.want)
		}
	}
}

func TestParseVersion(t *testing.T) {
	v, ok := parseVersion("v1.6.3")
	if !ok || v != [3]int{1, 6, 3} {
		t.Fatalf("got %v ok=%v", v, ok)
	}
	if _, ok := parseVersion("1.6"); ok {
		t.Fatal("two-part version should fail")
	}
}
