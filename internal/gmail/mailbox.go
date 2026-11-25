// Package gmail wraps the Gmail API behind a small Mailbox interface.
package gmail

import (
	"context"
	"errors"
	"time"
)

const (
	LabelInbox = "INBOX"
	LabelTrash = "TRASH"
)

// ErrNotFound means the message no longer exists (e.g. deleted after listing).
var ErrNotFound = errors.New("gmail: message not found")

// ErrAuth wraps errors caused by an expired or revoked authorization.
var ErrAuth = errors.New("gmail: authorization expired or revoked")

type MessageMeta struct {
	ID                  string
	ThreadID            string
	From                string
	Subject             string
	Snippet             string
	ListUnsubscribe     string
	ListUnsubscribePost string
	Date                time.Time
}

type FilterAction string

const (
	FilterTrash   FilterAction = "trash"
	FilterArchive FilterAction = "archive"
)

type Mailbox interface {
	// Profile returns the connected account's email address.
	Profile(ctx context.Context) (string, error)
	// ListInboxIDs returns all message IDs matching a Gmail search query.
	ListInboxIDs(ctx context.Context, query string) ([]string, error)
	GetMetadata(ctx context.Context, id string) (MessageMeta, error)
	BatchModify(ctx context.Context, ids, add, remove []string) error
	CreateFilter(ctx context.Context, from string, action FilterAction) error
	SendMail(ctx context.Context, to, subject, body string) error
}
