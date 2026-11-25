package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	StatusPending = "pending"
	StatusKept    = "kept"
	StatusCleaned = "cleaned"

	// UnanalyzedCategory is the display/filter name for senders without an AI verdict.
	UnanalyzedCategory = "Unanalyzed"
)

type Sender struct {
	Email          string
	Domain         string
	DisplayName    string
	MessageCount   int
	LatestDate     time.Time
	HasUnsubscribe bool
	Category       string
	Summary        string
	Recommendation string
	Confidence     float64
	Analyzed       bool
	Fallback       bool // placeholder verdict from a failed analysis; will be retried
	Status         string
}

type SenderFilter struct {
	Category       string // "" = all; UnanalyzedCategory = not analyzed yet
	Recommendation string // "" = all
	Query          string // substring of email or display name
	Sort           string // "count" (default) or "date"
	IncludeDone    bool   // include kept and cleaned senders
}

type Overview struct {
	InboxMessages  int
	Senders        int
	SafeToClean    int
	Unsubscribable int
}

type CategoryStat struct {
	Name     string
	Senders  int
	Messages int
}

type Analysis struct {
	Category       string
	Summary        string
	Recommendation string
	Confidence     float64
}

const senderCols = `email, domain, display_name, message_count, latest_date, has_unsubscribe,
	category, summary, recommendation, confidence, analyzed_at, analyzed_count, status`

type scanner interface{ Scan(dest ...any) error }

func scanSender(sc scanner) (Sender, error) {
	var s Sender
	var latest, analyzedAt, analyzedCount int64
	var hasUnsub int
	err := sc.Scan(&s.Email, &s.Domain, &s.DisplayName, &s.MessageCount, &latest, &hasUnsub,
		&s.Category, &s.Summary, &s.Recommendation, &s.Confidence, &analyzedAt, &analyzedCount, &s.Status)
	s.LatestDate = fromUnix(latest)
	s.HasUnsubscribe = hasUnsub == 1
	s.Analyzed = analyzedAt != 0
	s.Fallback = analyzedCount == -1
	return s, err
}

func (s *Store) querySenders(ctx context.Context, q string, args ...any) ([]Sender, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sender
	for rows.Next() {
		snd, err := scanSender(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, snd)
	}
	return out, rows.Err()
}

// RefreshSenders rebuilds sender aggregates from messages. AI fields are kept,
// and a cleaned sender that has new inbox mail goes back to pending.
func (s *Store) RefreshSenders(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO senders (email, domain, display_name, message_count, latest_date, has_unsubscribe)
		SELECT m.sender_email,
		       CASE WHEN instr(m.sender_email, '@') > 0 THEN substr(m.sender_email, instr(m.sender_email, '@') + 1) ELSE '' END,
		       (SELECT m2.sender_name FROM messages m2 WHERE m2.sender_email = m.sender_email ORDER BY m2.date DESC LIMIT 1),
		       SUM(CASE WHEN m.state = 'inbox' THEN 1 ELSE 0 END),
		       MAX(m.date),
		       MAX(CASE WHEN m.list_unsubscribe <> '' THEN 1 ELSE 0 END)
		FROM messages m
		WHERE true
		GROUP BY m.sender_email
		ON CONFLICT(email) DO UPDATE SET
		  display_name = excluded.display_name,
		  message_count = excluded.message_count,
		  latest_date = excluded.latest_date,
		  has_unsubscribe = excluded.has_unsubscribe,
		  status = CASE WHEN senders.status = 'cleaned' AND excluded.message_count > 0 AND excluded.latest_date > senders.latest_date THEN 'pending' ELSE senders.status END`)
	return err
}

func (s *Store) ListSenders(ctx context.Context, f SenderFilter) ([]Sender, error) {
	q := `SELECT ` + senderCols + ` FROM senders WHERE `
	var args []any
	if f.IncludeDone {
		q += `(message_count > 0 OR status <> 'pending')`
	} else {
		q += `message_count > 0 AND status = 'pending'`
	}
	switch f.Category {
	case "":
	case UnanalyzedCategory:
		q += ` AND category = ''`
	default:
		q += ` AND category = ?`
		args = append(args, f.Category)
	}
	if f.Recommendation != "" {
		q += ` AND recommendation = ?`
		args = append(args, f.Recommendation)
	}
	if f.Query != "" {
		like := "%" + strings.ToLower(f.Query) + "%"
		q += ` AND (email LIKE ? OR lower(display_name) LIKE ?)`
		args = append(args, like, like)
	}
	if f.Sort == "date" {
		q += ` ORDER BY latest_date DESC, email`
	} else {
		q += ` ORDER BY message_count DESC, email`
	}
	return s.querySenders(ctx, q, args...)
}

func (s *Store) GetSender(ctx context.Context, email string) (Sender, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+senderCols+` FROM senders WHERE email = ?`, strings.ToLower(email))
	snd, err := scanSender(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Sender{}, ErrNotFound
	}
	return snd, err
}

func (s *Store) Overview(ctx context.Context) (Overview, error) {
	var o Overview
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM messages WHERE state = 'inbox'),
		(SELECT COUNT(*) FROM senders WHERE message_count > 0),
		(SELECT COALESCE(SUM(message_count), 0) FROM senders
		   WHERE status = 'pending' AND recommendation IN ('trash', 'archive', 'unsubscribe')),
		(SELECT COUNT(*) FROM senders WHERE status = 'pending' AND message_count > 0 AND has_unsubscribe = 1)`).
		Scan(&o.InboxMessages, &o.Senders, &o.SafeToClean, &o.Unsubscribable)
	return o, err
}

