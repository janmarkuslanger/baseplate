package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// APIKey lets a program act for an admin user, such as an AI agent over
// MCP. The store keeps a hash of the key, never the key itself.
type APIKey struct {
	ID     int64
	UserID int64
	// Name tells the keys apart in the admin, e.g. "Claude".
	Name string
	// Scope is what the key may do (see internal/auth).
	Scope string
	// Hash identifies the key: SHA-256 of it, hex-encoded.
	Hash string
	// Hint is the start of the key, shown in the admin to recognize it.
	Hint       string
	CreatedAt  time.Time
	LastUsedAt time.Time // zero: never used
}

// APIKeys stores API keys.
type APIKeys interface {
	CreateAPIKey(ctx context.Context, k *APIKey) error
	// GetAPIKey returns the key with the given hash, ErrNotFound if none.
	GetAPIKey(ctx context.Context, hash string) (*APIKey, error)
	// ListAPIKeys returns all keys, newest first.
	ListAPIKeys(ctx context.Context) ([]APIKey, error)
	// DeleteAPIKey revokes a key; ErrNotFound if there is none with id.
	DeleteAPIKey(ctx context.Context, id int64) error
	// TouchAPIKey records that the key was used at t.
	TouchAPIKey(ctx context.Context, id int64, t time.Time) error
}

const apiKeyColumns = `id, user_id, name, scope, hash, hint, created_at, last_used_at`

func (s *SQLStore) CreateAPIKey(ctx context.Context, k *APIKey) error {
	k.CreatedAt = s.now()
	res, err := s.conn().ExecContext(ctx, `INSERT INTO api_keys (user_id, name, scope, hash, hint, created_at, last_used_at) VALUES (?, ?, ?, ?, ?, ?, 0)`,
		k.UserID, k.Name, k.Scope, k.Hash, k.Hint, k.CreatedAt.Unix())
	if err != nil {
		return err
	}
	k.ID, err = res.LastInsertId()
	return err
}

func (s *SQLStore) GetAPIKey(ctx context.Context, hash string) (*APIKey, error) {
	k, err := scanAPIKey(s.reader().QueryRowContext(ctx, `SELECT `+apiKeyColumns+` FROM api_keys WHERE hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return k, err
}

func (s *SQLStore) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	rows, err := s.reader().QueryContext(ctx, `SELECT `+apiKeyColumns+` FROM api_keys ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

func (s *SQLStore) DeleteAPIKey(ctx context.Context, id int64) error {
	res, err := s.conn().ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return mustAffect(res)
}

func (s *SQLStore) TouchAPIKey(ctx context.Context, id int64, t time.Time) error {
	_, err := s.conn().ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, t.Unix(), id)
	return err
}

func scanAPIKey(r scanner) (*APIKey, error) {
	var k APIKey
	var created, used int64
	if err := r.Scan(&k.ID, &k.UserID, &k.Name, &k.Scope, &k.Hash, &k.Hint, &created, &used); err != nil {
		return nil, err
	}
	k.CreatedAt = time.Unix(created, 0)
	if used != 0 {
		k.LastUsedAt = time.Unix(used, 0)
	}
	return &k, nil
}
