package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sync/errgroup"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

var Windows = []string{"1m", "3m", "6m", "1y"}

const DefaultWindow = "6m"

// WindowStart returns the oldest date covered by a sync window.
func WindowStart(now time.Time, window string) (time.Time, error) {
	switch window {
	case "1m":
		return now.AddDate(0, -1, 0), nil
	case "3m":
		return now.AddDate(0, -3, 0), nil
	case "6m":
		return now.AddDate(0, -6, 0), nil
	case "1y":
		return now.AddDate(-1, 0, 0), nil
	}
	return time.Time{}, fmt.Errorf("unknown window %q", window)
}

type Syncer struct {
	Store       *store.Store
	Mailbox     gmail.Mailbox
	Concurrency int // default 10
	Now         func() time.Time
}

// Run lists inbox mail in the window, fetches metadata for unseen messages,
// reconciles inbox state and rebuilds sender aggregates. Messages are stored as
// they arrive, so a failed run resumes where it stopped.
func (s *Syncer) Run(ctx context.Context, rep *Reporter, window string) error {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	start, err := WindowStart(now(), window)
	if err != nil {
		return err
	}

	rep.Phase("listing inbox", 0)
	ids, err := s.Mailbox.ListInboxIDs(ctx, "in:inbox newer_than:"+window)
	if err != nil {
		return fmt.Errorf("list inbox: %w", err)
	}
	known, err := s.Store.KnownMessageIDs(ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, id := range ids {
		if _, ok := known[id]; !ok {
			missing = append(missing, id)
		}
	}

	rep.Phase("fetching messages", len(missing))
	conc := s.Concurrency
	if conc <= 0 {
		conc = 10
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(conc)
	for _, id := range missing {
		g.Go(func() error {
			meta, err := s.Mailbox.GetMetadata(gctx, id)
			if errors.Is(err, gmail.ErrNotFound) {
				rep.Add(1) // deleted between list and fetch
				return nil
			}
			if err != nil {
				return fmt.Errorf("fetch message %s: %w", id, err)
			}
			email, name := gmail.ParseFrom(meta.From)
			if err := s.Store.InsertMessage(gctx, store.Message{
				ID: meta.ID, ThreadID: meta.ThreadID, SenderEmail: email, SenderName: name,
				Subject: meta.Subject, Snippet: meta.Snippet, Date: meta.Date,
				ListUnsubscribe: meta.ListUnsubscribe, ListUnsubscribePost: meta.ListUnsubscribePost,
				State: store.StateInbox,
			}); err != nil {
				return err
			}
			rep.Add(1)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	rep.Phase("updating senders", 0)
	if err := s.Store.ReconcileInbox(ctx, ids, start); err != nil {
		return err
	}
	if err := s.Store.RefreshSenders(ctx); err != nil {
		return err
	}
	return s.Store.SetTimeSetting(ctx, store.SettingLastSync, now())
}
