package scrape

import "testing"

func TestNormalizeBackdropSize(t *testing.T) {
	ok := []string{"w780", "w1280", "original", "W1280", " original "}
	for _, v := range ok {
		if _, valid := normalizeBackdropSize(v); !valid {
			t.Errorf("normalizeBackdropSize(%q) should be valid", v)
		}
	}
	bad := []string{"", "w500", "w300", "huge", "1920"}
	for _, v := range bad {
		if _, valid := normalizeBackdropSize(v); valid {
			t.Errorf("normalizeBackdropSize(%q) should be invalid", v)
		}
	}
	if v, _ := normalizeBackdropSize("W1280"); v != "w1280" {
		t.Errorf("uppercase should normalize to lowercase, got %q", v)
	}
}
