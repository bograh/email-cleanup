// Package gmailfake provides an in-memory gmail.Mailbox for tests.
package gmailfake

import (
	"context"
	"slices"
	"sync"

	"email-cleanup/internal/gmail"
)

type ModifyCall struct{ IDs, Add, Remove []string }

type FilterCall struct {
	From   string
	Action gmail.FilterAction
}

type SentMail struct{ To, Subject, Body string }

// Fake is safe for concurrent use. Set the error fields before use.
type Fake struct {
	ListErr, ModifyErr, FilterErr, SendErr error
	GetErr                                 map[string]error

	mu       sync.Mutex
	email    string
	inbox    []string
	messages map[string]gmail.MessageMeta
	queries  []string
	getCalls int
	modified []ModifyCall
	filters  []FilterCall
	sent     []SentMail
}

func New(email string) *Fake {
	return &Fake{email: email, GetErr: map[string]error{}, messages: map[string]gmail.MessageMeta{}}
}

func (f *Fake) AddInbox(m gmail.MessageMeta) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages[m.ID] = m
	f.inbox = append(f.inbox, m.ID)
}

func (f *Fake) RemoveFromInbox(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inbox = slices.DeleteFunc(f.inbox, func(s string) bool { return s == id })
}

func (f *Fake) Profile(ctx context.Context) (string, error) { return f.email, nil }

func (f *Fake) ListInboxIDs(ctx context.Context, query string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, query)
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	return slices.Clone(f.inbox), nil
}

func (f *Fake) GetMetadata(ctx context.Context, id string) (gmail.MessageMeta, error) {
	if err := ctx.Err(); err != nil {
		return gmail.MessageMeta{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	if err := f.GetErr[id]; err != nil {
		return gmail.MessageMeta{}, err
	}
	return f.messages[id], nil
}

func (f *Fake) BatchModify(ctx context.Context, ids, add, remove []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ModifyErr != nil {
		return f.ModifyErr
	}
	f.modified = append(f.modified, ModifyCall{IDs: slices.Clone(ids), Add: slices.Clone(add), Remove: slices.Clone(remove)})
	if slices.Contains(remove, gmail.LabelInbox) {
		f.inbox = slices.DeleteFunc(f.inbox, func(s string) bool { return slices.Contains(ids, s) })
	}
	return nil
}

func (f *Fake) CreateFilter(ctx context.Context, from string, action gmail.FilterAction) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FilterErr != nil {
		return f.FilterErr
	}
	f.filters = append(f.filters, FilterCall{From: from, Action: action})
	return nil
}

func (f *Fake) SendMail(ctx context.Context, to, subject, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.SendErr != nil {
		return f.SendErr
	}
	f.sent = append(f.sent, SentMail{To: to, Subject: subject, Body: body})
	return nil
}

func (f *Fake) Queries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.queries)
}

func (f *Fake) GetCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getCalls
}

func (f *Fake) ModifyCalls() []ModifyCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.modified)
}

func (f *Fake) FilterCalls() []FilterCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.filters)
}

func (f *Fake) SentMail() []SentMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}
