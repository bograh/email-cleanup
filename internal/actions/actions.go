// Package actions performs cleanup actions on a sender's mail and logs them.
package actions

import (
	"context"
	"fmt"
	"log"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
	"email-cleanup/internal/unsubscribe"
)

type Kind string

const (
	Trash         Kind = "trash"
	Archive       Kind = "archive"
	Unsubscribe   Kind = "unsubscribe"
	FilterTrash   Kind = "filter_trash"
	FilterArchive Kind = "filter_archive"
	Keep          Kind = "keep"
	Recommended   Kind = "recommended"
)

func ParseKind(s string) (Kind, bool) {
	switch k := Kind(s); k {
	case Trash, Archive, Unsubscribe, FilterTrash, FilterArchive, Keep, Recommended:
		return k, true
	}
	return "", false
}

type Result struct {
	Sender     string
	Action     Kind // the action actually performed (Recommended resolves to a concrete one)
	Messages   int
	OK         bool
	Detail     string
	ManualLink string
	Err        error
}

type Service struct {
	Store   *store.Store
	Mailbox gmail.Mailbox
	Unsub   *unsubscribe.Unsubscriber
	Now     func() time.Time
}

func NewService(st *store.Store, mb gmail.Mailbox) *Service {
	return &Service{Store: st, Mailbox: mb, Unsub: unsubscribe.New(mb), Now: time.Now}
}

// Apply runs one action for one sender and records it in the action log.
func (s *Service) Apply(ctx context.Context, email string, kind Kind) Result {
	res := s.apply(ctx, email, kind)
	res.Sender = email
	if res.Action == "" {
		res.Action = kind
	}
	if res.Err != nil {
		res.OK = false
		if res.Detail == "" {
			res.Detail = res.Err.Error()
		}
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	if err := s.Store.LogAction(ctx, store.ActionLog{
		SenderEmail: email, Action: string(res.Action), MessageCount: res.Messages,
		OK: res.OK, Detail: res.Detail, CreatedAt: now(),
	}); err != nil {
		// The Gmail change already happened; surface the missing audit row in the server log.
		log.Printf("actions: log %s for %s: %v", res.Action, email, err)
	}
	return res
}

func (s *Service) apply(ctx context.Context, email string, kind Kind) Result {
	switch kind {
	case Keep:
		if err := s.Store.SetSenderStatus(ctx, email, store.StatusKept); err != nil {
			return Result{Action: Keep, Err: err}
		}
		return Result{Action: Keep, OK: true, Detail: "Marked as keep"}
	case Trash, Archive:
		return s.move(ctx, email, kind)
	case FilterTrash, FilterArchive:
		fa, base := gmail.FilterTrash, Trash
		if kind == FilterArchive {
			fa, base = gmail.FilterArchive, Archive
		}
		if err := s.Mailbox.CreateFilter(ctx, email, fa); err != nil {
			return Result{Action: kind, Err: fmt.Errorf("create filter: %w", err)}
		}
		r := s.move(ctx, email, base)
		r.Action = kind
		if r.OK {
			r.Detail = "Filter created; " + r.Detail
		}
		return r
	case Unsubscribe:
		return s.unsubscribe(ctx, email, false)
	case Recommended:
		sender, err := s.Store.GetSender(ctx, email)
		if err != nil {
			return Result{Action: kind, Err: err}
		}
		if !sender.Analyzed || sender.Fallback {
			return Result{Action: Recommended, OK: false, Detail: "Not analyzed yet, skipped"}
		}
		switch sender.Recommendation {
		case "unsubscribe":
			return s.unsubscribe(ctx, email, true)
		case "trash":
			return s.move(ctx, email, Trash)
		case "archive":
			return s.move(ctx, email, Archive)
		default:
			return s.apply(ctx, email, Keep)
		}
	}
	return Result{Action: kind, Err: fmt.Errorf("unknown action %q", kind)}
}

// move trashes or archives all of the sender's cached inbox messages.
func (s *Service) move(ctx context.Context, email string, kind Kind) Result {
	ids, err := s.Store.InboxMessageIDs(ctx, email)
	if err != nil {
		return Result{Action: kind, Err: err}
	}
	add, state, verb := []string{gmail.LabelTrash}, store.StateTrashed, "Trashed"
	if kind == Archive {
		add, state, verb = nil, store.StateArchived, "Archived"
	}
	if len(ids) > 0 {
		if err := s.Mailbox.BatchModify(ctx, ids, add, []string{gmail.LabelInbox}); err != nil {
			return Result{Action: kind, Err: err}
		}
		if err := s.Store.SetMessagesState(ctx, ids, state); err != nil {
			return Result{Action: kind, Err: err}
		}
	}
	if err := s.Store.SetSenderStatus(ctx, email, store.StatusCleaned); err != nil {
		return Result{Action: kind, Err: err}
	}
	if err := s.Store.RefreshSenders(ctx); err != nil {
		return Result{Action: kind, Err: err}
	}
	return Result{Action: kind, Messages: len(ids), OK: true, Detail: fmt.Sprintf("%s %d messages", verb, len(ids))}
}

func (s *Service) unsubscribe(ctx context.Context, email string, thenArchive bool) Result {
	lu, lup, err := s.Store.LatestUnsubscribeHeaders(ctx, email)
	if err != nil {
		return Result{Action: Unsubscribe, Err: err}
	}
	r, err := s.Unsub.Do(ctx, unsubscribe.Parse(lu, lup))
	if err != nil {
		return Result{Action: Unsubscribe, Err: fmt.Errorf("unsubscribe via %s failed: %w", r.Method, err)}
	}
	switch r.Method {
	case unsubscribe.MethodNone:
		return Result{Action: Unsubscribe, Detail: "No unsubscribe option"}
	case unsubscribe.MethodManual:
		return Result{Action: Unsubscribe, OK: true, ManualLink: r.Link, Detail: "Open the unsubscribe page to finish: " + r.Link}
	}
	detail := "Unsubscribed via " + r.Method
	if thenArchive {
		m := s.move(ctx, email, Archive)
		if m.Err != nil {
			return Result{Action: Unsubscribe, Err: m.Err, Detail: detail + "; archive failed: " + m.Err.Error()}
		}
		return Result{Action: Unsubscribe, Messages: m.Messages, OK: true, Detail: detail + "; " + m.Detail}
	}
	if err := s.Store.SetSenderStatus(ctx, email, store.StatusCleaned); err != nil {
		return Result{Action: Unsubscribe, Err: err}
	}
	return Result{Action: Unsubscribe, OK: true, Detail: detail}
}
