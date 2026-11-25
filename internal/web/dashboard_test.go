package web

import (
	"strings"
	"testing"

	"email-cleanup/internal/store"
)

func TestDashboardShowsConnectWhenDisconnected(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.get("/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Connect Gmail") {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	env.store.SetSetting(ctx, store.SettingReconnect, "1")
	if body := env.get("/").Body.String(); !strings.Contains(body, "Reconnect Gmail") || !strings.Contains(body, "expired or was revoked") {
		t.Fatalf("reconnect banner missing: %s", body)
	}
}

func TestDashboardConnected(t *testing.T) {
	env := newTestEnv(t, true)
	body := env.get("/").Body.String()
	for _, want := range []string{"me@example.com", `id="overview"`, `id="senders"`, `id="job-status"`, `id="bulk-form"`, "Last 6 months"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
}

func TestUnknownPathIs404(t *testing.T) {
	env := newTestEnv(t, true)
	if rec := env.get("/nope"); rec.Code != 404 {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestOverviewFragment(t *testing.T) {
	env := newTestEnv(t, true)
	body := env.get("/overview").Body.String()
	if !strings.Contains(body, "No mail synced yet") {
		t.Fatalf("empty state missing: %s", body)
	}
	seedSender(t, env.store, "news@shop.com", 3, "<https://shop.com/u>", "unsubscribe")
	seedSender(t, env.store, "friend@mail.com", 1, "", "")
	body = env.get("/overview").Body.String()
	for _, want := range []string{"Inbox messages", "Safe to clean", "Promotions", "Unanalyzed", `data-category="Promotions"`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview missing %q", want)
		}
	}
}

func TestSendersFragmentAndFilters(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 3, "<https://shop.com/u>", "unsubscribe")
	seedSender(t, env.store, "friend@mail.com", 1, "", "")

	body := env.get("/senders").Body.String()
	for _, want := range []string{"news@shop.com", "friend@mail.com", "Deals from news@shop.com", "Unsubscribe", "/senders/news@shop.com/actions/trash", "90%"} {
		if !strings.Contains(body, want) {
			t.Errorf("senders missing %q", want)
		}
	}
	body = env.get("/senders?category=Promotions").Body.String()
	if !strings.Contains(body, "news@shop.com") || strings.Contains(body, "friend@mail.com") {
		t.Fatalf("category filter: %s", body)
	}
	body = env.get("/senders?q=friend").Body.String()
	if strings.Contains(body, "news@shop.com") || !strings.Contains(body, "friend@mail.com") {
		t.Fatalf("query filter: %s", body)
	}
	if body := env.get("/senders?q=zzz").Body.String(); !strings.Contains(body, "No senders match") {
		t.Fatalf("empty state: %s", body)
	}
}

func TestSamplesFragment(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "")
	body := env.get("/senders/news@shop.com/samples").Body.String()
	if !strings.Contains(body, "Subject news@shop.com-a") || !strings.Contains(body, "Snippet news@shop.com-b") {
		t.Fatalf("samples: %s", body)
	}
}
