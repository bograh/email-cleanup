package web

import (
	"context"
	"errors"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

func TestDisconnectRevokesAndClearsData(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "trash")
	env.store.LogAction(ctx, store.ActionLog{SenderEmail: "news@shop.com", Action: "keep", OK: true})
	var revoked string
	env.srv.RevokeToken = func(_ context.Context, tok *oauth2.Token) error { revoked = tok.AccessToken; return nil }

	if body := env.get("/").Body.String(); !strings.Contains(body, `hx-post="/auth/disconnect"`) {
		t.Fatal("dashboard has no disconnect control")
	}

	rec := env.post("/auth/disconnect", nil, "HX-Request", "true")
	if rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("code %d headers %v body %s", rec.Code, rec.Header(), rec.Body)
	}
	if revoked != "x" {
		t.Fatalf("revoked %q", revoked)
	}
	if _, _, err := env.store.LoadToken(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("token still stored: %v", err)
	}
	if senders, _ := env.store.ListSenders(ctx, store.SenderFilter{IncludeDone: true}); len(senders) != 0 {
		t.Fatalf("cached senders left: %d", len(senders))
	}
	if logs, _ := env.store.ListActions(ctx, 10); len(logs) != 1 {
		t.Fatalf("history should be kept, got %d", len(logs))
	}
	body := env.get("/").Body.String()
	if !strings.Contains(body, "Connect Gmail") || strings.Contains(body, "expired or was revoked") {
		t.Fatalf("expected plain connect page: %s", body)
	}
}

func TestDisconnectStillSucceedsWhenRevokeFails(t *testing.T) {
	env := newTestEnv(t, true)
	env.srv.RevokeToken = func(context.Context, *oauth2.Token) error { return errors.New("google down") }
	env.post("/auth/disconnect", nil, "HX-Request", "true")
	if _, _, err := env.store.LoadToken(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("token still stored: %v", err)
	}
}

func TestDisconnectRefusedWhileJobRuns(t *testing.T) {
	env := newTestEnv(t, true)
	release := make(chan struct{})
	defer close(release)
	if err := env.runner.Start(jobs.KindAnalyze, func(context.Context, *jobs.Reporter) error { <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	rec := env.post("/auth/disconnect", nil, "HX-Request", "true")
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "job is running") {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	if _, _, err := env.store.LoadToken(ctx); err != nil {
		t.Fatalf("token should be kept: %v", err)
	}
}

func TestDisconnectCrossOriginRejected(t *testing.T) {
	env := newTestEnv(t, true)
	if rec := env.post("/auth/disconnect", nil, "Origin", "http://evil.com"); rec.Code != 403 {
		t.Fatalf("code %d", rec.Code)
	}
}
