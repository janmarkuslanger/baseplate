package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/storage"
	"github.com/janmarkuslanger/baseplate/storage/sqlite"
)

// failingParentStore fails to read published entries while down is set, as
// the URL of an entry reads its parents.
type failingParentStore struct {
	storage.Store
	down bool
}

var errDisk = errors.New("disk on fire")

func (s *failingParentStore) GetEntry(ctx context.Context, typ string, id int64, locale string, v storage.Version) (*storage.Entry, error) {
	if s.down && v == storage.Published {
		return nil, errDisk
	}
	return s.Store.GetEntry(ctx, typ, id, locale, v)
}

// docType is a routable type with parents.
type docType struct{}

func (docType) Name() string { return "test/doc" }
func (docType) Register(r *plugin.Registry) error {
	return r.Schema.AddType(content.Type{
		Name: "doc", Label: "Doc", Routable: true, Path: "/{parents}/{slug}/",
		Fields: []content.Field{
			{Name: "title", Kind: "text"},
			{Name: "slug", Kind: "slug", Required: true},
			{Name: "parent", Kind: "relation", Ref: "doc"},
		},
	})
}

// docServer has a published doc "team" with the child draft "jobs".
func docServer(t *testing.T) (s *Server, st *failingParentStore, parent, child int64) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(ctx, storage.CoreMigrations); err != nil {
		t.Fatal(err)
	}
	st = &failingParentStore{Store: db}
	reg := plugin.NewRegistry(plugin.Services{Store: st})
	if err := reg.Use(fields.Core{}, docType{}); err != nil {
		t.Fatal(err)
	}
	if err := db.UseSchema(ctx, reg.Schema); err != nil {
		t.Fatal(err)
	}
	p, err := reg.Entries.Save(ctx, entries.Save{Type: "doc", Data: map[string]any{"title": "Team", "slug": "team"}, Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Entries.Save(ctx, entries.Save{Type: "doc", Data: map[string]any{"title": "Jobs", "slug": "jobs", "parent": p.Entry.ID}})
	if err != nil {
		t.Fatal(err)
	}
	return New(reg, nil, "", nil), st, p.Entry.ID, c.Entry.ID
}

func TestReadsReportFailingParentLookup(t *testing.T) {
	s, st, _, child := docServer(t)
	get := fmt.Sprintf(`{"type":"doc","id":%d}`, child)
	got, err := callTool(t, s, "entries_get", get)
	if err != nil || got["url"] != "/team/jobs/" {
		t.Fatalf("url = %v, %v; want /team/jobs/", got["url"], err)
	}
	st.down = true
	for name, args := range map[string]string{"entries_get": get, "entries_list": `{"type":"doc"}`} {
		if got, err := callTool(t, s, name, args); !errors.Is(err, errDisk) {
			t.Errorf("%s = %v, %v; want the storage error", name, got, err)
		}
	}
}

func TestSaveReportsFailingParentLookupAsSaved(t *testing.T) {
	s, st, parent, child := docServer(t)
	st.down = true
	_, err := callTool(t, s, "entries_save", fmt.Sprintf(`{"type":"doc","data":{"title":"New","slug":"new","parent":%d}}`, parent))
	if !errors.Is(err, errDisk) {
		t.Fatalf("save = %v, want the storage error", err)
	}
	id := child + 1
	if want := fmt.Sprintf("the draft was saved as doc %d at revision 1", id); !strings.Contains(err.Error(), want) {
		t.Errorf("save = %q, want it to say %q", err, want)
	}
	st.down = false
	got, err := callTool(t, s, "entries_get", fmt.Sprintf(`{"type":"doc","id":%d}`, id))
	if err != nil || got["url"] != "/team/new/" || got["revision"] != float64(1) {
		t.Errorf("saved draft = %v, %v", got, err)
	}
}

func TestParentsWithoutPublishedVersionOrInACycle(t *testing.T) {
	s, _, parent, child := docServer(t)
	// "jobs" is a draft only: it ends the chain of its child.
	got, err := callTool(t, s, "entries_save", fmt.Sprintf(`{"type":"doc","data":{"title":"Go","slug":"go","parent":%d}}`, child))
	if err != nil || got["url"] != "/go/" {
		t.Errorf("under an unpublished parent: url = %v, %v; want /go/", got["url"], err)
	}
	// An entry that is its own parent has no URL, but stays readable.
	got, err = callTool(t, s, "entries_save", fmt.Sprintf(`{"type":"doc","id":%d,"data":{"parent":%d}}`, parent, parent))
	if err != nil || got["url"] != nil {
		t.Errorf("in a parent cycle: url = %v, %v; want none", got["url"], err)
	}
	if _, err := callTool(t, s, "entries_list", `{"type":"doc"}`); err != nil {
		t.Errorf("list with a parent cycle: %v", err)
	}
}
