package jobs

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
)

type fakeClassifier struct {
	mu    sync.Mutex
	calls [][]llm.SenderInput
	fn    func(call int, in []llm.SenderInput) ([]llm.Verdict, error)
}

func (f *fakeClassifier) Classify(_ context.Context, in []llm.SenderInput) ([]llm.Verdict, error) {
	f.mu.Lock()
	f.calls = append(f.calls, in)
	n := len(f.calls)
	f.mu.Unlock()
	return f.fn(n, in)
}

func verdictsFor(in []llm.SenderInput, skip string) []llm.Verdict {
	var out []llm.Verdict
	for _, s := range in {
		if s.Email == skip {
			continue
		}
		out = append(out, llm.Verdict{Email: s.Email, Category: "Promotions", Summary: "Deals", Recommendation: "unsubscribe", Confidence: 0.9})
	}
	return out
}

func seedSenders(t *testing.T, st *store.Store) {
	t.Helper()
	long := strings.Repeat("y", 400)
	for i, sender := range []string{"a@x.com", "b@x.com", "c@x.com"} {
		for j := 0; j <= i; j++ {
			id := sender + string(rune('0'+j))
			if err := st.InsertMessage(ctx, store.Message{ID: id, ThreadID: id, SenderEmail: sender, Subject: "S" + id, Snippet: long, Date: time.Now().Add(-time.Duration(j) * time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := st.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAnalyzeBatchesAndSaves(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(_ int, in []llm.SenderInput) ([]llm.Verdict, error) { return verdictsFor(in, ""), nil }}
	if err := (&Analyzer{Store: st, LLM: fc, BatchSize: 2}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 2 || len(fc.calls[0]) != 2 || len(fc.calls[1]) != 1 {
		t.Fatalf("batches = %d", len(fc.calls))
	}
	first := fc.calls[0][0]
	if first.Email != "c@x.com" || first.Count != 3 || len(first.Samples) != 3 || len([]rune(first.Samples[0].Snippet)) != 160 {
		t.Fatalf("first input = %+v", first)
	}
	for _, e := range []string{"a@x.com", "b@x.com", "c@x.com"} {
		s, _ := st.GetSender(ctx, e)
		if !s.Analyzed || s.Category != "Promotions" || s.Recommendation != "unsubscribe" {
			t.Fatalf("%s = %+v", e, s)
		}
	}
	if last, _ := st.GetTimeSetting(ctx, store.SettingLastAnalyze); last.IsZero() {
		t.Fatal("last analyze not recorded")
	}
	if need, _ := st.SendersNeedingAnalysis(ctx); len(need) != 0 {
		t.Fatalf("still need analysis: %d", len(need))
	}
}

func TestAnalyzeRetriesMissingSendersOnce(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(call int, in []llm.SenderInput) ([]llm.Verdict, error) {
		return verdictsFor(in, "b@x.com"), nil // never returns b
	}}
	if err := (&Analyzer{Store: st, LLM: fc}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 2 || len(fc.calls[1]) != 1 || fc.calls[1][0].Email != "b@x.com" {
		t.Fatalf("calls = %+v", fc.calls)
	}
	b, _ := st.GetSender(ctx, "b@x.com")
	if b.Category != "Other" || b.Recommendation != "keep" || !b.Analyzed {
		t.Fatalf("b = %+v", b)
	}
	need, _ := st.SendersNeedingAnalysis(ctx)
	if len(need) != 1 || need[0].Email != "b@x.com" {
		t.Fatalf("only b should be retried next run, need = %+v", need)
	}
}

func TestAnalyzeRetrySucceeds(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(call int, in []llm.SenderInput) ([]llm.Verdict, error) {
		if call == 1 {
			return verdictsFor(in, "b@x.com"), nil // omits b once
		}
		return verdictsFor(in, ""), nil
	}}
	if err := (&Analyzer{Store: st, LLM: fc}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	b, _ := st.GetSender(ctx, "b@x.com")
	if b.Category != "Promotions" || !b.Analyzed {
		t.Fatalf("b = %+v", b)
	}
	if need, _ := st.SendersNeedingAnalysis(ctx); len(need) != 0 {
		t.Fatalf("still need analysis: %+v", need)
	}
}

func TestAnalyzeFallsBackOnFailedBatch(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(call int, in []llm.SenderInput) ([]llm.Verdict, error) {
		if call == 1 {
			return nil, errors.New("llm down")
		}
		return verdictsFor(in, ""), nil
	}}
	if err := (&Analyzer{Store: st, LLM: fc, BatchSize: 2}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	c, _ := st.GetSender(ctx, "c@x.com")
	if c.Category != "Other" || c.Summary != "Could not analyze" {
		t.Fatalf("c = %+v", c)
	}
	a, _ := st.GetSender(ctx, "a@x.com")
	if a.Category != "Promotions" {
		t.Fatalf("a = %+v", a)
	}
}

func TestAnalyzeErrorsWhenEveryBatchFails(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(int, []llm.SenderInput) ([]llm.Verdict, error) { return nil, errors.New("llm down") }}
	err := (&Analyzer{Store: st, LLM: fc}).Run(ctx, testReporter())
	if err == nil || !strings.Contains(err.Error(), "llm down") {
		t.Fatalf("err = %v", err)
	}
	need, _ := st.SendersNeedingAnalysis(ctx)
	if len(need) != 3 {
		t.Fatalf("fallback senders should stay retryable, need = %d", len(need))
	}
}

func TestAnalyzeNothingToDo(t *testing.T) {
	st := openStore(t)
	fc := &fakeClassifier{fn: func(int, []llm.SenderInput) ([]llm.Verdict, error) { return nil, nil }}
	if err := (&Analyzer{Store: st, LLM: fc}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 0 {
		t.Fatal("should not call LLM")
	}
}
