package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllowedHost(t *testing.T) {
	env := newTestEnv(t, true)
	env.srv.AllowedHosts = []string{"127.0.0.1:8080"}
	for host, want := range map[string]int{"evil.com:8080": 403, "127.0.0.1:8080": 200} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := env.do(req, nil)
		if rec.Code != want {
			t.Fatalf("host %s: code %d want %d", host, rec.Code, want)
		}
	}
}
