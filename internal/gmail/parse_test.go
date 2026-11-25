package gmail

import (
	"testing"
	"time"

	gmailapi "google.golang.org/api/gmail/v1"
)

func TestParseFrom(t *testing.T) {
	cases := []struct{ raw, email, name string }{
		{`"Shop News" <News@Shop.com>`, "news@shop.com", "Shop News"},
		{`alerts@bank.com`, "alerts@bank.com", ""},
		{`=?UTF-8?Q?Caf=C3=A9?= <cafe@x.com>`, "cafe@x.com", "Café"},
		{`Broken Name, Inc <weird@x.com>`, "weird@x.com", "Broken Name, Inc"},
		{`not an address`, "not an address", ""},
	}
	for _, c := range cases {
		email, name := ParseFrom(c.raw)
		if email != c.email || name != c.name {
			t.Errorf("ParseFrom(%q) = %q, %q; want %q, %q", c.raw, email, name, c.email, c.name)
		}
	}
}

func TestMetaFromMessage(t *testing.T) {
	m := &gmailapi.Message{
		Id: "m1", ThreadId: "t1", Snippet: "Hi &amp; bye &#39;all&#39;", InternalDate: 1700000000000,
		Payload: &gmailapi.MessagePart{Headers: []*gmailapi.MessagePartHeader{
			{Name: "From", Value: "A <a@b.com>"},
			{Name: "subject", Value: "Hello"},
			{Name: "List-Unsubscribe", Value: "<https://x>"},
			{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"},
		}},
	}
	got := metaFromMessage(m)
	want := MessageMeta{
		ID: "m1", ThreadID: "t1", From: "A <a@b.com>", Subject: "Hello", Snippet: "Hi & bye 'all'",
		ListUnsubscribe: "<https://x>", ListUnsubscribePost: "List-Unsubscribe=One-Click",
		Date: time.UnixMilli(1700000000000).UTC(),
	}
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
