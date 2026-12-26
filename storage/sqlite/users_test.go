package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/janmarkuslanger/baseplate/storage"
)

// userWithAccess creates a user with two sessions and an API key; their
// tokens and the key's hash start with name.
func userWithAccess(t *testing.T, s *storage.SQLStore, name string) *storage.User {
	t.Helper()
	ctx := context.Background()
	u := &storage.User{Email: name + "@a.test", PasswordHash: "old"}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{name + "1", name + "2"} {
		if err := s.CreateSession(ctx, &storage.Session{Token: tok, UserID: u.ID, CSRF: "c", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateAPIKey(ctx, &storage.APIKey{UserID: u.ID, Name: name, Scope: "read", Hash: name}); err != nil {
		t.Fatal(err)
	}
	return u
}

// wantAccess checks the password hash ("" for no user), the number of
// sessions and the number of API keys of u.
func wantAccess(t *testing.T, s *storage.SQLStore, u *storage.User, hash string, sessions, keys int) {
	t.Helper()
	ctx := context.Background()
	got, err := s.GetUser(ctx, u.ID)
	switch {
	case hash == "" && !errors.Is(err, storage.ErrNotFound):
		t.Errorf("%s: want ErrNotFound, got %v %v", u.Email, got, err)
	case hash != "" && (err != nil || got.PasswordHash != hash):
		t.Errorf("%s: want hash %q, got %v %v", u.Email, hash, got, err)
	}
	for table, want := range map[string]int{"sessions": sessions, "api_keys": keys} {
		var n int
		if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE user_id = ?`, u.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Errorf("%s: %d rows in %s, want %d", u.Email, n, table, want)
		}
	}
}

func TestDeleteUser(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	gone, other := userWithAccess(t, s, "gone"), userWithAccess(t, s, "other")
	if err := s.DeleteUser(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	wantAccess(t, s, gone, "", 0, 0)
	wantAccess(t, s, other, "old", 2, 1)
	if err := s.DeleteUser(ctx, gone.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("delete twice: want ErrNotFound, got %v", err)
	}
}

func TestSetPassword(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	u, other := userWithAccess(t, s, "u"), userWithAccess(t, s, "other")
	if err := s.SetPassword(ctx, u.ID, "new"); err != nil {
		t.Fatal(err)
	}
	wantAccess(t, s, u, "new", 0, 1)
	wantAccess(t, s, other, "old", 2, 1)
	if err := s.SetPassword(ctx, 99, "new"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("unknown user: want ErrNotFound, got %v", err)
	}
}

// Neither change is applied in part: a failure in a later statement keeps
// the user, the password and all access.
func TestUserChangesRollBack(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		table  string
		change func(*storage.SQLStore, int64) error
	}{
		"delete":   {"api_keys", func(s *storage.SQLStore, id int64) error { return s.DeleteUser(ctx, id) }},
		"password": {"sessions", func(s *storage.SQLStore, id int64) error { return s.SetPassword(ctx, id, "new") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := openTest(t)
			u := userWithAccess(t, s, "u")
			if _, err := s.DB().ExecContext(ctx, `CREATE TRIGGER keep BEFORE DELETE ON `+tc.table+` BEGIN SELECT RAISE(ABORT, 'locked'); END`); err != nil {
				t.Fatal(err)
			}
			if err := tc.change(s, u.ID); err == nil {
				t.Fatal("want the delete error, got nil")
			}
			wantAccess(t, s, u, "old", 2, 1)
		})
	}
}
