package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

const (
	SettingWindow      = "window"
	SettingLastSync    = "last_sync_at"
	SettingLastAnalyze = "last_analyze_at"
	SettingReconnect   = "reconnect"
)

func (s *Store) GetSetting(ctx context.Context, key, def string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// GetTimeSetting returns the zero time when the setting is unset.
func (s *Store) GetTimeSetting(ctx context.Context, key string) (time.Time, error) {
	v, err := s.GetSetting(ctx, key, "0")
	if err != nil {
		return time.Time{}, err
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return time.Time{}, nil
	}
	return fromUnix(n), nil
}

func (s *Store) SetTimeSetting(ctx context.Context, key string, t time.Time) error {
	return s.SetSetting(ctx, key, strconv.FormatInt(unix(t), 10))
}
