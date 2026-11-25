package gmail

import (
	"html"
	"net/mail"
	"strings"
	"time"

	gmailapi "google.golang.org/api/gmail/v1"
)

// ParseFrom extracts a lowercased address and display name from a From header.
func ParseFrom(raw string) (email, name string) {
	if addr, err := mail.ParseAddress(raw); err == nil {
		return strings.ToLower(addr.Address), addr.Name
	}
	if i, j := strings.LastIndex(raw, "<"), strings.LastIndex(raw, ">"); i >= 0 && j > i {
		return strings.ToLower(strings.TrimSpace(raw[i+1 : j])), strings.Trim(strings.TrimSpace(raw[:i]), `"`)
	}
	return strings.ToLower(strings.TrimSpace(raw)), ""
}

func metaFromMessage(m *gmailapi.Message) MessageMeta {
	meta := MessageMeta{
		ID:       m.Id,
		ThreadID: m.ThreadId,
		Snippet:  html.UnescapeString(m.Snippet),
		Date:     time.UnixMilli(m.InternalDate).UTC(),
	}
	if m.Payload == nil {
		return meta
	}
	for _, h := range m.Payload.Headers {
		switch strings.ToLower(h.Name) {
		case "from":
			meta.From = h.Value
		case "subject":
			meta.Subject = h.Value
		case "list-unsubscribe":
			meta.ListUnsubscribe = h.Value
		case "list-unsubscribe-post":
			meta.ListUnsubscribePost = h.Value
		}
	}
	return meta
}
