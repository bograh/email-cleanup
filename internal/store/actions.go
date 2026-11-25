package store

import (
	"context"
	"time"
)

type ActionLog struct {
	ID           int64
	SenderEmail  string
	Action       string
	MessageCount int
	OK           bool
	Detail       string
	CreatedAt    time.Time
}

func (s *Store) LogAction(ctx context.Context, a ActionLog) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	ok := 0
	if a.OK {
		ok = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO actions (sender_email, action, message_count, ok, detail, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		a.SenderEmail, a.Action, a.MessageCount, ok, a.Detail, unix(a.CreatedAt))
	return err
}

// ListActions returns the newest actions first.
func (s *Store) ListActions(ctx context.Context, limit int) ([]ActionLog, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, sender_email, action, message_count, ok, detail, created_at
		 FROM actions ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActionLog
	for rows.Next() {
		var a ActionLog
		var ok int
		var created int64
		if err := rows.Scan(&a.ID, &a.SenderEmail, &a.Action, &a.MessageCount, &ok, &a.Detail, &created); err != nil {
			return nil, err
		}
		a.OK = ok == 1
		a.CreatedAt = fromUnix(created)
		out = append(out, a)
	}
	return out, rows.Err()
}
