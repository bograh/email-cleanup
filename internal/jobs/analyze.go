package jobs

import (
	"context"
	"fmt"
	"strings"
	"time"

	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
)

type Classifier interface {
	Classify(ctx context.Context, senders []llm.SenderInput) ([]llm.Verdict, error)
}

type Analyzer struct {
	Store     *store.Store
	LLM       Classifier
	BatchSize int // default 25
	Now       func() time.Time
}

func (a *Analyzer) Run(ctx context.Context, rep *Reporter) error {
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	size := a.BatchSize
	if size <= 0 {
		size = 25
	}

	senders, err := a.Store.SendersNeedingAnalysis(ctx)
	if err != nil {
		return err
	}
	rep.Phase("preparing", len(senders))
	inputs := make([]llm.SenderInput, 0, len(senders))
	for _, s := range senders {
		msgs, err := a.Store.RecentMessages(ctx, s.Email, 3)
		if err != nil {
			return err
		}
		in := llm.SenderInput{Email: s.Email, Name: s.DisplayName, Count: s.MessageCount, HasUnsubscribe: s.HasUnsubscribe}
		for _, m := range msgs {
			in.Samples = append(in.Samples, llm.Sample{Subject: m.Subject, Snippet: truncate(m.Snippet, 160)})
		}
		inputs = append(inputs, in)
	}

	rep.Phase("analyzing senders", len(inputs))
	var batches, failed int
	var lastErr error
	// save stores a verdict and counts it toward progress. Fallbacks use
	// SaveFallbackAnalysis so the sender is selected again on the next run.
	save := func(v llm.Verdict, fallback bool) error {
		an := store.Analysis{
			Category: v.Category, Summary: v.Summary, Recommendation: v.Recommendation, Confidence: v.Confidence,
		}
		var err error
		if fallback {
			err = a.Store.SaveFallbackAnalysis(ctx, v.Email, an, now())
		} else {
			err = a.Store.SaveAnalysis(ctx, v.Email, an, now())
		}
		if err != nil {
			return err
		}
		rep.Add(1)
		return nil
	}
	// process classifies one batch. On the final pass, missing senders get the fallback;
	// otherwise they are returned for one retry.
	process := func(batch []llm.SenderInput, final bool) ([]llm.SenderInput, error) {
		batches++
		verdicts, err := a.LLM.Classify(ctx, batch)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			failed++
			lastErr = err
			for _, in := range batch {
				if err := save(llm.Fallback(in.Email), true); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}
		got := make(map[string]llm.Verdict, len(verdicts))
		for _, v := range verdicts {
			got[v.Email] = v
		}
		var missing []llm.SenderInput
		for _, in := range batch {
			v, ok := got[strings.ToLower(in.Email)]
			switch {
			case ok:
				if err := save(v, false); err != nil {
					return nil, err
				}
			case final:
				if err := save(llm.Fallback(in.Email), true); err != nil {
					return nil, err
				}
			default:
				missing = append(missing, in)
			}
		}
		return missing, nil
	}

	var retry []llm.SenderInput
	for _, b := range chunk(inputs, size) {
		missing, err := process(b, false)
		if err != nil {
			return err
		}
		retry = append(retry, missing...)
	}
	for _, b := range chunk(retry, size) {
		if _, err := process(b, true); err != nil {
			return err
		}
	}
	if batches > 0 && failed == batches {
		return fmt.Errorf("the LLM failed for every batch: %w", lastErr)
	}
	return a.Store.SetTimeSetting(ctx, store.SettingLastAnalyze, now())
}

func chunk[T any](s []T, n int) [][]T {
	var out [][]T
	for len(s) > 0 {
		k := min(n, len(s))
		out = append(out, s[:k])
		s = s[k:]
	}
	return out
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
