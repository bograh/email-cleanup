package actions

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/gmail/gmailfake"
	"email-cleanup/internal/store"
)

var ctx = context.Background()

func setup(t *testing.T) (*Service, *store.Store, *gmailfake.Fake) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := gmailfake.New("me@example.com")
	return NewService(st, fake), st, fake
}

func seed(t *testing.T, st *store.Store, sender string, ids []string, lu, lup, rec string) {
	t.Helper()
	for i, id := range ids {
		if err := st.InsertMessage(ctx, store.Message{ID: id, ThreadID: "t" + id, SenderEmail: sender, Subject: "s",
			Date: time.Now().Add(-time.Duration(i) * time.Hour), ListUnsubscribe: lu, ListUnsubscribePost: lup}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
	if rec != "" {
		if err := st.SaveAnalysis(ctx, sender, store.Analysis{Category: "Promotions", Summary: "x", Recommendation: rec, Confidence: 0.9}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

func lastLog(t *testing.T, st *store.Store) store.ActionLog {
	t.Helper()
	logs, err := st.ListActions(ctx, 1)
	if err != nil || len(logs) != 1 {
		t.Fatalf("logs %v err %v", logs, err)
	}
	return logs[0]
}

func TestParseKind(t *testing.T) {
	if k, ok := ParseKind("filter_trash"); !ok || k != FilterTrash {
		t.Fatal("filter_trash")
	}
	if _, ok := ParseKind("delete"); ok {
		t.Fatal("delete should be invalid")
	}
}

func TestTrash(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1", "m2"}, "", "", "")
	res := svc.Apply(ctx, "news@shop.com", Trash)
	if !res.OK || res.Messages != 2 || res.Detail != "Trashed 2 messages" {
		t.Fatalf("res = %+v", res)
	}
	calls := fake.ModifyCalls()
	want := gmailfake.ModifyCall{IDs: []string{"m1", "m2"}, Add: []string{gmail.LabelTrash}, Remove: []string{gmail.LabelInbox}}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], want) {
		t.Fatalf("calls = %+v", calls)
	}
	s, _ := st.GetSender(ctx, "news@shop.com")
	if s.Status != store.StatusCleaned || s.MessageCount != 0 {
		t.Fatalf("sender = %+v", s)
	}
	if l := lastLog(t, st); l.Action != "trash" || !l.OK || l.MessageCount != 2 {
		t.Fatalf("log = %+v", l)
	}
}

func TestArchiveWithFilter(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "", "", "")
	res := svc.Apply(ctx, "news@shop.com", FilterArchive)
	if !res.OK || res.Action != FilterArchive || !strings.HasPrefix(res.Detail, "Filter created") {
		t.Fatalf("res = %+v", res)
	}
	if f := fake.FilterCalls(); len(f) != 1 || f[0] != (gmailfake.FilterCall{From: "news@shop.com", Action: gmail.FilterArchive}) {
		t.Fatalf("filters = %+v", f)
	}
	if c := fake.ModifyCalls(); len(c) != 1 || c[0].Add != nil {
		t.Fatalf("modify = %+v", c)
	}
	if ids, _ := st.InboxMessageIDs(ctx, "news@shop.com"); len(ids) != 0 {
		t.Fatalf("still in inbox: %v", ids)
	}
}

func TestModifyErrorIsLoggedAndLeavesSenderPending(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "", "", "")
	fake.ModifyErr = errors.New("gmail down")
	res := svc.Apply(ctx, "news@shop.com", Trash)
	if res.OK || res.Err == nil || !strings.Contains(res.Detail, "gmail down") {
		t.Fatalf("res = %+v", res)
	}
	s, _ := st.GetSender(ctx, "news@shop.com")
	if s.Status != store.StatusPending || s.MessageCount != 1 {
		t.Fatalf("sender = %+v", s)
	}
	if l := lastLog(t, st); l.OK || !strings.Contains(l.Detail, "gmail down") {
		t.Fatalf("log = %+v", l)
	}
}

func TestKeep(t *testing.T) {
	svc, st, _ := setup(t)
	seed(t, st, "friend@mail.com", []string{"m1"}, "", "", "")
	if res := svc.Apply(ctx, "friend@mail.com", Keep); !res.OK {
		t.Fatalf("res = %+v", res)
	}
	s, _ := st.GetSender(ctx, "friend@mail.com")
	if s.Status != store.StatusKept {
		t.Fatalf("status = %s", s.Status)
	}
}

func TestUnsubscribeOneClick(t *testing.T) {
	svc, st, _ := setup(t)
	var hit atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Store(true) }))
	defer srv.Close()
	svc.Unsub.HTTP = srv.Client()
	seed(t, st, "news@shop.com", []string{"m1"}, "<"+srv.URL+"/u>", "List-Unsubscribe=One-Click", "")

	res := svc.Apply(ctx, "news@shop.com", Unsubscribe)
	if !res.OK || !hit.Load() || res.Detail != "Unsubscribed via one-click" {
		t.Fatalf("res = %+v hit %v", res, hit.Load())
	}
	s, _ := st.GetSender(ctx, "news@shop.com")
	if s.Status != store.StatusCleaned {
		t.Fatalf("status = %s", s.Status)
	}
}

