package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	StateInbox    = "inbox"
	StateArchived = "archived"
	StateTrashed  = "trashed"
)

type Message struct {
	ID                  string
	ThreadID            string
	SenderEmail         string
	SenderName          string
	Subject             string
	Snippet             string
	Date                time.Time
	ListUnsubscribe     string
	ListUnsubscribePost string
	State               string
}

const messageCols = `id, thread_id, sender_email, sender_name, subject, snippet, date, list_unsubscribe, list_unsubscribe_post, state`

// InsertMessage inserts or replaces a message. SenderEmail is lowercased; empty State means inbox.
func (s *Store) InsertMessage(ctx context.Context, m Message) error {
	if m.State == "" {
		m.State = StateInbox
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (`+messageCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET thread_id = excluded.thread_id, sender_email = excluded.sender_email,
		   sender_name = excluded.sender_name, subject = excluded.subject, snippet = excluded.snippet,
		   date = excluded.date, list_unsubscribe = excluded.list_unsubscribe,
		   list_unsubscribe_post = excluded.list_unsubscribe_post, state = excluded.state`,
		m.ID, m.ThreadID, strings.ToLower(strings.TrimSpace(m.SenderEmail)), m.SenderName, m.Subject, m.Snippet,
		unix(m.Date), m.ListUnsubscribe, m.ListUnsubscribePost, m.State)
	return err
}

func (s *Store) KnownMessageIDs(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM messages`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

// ReconcileInbox makes the cache match Gmail after a sync: listed messages are
// set back to inbox, and cached inbox messages inside the window that were not
// listed are marked archived (they left the inbox outside this app).
func (s *Store) ReconcileInbox(ctx context.Context, listed []string, windowStart time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS listed_ids (id TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM listed_ids`); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO listed_ids (id) VALUES (?)`)
	if err != nil {
		return err
	}
	for _, id := range listed {
		if _, err := stmt.ExecContext(ctx, id); err != nil {
			stmt.Close()
			return err
		}
	}
	stmt.Close()
	if _, err := tx.ExecContext(ctx,
		`UPDATE messages SET state = 'inbox' WHERE state <> 'inbox' AND id IN (SELECT id FROM listed_ids)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE messages SET state = 'archived'
		 WHERE state = 'inbox' AND date >= ? AND id NOT IN (SELECT id FROM listed_ids)`, unix(windowStart)); err != nil {
		return err
	}
	return tx.Commit()
}

// RecentMessages returns the sender's newest inbox messages.
func (s *Store) RecentMessages(ctx context.Context, senderEmail string, limit int) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageCols+` FROM messages WHERE sender_email = ? AND state = 'inbox' ORDER BY date DESC LIMIT ?`,
		strings.ToLower(senderEmail), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var date int64
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.SenderEmail, &m.SenderName, &m.Subject, &m.Snippet,
			&date, &m.ListUnsubscribe, &m.ListUnsubscribePost, &m.State); err != nil {
			return nil, err
		}
		m.Date = fromUnix(date)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) InboxMessageIDs(ctx context.Context, senderEmail string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE sender_email = ? AND state = 'inbox' ORDER BY date DESC`,
		strings.ToLower(senderEmail))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) SetMessagesState(ctx context.Context, ids []string, state string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE messages SET state = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.ExecContext(ctx, state, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LatestUnsubscribeHeaders returns the List-Unsubscribe headers from the sender's
// newest message that has one, or empty strings if none does.
func (s *Store) LatestUnsubscribeHeaders(ctx context.Context, senderEmail string) (string, string, error) {
	var lu, lup string
	err := s.db.QueryRowContext(ctx,
		`SELECT list_unsubscribe, list_unsubscribe_post FROM messages
		 WHERE sender_email = ? AND list_unsubscribe <> '' ORDER BY date DESC LIMIT 1`,
		strings.ToLower(senderEmail)).Scan(&lu, &lup)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return lu, lup, err
}
