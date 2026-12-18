package auth

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/storage"
)

func TestAPIKeys(t *testing.T) {
	m := setup(t)
	ctx := context.Background()
	if _, _, err := m.CreateAPIKey(ctx, 1, "x", "publish"); !errors.Is(err, ErrScope) {
		t.Fatalf("unknown scope: %v", err)
	}
	key, k, err := m.CreateAPIKey(ctx, 1, "Claude", ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, "bpk_") || len(key) < 30 || k.Hint != key[:8] {
		t.Fatalf("key %q, hint %q", key, k.Hint)
	}
	// The store keeps only the hash.
	keys, err := m.Store.ListAPIKeys(ctx)
	if err != nil || len(keys) != 1 {
		t.Fatalf("list: %v %v", keys, err)
	}
	if s := keys[0]; s.Hash == key || strings.Contains(s.Hash+s.Hint+s.Name, key) || s.Name != "Claude" || s.Scope != ScopeWrite || !s.LastUsedAt.IsZero() {
		t.Fatalf("stored key: %+v", s)
	}

	check := func(header string) (*storage.APIKey, *storage.User) {
		t.Helper()
		r := httptest.NewRequest("POST", "/mcp", nil)
		if header != "" {
			r.Header.Set("Authorization", header)
		}
		k, u, err := m.APIKey(r)
		if err != nil {
			t.Fatalf("%q: %v", header, err)
		}
		if (k == nil) != (u == nil) {
			t.Fatalf("%q: key %v, user %v", header, k, u)
		}
		return k, u
	}
	for _, h := range []string{"Bearer " + key, "bearer " + key, key, "  Bearer   " + key + " "} {
		if k, u := check(h); k == nil || u.Email != "a@b.de" || k.Scope != ScopeWrite {
			t.Errorf("%q: key %v, user %v", h, k, u)
		}
	}
	for _, h := range []string{"", "Bearer", "Bearer " + key + "x", "Basic " + key, "Bearer bpk_", "Bearer " + strings.TrimPrefix(key, "bpk_")} {
		if k, _ := check(h); k != nil {
			t.Errorf("%q accepted", h)
		}
	}
	// Use is recorded, so the admin can show it.
	got, err := m.Store.GetAPIKey(ctx, k.Hash)
	if err != nil || got.LastUsedAt.IsZero() {
		t.Errorf("last use not recorded: %+v %v", got, err)
	}

	// A key of a user that is gone acts for no one.
	orphan, _, err := m.CreateAPIKey(ctx, 99, "old", ScopeRead)
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := check("Bearer " + orphan); k != nil {
		t.Error("key without user accepted")
	}

	// Revoked keys stop working at once.
	if err := m.Store.DeleteAPIKey(ctx, k.ID); err != nil {
		t.Fatal(err)
	}
	if k, _ := check("Bearer " + key); k != nil {
		t.Error("revoked key accepted")
	}
	if err := m.Store.DeleteAPIKey(ctx, k.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
}
