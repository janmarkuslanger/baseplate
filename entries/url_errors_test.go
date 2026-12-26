package entries_test

import (
	"context"
	"errors"
	"testing"

	"github.com/janmarkuslanger/baseplate/storage"
)

// failingStore fails the reads the URL checks add.
type failingStore struct {
	storage.Store
	fail error
}

type failingEntries struct {
	storage.Entries
	fail error
}

func (s failingStore) Atomic(ctx context.Context, fn func(storage.Entries) error) error {
	return s.Store.Atomic(ctx, func(st storage.Entries) error { return fn(failingEntries{st, s.fail}) })
}

func (s failingEntries) Referrers(context.Context, string, int64) ([]storage.Referrer, error) {
	return nil, s.fail
}

func (s failingEntries) GetEntry(ctx context.Context, typ string, id int64, locale string, v storage.Version) (*storage.Entry, error) {
	if v == storage.Published {
		return nil, s.fail
	}
	return s.Entries.GetEntry(ctx, typ, id, locale, v)
}

// A failed lookup is an internal error, not a missing parent or child.
func TestURLCheckLookupErrors(t *testing.T) {
	svc, reg := urlService(t, nil)
	parent := mustSave(t, svc, "page", 0, page("about", 0), true)
	broken := errors.New("disk")
	svc.Store = failingStore{reg.Store, broken}
	if _, err := save(svc, "page", 0, page("team", parent), true); !errors.Is(err, broken) {
		t.Errorf("publish: %v", err)
	}
	if _, err := svc.Unpublish(context.Background(), "page", parent, ""); !errors.Is(err, broken) {
		t.Errorf("unpublish: %v", err)
	}
}
