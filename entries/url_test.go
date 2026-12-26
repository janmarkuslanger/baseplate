package entries_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/storage"
)

// urlService is a service with the core page and more routable types.
func urlService(t *testing.T, paths map[string]string) (*entries.Service, *plugin.Registry) {
	t.Helper()
	svc, reg := service(t)
	for name, path := range paths {
		reg.ContentType(content.Type{Name: name, Routable: true, Path: path, Fields: fields.RoutableFields()})
	}
	if err := reg.Store.UseSchema(context.Background(), reg.Schema); err != nil {
		t.Fatal(err)
	}
	return svc, reg
}

func save(svc *entries.Service, typ string, id int64, data map[string]any, publish bool) (int64, error) {
	res, err := svc.Save(context.Background(), entries.Save{Type: typ, ID: id, Data: data, Publish: publish})
	if err != nil {
		return 0, err
	}
	return res.Entry.ID, nil
}

func mustSave(t *testing.T, svc *entries.Service, typ string, id int64, data map[string]any, publish bool) int64 {
	t.Helper()
	id, err := save(svc, typ, id, data, publish)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// wantRefused checks for a content.Errors at path with the given key.
func wantRefused(t *testing.T, err error, path, key string) {
	t.Helper()
	var errs content.Errors
	if !errors.As(err, &errs) || errs[path] == nil || !strings.Contains(errs[path].Error(), wantText[key]) {
		t.Errorf("want %s at %q, got %v", key, path, err)
	}
}

// wantText is a part of the messages that tells them apart.
var wantText = map[string]string{
	"build.parentCycle":        "zyklische",
	"validation.urlTaken":      "die URL",
	"validation.childURLTaken": "Die Unterseite",
	"edit.unpublish.children":  "veröffentlichte Unterseite",
}

func TestPublishRefusesTakenURL(t *testing.T) {
	for _, c := range []struct {
		name, path, slug string
		page             []string // slugs of the page and its parents, outermost first
		taken            bool
	}{
		{"same URL", "/{slug}/", "team", []string{"team"}, true},
		{"other URL", "/{slug}/", "team", []string{"jobs"}, false},
		{"prefix in the segment", "/post-{slug}/", "a", []string{"post-a"}, true},
		{"slug in the middle", "/x/{slug}/info/", "a", []string{"x", "a", "info"}, true},
		{"index of the other type", "/shop/{slug}/", "index", []string{"shop"}, true},
		{"index on both sides", "/{slug}/", "index", []string{"index"}, true},
		{"index as a parent stays", "/{slug}/", "team", []string{"index", "team"}, false},
		{"index below a parent", "/{slug}/", "team", []string{"team", "index"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Whichever is published last is refused.
			for _, pageFirst := range []bool{true, false} {
				svc, _ := urlService(t, map[string]string{"other": c.path})
				var parent int64
				for _, s := range c.page[:len(c.page)-1] {
					parent = mustSave(t, svc, "page", 0, page(s, parent), true)
				}
				pub := []func() error{
					func() error { _, err := save(svc, "page", 0, page(c.page[len(c.page)-1], parent), true); return err },
					func() error { _, err := save(svc, "other", 0, page(c.slug, 0), true); return err },
				}
				first, last := pub[0], pub[1]
				if !pageFirst {
					first, last = last, first
				}
				if c.page[len(c.page)-1] == "index" && len(c.page) > 1 {
					// The parent itself has the URL already.
					wantRefused(t, first(), "slug", "validation.urlTaken")
					continue
				}
				if err := first(); err != nil {
					t.Fatal(err)
				}
				if err := last(); !c.taken && err != nil {
					t.Errorf("pageFirst=%v: %v", pageFirst, err)
				} else if c.taken {
					wantRefused(t, err, "slug", "validation.urlTaken")
				}
			}
		})
	}
}

// A refused publish stores nothing, also inside an outer transaction,
// which does not roll back by itself.
func TestRefusedPublishStoresNothing(t *testing.T) {
	svc, reg := urlService(t, map[string]string{"other": "/{slug}/"})
	ctx := context.Background()
	mustSave(t, svc, "other", 0, page("team", 0), true)
	err := reg.Store.Atomic(ctx, func(st storage.Entries) error {
		inner := *svc
		inner.Store = st
		_, err := save(&inner, "page", 0, page("team", 0), true)
		wantRefused(t, err, "slug", "validation.urlTaken")
		return nil // the caller goes on
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, n, err := reg.Store.ListEntries(ctx, storage.ListQuery{Type: "page", Version: storage.Draft}); err != nil || n != 0 {
		t.Errorf("%d pages stored, %v", n, err)
	}
	// The draft alone is fine: it has no URL yet.
	mustSave(t, svc, "page", 0, page("team", 0), false)
}

func TestPublishRefusesParentCycle(t *testing.T) {
	svc, reg := urlService(t, nil)
	a := mustSave(t, svc, "page", 0, page("a", 0), true)
	b := mustSave(t, svc, "page", 0, page("b", a), true)
	c := mustSave(t, svc, "page", 0, page("c", b), true)
	_, err := save(svc, "page", a, page("a", c), true)
	wantRefused(t, err, "parent", "build.parentCycle")
	_, err = save(svc, "page", a, page("a", a), true)
	wantRefused(t, err, "parent", "build.parentCycle")
	if e, err := reg.Store.GetEntry(context.Background(), "page", a, "", storage.Published); err != nil || e.Data["parent"] != nil {
		t.Errorf("published version changed: %+v %v", e, err)
	}
}

// Publishing a page moves the published pages below it.
func TestPublishChecksDescendants(t *testing.T) {
	svc, _ := urlService(t, map[string]string{"other": "/new/mid/{slug}/"})
	root := mustSave(t, svc, "page", 0, page("old", 0), true)
	mid := mustSave(t, svc, "page", 0, page("mid", root), true)
	leaf := mustSave(t, svc, "page", 0, page("leaf", mid), true)
	other := mustSave(t, svc, "other", 0, page("leaf", 0), true)

	_, err := save(svc, "page", root, page("new", 0), true)
	wantRefused(t, err, "_", "validation.childURLTaken")
	if _, err := save(svc, "page", root, page("old", 0), true); err != nil {
		t.Errorf("publish without a move: %v", err)
	}
	mustSave(t, svc, "other", other, page("else", 0), true)
	if _, err := save(svc, "page", root, page("new", 0), true); err != nil {
		t.Errorf("URL is free now: %v", err)
	}
	// The URLs left behind are free.
	mustSave(t, svc, "page", 0, page("old", 0), true)
	if _, err := save(svc, "page", leaf, page("leaf", 0), true); err != nil {
		t.Errorf("move a leaf: %v", err)
	}
}

// A child of an unpublished parent may be published; publishing the parent
// then moves it.
func TestPublishParentAfterChild(t *testing.T) {
	svc, _ := urlService(t, map[string]string{"other": "/about/{slug}/"})
	parent := mustSave(t, svc, "page", 0, page("about", 0), false)
	mustSave(t, svc, "page", 0, page("team", parent), true)
	other := mustSave(t, svc, "other", 0, page("team", 0), true)
	_, err := save(svc, "page", parent, page("about", 0), true)
	wantRefused(t, err, "_", "validation.childURLTaken")
	mustSave(t, svc, "other", other, page("jobs", 0), true)
	mustSave(t, svc, "page", parent, page("about", 0), true)

	// Below another unpublished parent the same slug is at the same URL.
	p1 := mustSave(t, svc, "page", 0, page("p1", 0), false)
	p2 := mustSave(t, svc, "page", 0, page("p2", 0), false)
	mustSave(t, svc, "page", 0, page("x", p1), true)
	_, err = save(svc, "page", 0, page("x", p2), true)
	wantRefused(t, err, "slug", "validation.urlTaken")
}

func TestUnpublishParent(t *testing.T) {
	svc, reg := urlService(t, nil)
	ctx := context.Background()
	parent := mustSave(t, svc, "page", 0, page("about", 0), true)
	child := mustSave(t, svc, "page", 0, page("team", parent), true)
	events := 0
	entries.PublishedChanged.On(reg, func(context.Context, *entries.Event) error { events++; return nil })

	refused := func(when string) {
		t.Helper()
		changed, err := svc.Unpublish(ctx, "page", parent, "")
		wantRefused(t, err, "_", "edit.unpublish.children")
		if _, gerr := reg.Store.GetEntry(ctx, "page", parent, "", storage.Published); changed || gerr != nil || events != 0 {
			t.Errorf("%s: changed=%v events=%d, published version: %v", when, changed, events, gerr)
		}
	}
	refused("published child")
	// What counts is the published parent, not the one in the draft.
	mustSave(t, svc, "page", child, page("team", 0), false)
	refused("moved in the draft only")

	mustSave(t, svc, "page", child, page("team", 0), true)
	mustSave(t, svc, "page", child, page("team", parent), false)
	events = 0
	if changed, err := svc.Unpublish(ctx, "page", parent, ""); err != nil || !changed || events != 1 {
		t.Errorf("child points here in the draft only: %v %v, %d events", changed, err, events)
	}
	if changed, err := svc.Unpublish(ctx, "page", parent, ""); err != nil || changed {
		t.Errorf("not published: %v %v", changed, err)
	}
	if _, err := svc.Unpublish(ctx, "page", 999, ""); !errors.Is(err, entries.ErrNotFound) {
		t.Errorf("unknown entry: %v", err)
	}
}

// Types without {parents} in their path do not depend on the parent.
func TestParentOutsideTheURL(t *testing.T) {
	svc, reg := service(t)
	ctx := context.Background()
	reg.ContentType(content.Type{Name: "topic", Routable: true, Fields: fields.RoutableFields(
		content.Field{Name: "parent", Kind: fields.Relation, Ref: "topic"})})
	if err := reg.Store.UseSchema(ctx, reg.Schema); err != nil {
		t.Fatal(err)
	}
	a := mustSave(t, svc, "topic", 0, page("a", 0), true)
	b := mustSave(t, svc, "topic", 0, page("b", a), true)
	// Siblings only compare below one parent; the URL is the same.
	_, err := save(svc, "topic", 0, page("a", b), true)
	wantRefused(t, err, "slug", "validation.urlTaken")
	mustSave(t, svc, "topic", a, page("a", b), true) // not in the URL, so no cycle
	if changed, err := svc.Unpublish(ctx, "topic", a, ""); err != nil || !changed {
		t.Errorf("unpublish: %v %v", changed, err)
	}
}

// Slugs that are optional or free text can be empty or span segments.
func TestPublishRefusesTakenURLWithLooseSlugs(t *testing.T) {
	svc, reg := service(t)
	reg.ContentType(content.Type{Name: "shop", Routable: true, Fields: []content.Field{
		{Name: "title", Kind: fields.Text}, {Name: "slug", Kind: fields.Text}}})
	if err := reg.Store.UseSchema(context.Background(), reg.Schema); err != nil {
		t.Fatal(err)
	}
	mustSave(t, svc, "shop", 0, page("", 0), true)
	_, err := save(svc, "shop", 0, page("", 0), true)
	wantRefused(t, err, "slug", "validation.urlTaken")
	mustSave(t, svc, "shop", 0, page("a/b", 0), true)
	shop := mustSave(t, svc, "page", 0, page("shop", 0), false)
	a := mustSave(t, svc, "page", 0, page("a", shop), true)
	mustSave(t, svc, "page", 0, page("b", a), true) // /a/b/ while shop is a draft
	_, err = save(svc, "page", shop, page("shop", 0), true)
	wantRefused(t, err, "slug", "validation.urlTaken") // /shop/
	_, err = save(svc, "page", shop, page("other", 0), true)
	if err != nil {
		t.Error(err)
	}
}

// Locales are checked on their own.
func TestURLsPerLocale(t *testing.T) {
	svc, _ := urlService(t, map[string]string{"other": "/{slug}/"})
	ctx := context.Background()
	mustSave(t, svc, "other", 0, page("team", 0), true)
	en := entries.Save{Type: "page", Locale: "en", Data: page("team", 0), Publish: true}
	if _, err := svc.Save(ctx, en); err != nil {
		t.Errorf("URL taken in the site language only: %v", err)
	}
	en.Type = "other"
	_, err := svc.Save(ctx, en)
	wantRefused(t, err, "slug", "validation.urlTaken")
}
