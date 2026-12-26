package entries_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/storage"
)

// The slug is read after the hooks: a hook sees the typed one and may
// replace it, normalized and checked like input.
func TestHookChangesSlug(t *testing.T) {
	svc, reg := service(t)
	ctx := context.Background()
	taken, err := svc.Save(ctx, entries.Save{Type: "page", Data: page("taken", 0)})
	if err != nil {
		t.Fatal(err)
	}
	var seen, next string
	entries.BeforeSave.On(reg, func(_ context.Context, e *entries.Event) error {
		seen = e.Entry.Slug
		e.Entry.Data["slug"] = next
		return nil
	})

	next = " From-Hook "
	res, err := svc.Save(ctx, entries.Save{Type: "page", Data: page("typed", 0), Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	if seen != "typed" || res.Entry.Slug != "from-hook" || res.Entry.Data["slug"] != "from-hook" {
		t.Errorf("hook saw %q, stored %q / %v", seen, res.Entry.Slug, res.Entry.Data["slug"])
	}
	if _, err := reg.Store.GetEntryBySlug(ctx, "page", "from-hook", "", storage.Published); err != nil {
		t.Errorf("published under the hook's slug: %v", err)
	}

	var errs content.Errors
	next = "taken"
	if _, err := svc.Save(ctx, entries.Save{Type: "page", Data: page("free", 0)}); !errors.As(err, &errs) || errs["slug"] == nil {
		t.Errorf("the hook's slug must be unique: %v", err)
	}
	next = "moved"
	if _, err := svc.Save(ctx, entries.Save{Type: "page", Data: page("taken", 0)}); err != nil {
		t.Errorf("only the final slug counts (%d has the typed one): %v", taken.Entry.ID, err)
	}
}

func TestHookDataIsValidated(t *testing.T) {
	svc, reg := service(t)
	ctx := context.Background()
	var logs bytes.Buffer
	svc.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	var change func(e *storage.Entry)
	entries.BeforeSave.On(reg, func(_ context.Context, e *entries.Event) error {
		change(e.Entry)
		return nil
	})
	for path, fn := range map[string]func(e *storage.Entry){
		"slug":          func(e *storage.Entry) { e.Data["slug"] = "not valid" },
		"title":         func(e *storage.Entry) { delete(e.Data, "title") },
		"seo.canonical": func(e *storage.Entry) { e.Data["seo"] = map[string]any{"canonical": "javascript:x"} },
	} {
		change = fn
		logs.Reset()
		_, err := svc.Save(ctx, entries.Save{Type: "page", Data: page("a", 0)})
		var errs content.Errors
		if !errors.As(err, &errs) || errs[path] == nil {
			t.Errorf("%s: %v", path, err)
		}
		if !strings.Contains(logs.String(), path) {
			t.Errorf("%s: not logged: %q", path, logs.String())
		}
	}
	if _, total, err := reg.Store.ListEntries(ctx, storage.ListQuery{Type: "page", Version: storage.Draft}); err != nil || total != 0 {
		t.Errorf("a refused save stored %d entries (%v)", total, err)
	}

	// A hook may replace the data as a whole; it is normalized too.
	change = func(e *storage.Entry) { e.Data = map[string]any{"title": " New ", "slug": "new"} }
	res, err := svc.Save(ctx, entries.Save{Type: "page", Data: page("a", 0)})
	if err != nil || res.Entry.Data["title"] != "New" || res.Entry.Slug != "new" {
		t.Errorf("replaced data: %+v %v", res, err)
	}
}

// The slug of a singleton stays its type name, whatever a hook does.
func TestHookKeepsSingletonSlug(t *testing.T) {
	svc, reg := service(t)
	entries.BeforeSave.On(reg, func(_ context.Context, e *entries.Event) error {
		if e.Entry.Slug != fields.SettingsType {
			t.Errorf("hook saw slug %q", e.Entry.Slug)
		}
		e.Entry.Slug = "other"
		e.Entry.Data["slug"] = "other"
		e.Entry.Data["mediaMaxMB"] = 5 // an int, as Go code writes it
		return nil
	})
	res, err := svc.Save(context.Background(), entries.Save{Type: fields.SettingsType, Data: map[string]any{"siteName": "T", "baseURL": "https://a.test"}})
	if err != nil || res.Entry.Slug != fields.SettingsType || res.Entry.Data["mediaMaxMB"] != 5.0 {
		t.Errorf("singleton: %+v %v", res, err)
	}
}
