package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSameStreamHostProbe(t *testing.T) {
	f := newUserFixture(t)

	writeHealth := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"LiMe","productVersion":"v1.0.0","version":"12.0.0","status":"ok"}`))
	}
	writeInfo := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"LocalAddress":"http://` + r.Host + `"}`))
	}

	// 直连 LiMe：有 Content-Length、没有 Vary。
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeHealth(w)
		case "/System/Info/Public":
			writeInfo(w, r)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer direct.Close()

	var out struct {
		Ok           bool
		Status       int
		Version      string
		LocalAddress string
		HostMatches  bool
		Proxied      bool
		Error        string
	}
	rr := f.do(http.MethodPost, "/web/api/same-stream/probe-host", map[string]any{"Url": direct.URL + "/"}, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Ok || out.Proxied || out.Status != http.StatusOK || !out.HostMatches {
		t.Fatalf("direct result = %+v", out)
	}
	if out.Version != "v1.0.0" {
		t.Fatalf("version = %q", out.Version)
	}

	// PanSave 特征：Vary: Accept-Encoding + chunked，没有 Content-Length。
	proxied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Accept-Encoding")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/health" {
			writeHealth(w)
		} else {
			writeInfo(w, r)
		}
		w.(http.Flusher).Flush()
	}))
	defer proxied.Close()

	rr = f.do(http.MethodPost, "/web/api/same-stream/probe-host", map[string]any{"Url": proxied.URL}, f.adminTok)
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Ok || !out.Proxied || !out.HostMatches {
		t.Fatalf("proxy result = %+v", out)
	}

	// 域名返回的不是 LiMe，不能算成功。
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"Other"}`))
	}))
	defer other.Close()
	rr = f.do(http.MethodPost, "/web/api/same-stream/probe-host", map[string]any{"Url": other.URL}, f.adminTok)
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Ok {
		t.Fatalf("non-LiMe should not be ok: %+v", out)
	}

	// 非法地址
	if rr := f.do(http.MethodPost, "/web/api/same-stream/probe-host", map[string]any{"Url": "ftp://x"}, f.adminTok); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad scheme status = %d, want 400", rr.Code)
	}

	// 普通用户不能探测
	if rr := f.do(http.MethodPost, "/web/api/same-stream/probe-host", map[string]any{"Url": direct.URL}, f.bobTok); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want 403", rr.Code)
	}
}

func TestSameStreamProbeURLSetting(t *testing.T) {
	f := newUserFixture(t)

	body := map[string]any{
		"SameStreamMode":     "auto",
		"SameStreamEntries":  "http://192.0.2.10:1886",
		"SameStreamHosts":    "ps.example.com",
		"SameStreamProbeURL": "https://ps.example.com:50021/",
	}
	if rr := f.do(http.MethodPut, "/web/api/settings", body, f.adminTok); rr.Code != http.StatusNoContent && rr.Code != http.StatusOK {
		t.Fatalf("save status = %d: %s", rr.Code, rr.Body.String())
	}

	rr := f.do(http.MethodGet, "/web/api/settings", nil, f.adminTok)
	if rr.Code != http.StatusOK {
		t.Fatalf("get status = %d: %s", rr.Code, rr.Body.String())
	}
	var out struct {
		SameStreamProbeURL string `json:"SameStreamProbeURL"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.SameStreamProbeURL != "https://ps.example.com:50021" {
		t.Fatalf("probe url = %q", out.SameStreamProbeURL)
	}
}

func TestHostPortEqual(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://example.com", "https://example.com:443", true},
		{"http://example.com", "http://example.com:80", true},
		{"https://example.com:50021", "https://example.com:50021", true},
		{"https://example.com:50021", "https://example.com", false},
		{"https://example.com", "https://other.example.com", false},
	}
	for _, c := range cases {
		if got := hostPortEqual(c.a, c.b); got != c.want {
			t.Errorf("hostPortEqual(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