// CategoryStats summarizes pending senders by category, largest first.
func (s *Store) CategoryStats(ctx context.Context) ([]CategoryStat, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT CASE WHEN category = '' THEN ? ELSE category END AS c, COUNT(*), SUM(message_count)
		FROM senders WHERE status = 'pending' AND message_count > 0
		GROUP BY c ORDER BY SUM(message_count) DESC, c`, UnanalyzedCategory)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CategoryStat
	for rows.Next() {
		var c CategoryStat
		if err := rows.Scan(&c.Name, &c.Senders, &c.Messages); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) SetSenderStatus(ctx context.Context, email, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE senders SET status = ? WHERE email = ?`, status, strings.ToLower(email))
	return err
}

// SendersNeedingAnalysis returns pending senders never analyzed or whose inbox count changed since.
func (s *Store) SendersNeedingAnalysis(ctx context.Context) ([]Sender, error) {
	return s.querySenders(ctx, `SELECT `+senderCols+` FROM senders
		WHERE status = 'pending' AND message_count > 0 AND (analyzed_at = 0 OR message_count <> analyzed_count)
		ORDER BY message_count DESC, email`)
}

func (s *Store) SaveAnalysis(ctx context.Context, email string, a Analysis, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE senders SET category = ?, summary = ?, recommendation = ?,
		confidence = ?, analyzed_at = ?, analyzed_count = message_count WHERE email = ?`,
		a.Category, a.Summary, a.Recommendation, a.Confidence, unix(at), strings.ToLower(email))
	return err
}

// SaveFallbackAnalysis stores a placeholder verdict but leaves the sender
// selected by SendersNeedingAnalysis so the next Analyze run retries it.
// message_count is never negative, so analyzed_count = -1 never matches it.
func (s *Store) SaveFallbackAnalysis(ctx context.Context, email string, a Analysis, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE senders SET category = ?, summary = ?, recommendation = ?,
		confidence = ?, analyzed_at = ?, analyzed_count = -1 WHERE email = ?`,
		a.Category, a.Summary, a.Recommendation, a.Confidence, unix(at), strings.ToLower(email))
	return err
}

// ClearMailData removes the cached messages, sender aggregates/analysis and
// sync timestamps, e.g. when the account is disconnected. The action history
// and user preferences (such as the sync window) are kept.
func (s *Store) ClearMailData(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM messages`,
		`DELETE FROM senders`,
		`DELETE FROM settings WHERE key IN ('` + SettingLastSync + `', '` + SettingLastAnalyze + `')`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}
