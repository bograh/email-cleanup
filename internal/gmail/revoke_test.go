package gmail

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"golang.org/x/oauth2"
)

func revokeServer(t *testing.T, status int, body string, gotToken *string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		v, _ := url.ParseQuery(string(b))
		*gotToken = v.Get("token")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	old := RevokeURL
	RevokeURL = srv.URL
	t.Cleanup(func() { RevokeURL = old })
}

func TestRevokeTokenPrefersRefreshToken(t *testing.T) {
	var got string
	revokeServer(t, 200, "", &got)
	if err := RevokeToken(context.Background(), &oauth2.Token{AccessToken: "at", RefreshToken: "rt"}); err != nil {
		t.Fatal(err)
	}
	if got != "rt" {
		t.Fatalf("revoked %q, want refresh token", got)
	}
}

func TestRevokeTokenAlreadyInvalidIsSuccess(t *testing.T) {
	var got string
	revokeServer(t, 400, `{"error":"invalid_token"}`, &got)
	if err := RevokeToken(context.Background(), &oauth2.Token{AccessToken: "at"}); err != nil {
		t.Fatalf("invalid_token should count as revoked: %v", err)
	}
	if got != "at" {
		t.Fatalf("revoked %q, want access token fallback", got)
	}
}

func TestRevokeTokenServerError(t *testing.T) {
	var got string
	revokeServer(t, 503, "down", &got)
	if err := RevokeToken(context.Background(), &oauth2.Token{AccessToken: "at"}); err == nil {
		t.Fatal("expected error")
	}
}
