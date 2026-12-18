package entries_test

import (
	"context"
	"errors"
	"testing"

	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/storage"
)

func TestCheckRevision(t *testing.T) {
	svc, reg := service(t)
	ctx := context.Background()

	res, err := svc.Save(ctx, entries.Save{Type: "page", Data: page("team", 0)})
	if err != nil || res.Entry.Revision != 1 {
		t.Fatalf("create: %+v %v", res, err)
	}
	id := res.Entry.ID

	// Based on the current revision: saved, the revision counts up.
	res, err = svc.Save(ctx, entries.Save{Type: "page", ID: id, Data: map[string]any{"title": "Second", "slug": "team"}, Revision: 1, CheckRevision: true})
	if err != nil || res.Entry.Revision != 2 {
		t.Fatalf("save on revision 1: %+v %v", res, err)
	}

	// Based on a revision someone else has saved over: refused, nothing written.
	_, err = svc.Save(ctx, entries.Save{Type: "page", ID: id, Data: map[string]any{"title": "Stale", "slug": "team"}, Revision: 1, CheckRevision: true})
	if !errors.Is(err, entries.ErrConflict) {
		t.Fatalf("stale save = %v, want ErrConflict", err)
	}
	if d, _ := reg.Store.GetEntry(ctx, "page", id, "", storage.Draft); d.Data["title"] != "Second" || d.Revision != 2 {
		t.Errorf("draft after the refused save: %v rev %d", d.Data["title"], d.Revision)
	}

	// Without the check the last save wins, as in the admin.
	if _, err := svc.Save(ctx, entries.Save{Type: "page", ID: id, Data: map[string]any{"title": "Last", "slug": "team"}}); err != nil {
		t.Fatal(err)
	}

	// Publishing copies the draft's revision.
	res, err = svc.Save(ctx, entries.Save{Type: "page", ID: id, Data: map[string]any{"title": "Live", "slug": "team"}, Publish: true, Revision: 3, CheckRevision: true})
	if err != nil {
		t.Fatal(err)
	}
	if pub, _ := reg.Store.GetEntry(ctx, "page", id, "", storage.Published); pub.Revision != res.Entry.Revision {
		t.Errorf("published revision %d, draft %d", pub.Revision, res.Entry.Revision)
	}

	// Revision 0: there was no draft. A new locale and a new singleton pass;
	// a singleton created in the meantime does not.
	if _, err := svc.Save(ctx, entries.Save{Type: "page", ID: id, Locale: "en", Data: page("team", 0), CheckRevision: true}); err != nil {
		t.Errorf("new locale: %v", err)
	}
	settings := map[string]any{"siteName": "Acme", "baseURL": "https://acme.test"}
	if _, err := svc.Save(ctx, entries.Save{Type: "settings", Data: settings, CheckRevision: true}); err != nil {
		t.Fatalf("new singleton: %v", err)
	}
	if _, err := svc.Save(ctx, entries.Save{Type: "settings", Data: settings, CheckRevision: true}); !errors.Is(err, entries.ErrConflict) {
		t.Errorf("singleton that exists now = %v, want ErrConflict", err)
	}
}
