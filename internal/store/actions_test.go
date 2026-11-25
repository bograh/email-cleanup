package store

import (
	"testing"
	"time"
)

func TestActionLog(t *testing.T) {
	s := openTest(t)
	now := time.Now().Truncate(time.Second)
	if err := s.LogAction(ctx, ActionLog{SenderEmail: "a@x.com", Action: "trash", MessageCount: 3, OK: true, Detail: "Trashed 3 messages", CreatedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.LogAction(ctx, ActionLog{SenderEmail: "b@x.com", Action: "unsubscribe", OK: false, Detail: "boom", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	logs, err := s.ListActions(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 || logs[0].SenderEmail != "b@x.com" || logs[0].OK || logs[1].MessageCount != 3 || !logs[1].OK {
		t.Fatalf("logs = %+v", logs)
	}
	if !logs[0].CreatedAt.Equal(now) {
		t.Fatalf("CreatedAt = %v", logs[0].CreatedAt)
	}
}
