package jobs

import (
	"context"
	"errors"
	"testing"
)

// testReporter returns a Reporter backed by a throwaway runner.
func testReporter() *Reporter { return &Reporter{r: &Runner{}} }

func TestRunnerRunsAndReportsProgress(t *testing.T) {
	r := NewRunner(context.Background())
	release := make(chan struct{})
	err := r.Start(KindSync, func(ctx context.Context, rep *Reporter) error {
		rep.Phase("fetching", 4)
		rep.Add(2)
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Start(KindAnalyze, func(context.Context, *Reporter) error { return nil }); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	close(release)
	r.Wait()
	p := r.Status()
	if p.Running || p.Err != "" || p.Kind != KindSync || p.FinishedAt.IsZero() || p.Done != 2 || p.Total != 4 {
		t.Fatalf("progress = %+v", p)
	}
}

func TestRunnerRecordsErrorsAndPanics(t *testing.T) {
	r := NewRunner(context.Background())
	r.Start(KindSync, func(context.Context, *Reporter) error { return errors.New("boom") })
	r.Wait()
	if r.Status().Err != "boom" {
		t.Fatalf("err = %q", r.Status().Err)
	}
	r.Start(KindAnalyze, func(context.Context, *Reporter) error { panic("kaboom") })
	r.Wait()
	if p := r.Status(); p.Running || p.Err == "" || p.Kind != KindAnalyze {
		t.Fatalf("after panic = %+v", p)
	}
}

func TestPercent(t *testing.T) {
	if (Progress{Done: 1, Total: 4}).Percent() != 25 || (Progress{}).Percent() != 0 {
		t.Fatal("bad percent")
	}
}
