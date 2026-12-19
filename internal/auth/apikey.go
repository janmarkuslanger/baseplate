package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/storage"
)

// API key scopes: what a key may do.
const (
	// ScopeRead reads content.
	ScopeRead = "read"
	// ScopeWrite reads content and saves drafts. It does not publish.
	ScopeWrite = "write"
)

const (
	// apiKeyPrefix starts every key, so it is recognizable in configs and
	// secret scanners.
	apiKeyPrefix = "bpk_"
	// apiKeyHint is how much of the key the admin shows: the prefix and
	// four characters.
	apiKeyHint = len(apiKeyPrefix) + 4
	// touchEvery limits how often a key's last use is written.
	touchEvery = 5 * time.Minute
)

// ErrScope is returned for a scope other than ScopeRead and ScopeWrite.
var ErrScope = i18n.Key("keys.error.scope")

// CreateAPIKey creates a key that acts for the user. It returns the key,
// which cannot be shown again: the store keeps only its hash.
func (m *Manager) CreateAPIKey(ctx context.Context, userID int64, name, scope string) (string, *storage.APIKey, error) {
	if scope != ScopeRead && scope != ScopeWrite {
		return "", nil, ErrScope
	}
	key := apiKeyPrefix + token()
	k := &storage.APIKey{UserID: userID, Name: name, Scope: scope, Hash: tokenHash(key), Hint: key[:apiKeyHint]}
	if err := m.Store.CreateAPIKey(ctx, k); err != nil {
		return "", nil, err
	}
	return key, k, nil
}

// APIKey returns the key sent in the request's Authorization header, as
// "Bearer <key>" or the key alone, and the user it acts for. Without a
// valid key both are nil; err means the store failed to answer.
func (m *Manager) APIKey(r *http.Request) (*storage.APIKey, *storage.User, error) {
	key := bearerToken(r)
	if !strings.HasPrefix(key, apiKeyPrefix) {
		return nil, nil, nil
	}
	ctx := r.Context()
	k, err := m.Store.GetAPIKey(ctx, tokenHash(key))
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("get api key: %w", err)
	}
	u, err := m.Store.GetUser(ctx, k.UserID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("get user %d: %w", k.UserID, err)
	}
	if now := time.Now(); now.Sub(k.LastUsedAt) >= touchEvery {
		// Only shown in the admin: a failed write must not fail the request.
		if err := m.Store.TouchAPIKey(ctx, k.ID, now); err != nil {
			m.logger().Warn("auth: record api key use", "key", k.ID, "err", err)
		}
	}
	return k, u, nil
}

// bearerToken returns the credential of the Authorization header: what
// follows "Bearer ", or the whole value if it has no scheme.
func bearerToken(r *http.Request) string {
	v := strings.TrimSpace(r.Header.Get("Authorization"))
	if scheme, rest, ok := strings.Cut(v, " "); ok && strings.EqualFold(scheme, "Bearer") {
		v = strings.TrimSpace(rest)
	}
	return v
}
