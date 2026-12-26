package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/janmarkuslanger/baseplate/password"
	"github.com/janmarkuslanger/baseplate/storage"
)

// changingStore runs change right before a login stores its session, after
// the password was checked.
type changingStore struct {
	storage.Store
	change func(ctx context.Context, userID int64) error
}

func (s changingStore) CreateSession(ctx context.Context, ses *storage.Session) error {
	if err := s.change(ctx, ses.UserID); err != nil {
		return err
	}
	return s.Store.CreateSession(ctx, ses)
}

// A login with the old password that is in flight while the password
// changes or the user is removed gets no session.
func TestLoginDuringUserChange(t *testing.T) {
	for name, change := range map[string]func(storage.Store, context.Context, int64) error{
		"password": func(s storage.Store, ctx context.Context, id int64) error {
			return s.SetPassword(ctx, id, password.Hash("new"))
		},
		"remove": func(s storage.Store, ctx context.Context, id int64) error { return s.DeleteUser(ctx, id) },
	} {
		t.Run(name, func(t *testing.T) {
			st := setup(t).Store.(storage.Store)
			m := &Manager{Store: changingStore{st, func(ctx context.Context, id int64) error { return change(st, ctx, id) }}}
			if ses, err := m.Login(context.Background(), "ip", "a@b.de", "pw"); !errors.Is(err, ErrInvalidLogin) {
				t.Fatalf("want ErrInvalidLogin, got %v %v", ses, err)
			}
		})
	}
}
