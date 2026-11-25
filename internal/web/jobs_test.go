package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

func TestSyncJobEndToEnd(t *testing.T) {
	env := newTestEnv(t, true)
	env.mb.AddInbox(gmail.MessageMeta{ID: "m1", ThreadID: "t1", From: "Shop <news@shop.com>", Subject: "Sale", Date: time.Now()})
	env.mb.AddInbox(gmail.MessageMeta{ID: "m2", ThreadID: "t2", From: "Shop <news@shop.com>", Subject: "Sale 2", Date: time.Now()})

	rec := env.post("/jobs/sync", url.Values{"window": {"3m"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="job-status"`) {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	env.runner.Wait()
	if p := env.runner.Status(); p.Err != "" {
		t.Fatalf("job error: %s", p.Err)
	}
	if q := env.mb.Queries(); len(q) != 1 || q[0] != "in:inbox newer_than:3m" {
		t.Fatalf("queries %v", q)
	}
	if w, _ := env.store.GetSetting(ctx, store.SettingWindow, ""); w != "3m" {
		t.Fatalf("window = %q", w)
	}
	s, err := env.store.GetSender(ctx, "news@shop.com")
	if err != nil || s.MessageCount != 2 {
		t.Fatalf("sender %+v err %v", s, err)
	}

	rec = env.get("/jobs/status?poll=1")
	if rec.Header().Get("HX-Trigger") != "refresh-dashboard" {
		t.Fatalf("missing refresh trigger; headers %v", rec.Header())
	}
	if strings.Contains(rec.Body.String(), "every 1s") {
		t.Fatal("finished job must stop polling")
	}
	if rec := env.get("/jobs/status"); rec.Header().Get("HX-Trigger") != "" {
		t.Fatal("non-poll status should not trigger refresh")
	}
}

func TestAnalyzeJob(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "")
	if rec := env.post("/jobs/analyze", nil); rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	env.runner.Wait()
	s, _ := env.store.GetSender(ctx, "news@shop.com")
	if s.Category != "Promotions" || s.Recommendation != "unsubscribe" {
		t.Fatalf("sender %+v", s)
	}
}

func TestJobBusyNotice(t *testing.T) {
	env := newTestEnv(t, true)
	release := make(chan struct{})
	env.runner.Start(jobs.KindSync, func(context.Context, *jobs.Reporter) error { <-release; return nil })
	rec := env.post("/jobs/analyze", nil)
	body := rec.Body.String()
	close(release)
	if !strings.Contains(body, "A job is already running") || !strings.Contains(body, "every 1s") {
		t.Fatalf("body %s", body)
	}
}

func TestSyncRequiresConnection(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.post("/jobs/sync", nil, "HX-Request", "true")
	if rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("headers %v", rec.Header())
	}
}

func TestSyncAuthFailureDisconnects(t *testing.T) {
	env := newTestEnv(t, true)
	env.mb.ListErr = errors.Join(gmail.ErrAuth, errors.New("invalid_grant"))
	env.post("/jobs/sync", nil)
	env.runner.Wait()
	if p := env.runner.Status(); !strings.Contains(p.Err, "Gmail disconnected") {
		t.Fatalf("err = %q", p.Err)
	}
	if _, _, err := env.store.LoadToken(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("token should be cleared: %v", err)
	}
	if v, _ := env.store.GetSetting(ctx, store.SettingReconnect, ""); v != "1" {
		t.Fatalf("reconnect = %q", v)
	}
}

func TestSetWindow(t *testing.T) {
	env := newTestEnv(t, true)
	if rec := env.post("/settings/window", url.Values{"window": {"1y"}}); rec.Code != 204 {
		t.Fatalf("code %d", rec.Code)
	}
	if w, _ := env.store.GetSetting(ctx, store.SettingWindow, ""); w != "1y" {
		t.Fatalf("window %q", w)
	}
	if rec := env.post("/settings/window", url.Values{"window": {"5y"}}); rec.Code != 400 {
		t.Fatalf("bad window code %d", rec.Code)
	}
	if rec := env.post("/settings/window", url.Values{"window": {"1m"}}, "Origin", "http://evil.com"); rec.Code != 403 {
		t.Fatalf("cross-origin code %d", rec.Code)
	}
}
