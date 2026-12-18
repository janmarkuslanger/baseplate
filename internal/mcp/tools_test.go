package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/storage"
	"github.com/janmarkuslanger/baseplate/storage/sqlite"
)

// recreatingStore deletes the settings and creates them anew right after
// their draft is read once, as a plugin could: between the MCP server
// reading the draft it merges into and saving it.
type recreatingStore struct {
	storage.Store
	armed bool
	newID int64
}

func (s *recreatingStore) GetEntry(ctx context.Context, typ string, id int64, locale string, v storage.Version) (*storage.Entry, error) {
	e, err := s.Store.GetEntry(ctx, typ, id, locale, v)
	if err != nil || !s.armed || typ != fields.SettingsType || v != storage.Draft {
		return e, err
	}
	s.armed = false
	if err := s.Store.DeleteEntry(ctx, typ, id); err != nil {
		return nil, err
	}
	b := &storage.Entry{Type: typ, Slug: typ, Data: map[string]any{"siteName": "New", "baseURL": "https://new.test"}}
	if err := s.Store.SaveDraft(ctx, b); err != nil {
		return nil, err
	}
	s.newID = b.ID
	return e, nil
}

func toolsFor(t *testing.T) (*Server, *recreatingStore) {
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
	st := &recreatingStore{Store: db}
	reg := plugin.NewRegistry(plugin.Services{Store: st})
	if err := reg.Use(fields.Core{}); err != nil {
		t.Fatal(err)
	}
	if err := db.UseSchema(ctx, reg.Schema); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Entries.Save(ctx, entries.Save{Type: fields.SettingsType, Data: map[string]any{"siteName": "Old", "baseURL": "https://old.test"}}); err != nil {
		t.Fatal(err)
	}
	return New(reg, nil, "", nil), st
}

func callTool(t *testing.T, s *Server, name, args string) (map[string]any, error) {
	t.Helper()
	i := slices.IndexFunc(s.Tools, func(tool Tool) bool { return tool.Name == name })
	v, err := s.Tools[i].Call(context.Background(), json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	var m map[string]any
	b, _ := json.Marshal(v)
	return m, json.Unmarshal(b, &m)
}

func TestSaveMergesIntoTheSingletonItRead(t *testing.T) {
	s, st := toolsFor(t)
	st.armed = true
	res, err := callTool(t, s, "entries_save", `{"type":"settings","data":{"siteName":"Agent"}}`)
	if err != nil {
		t.Fatal(err)
	}
	// The settings read were deleted: the merge is repeated on the new
	// ones instead of carrying the old fields over.
	data := res["data"].(map[string]any)
	if res["id"] != float64(st.newID) || data["siteName"] != "Agent" || data["baseURL"] != "https://new.test" {
		t.Errorf("saved %v %v, want id %d with the new baseURL", res["id"], data, st.newID)
	}
}

func TestSingletonRevisionNeedsTheID(t *testing.T) {
	s, _ := toolsFor(t)
	if _, err := callTool(t, s, "entries_save", `{"type":"settings","revision":1,"data":{"siteName":"x"}}`); err == nil || !strings.Contains(err.Error(), "needs the id") {
		t.Errorf("revision without id: %v", err)
	}
	got, err := callTool(t, s, "entries_get", `{"type":"settings"}`)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"type": "settings", "id": got["id"], "revision": got["revision"], "data": map[string]any{"siteName": "x"}})
	if _, err := callTool(t, s, "entries_save", string(args)); err != nil {
		t.Errorf("revision with id: %v", err)
	}
	// Revision 0 means "not saved yet": refused, they exist.
	if _, err := callTool(t, s, "entries_save", `{"type":"settings","revision":0,"data":{"siteName":"y"}}`); err == nil || !strings.Contains(err.Error(), "no longer at revision 0") {
		t.Errorf("revision 0 on existing settings: %v", err)
	}
}
