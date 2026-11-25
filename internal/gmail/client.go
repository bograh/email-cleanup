package gmail

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/oauth2"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// Client is the real Gmail implementation of Mailbox.
type Client struct{ svc *gmailapi.Service }

// NewClient builds a Gmail client. onRefresh is called with every newly refreshed token.
func NewClient(cfg *oauth2.Config, tok *oauth2.Token, onRefresh func(*oauth2.Token)) (*Client, error) {
	// Background context: the token source outlives any single request.
	if tok == nil {
		return nil, errors.New("gmail: nil token")
	}
	ctx := context.Background()
	ts := &persistingSource{base: cfg.TokenSource(ctx, tok), save: onRefresh, last: tok.AccessToken}
	svc, err := gmailapi.NewService(ctx, option.WithTokenSource(ts))
	if err != nil {
		return nil, err
	}
	return &Client{svc: svc}, nil
}

func (c *Client) Profile(ctx context.Context) (string, error) {
	var email string
	err := withRetry(ctx, func() error {
		p, err := c.svc.Users.GetProfile("me").Context(ctx).Do()
		if err != nil {
			return err
		}
		email = p.EmailAddress
		return nil
	})
	return email, err
}

func (c *Client) ListInboxIDs(ctx context.Context, query string) ([]string, error) {
	var ids []string
	pageToken := ""
	for {
		var resp *gmailapi.ListMessagesResponse
		err := withRetry(ctx, func() error {
			call := c.svc.Users.Messages.List("me").Q(query).MaxResults(500).
				Fields("messages/id", "nextPageToken").Context(ctx)
			if pageToken != "" {
				call = call.PageToken(pageToken)
			}
			var err error
			resp, err = call.Do()
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, m := range resp.Messages {
			ids = append(ids, m.Id)
		}
		if resp.NextPageToken == "" {
			return ids, nil
		}
		pageToken = resp.NextPageToken
	}
}

func (c *Client) GetMetadata(ctx context.Context, id string) (MessageMeta, error) {
	var meta MessageMeta
	err := withRetry(ctx, func() error {
		m, err := c.svc.Users.Messages.Get("me", id).Format("metadata").
			MetadataHeaders("From", "Subject", "Date", "List-Unsubscribe", "List-Unsubscribe-Post").
			Context(ctx).Do()
		if err != nil {
			return err
		}
		meta = metaFromMessage(m)
		return nil
	})
	var ge *googleapi.Error
	if errors.As(err, &ge) && ge.Code == 404 {
		return meta, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return meta, err
}

// BatchModify changes labels in chunks of 1000 (the API limit).
func (c *Client) BatchModify(ctx context.Context, ids, add, remove []string) error {
	for start := 0; start < len(ids); start += 1000 {
		end := min(start+1000, len(ids))
		chunk := ids[start:end]
		err := withRetry(ctx, func() error {
			return c.svc.Users.Messages.BatchModify("me", &gmailapi.BatchModifyMessagesRequest{
				Ids: chunk, AddLabelIds: add, RemoveLabelIds: remove,
			}).Context(ctx).Do()
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// CreateFilter makes future mail from `from` skip the inbox (and go to Trash for FilterTrash).
// An identical existing filter counts as success.
func (c *Client) CreateFilter(ctx context.Context, from string, action FilterAction) error {
	act := &gmailapi.FilterAction{RemoveLabelIds: []string{LabelInbox}}
	if action == FilterTrash {
		act.AddLabelIds = []string{LabelTrash}
	}
	err := withRetry(ctx, func() error {
		_, err := c.svc.Users.Settings.Filters.Create("me", &gmailapi.Filter{
			Criteria: &gmailapi.FilterCriteria{From: from},
			Action:   act,
		}).Context(ctx).Do()
		return err
	})
	var ge *googleapi.Error
	if errors.As(err, &ge) && ge.Code == 400 && strings.Contains(strings.ToLower(ge.Message), "already exists") {
		return nil
	}
	return err
}

func (c *Client) SendMail(ctx context.Context, to, subject, body string) error {
	clean := func(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
	raw := fmt.Sprintf("To: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		clean(to), clean(subject), body)
	return withRetry(ctx, func() error {
		_, err := c.svc.Users.Messages.Send("me", &gmailapi.Message{
			Raw: base64.URLEncoding.EncodeToString([]byte(raw)),
		}).Context(ctx).Do()
		return err
	})
}

var _ Mailbox = (*Client)(nil)