func TestUnsubscribeMailto(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "<mailto:leave@shop.com?subject=bye>", "", "")
	res := svc.Apply(ctx, "news@shop.com", Unsubscribe)
	if !res.OK {
		t.Fatalf("res = %+v", res)
	}
	if m := fake.SentMail(); len(m) != 1 || m[0].To != "leave@shop.com" || m[0].Subject != "bye" {
		t.Fatalf("sent = %+v", m)
	}
}

func TestUnsubscribeManualAndNone(t *testing.T) {
	svc, st, _ := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "<https://shop.com/prefs>", "", "")
	seed(t, st, "plain@x.com", []string{"p1"}, "", "", "")

	res := svc.Apply(ctx, "news@shop.com", Unsubscribe)
	if !res.OK || res.ManualLink != "https://shop.com/prefs" {
		t.Fatalf("manual = %+v", res)
	}
	if s, _ := st.GetSender(ctx, "news@shop.com"); s.Status != store.StatusPending {
		t.Fatalf("manual should leave pending: %s", s.Status)
	}
	res = svc.Apply(ctx, "plain@x.com", Unsubscribe)
	if res.OK || res.Detail != "No unsubscribe option" {
		t.Fatalf("none = %+v", res)
	}
}

func TestRecommended(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "trashme@x.com", []string{"t1"}, "", "", "trash")
	seed(t, st, "unsub@x.com", []string{"u1", "u2"}, "<mailto:leave@x.com>", "", "unsubscribe")
	seed(t, st, "keepme@x.com", []string{"k1"}, "", "", "keep")

	if res := svc.Apply(ctx, "trashme@x.com", Recommended); !res.OK || res.Action != Trash {
		t.Fatalf("trash = %+v", res)
	}
	res := svc.Apply(ctx, "unsub@x.com", Recommended)
	if !res.OK || res.Action != Unsubscribe || res.Messages != 2 || !strings.Contains(res.Detail, "Archived 2 messages") {
		t.Fatalf("unsub = %+v", res)
	}
	if len(fake.SentMail()) != 1 {
		t.Fatal("mailto not sent")
	}
	if res := svc.Apply(ctx, "keepme@x.com", Recommended); !res.OK || res.Action != Keep {
		t.Fatalf("keep = %+v", res)
	}
}

func TestUnsubscribeSurvivesLaterActions(t *testing.T) {
	svc, st, _ := setup(t)
	seed(t, st, "a@shop.com", []string{"a1"}, "<mailto:leave@shop.com>", "", "")
	seed(t, st, "b@shop.com", []string{"b1"}, "", "", "")
	if res := svc.Apply(ctx, "a@shop.com", Unsubscribe); !res.OK {
		t.Fatalf("unsub = %+v", res)
	}
	if res := svc.Apply(ctx, "b@shop.com", Trash); !res.OK {
		t.Fatalf("trash = %+v", res)
	}
	if s, _ := st.GetSender(ctx, "a@shop.com"); s.Status != store.StatusCleaned {
		t.Fatalf("a status = %s", s.Status)
	}
}

func TestRecommendedSkipsUnanalyzedAndFallback(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "new@x.com", []string{"n1"}, "", "", "")
	seed(t, st, "fb@x.com", []string{"f1"}, "", "", "")
	if err := st.SaveFallbackAnalysis(ctx, "fb@x.com", store.Analysis{Category: "Other", Summary: "x", Recommendation: "keep"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{"new@x.com", "fb@x.com"} {
		res := svc.Apply(ctx, e, Recommended)
		if res.OK || res.Detail != "Not analyzed yet, skipped" {
			t.Fatalf("%s = %+v", e, res)
		}
		if s, _ := st.GetSender(ctx, e); s.Status != store.StatusPending {
			t.Fatalf("%s status = %s", e, s.Status)
		}
	}
	need, _ := st.SendersNeedingAnalysis(ctx)
	if len(need) != 2 {
		t.Fatalf("need = %v", need)
	}
	if len(fake.ModifyCalls()) != 0 {
		t.Fatal("unexpected modify")
	}
}
