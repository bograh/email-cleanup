// Package jobs runs the long-running sync and analyze jobs in the background.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type Kind string

const (
	KindSync    Kind = "sync"
	KindAnalyze Kind = "analyze"
)

var ErrBusy = errors.New("a job is already running")

type Progress struct {
	Kind       Kind
	Phase      string
	Done       int
	Total      int
	Running    bool
	Err        string
	FinishedAt time.Time
}

func (p Progress) Percent() int {
	if p.Total <= 0 {
		return 0
	}
	return p.Done * 100 / p.Total
}

// Runner runs at most one job at a time and exposes its progress.
type Runner struct {
	ctx  context.Context
	mu   sync.Mutex
	p    Progress
	done chan struct{}
}

// NewRunner creates a runner whose jobs stop when ctx is cancelled.
func NewRunner(ctx context.Context) *Runner { return &Runner{ctx: ctx} }

func (r *Runner) Start(kind Kind, fn func(ctx context.Context, rep *Reporter) error) error {
	r.mu.Lock()
	if r.p.Running {
		r.mu.Unlock()
		return ErrBusy
	}
	r.p = Progress{Kind: kind, Phase: "starting", Running: true}
	done := make(chan struct{})
	r.done = done
	r.mu.Unlock()

	go func() {
		defer close(done)
		var err error
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					err = fmt.Errorf("job panicked: %v", rec)
				}
			}()
			err = fn(r.ctx, &Reporter{r: r})
		}()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.p.Running = false
		r.p.FinishedAt = time.Now()
		if err != nil {
			r.p.Err = err.Error()
		} else {
			r.p.Phase = "done"
		}
	}()
	return nil
}

func (r *Runner) Status() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.p
}

// Wait blocks until the most recently started job finishes.
func (r *Runner) Wait() {
	r.mu.Lock()
	d := r.done
	r.mu.Unlock()
	if d != nil {
		<-d
	}
}

type Reporter struct{ r *Runner }

func (rep *Reporter) Phase(name string, total int) {
	rep.r.mu.Lock()
	defer rep.r.mu.Unlock()
	rep.r.p.Phase, rep.r.p.Total, rep.r.p.Done = name, total, 0
}

func (rep *Reporter) Add(n int) {
	rep.r.mu.Lock()
	defer rep.r.mu.Unlock()
	rep.r.p.Done += n
}
