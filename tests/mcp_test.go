package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/storage"
)

// mcpApp returns an app with published settings and a published page
// "About" with one richtext block, and the page's id.
func mcpApp(t *testing.T, plugins ...plugin.Plugin) (*baseplate.App, int64) {
	t.Helper()
	dir := t.TempDir()
	app := baseplate.New(baseplate.Config{DataDir: filepath.Join(dir, "data"), DistDir: filepath.Join(dir, "dist"), Theme: testTheme,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	app.Use(fields.CoreBlocks{})
	app.Use(plugins...)
	ctx := context.Background()
	if err := app.Setup(ctx); err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	svc := app.Registry.Entries
	if _, err := svc.Save(ctx, entries.Save{Type: fields.SettingsType, Data: map[string]any{"siteName": "Acme", "baseURL": "https://acme.test"}, Publish: true}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.Save(ctx, entries.Save{Type: fields.PageType, Publish: true, Data: map[string]any{
		"title": "About", "slug": "about", "body": []any{map[string]any{"_type": "richtext", "html": "<p>Hello</p>"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return app, res.Entry.ID
}

type mcpCall struct {
	tool string
	args map[string]any
}

type mcpResult struct {
	text    string
	isError bool
}

// json decodes a successful result.
func (r mcpResult) json(t *testing.T) map[string]any {
	t.Helper()
	if r.isError {
		t.Fatalf("tool failed: %s", r.text)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(r.text), &m); err != nil {
		t.Fatalf("result %q: %v", r.text, err)
	}
	return m
}

// runMCP runs the mcp command with an initialize request and one tools/call
// per call, and returns the tool results in order.
func runMCP(t *testing.T, app *baseplate.App, calls ...mcpCall) []mcpResult {
	t.Helper()
	var in bytes.Buffer
	in.WriteString(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n")
	in.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
	enc := json.NewEncoder(&in)
	for i, c := range calls {
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "tools/call", "params": map[string]any{"name": c.tool, "arguments": c.args}}); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := app.Run(context.Background(), []string{"mcp"}, &in, &out); err != nil {
		t.Fatal(err)
	}
	// stdout holds nothing but responses, one per line.
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(calls)+1 {
		t.Fatalf("%d responses for %d requests:\n%s", len(lines), len(calls)+1, out.String())
	}
	res := make([]mcpResult, len(calls))
	for i, l := range lines[1:] {
		var m struct {
			ID     int
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err := json.Unmarshal([]byte(l), &m); err != nil || m.ID != i+1 || len(m.Result.Content) != 1 {
			t.Fatalf("response %d: %s (%v)", i+1, l, err)
		}
		res[i] = mcpResult{m.Result.Content[0].Text, m.Result.IsError}
	}
	return res
}

func TestMCPSaveChangesOnlyTheDraft(t *testing.T) {
	app, id := mcpApp(t)
	res := runMCP(t, app,
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "data": map[string]any{"title": "About us"}}},
		mcpCall{"entries_get", map[string]any{"type": "page", "id": id, "version": "published"}},
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "replace": true, "data": map[string]any{"title": "Only", "slug": "about"}}},
	)

	saved := res[0].json(t)
	data := saved["data"].(map[string]any)
	if data["title"] != "About us" || saved["published"] != true || saved["unpublishedChanges"] != true || saved["url"] != "/about/" {
		t.Errorf("saved: %v", saved)
	}
	if body, _ := data["body"].([]any); len(body) != 1 {
		t.Errorf("fields not in data keep their values, body = %v", data["body"])
	}
	if !strings.Contains(saved["note"].(string), "draft") {
		t.Errorf("note: %v", saved["note"])
	}
	if pub := res[1].json(t); pub["title"] != "About" || pub["version"] != "published" {
		t.Errorf("published version changed: %v", pub)
	}
	if body, _ := res[2].json(t)["data"].(map[string]any)["body"].([]any); len(body) != 0 {
		t.Errorf("replace keeps body: %v", body)
	}

	// The site still sees the published version.
	if err := app.Setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	pub, err := app.Registry.Store.GetEntry(context.Background(), "page", id, "", storage.Published)
	if err != nil || pub.Data["title"] != "About" {
		t.Errorf("published = %v, %v", pub, err)
	}
}

func TestMCPCreateAndList(t *testing.T) {
	app, id := mcpApp(t)
	res := runMCP(t, app,
		mcpCall{"entries_save", map[string]any{"type": "page", "data": map[string]any{"title": "Contact", "slug": "contact", "parent": id}}},
		mcpCall{"entries_list", map[string]any{"type": "page", "status": "unpublished"}},
		mcpCall{"entries_list", map[string]any{"type": "page", "search": "abo"}},
		mcpCall{"entries_get", map[string]any{"type": "settings"}},
	)
	created := res[0].json(t)
	if created["published"] != false || created["url"] != "/about/contact/" || created["adminPath"] == "" {
		t.Errorf("created: %v", created)
	}
	unpublished := res[1].json(t)
	list := unpublished["entries"].([]any)
	if unpublished["total"] != 1.0 || list[0].(map[string]any)["title"] != "Contact" {
		t.Errorf("unpublished: %v", unpublished)
	}
	if found := res[2].json(t)["entries"].([]any); len(found) != 1 || found[0].(map[string]any)["slug"] != "about" {
		t.Errorf("search: %v", found)
	}
	settings := res[3].json(t)
	if settings["data"].(map[string]any)["siteName"] != "Acme" || settings["adminPath"] != "/admin/c/settings" {
		t.Errorf("singleton without id: %v", settings)
	}
}

func TestMCPReportsInvalidInput(t *testing.T) {
	app, id := mcpApp(t)
	res := runMCP(t, app,
		mcpCall{"entries_save", map[string]any{"type": "page", "data": map[string]any{"title": "X", "slug": "Not a slug"}}},
		mcpCall{"entries_save", map[string]any{"type": "page", "data": map[string]any{"title": "Copy", "slug": "about"}}},
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "data": map[string]any{"body": []any{map[string]any{"_type": "richtext"}}}}},
		mcpCall{"entries_save", map[string]any{"type": "post", "data": map[string]any{}}},
		mcpCall{"entries_get", map[string]any{"type": "page", "id": 999}},
		mcpCall{"entries_get", map[string]any{"type": "page", "entry": id}},
		mcpCall{"entries_list", map[string]any{"type": "page", "status": "live"}},
		mcpCall{"entries_save", map[string]any{"type": "page", "id": -1, "replace": true, "data": map[string]any{"title": "New", "slug": "new"}}},
		mcpCall{"entries_get", map[string]any{"type": "page", "ID": id}},
	)
	want := []string{
		"slug: ",                 // the field path …
		"[validation.slugTaken]", // … and the catalog key
		"body.0.html: ",
		`unknown content type "post"; types: page, settings`,
		"no page with id 999",
		`unknown field "entry"`,
		`invalid status "live"`,
		"id must be a positive number",
		`unknown field "ID"`,
	}
	for i, w := range want {
		if !res[i].isError || !strings.Contains(res[i].text, w) {
			t.Errorf("call %d = %q (error %v), want error containing %q", i+1, res[i].text, res[i].isError, w)
		}
	}
	if !strings.Contains(res[0].text, "[validation.slug]") {
		t.Errorf("invalid slug: %q", res[0].text)
	}
}

func TestMCPSchemaDescribe(t *testing.T) {
	app, _ := mcpApp(t)
	res := runMCP(t, app, mcpCall{"schema_describe", nil}, mcpCall{"schema_describe", map[string]any{"type": "settings"}})
	all := res[0].json(t)
	var page map[string]any
	for _, typ := range all["types"].([]any) {
		if m := typ.(map[string]any); m["name"] == "page" {
			page = m
		}
	}
	if page == nil || page["routable"] != true || page["path"] != "/{parents}/{slug}/" {
		t.Fatalf("page type: %v", page)
	}
	byName := map[string]map[string]any{}
	for _, f := range page["fields"].([]any) {
		byName[f.(map[string]any)["name"].(string)] = f.(map[string]any)
	}
	if f := byName["title"]; f["label"] != "Titel" || f["required"] != true || f["value"] != "string" {
		t.Errorf("title field (labels in the admin language): %v", f)
	}
	if f := byName["parent"]; f["ref"] != "page" || f["value"] != "integer" {
		t.Errorf("parent field: %v", f)
	}
	if f := byName["body"]; f["value"] != "array" || !strings.Contains(strings.Join(toStrings(f["blocks"]), ","), "richtext") {
		t.Errorf("body field: %v", f)
	}
	if f := byName["seo"]; len(f["fields"].([]any)) == 0 {
		t.Errorf("group without sub-fields: %v", f)
	}
	if len(all["blocks"].([]any)) == 0 {
		t.Error("no blocks")
	}
	one := res[1].json(t)["types"].([]any)
	if len(one) != 1 || one[0].(map[string]any)["singleton"] != true {
		t.Errorf("type filter: %v", one)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

func TestMCPPreviewRendersTheDraft(t *testing.T) {
	app, id := mcpApp(t)
	res := runMCP(t, app,
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "data": map[string]any{"title": "Draft title"}}},
		mcpCall{"entries_preview", map[string]any{"type": "page", "id": id}},
		mcpCall{"entries_preview", map[string]any{"type": "settings", "id": 1}},
	)
	if res[1].isError || !strings.Contains(res[1].text, "<h1>Draft title</h1>") || !strings.Contains(res[1].text, "<p>Hello</p>") {
		t.Errorf("preview: %q", res[1].text)
	}
	if !res[2].isError || !strings.Contains(res[2].text, "only routable types") {
		t.Errorf("preview of settings: %q", res[2].text)
	}
}

// interloper saves the page's draft once, like an editor in the admin, from
// a BeforeSave hook: between the MCP server reading the draft and writing it.
type interloper struct{ armed bool }

func (*interloper) Name() string { return "interloper" }

func (p *interloper) Register(r *plugin.Registry) error {
	entries.BeforeSave.On(r, func(ctx context.Context, e *entries.Event) error {
		if !p.armed || e.Type.Name != "page" {
			return nil
		}
		p.armed = false
		d, err := r.Store.GetEntry(ctx, "page", e.Entry.ID, "", storage.Draft)
		if err != nil {
			return err
		}
		d.Data["body"] = []any{map[string]any{"_type": "richtext", "html": "<p>Editor</p>"}}
		return r.Store.SaveDraft(ctx, d)
	})
	return nil
}

func TestMCPSaveKeepsConcurrentEdits(t *testing.T) {
	p := &interloper{}
	app, id := mcpApp(t, p)
	p.armed = true
	res := runMCP(t, app,
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "data": map[string]any{"title": "Agent title"}}},
	)
	data := res[0].json(t)["data"].(map[string]any)
	body, _ := data["body"].([]any)
	if data["title"] != "Agent title" || len(body) != 1 || body[0].(map[string]any)["html"] != "<p>Editor</p>" {
		t.Errorf("the editor's body saved in between is lost: %v", data)
	}
}

func TestMCPSaveWithRevision(t *testing.T) {
	app, id := mcpApp(t)
	res := runMCP(t, app, mcpCall{"entries_get", map[string]any{"type": "page", "id": id}})
	rev := res[0].json(t)["revision"].(float64)
	res = runMCP(t, app,
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "revision": rev, "data": map[string]any{"title": "First"}}},
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "revision": rev, "data": map[string]any{"title": "Stale"}}},
		mcpCall{"entries_save", map[string]any{"type": "page", "id": id, "revision": rev, "replace": true, "data": map[string]any{"title": "Stale", "slug": "about"}}},
		mcpCall{"entries_get", map[string]any{"type": "page", "id": id}},
	)
	if first := res[0].json(t); first["revision"] != rev+1 {
		t.Errorf("save on the current revision: %v", first)
	}
	for _, r := range res[1:3] {
		if !r.isError || !strings.Contains(r.text, "no longer at revision") {
			t.Errorf("save on an old revision = %q (error %v)", r.text, r.isError)
		}
	}
	if got := res[3].json(t); got["title"] != "First" || got["revision"] != rev+1 {
		t.Errorf("draft after the refused saves: %v", got)
	}
}
