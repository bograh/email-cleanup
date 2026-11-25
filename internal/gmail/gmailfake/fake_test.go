package gmailfake

import (
	"context"
	"testing"

	"email-cleanup/internal/gmail"
)

var _ gmail.Mailbox = (*Fake)(nil)

func TestFakeBatchModifyRemovesFromInbox(t *testing.T) {
	f := New("me@example.com")
	f.AddInbox(gmail.MessageMeta{ID: "m1"})
	f.AddInbox(gmail.MessageMeta{ID: "m2"})
	if err := f.BatchModify(context.Background(), []string{"m1"}, nil, []string{gmail.LabelInbox}); err != nil {
		t.Fatal(err)
	}
	ids, _ := f.ListInboxIDs(context.Background(), "q")
	if len(ids) != 1 || ids[0] != "m2" {
		t.Fatalf("ids = %v", ids)
	}
	if len(f.ModifyCalls()) != 1 || f.Queries()[0] != "q" {
		t.Fatal("calls not recorded")
	}
}
