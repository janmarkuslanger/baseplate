package auth

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/janmarkuslanger/baseplate/password"
	"github.com/janmarkuslanger/baseplate/storage"
)

// Whoever has an account must not clear the count of their guesses at
// another one by logging in to their own.
func TestOwnLoginKeepsFailedAttempts(t *testing.T) {
	m := setup(t)
	ctx := context.Background()
	if err := m.Store.CreateUser(ctx, &storage.User{Email: "victim@b.de", PasswordHash: password.Hash("secret")}); err != nil {
		t.Fatal(err)
	}
	for i := range limitMax {
		if _, err := m.Login(ctx, "ip", "victim@b.de", "guess"); !errors.Is(err, ErrInvalidLogin) {
			t.Fatalf("guess %d: %v", i+1, err)
		}
		if i == limitMax-1 {
			break
		}
		if _, err := m.Login(ctx, "ip", "a@b.de", "pw"); err != nil {
			t.Fatalf("own login %d: %v", i+1, err)
		}
	}
	if _, err := m.Login(ctx, "ip", "victim@b.de", "secret"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("guess beyond the limit: want ErrRateLimited, got %v", err)
	}
}

func TestSuccessfulLoginsAreNotLimited(t *testing.T) {
	m := setup(t)
	for i := range limitMax + 2 {
		if _, err := m.Login(context.Background(), "ip", "a@b.de", "pw"); err != nil {
			t.Fatalf("login %d: %v", i+1, err)
		}
	}
}

// Guesses at one account count together, whatever address they come from
// and however the e-mail is written; unknown e-mails behave the same.
func TestLoginLimitPerAccount(t *testing.T) {
	for _, c := range []struct{ name, email, variant string }{
		{"known", "a@b.de", "A@B.de"},
		{"unknown", "nobody@b.de", "Nobody@B.de"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := setup(t)
			ctx := context.Background()
			u, err := m.Store.GetUserByEmail(ctx, c.email)
			if errors.Is(err, storage.ErrNotFound) {
				u = nil
			} else if err != nil {
				t.Fatal(err)
			}
			// Counted directly: a hundred password checks take seconds.
			for range accountLimitMax - 1 {
				m.accountLimiter.Allow(accountKey(u, c.email), accountLimitMax, limitWindow)
			}
			if _, err := m.Login(ctx, "ip1", c.variant, "guess"); !errors.Is(err, ErrInvalidLogin) {
				t.Fatalf("last allowed guess: %v", err)
			}
			if _, err := m.Login(ctx, "ip2", c.email, "pw"); !errors.Is(err, ErrRateLimited) {
				t.Errorf("want ErrRateLimited, got %v", err)
			}
		})
	}
}

func TestUnknownEmailsCannotFillTheTable(t *testing.T) {
	keys := map[string]bool{}
	for i := range 20_000 {
		keys[accountKey(nil, fmt.Sprintf("x%d@b.de", i))] = true
	}
	if len(keys) > 4096 {
		t.Errorf("%d keys for unknown e-mails, want at most 4096", len(keys))
	}
}
