package probe

import (
	"strings"
	"testing"
)

func TestFFprobeErrTextKeepsStatusAndRedactsURL(t *testing.T) {
	in := "http://192.168.5.72:16868/strm/115/drive?drive_id=1&file_id=123&pickcode=pick999" +
		"&sha1=DEADBEEF&size=1&file_name=SONE-768.mp4: Server returned 404 Not Found\n"
	got := ffprobeErrText(in)
	if !strings.Contains(got, "Server returned 404 Not Found") {
		t.Fatalf("status lost: %q", got)
	}
	for _, secret := range []string{"pickcode", "pick999", "sha1", "DEADBEEF", "http://"} {
		if strings.Contains(got, secret) {
			t.Fatalf("url/secret leaked (%s): %q", secret, got)
		}
	}
	if len(got) > 203 {
		t.Fatalf("too long: %d", len(got))
	}
}

func TestFFprobeErrTextRedactsURLWithoutStatus(t *testing.T) {
	got := ffprobeErrText("http://host/path/a.mp4?pickcode=x&sha1=y: Connection refused")
	if strings.Contains(got, "pickcode") || strings.Contains(got, "sha1") {
		t.Fatalf("secret leaked: %q", got)
	}
	if !strings.Contains(got, "Connection refused") {
		t.Fatalf("reason lost: %q", got)
	}
	if !strings.Contains(got, "http://host/path/a.mp4") {
		t.Fatalf("host/path should stay: %q", got)
	}
}

func TestClassifyProbeFailure(t *testing.T) {
	cases := []struct {
		msg  string
		want string
	}{
		{"ffprobe: Server returned 404 Not Found", failHTTP4xx},
		{"ffprobe: Server returned 503 Service Unavailable", failHTTP5xx},
		{"ffprobe: [tcp] Connection to tcp://127.0.0.1:12366 failed: Connection refused", failConnect},
		{"ffprobe timeout after 30s", failTimeout},
		{"database is locked (5) (SQLITE_BUSY)", failDBBusy},
		{"decode ffprobe output: unexpected end of JSON input", failDecode},
		{"something else", failOther},
	}
	for _, c := range cases {
		if got := classifyProbeFailure(errString(c.msg)); got != c.want {
			t.Fatalf("classify %q = %q, want %q", c.msg, got, c.want)
		}
	}
}

func TestProbeFailTrackerRateLimit(t *testing.T) {
	tr := newProbeFailTracker()
	for i := 0; i < 4; i++ {
		_, logNow := tr.note(failHTTP4xx, "item", "Server returned 404 Not Found")
		if want := i < 3; logNow != want {
			t.Fatalf("note #%d logNow=%v want %v", i+1, logNow, want)
		}
	}
	if got := tr.total(); got != 4 {
		t.Fatalf("total = %d", got)
	}
	if got := tr.summary(3); !strings.Contains(got, "http_4xx=4") {
		t.Fatalf("summary = %q", got)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
