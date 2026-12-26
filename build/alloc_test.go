package build

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/storage"
)

// manyPagesStore lists n generated pages, each but the first below page 1.
// Saving that many pages would take most of the test's time.
type manyPagesStore struct {
	storage.Store
	n int
}

func (s manyPagesStore) ListEntries(ctx context.Context, q storage.ListQuery) ([]storage.Entry, int, error) {
	if q.Type != fields.PageType {
		return s.Store.ListEntries(ctx, q)
	}
	list := make([]storage.Entry, s.n)
	for i := range list {
		list[i] = manyPagesEntry(int64(i + 1))
	}
	return list, s.n, nil
}

func (s manyPagesStore) GetEntry(ctx context.Context, typ string, id int64, locale string, v storage.Version) (*storage.Entry, error) {
	if typ != fields.PageType {
		return s.Store.GetEntry(ctx, typ, id, locale, v)
	}
	e := manyPagesEntry(id)
	return &e, nil
}

func manyPagesEntry(id int64) storage.Entry {
	data := map[string]any{"title": fmt.Sprintf("Page %d", id)}
	if id > 1 {
		data["parent"] = int64(1)
	}
	return storage.Entry{ID: id, Type: fields.PageType, Slug: fmt.Sprintf("page-%d", id), Data: data}
}

// Collecting the pages, which every build and every preview does, allocates
// about the same per page however many pages the site has. Work per page
// that grows with the site makes both quadratic.
func TestCollectAllocatesLinearly(t *testing.T) {
	b, st := setup(t)
	add(t, st, fields.SettingsType, fields.SettingsType, storage.Published, map[string]any{"siteName": "Acme", "baseURL": "https://a.test"})
	perPage := func(n int) float64 {
		b.Reg.Store = manyPagesStore{Store: st, n: n}
		e := manyPagesEntry(int64(n))
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		html, err := b.Preview(context.Background(), &e)
		runtime.ReadMemStats(&after)
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(`"item":"https://a.test/page-1/page-%d/","name":"Page %d","position":3`, n, n); !strings.Contains(string(html), want) {
			t.Fatalf("breadcrumbs of page %d miss %s", n, want)
		}
		return float64(after.TotalAlloc-before.TotalAlloc) / float64(n)
	}
	small, large := perPage(500), perPage(5_000)
	t.Logf("bytes per page: %.0f with 500 pages, %.0f with 5000", small, large)
	if large > 1.5*small {
		t.Errorf("bytes per page grow with the site: %.0f with 500 pages, %.0f with 5000", small, large)
	}
}
