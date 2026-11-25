package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

func TestTrashActionUpdatesRow(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "unsubscribe")
	rec := env.post("/senders/news@shop.com/actions/trash", nil)
	if rec.Code != 200 {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Trashed 2 messages") || !strings.Contains(body, "Cleaned") || !strings.HasPrefix(strings.TrimSpace(body), "<tbody") {
		t.Fatalf("body %s", body)
	}
	if rec.Header().Get("HX-Trigger") != "refresh-overview" {
		t.Fatalf("headers %v", rec.Header())
	}
	calls := env.mb.ModifyCalls()
	if len(calls) != 1 || len(calls[0].IDs) != 2 || calls[0].Add[0] != gmail.LabelTrash {
		t.Fatalf("calls %+v", calls)
	}
}

func TestArchiveWithFilterCheckbox(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.post("/senders/news@shop.com/actions/archive", url.Values{"filter": {"1"}})
	if f := env.mb.FilterCalls(); len(f) != 1 || f[0].Action != gmail.FilterArchive {
		t.Fatalf("filters %+v", f)
	}
}

func TestActionErrorsShowInRow(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.mb.ModifyErr = errors.New("quota exceeded")
	body := env.post("/senders/news@shop.com/actions/trash", nil).Body.String()
	if !strings.Contains(body, "quota exceeded") {
		t.Fatalf("body %s", body)
	}
}

func TestActionAuthFailureRedirects(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.mb.ModifyErr = errors.Join(gmail.ErrAuth, errors.New("revoked"))
	rec := env.post("/senders/news@shop.com/actions/trash", nil, "HX-Request", "true")
	if rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("headers %v", rec.Header())
	}
	if _, _, err := env.store.LoadToken(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("token should be cleared")
	}
}

func TestActionValidation(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	if rec := env.post("/senders/news@shop.com/actions/delete", nil); rec.Code != 400 {
		t.Fatalf("unknown action code %d", rec.Code)
	}
	if rec := env.post("/senders/news@shop.com/actions/recommended", nil); rec.Code != 400 {
		t.Fatalf("recommended single code %d", rec.Code)
	}
	if rec := env.post("/senders/nobody@x.com/actions/keep", nil); rec.Code != 404 {
		t.Fatalf("unknown sender code %d", rec.Code)
	}
}

func TestBulkConfirmAndApply(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "a@x.com", 2, "", "trash")
	seedSender(t, env.store, "b@x.com", 1, "", "archive")
	form := url.Values{"action": {"recommended"}, "senders": {"a@x.com", "b@x.com"}}

	body := env.post("/actions/bulk/confirm", form).Body.String()
	for _, want := range []string{"2 senders", "3 inbox messages", `name="senders"`, `value="recommended"`} {
		if !strings.Contains(body, want) {
			t.Errorf("confirm missing %q: %s", want, body)
		}
	}

	rec := env.post("/actions/bulk", form)
	if rec.Header().Get("HX-Trigger") != "refresh-dashboard" {
		t.Fatalf("headers %v", rec.Header())
	}
	body = rec.Body.String()
	if !strings.Contains(body, "2 succeeded") || !strings.Contains(body, "Trashed 2 messages") || !strings.Contains(body, "Archived 1 messages") {
		t.Fatalf("result %s", body)
	}
	if len(env.mb.ModifyCalls()) != 2 {
		t.Fatalf("modify calls %d", len(env.mb.ModifyCalls()))
	}
}

func TestBulkRejectsBadInput(t *testing.T) {
	env := newTestEnv(t, true)
	if rec := env.post("/actions/bulk/confirm", url.Values{"action": {"keep"}, "senders": {"a@x.com"}}); rec.Code != 400 {
		t.Fatalf("keep bulk code %d", rec.Code)
	}
	if rec := env.post("/actions/bulk/confirm", url.Values{"action": {"trash"}}); rec.Code != 400 {
		t.Fatalf("no senders code %d", rec.Code)
	}
}

func TestHistoryPage(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.post("/senders/news@shop.com/actions/keep", nil)
	body := env.get("/history").Body.String()
	if !strings.Contains(body, "news@shop.com") || !strings.Contains(body, "keep") || !strings.Contains(body, "Marked as keep") {
		t.Fatalf("history %s", body)
	}
}

func TestActionCanonicalizesSenderEmail(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.post("/senders/News@Shop.com/actions/archive", url.Values{"filter": {"1"}})
	if f := env.mb.FilterCalls(); len(f) != 1 || f[0].From != "news@shop.com" {
		t.Fatalf("filters %+v", f)
	}
	if c := env.mb.ModifyCalls(); len(c) != 1 || len(c[0].IDs) != 1 {
		t.Fatalf("modify calls %+v", c)
	}
	logs, _ := env.store.ListActions(ctx, 1)
	if len(logs) != 1 || logs[0].SenderEmail != "news@shop.com" {
		t.Fatalf("logs %+v", logs)
	}
}

func TestBulkDeduplicatesSenders(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "a@x.com", 2, "", "")
	form := url.Values{"action": {"archive"}, "senders": {"a@x.com", "A@x.com", "a@x.com"}}
	env.post("/actions/bulk", form)
	if n := len(env.mb.ModifyCalls()); n != 1 {
		t.Fatalf("modify calls %d, want 1", n)
	}
}

func TestActionsRefusedDuringSync(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "trash")
	release := make(chan struct{})
	defer close(release)
	if err := env.runner.Start(jobs.KindSync, func(context.Context, *jobs.Reporter) error { <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	rec := env.post("/senders/news@shop.com/actions/trash", nil)
	if !strings.Contains(rec.Body.String(), "A sync is running") {
		t.Fatalf("row body %s", rec.Body.String())
	}
	rec = env.post("/actions/bulk", url.Values{"action": {"trash"}, "senders": {"news@shop.com"}})
	if !strings.Contains(rec.Body.String(), "A sync is running") || !strings.Contains(rec.Body.String(), "0 succeeded") {
		t.Fatalf("bulk body %s", rec.Body.String())
	}
	if n := len(env.mb.ModifyCalls()); n != 0 {
		t.Fatalf("modify calls = %d", n)
	}
}

func TestBulkMarkupForLoadingAndPersistentSelection(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "a@x.com", 1, "", "trash")

	confirm := env.post("/actions/bulk/confirm", url.Values{"action": {"recommended"}, "senders": {"a@x.com"}}).Body.String()
	for _, want := range []string{`hx-disabled-elt="find button"`, "Applying…", "group-[.htmx-request]:flex"} {
		if !strings.Contains(confirm, want) {
			t.Errorf("confirm modal missing %q", want)
		}
	}

	table := env.get("/senders").Body.String()
	if !strings.Contains(table, `data-sender-select value="a@x.com"`) || !strings.Contains(table, `data-sender-row="a@x.com"`) {
		t.Fatalf("row selection hooks missing: %s", table)
	}
	if strings.Contains(table, `form="bulk-form"`) {
		t.Fatal("rows must not submit themselves; JS mirrors the selection into the bulk form")
	}
	if dash := env.get("/").Body.String(); !strings.Contains(dash, "data-selected-inputs") || !strings.Contains(dash, "data-clear-selection") {
		t.Fatal("bulk bar missing selection holder or Clear button")
	}
}
