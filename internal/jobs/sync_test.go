package jobs

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/gmail/gmailfake"
	"email-cleanup/internal/store"
)

var ctx = context.Background()

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func fakeWithMail() *gmailfake.Fake {
	f := gmailfake.New("me@example.com")
	now := time.Now()
	f.AddInbox(gmail.MessageMeta{ID: "m1", ThreadID: "t1", From: `"Shop" <News@Shop.com>`, Subject: "Sale", Snippet: "50% off", Date: now.Add(-time.Hour), ListUnsubscribe: "<https://shop.com/u>"})
	f.AddInbox(gmail.MessageMeta{ID: "m2", ThreadID: "t2", From: `"Shop" <news@shop.com>`, Subject: "More sale", Snippet: "60% off", Date: now.Add(-2 * time.Hour)})
	f.AddInbox(gmail.MessageMeta{ID: "m3", ThreadID: "t3", From: "Friend <friend@mail.com>", Subject: "Lunch?", Snippet: "Tomorrow", Date: now.Add(-3 * time.Hour)})
	return f
}

func TestWindowStart(t *testing.T) {
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	for w, want := range map[string]time.Time{
		"1m": now.AddDate(0, -1, 0), "3m": now.AddDate(0, -3, 0),
		"6m": now.AddDate(0, -6, 0), "1y": now.AddDate(-1, 0, 0),
	} {
		got, err := WindowStart(now, w)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v", w, got, err)
		}
	}
	if _, err := WindowStart(now, "2w"); err == nil {
		t.Error("expected error for unknown window")
	}
}

func TestSyncFetchesAndBuildsSenders(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	if err := (&Syncer{Store: st, Mailbox: fake}).Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	if q := fake.Queries(); len(q) != 1 || q[0] != "in:inbox newer_than:6m" {
		t.Fatalf("queries = %v", q)
	}
	news, err := st.GetSender(ctx, "news@shop.com")
	if err != nil {
		t.Fatal(err)
	}
	if news.MessageCount != 2 || !news.HasUnsubscribe || news.DisplayName != "Shop" {
		t.Fatalf("news = %+v", news)
	}
	if last, _ := st.GetTimeSetting(ctx, store.SettingLastSync); last.IsZero() {
		t.Fatal("last sync not recorded")
	}
}

func TestSyncSkipsMessagesDeletedMidSync(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	fake.GetErr["m2"] = gmail.ErrNotFound
	if err := (&Syncer{Store: st, Mailbox: fake}).Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	ids, err := st.InboxMessageIDs(ctx, "news@shop.com")
	if err != nil || len(ids) != 1 || ids[0] != "m1" {
		t.Fatalf("news ids = %v err %v", ids, err)
	}
	if _, err := st.GetSender(ctx, "friend@mail.com"); err != nil {
		t.Fatal(err)
	}
}

func TestSyncSkipsKnownAndArchivesRemoved(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	s := &Syncer{Store: st, Mailbox: fake}
	if err := s.Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	before := fake.GetCalls()
	fake.RemoveFromInbox("m1")
	fake.AddInbox(gmail.MessageMeta{ID: "m4", ThreadID: "t4", From: "news@shop.com", Subject: "New", Date: time.Now()})
	if err := s.Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	if got := fake.GetCalls() - before; got != 1 {
		t.Fatalf("fetched %d messages on resync, want 1", got)
	}
	ids, _ := st.InboxMessageIDs(ctx, "news@shop.com")
	if !reflect.DeepEqual(ids, []string{"m4", "m2"}) {
		t.Fatalf("inbox ids = %v", ids)
	}
}

func TestSyncResumesAfterFetchError(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	fake.GetErr["m2"] = errors.New("boom")
	s := &Syncer{Store: st, Mailbox: fake, Concurrency: 1}
	err := s.Run(ctx, testReporter(), "6m")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	known, _ := st.KnownMessageIDs(ctx)
	if _, ok := known["m1"]; !ok {
		t.Fatalf("m1 should be kept after partial failure: %v", known)
	}
	delete(fake.GetErr, "m2")
	before := fake.GetCalls()
	if err := s.Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	if got := fake.GetCalls() - before; got != 3-len(known) {
		t.Fatalf("refetched %d, want %d", got, 3-len(known))
	}
	known, _ = st.KnownMessageIDs(ctx)
	if len(known) != 3 {
		t.Fatalf("known = %v", known)
	}
}

func TestSyncPropagatesAuthError(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	fake.ListErr = errors.Join(gmail.ErrAuth, errors.New("revoked"))
	err := (&Syncer{Store: st, Mailbox: fake}).Run(ctx, testReporter(), "6m")
	if !errors.Is(err, gmail.ErrAuth) {
		t.Fatalf("err = %v", err)
	}
}
