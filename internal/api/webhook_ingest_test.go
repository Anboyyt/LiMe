package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIngestWebhookAuth(t *testing.T) {
	env := newTestEnv(t)
	if err := env.db.SetSetting(context.Background(), ingestWebhookTokenKey, "tok123456"); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		header map[string]string
		want   int
	}{
		{"missing", nil, http.StatusUnauthorized},
		{"wrong query", nil, http.StatusUnauthorized},
		{"bearer", map[string]string{"Authorization": "Bearer tok123456"}, http.StatusBadRequest},
		{"header", map[string]string{"X-LiMe-Token": "tok123456"}, http.StatusBadRequest},
	}
	for _, c := range cases {
		path := "/api/webhook/ingest"
		if c.name == "wrong query" {
			path += "?token=nope"
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"paths":[]}`))
		for k, v := range c.header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Fatalf("%s: status = %d, want %d (body %s)", c.name, rec.Code, c.want, rec.Body.String())
		}
	}
}
