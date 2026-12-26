package tests

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/storage"
)

const conflictText = "in der Zwischenzeit"

// editor is the part of the editor form a browser sends back.
type editor struct {
	id, revision string
	data         map[string]any
}

var (
	formIDRe       = regexp.MustCompile(`name="id" value="(\d*)"`)
	formRevisionRe = regexp.MustCompile(`name="revision" value="(\d+)"`)
	formDataRe     = regexp.MustCompile(`data-initial="([^"]*)"`)
)

func parseEditor(t *testing.T, body string) editor {
	t.Helper()
	id, rev, data := formIDRe.FindStringSubmatch(body), formRevisionRe.FindStringSubmatch(body), formDataRe.FindStringSubmatch(body)
	if id == nil || rev == nil || data == nil {
		t.Fatalf("no editor form in:\n%s", body)
	}
	e := editor{id: id[1], revision: rev[1]}
	if err := json.Unmarshal([]byte(html.UnescapeString(data[1])), &e.data); err != nil {
		t.Fatal(err)
	}
	return e
}

func (c *client) open(path string) editor {
	c.t.Helper()
	res, body := c.do("GET", path, nil)
	if res.StatusCode != http.StatusOK {
		c.t.Fatalf("GET %s: %d", path, res.StatusCode)
	}
	return parseEditor(c.t.(*testing.T), body)
}

// submit sends the form with the fields in change typed over.
func (c *client) submit(typ string, e editor, publish bool, change map[string]any) (*http.Response, string) {
	c.t.Helper()
	for k, v := range change {
		e.data[k] = v
	}
	b, err := json.Marshal(e.data)
	if err != nil {
		c.t.Fatal(err)
	}
	form := url.Values{"csrf": {c.csrf}, "id": {e.id}, "revision": {e.revision}, "data": {string(b)}}
	if publish {
		form.Set("publish", "1")
	}
	return c.do("POST", "/admin/c/"+typ+"/save", form)
}

func wantSaved(t *testing.T, res *http.Response) {
	t.Helper()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d, want 303", res.StatusCode)
	}
}

// wantConflict checks the refusal and returns the form to save again.
func wantConflict(t *testing.T, res *http.Response, body, field, typed string) editor {
	t.Helper()
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, conflictText) {
		t.Fatalf("save on an old revision: %d, want 409 with the reason", res.StatusCode)
	}
	if !strings.Contains(body, "data-unsaved") {
		t.Error("the refused form is not marked as unsaved")
	}
	e := parseEditor(t, body)
	if e.data[field] != typed {
		t.Errorf("%s in the refused form = %v, want the typed %q", field, e.data[field], typed)
	}
	return e
}

// teamPage returns the page "team" in version v.
func teamPage(t *testing.T, app *baseplate.App, v storage.Version) *storage.Entry {
	t.Helper()
	e, err := app.Registry.Store.GetEntryBySlug(context.Background(), "page", "team", "", v)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAdminSaveConflict(t *testing.T) {
	for _, publish := range []bool{false, true} {
		app, _, c := startApp(t, io.Discard)
		c.login()

		// A new entry has no draft yet.
		form := c.open("/admin/c/page/new")
		if form.id != "" || form.revision != "0" {
			t.Fatalf("new form: id %q revision %q", form.id, form.revision)
		}
		res, _ := c.submit("page", form, false, map[string]any{"title": "Team", "slug": "team"})
		wantSaved(t, res)
		path, _, _ := strings.Cut(res.Header.Get("Location"), "?")

		mine, theirs := c.open(path), c.open(path)
		res, _ = c.submit("page", theirs, false, map[string]any{"title": "Theirs"})
		wantSaved(t, res)

		res, body := c.submit("page", mine, publish, map[string]any{"title": "Mine"})
		again := wantConflict(t, res, body, "title", "Mine")
		if d := teamPage(t, app, storage.Draft); d.Data["title"] != "Theirs" || d.Published() {
			t.Fatalf("draft after the refused save: %v, published %v", d.Data["title"], d.Published())
		}

		// Saving the refused form again overwrites deliberately.
		res, _ = c.submit("page", again, publish, nil)
		wantSaved(t, res)
		if d := teamPage(t, app, storage.Draft); d.Data["title"] != "Mine" || d.Published() != publish {
			t.Errorf("draft after saving again: %v, published %v", d.Data["title"], d.Published())
		}
	}
}

// A draft saved once more after the conflict was shown is a new conflict.
func TestAdminSaveConflictTwice(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	res, _ := c.save("page", "draft", map[string]any{"title": "Team", "slug": "team"})
	path, _, _ := strings.Cut(res.Header.Get("Location"), "?")
	mine := c.open(path)
	for _, title := range []string{"One", "Two"} {
		res, _ = c.submit("page", c.open(path), false, map[string]any{"title": title})
		wantSaved(t, res)
		res, body := c.submit("page", mine, false, map[string]any{"title": "Mine"})
		mine = wantConflict(t, res, body, "title", "Mine")
	}
	res, _ = c.submit("page", mine, false, nil)
	wantSaved(t, res)
}

// A validation error in between must not hide the conflict.
func TestAdminValidationKeepsRevision(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	res, _ := c.save("page", "draft", map[string]any{"title": "Team", "slug": "team"})
	path, _, _ := strings.Cut(res.Header.Get("Location"), "?")
	mine := c.open(path)
	res, _ = c.submit("page", c.open(path), false, map[string]any{"title": "Theirs"})
	wantSaved(t, res)

	res, body := c.submit("page", mine, false, map[string]any{"title": ""})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid save: %d", res.StatusCode)
	}
	invalid := parseEditor(t, body)
	if invalid.revision != mine.revision {
		t.Errorf("revision after a validation error = %s, want the submitted %s", invalid.revision, mine.revision)
	}
	res, body = c.submit("page", invalid, false, map[string]any{"title": "Mine"})
	wantConflict(t, res, body, "title", "Mine")
}

