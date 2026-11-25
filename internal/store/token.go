package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *Store) SaveToken(ctx context.Context, tokenJSON, accountEmail string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO oauth_token (id, token_json, account_email, updated_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET token_json = excluded.token_json,
		   account_email = excluded.account_email, updated_at = excluded.updated_at`,
		tokenJSON, accountEmail, time.Now().Unix())
	return err
}

// LoadToken returns ErrNotFound when no account is connected.
func (s *Store) LoadToken(ctx context.Context) (tokenJSON, accountEmail string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT token_json, account_email FROM oauth_token WHERE id = 1`).
		Scan(&tokenJSON, &accountEmail)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return tokenJSON, accountEmail, err
}

func (s *Store) DeleteToken(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM oauth_token`)
	return err
}
