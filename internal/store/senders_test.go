package store

import (
	"errors"
	"testing"
	"time"
)

func refresh(t *testing.T, s *Store) {
	t.Helper()
	if err := s.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshSendersAggregates(t *testing.T) {
	s := openTest(t)
	a2 := msg("a2", "news@shop.com", 1)
	a2.ListUnsubscribe = "<https://shop.com/u>"
	insert(t, s, msg("a1", "news@shop.com", 3), a2, msg("b1", "friend@mail.com", 2))
	refresh(t, s)

	news, err := s.GetSender(ctx, "news@shop.com")
	if err != nil {
		t.Fatal(err)
	}
	if news.MessageCount != 2 || news.Domain != "shop.com" || !news.HasUnsubscribe ||
		news.Status != StatusPending || news.DisplayName != "Name news@shop.com" || news.Analyzed {
		t.Fatalf("news = %+v", news)
	}
	friend, _ := s.GetSender(ctx, "friend@mail.com")
	if friend.MessageCount != 1 || friend.HasUnsubscribe {
		t.Fatalf("friend = %+v", friend)
	}
	if _, err := s.GetSender(ctx, "nobody@x.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestRefreshPreservesAnalysisAndReopensCleaned(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("a1", "news@shop.com", 3))
	refresh(t, s)
	if err := s.SaveAnalysis(ctx, "news@shop.com", Analysis{Category: "Promotions", Summary: "Deals", Recommendation: "unsubscribe", Confidence: 0.9}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMessagesState(ctx, []string{"a1"}, StateTrashed); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSenderStatus(ctx, "news@shop.com", StatusCleaned); err != nil {
		t.Fatal(err)
	}
	refresh(t, s)
	got, _ := s.GetSender(ctx, "news@shop.com")
	if got.MessageCount != 0 || got.Status != StatusCleaned || got.Category != "Promotions" || !got.Analyzed {
		t.Fatalf("after clean = %+v", got)
	}

	insert(t, s, msg("a3", "news@shop.com", 0))
	refresh(t, s)
	got, _ = s.GetSender(ctx, "news@shop.com")
	if got.MessageCount != 1 || got.Status != StatusPending || got.Category != "Promotions" {
		t.Fatalf("after new mail = %+v", got)
	}
}

func seedAnalyzed(t *testing.T, s *Store) {
	t.Helper()
	insert(t, s,
		msg("a1", "news@shop.com", 1), msg("a2", "news@shop.com", 2), msg("a3", "news@shop.com", 3),
		msg("b1", "friend@mail.com", 10),
		msg("c1", "alerts@bank.com", 5), msg("c2", "alerts@bank.com", 6),
		msg("d1", "new@unknown.com", 1),
	)
	refresh(t, s)
	save := func(email, cat, rec string) {
		if err := s.SaveAnalysis(ctx, email, Analysis{Category: cat, Summary: "sum " + email, Recommendation: rec, Confidence: 0.8}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	save("news@shop.com", "Promotions", "unsubscribe")
	save("friend@mail.com", "Personal", "keep")
	save("alerts@bank.com", "Notifications", "archive")
}

func emails(ss []Sender) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Email)
	}
	return out
}

func TestListSendersFilters(t *testing.T) {
	s := openTest(t)
	seedAnalyzed(t, s)

	all, err := s.ListSenders(ctx, SenderFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if got := emails(all); len(got) != 4 || got[0] != "news@shop.com" {
		t.Fatalf("default order by count: %v", got)
	}
	byCat, _ := s.ListSenders(ctx, SenderFilter{Category: "Promotions"})
	if got := emails(byCat); len(got) != 1 || got[0] != "news@shop.com" {
		t.Fatalf("category: %v", got)
	}
	unanalyzed, _ := s.ListSenders(ctx, SenderFilter{Category: UnanalyzedCategory})
	if got := emails(unanalyzed); len(got) != 1 || got[0] != "new@unknown.com" {
		t.Fatalf("unanalyzed: %v", got)
	}
	byRec, _ := s.ListSenders(ctx, SenderFilter{Recommendation: "archive"})
	if got := emails(byRec); len(got) != 1 || got[0] != "alerts@bank.com" {
		t.Fatalf("rec: %v", got)
	}
	byQuery, _ := s.ListSenders(ctx, SenderFilter{Query: "BANK"})
	if got := emails(byQuery); len(got) != 1 || got[0] != "alerts@bank.com" {
		t.Fatalf("query: %v", got)
	}
	byDate, _ := s.ListSenders(ctx, SenderFilter{Sort: "date"})
	if got := emails(byDate); got[len(got)-1] != "friend@mail.com" {
		t.Fatalf("date order: %v", got)
	}

	if err := s.SetSenderStatus(ctx, "friend@mail.com", StatusKept); err != nil {
		t.Fatal(err)
	}
	pending, _ := s.ListSenders(ctx, SenderFilter{})
	if len(pending) != 3 {
		t.Fatalf("kept sender should be hidden: %v", emails(pending))
	}
	withDone, _ := s.ListSenders(ctx, SenderFilter{IncludeDone: true})
	if len(withDone) != 4 {
		t.Fatalf("IncludeDone: %v", emails(withDone))
	}
}

func TestOverviewAndCategoryStats(t *testing.T) {
	s := openTest(t)
	seedAnalyzed(t, s)
	o, err := s.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 7 inbox messages, 4 senders; safe to clean = news(3, unsubscribe) + alerts(2, archive)
	if o.InboxMessages != 7 || o.Senders != 4 || o.SafeToClean != 5 || o.Unsubscribable != 0 {
		t.Fatalf("overview = %+v", o)
	}
	cats, err := s.CategoryStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cats) != 4 || cats[0].Name != "Promotions" || cats[0].Messages != 3 || cats[0].Senders != 1 {
		t.Fatalf("cats = %+v", cats)
	}
	found := false
	for _, c := range cats {
		if c.Name == UnanalyzedCategory && c.Messages == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing Unanalyzed: %+v", cats)
	}
}

func TestSendersNeedingAnalysis(t *testing.T) {
	s := openTest(t)
	seedAnalyzed(t, s)
	need, err := s.SendersNeedingAnalysis(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := emails(need); len(got) != 1 || got[0] != "new@unknown.com" {
		t.Fatalf("need = %v", got)
	}
	insert(t, s, msg("a9", "news@shop.com", 0))
	refresh(t, s)
	need, _ = s.SendersNeedingAnalysis(ctx)
	if len(need) != 2 {
		t.Fatalf("new mail should trigger re-analysis: %v", emails(need))
	}
}

func TestFallbackAnalysisIsRetried(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("f1", "flaky@x.com", 0))
	refresh(t, s)
	fb := Analysis{Category: "Other", Summary: "Could not analyze", Recommendation: "keep"}
	if err := s.SaveFallbackAnalysis(ctx, "flaky@x.com", fb, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetSender(ctx, "flaky@x.com")
	if !got.Analyzed || got.Category != "Other" || got.Summary != "Could not analyze" {
		t.Fatalf("fallback not saved: %+v", got)
	}
	need, _ := s.SendersNeedingAnalysis(ctx)
	if got := emails(need); len(got) != 1 || got[0] != "flaky@x.com" {
		t.Fatalf("fallback sender should be retried, need = %v", got)
	}
	if err := s.SaveAnalysis(ctx, "flaky@x.com", Analysis{Category: "Promotions", Summary: "Deals", Recommendation: "unsubscribe", Confidence: 0.9}, time.Now()); err != nil {
		t.Fatal(err)
	}
	need, _ = s.SendersNeedingAnalysis(ctx)
	if len(need) != 0 {
		t.Fatalf("real verdict should clear retry, need = %v", emails(need))
	}
}

func TestRefreshKeepsCleanedWithoutNewMail(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("u1", "news@shop.com", 3))
	refresh(t, s)
	if err := s.SetSenderStatus(ctx, "news@shop.com", StatusCleaned); err != nil {
		t.Fatal(err)
	}
	refresh(t, s)
	got, _ := s.GetSender(ctx, "news@shop.com")
	if got.MessageCount != 1 || got.Status != StatusCleaned {
		t.Fatalf("cleaned sender without new mail = %+v", got)
	}
	insert(t, s, msg("u2", "news@shop.com", 0))
	refresh(t, s)
	got, _ = s.GetSender(ctx, "news@shop.com")
	if got.Status != StatusPending {
		t.Fatalf("new mail should reopen: %+v", got)
	}
}

func TestFallbackFlag(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("f1", "flaky@x.com", 0))
	refresh(t, s)
	if got, _ := s.GetSender(ctx, "flaky@x.com"); got.Fallback {
		t.Fatal("unanalyzed should not be fallback")
	}
	fb := Analysis{Category: "Other", Summary: "Could not analyze", Recommendation: "keep"}
	if err := s.SaveFallbackAnalysis(ctx, "flaky@x.com", fb, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSender(ctx, "flaky@x.com"); !got.Fallback {
		t.Fatal("fallback flag not set")
	}
	if err := s.SaveAnalysis(ctx, "flaky@x.com", Analysis{Category: "Promotions", Summary: "d", Recommendation: "trash", Confidence: 0.9}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSender(ctx, "flaky@x.com"); got.Fallback {
		t.Fatal("fallback flag not cleared")
	}
}

func TestClearMailDataKeepsHistory(t *testing.T) {
	s := openTest(t)
	seedAnalyzed(t, s)
	if err := s.SetTimeSetting(ctx, SettingLastSync, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(ctx, SettingWindow, "3m"); err != nil {
		t.Fatal(err)
	}
	if err := s.LogAction(ctx, ActionLog{SenderEmail: "a@x.com", Action: "trash", OK: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearMailData(ctx); err != nil {
		t.Fatal(err)
	}
	if known, _ := s.KnownMessageIDs(ctx); len(known) != 0 {
		t.Fatalf("messages left: %d", len(known))
	}
	if all, _ := s.ListSenders(ctx, SenderFilter{IncludeDone: true}); len(all) != 0 {
		t.Fatalf("senders left: %d", len(all))
	}
	if last, _ := s.GetTimeSetting(ctx, SettingLastSync); !last.IsZero() {
		t.Fatal("last sync should be cleared")
	}
	if w, _ := s.GetSetting(ctx, SettingWindow, ""); w != "3m" {
		t.Fatalf("window preference should be kept, got %q", w)
	}
	if logs, _ := s.ListActions(ctx, 10); len(logs) != 1 {
		t.Fatalf("history should be kept, got %d rows", len(logs))
	}
}