// Two editors open the settings before they exist: the second save is
// refused, and saving again goes into the settings the first one created.
func TestAdminSingletonCreatedConcurrently(t *testing.T) {
	app, _, c := startApp(t, io.Discard)
	c.login()
	mine, theirs := c.open("/admin/c/settings"), c.open("/admin/c/settings")
	if mine.id != "" || mine.revision != "0" {
		t.Fatalf("settings not saved yet: id %q revision %q", mine.id, mine.revision)
	}
	res, _ := c.submit("settings", theirs, true, map[string]any{"siteName": "Theirs", "baseURL": "https://a.test"})
	wantSaved(t, res)

	// Also when a validation error comes first.
	res, body := c.submit("settings", mine, true, map[string]any{"siteName": ""})
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid save: %d", res.StatusCode)
	}
	res, body = c.submit("settings", parseEditor(t, body), true, map[string]any{"siteName": "Mine", "baseURL": "https://b.test"})
	again := wantConflict(t, res, body, "siteName", "Mine")
	res, _ = c.submit("settings", again, true, nil)
	wantSaved(t, res)

	all, _, err := app.Registry.Store.ListEntries(context.Background(), storage.ListQuery{Type: "settings", Version: storage.Published})
	if err != nil || len(all) != 1 || all[0].Data["siteName"] != "Mine" {
		t.Errorf("published settings: %+v %v", all, err)
	}
}

// A singleton is found by its type, not by its slug: a type may have become
// a singleton after its entry was saved with another slug.
func TestAdminSingletonWithOtherSlug(t *testing.T) {
	app, _, c := startApp(t, io.Discard)
	c.login()
	if err := app.Registry.Store.SaveDraft(context.Background(), &storage.Entry{Type: "settings", Slug: "about", Data: map[string]any{"siteName": "Old", "baseURL": "https://a.test"}}); err != nil {
		t.Fatal(err)
	}
	form := c.open("/admin/c/settings")
	if form.data["siteName"] != "Old" || form.revision != "1" {
		t.Fatalf("settings form: %v at revision %s", form.data["siteName"], form.revision)
	}
	res, _ := c.submit("settings", form, false, map[string]any{"siteName": "New"})
	wantSaved(t, res)
}

func TestAdminSaveRevisionField(t *testing.T) {
	app, _, c := startApp(t, io.Discard)
	c.login()
	res, err := app.Registry.Entries.Save(context.Background(), entries.Save{Type: "page", Data: map[string]any{"title": "Team", "slug": "team"}})
	if err != nil {
		t.Fatal(err)
	}
	form := c.open("/admin/c/page/1")
	for _, bad := range []string{"", "x", "-1", "1.5"} {
		form.revision = bad
		if res, _ := c.submit("page", form, false, map[string]any{"title": "Bad"}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("revision %q: %d, want 400", bad, res.StatusCode)
		}
	}
	if d := teamPage(t, app, storage.Draft); d.Revision != res.Entry.Revision {
		t.Errorf("a malformed revision saved: %v", d.Data)
	}

	// Without the field the last save wins; a validation error then leads
	// to a form on the current draft.
	post := func(title string) (*http.Response, string) {
		return c.do("POST", "/admin/c/page/save", url.Values{"csrf": {c.csrf}, "id": {"1"}, "data": {`{"title":"` + title + `","slug":"team"}`}})
	}
	for _, title := range []string{"One", "Two"} {
		res, _ := post(title)
		wantSaved(t, res)
	}
	_, body := post("")
	if got := parseEditor(t, body).revision; got != "3" {
		t.Errorf("revision after a validation error without one = %s, want 3", got)
	}
}

// An entry deleted while the editor was open is gone, not in conflict.
func TestAdminSaveDeletedEntry(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	res, _ := c.save("page", "draft", map[string]any{"title": "Team", "slug": "team"})
	path, _, _ := strings.Cut(res.Header.Get("Location"), "?")
	form := c.open(path)
	if res, _ := c.do("POST", path+"/delete", url.Values{"csrf": {c.csrf}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete: %d", res.StatusCode)
	}
	if res, _ := c.submit("page", form, false, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("save of a deleted entry: %d, want 404", res.StatusCode)
	}
	for _, p := range []string{path, "/admin/c/page/0", "/admin/c/page/x"} {
		if res, _ := c.do("GET", p, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", p, res.StatusCode)
		}
	}
}
