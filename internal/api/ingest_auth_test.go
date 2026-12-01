package api

import "testing"

func TestIngestAuthThrottle(t *testing.T) {
	h := &Handler{}
	for i := 0; i < ingestAuthFailLimit; i++ {
		if !h.ingestAuthAllowed() {
			t.Fatalf("throttled too early at %d", i)
		}
		h.noteIngestAuthFail()
	}
	if h.ingestAuthAllowed() {
		t.Fatal("expected throttle after repeated failures")
	}
	h.resetIngestAuthFail()
	if !h.ingestAuthAllowed() {
		t.Fatal("correct token should clear throttle")
	}
}
