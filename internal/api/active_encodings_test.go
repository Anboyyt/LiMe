package api

import (
	"net/http"
	"testing"
)

// Jellyfin 客户端停止转码会话会 DELETE /Videos/ActiveEncodings；
// LiMe 不做转码，返回 204，不再落到 405。
func TestDeleteActiveEncodingsReturnsNoContent(t *testing.T) {
	f := newUserFixture(t)
	rr := f.do(http.MethodDelete, "/Videos/ActiveEncodings?DeviceId=dev&PlaySessionId=ps", nil, f.adminTok)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204, body=%s", rr.Code, rr.Body.String())
	}
}
