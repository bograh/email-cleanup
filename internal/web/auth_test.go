package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

func TestStaticAssetsServed(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.get("/static/app.js")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "renderSelection") {
		t.Fatalf("code %d", rec.Code)
	}
	if rec := env.get("/static/htmx.min.js"); rec.Code != 200 {
		t.Fatalf("htmx code %d", rec.Code)
	}
}

func TestSameOrigin(t *testing.T) {
	h := sameOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	cases := []struct {
		name, origin, referer string
		want                  int
	}{
		{"matching origin", "http://example.com", "", 204},
		{"foreign origin", "http://evil.com", "", 403},
		{"matching referer", "", "http://example.com/x", 204},
		{"foreign referer", "", "http://example.com.evil.com/", 403},
		{"no headers", "", "", 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.referer != "" {
			req.Header.Set("Referer", c.referer)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: code %d want %d", c.name, rec.Code, c.want)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != 204 {
		t.Errorf("GET should pass, got %d", rec.Code)
	}
}

func TestAuthStartRedirectsWithState(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.get("/auth/google")
	if rec.Code != http.StatusFound {
		t.Fatalf("code %d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "https://accounts.example/auth") || !strings.Contains(loc, "access_type=offline") || !strings.Contains(loc, "state=") {
		t.Fatalf("location %q", loc)
	}
	if !strings.Contains(rec.Header().Get("Set-Cookie"), stateCookie+"=") {
		t.Fatal("state cookie not set")
	}
}

func TestAuthCallbackRejectsBadState(t *testing.T) {
	env := newTestEnv(t, false)
	req := httptest.NewRequest(http.MethodGet, "/auth/callback?state=abc&code=xyz", nil)
	req.AddCookie(&http.Cookie{Name: stateCookie, Value: "different"})
	if rec := env.do(req, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestAuthCallbackStoresToken(t *testing.T) {
	env := newTestEnv(t, false)
	env.store.SetSetting(ctx, store.SettingReconnect, "1")
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_in":3600}`)
	}))
	defer tokenSrv.Close()
	env.srv.OAuth.Endpoint.TokenURL = tokenSrv.URL

	req := httptest.NewRequest(http.MethodGet, "/auth/callback?state=abc&code=xyz", nil)
	req.AddCookie(&http.Cookie{Name: stateCookie, Value: "abc"})
	rec := env.do(req, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	tok, email, err := env.store.LoadToken(ctx)
	if err != nil || email != "me@example.com" || !strings.Contains(tok, `"refresh_token":"rt"`) {
		t.Fatalf("token %q email %q err %v", tok, email, err)
	}
	if v, _ := env.store.GetSetting(ctx, store.SettingReconnect, ""); v != "0" {
		t.Fatalf("reconnect flag = %q", v)
	}
}

func TestAuthFailedClearsToken(t *testing.T) {
	env := newTestEnv(t, true)
	if env.srv.authFailed(ctx, errors.New("other")) {
		t.Fatal("non-auth error treated as auth failure")
	}
	if _, _, err := env.srv.mailbox(ctx); err != nil {
		t.Fatalf("mailbox: %v", err)
	}
	if !env.srv.authFailed(ctx, fmt.Errorf("list inbox: %w", gmail.ErrAuth)) {
		t.Fatal("wrapped ErrAuth not treated as auth failure")
	}
	if _, _, err := env.srv.mailbox(ctx); !errors.Is(err, errNotConnected) {
		t.Fatalf("token should be cleared, mailbox err = %v", err)
	}
	if v, _ := env.store.GetSetting(ctx, store.SettingReconnect, ""); v != "1" {
		t.Fatalf("reconnect flag = %q", v)
	}
}
