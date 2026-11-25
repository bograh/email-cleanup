package store

import (
	"reflect"
	"sort"
	"testing"
	"time"
)

func msg(id, sender string, daysAgo int) Message {
	return Message{
		ID: id, ThreadID: "t" + id, SenderEmail: sender, SenderName: "Name " + sender,
		Subject: "Subject " + id, Snippet: "Snippet " + id,
		Date: time.Now().AddDate(0, 0, -daysAgo).Truncate(time.Second),
	}
}

func insert(t *testing.T, s *Store, msgs ...Message) {
	t.Helper()
	for _, m := range msgs {
		if err := s.InsertMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
}

func stateOf(t *testing.T, s *Store, id string) string {
	t.Helper()
	var st string
	if err := s.db.QueryRowContext(ctx, `SELECT state FROM messages WHERE id = ?`, id).Scan(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestInsertLowercasesSenderAndKnownIDs(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("a1", "News@Shop.com", 1), msg("b1", "friend@mail.com", 2))
	known, err := s.KnownMessageIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(known) != 2 {
		t.Fatalf("known = %v", known)
	}
	ids, err := s.InboxMessageIDs(ctx, "news@shop.com")
	if err != nil || !reflect.DeepEqual(ids, []string{"a1"}) {
		t.Fatalf("ids = %v, %v", ids, err)
	}
}

func TestRecentMessagesOrderAndLimit(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("old", "x@a.com", 10), msg("new", "x@a.com", 1), msg("mid", "x@a.com", 5))
	got, err := s.RecentMessages(ctx, "x@a.com", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "new" || got[1].ID != "mid" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Subject != "Subject new" || got[0].Date.IsZero() {
		t.Fatalf("fields not scanned: %+v", got[0])
	}
}

func TestSetMessagesStateExcludesFromInbox(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("a1", "x@a.com", 1), msg("a2", "x@a.com", 2))
	if err := s.SetMessagesState(ctx, []string{"a1"}, StateTrashed); err != nil {
		t.Fatal(err)
	}
	ids, _ := s.InboxMessageIDs(ctx, "x@a.com")
	if !reflect.DeepEqual(ids, []string{"a2"}) {
		t.Fatalf("ids = %v", ids)
	}
	if got := stateOf(t, s, "a1"); got != StateTrashed {
		t.Fatalf("state = %q", got)
	}
}

func TestReconcileInbox(t *testing.T) {
	s := openTest(t)
	trashed := msg("t1", "x@a.com", 3)
	trashed.State = StateTrashed
	insert(t, s, msg("o1", "x@a.com", 100), msg("r1", "x@a.com", 1), msg("r2", "x@a.com", 2), trashed)

	if err := s.ReconcileInbox(ctx, []string{"r1", "t1"}, time.Now().AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"o1": StateInbox, "r1": StateInbox, "r2": StateArchived, "t1": StateInbox}
	for id, st := range want {
		if got := stateOf(t, s, id); got != st {
			t.Errorf("%s: state %q, want %q", id, got, st)
		}
	}
}

func TestLatestUnsubscribeHeaders(t *testing.T) {
	s := openTest(t)
	older := msg("a1", "x@a.com", 5)
	older.ListUnsubscribe = "<https://old>"
	newer := msg("a2", "x@a.com", 1)
	newer.ListUnsubscribe = "<https://new>"
	newer.ListUnsubscribePost = "List-Unsubscribe=One-Click"
	none := msg("a3", "x@a.com", 0)
	insert(t, s, older, newer, none)

	lu, lup, err := s.LatestUnsubscribeHeaders(ctx, "x@a.com")
	if err != nil || lu != "<https://new>" || lup != "List-Unsubscribe=One-Click" {
		t.Fatalf("got %q %q %v", lu, lup, err)
	}
	lu, lup, err = s.LatestUnsubscribeHeaders(ctx, "nobody@a.com")
	if err != nil || lu != "" || lup != "" {
		t.Fatalf("none: %q %q %v", lu, lup, err)
	}
}

func TestKnownIDsSorted(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("b", "x@a.com", 1), msg("a", "x@a.com", 1))
	known, _ := s.KnownMessageIDs(ctx)
	var ids []string
	for id := range known {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if !reflect.DeepEqual(ids, []string{"a", "b"}) {
		t.Fatalf("ids = %v", ids)
	}
}
