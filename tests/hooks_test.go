package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/plugin"
)

// auditPlugin uppercases titles before saving, refuses "verboten" and
// records saved entries.
type auditPlugin struct{ saved *[]string }

func (auditPlugin) Name() string { return "audit" }
func (p auditPlugin) Register(r *plugin.Registry) error {
	entries.BeforeSave.On(r, func(_ context.Context, e *entries.Event) error {
		title, _ := e.Entry.Data["title"].(string)
		if title == "verboten" {
			return errors.New("Titel nicht erlaubt")
		}
		e.Entry.Data["title"] = strings.ToUpper(title)
		return nil
	})
	entries.AfterSave.On(r, func(_ context.Context, e *entries.Event) error {
		*p.saved = append(*p.saved, e.Type.Name+":"+e.Entry.Data["title"].(string))
		if e.UserID == 0 {
			return errors.New("user missing")
		}
		return nil
	})
	return nil
}

func TestEntryHooks(t *testing.T) {
	var saved []string
	_, c := newTestApp(t, auditPlugin{saved: &saved})
	c.login()
	save := func(title string) (int, string) {
		b, _ := json.Marshal(map[string]any{"title": title, "slug": strings.ToLower(title)})
		res, body := c.do("POST", "/admin/c/page/save", url.Values{"csrf": {c.csrf}, "data": {string(b)}})
		return res.StatusCode, body
	}
	if code, _ := save("hallo"); code != 303 {
		t.Fatalf("save: %d", code)
	}
	if len(saved) != 1 || saved[0] != "page:HALLO" {
		t.Errorf("afterSave saw %v", saved)
	}
	if code, body := save("verboten"); code != 422 || !strings.Contains(body, "Titel nicht erlaubt") {
		t.Errorf("beforeSave error must abort with a message: %d", code)
	}
	if len(saved) != 1 {
		t.Error("aborted save must not run afterSave")
	}
}

// slugPlugin prefixes page slugs with "p-" and turns "bad" into a slug
// that is not valid.
type slugPlugin struct{}

func (slugPlugin) Name() string { return "slug" }
func (slugPlugin) Register(r *plugin.Registry) error {
	entries.BeforeSave.On(r, func(_ context.Context, e *entries.Event) error {
		if e.Type.Name != "page" {
			return nil
		}
		if e.Entry.Slug == "bad" {
			e.Entry.Data["slug"] = "not valid"
			return nil
		}
		e.Entry.Data["slug"] = "p-" + strings.TrimPrefix(e.Entry.Slug, "p-")
		return nil
	})
	return nil
}

// A page is built under the slug a hook gave it, and a slug the hook broke
// is refused like a typed one.
func TestHookSlugReachesTheSite(t *testing.T) {
	dist, c := newTestApp(t, slugPlugin{})
	c.login()
	save := func(typ string, data map[string]any) (int, string) {
		b, _ := json.Marshal(data)
		res, body := c.do("POST", "/admin/c/"+typ+"/save", url.Values{"csrf": {c.csrf}, "publish": {"1"}, "data": {string(b)}})
		return res.StatusCode, body
	}
	if code, body := save("settings", map[string]any{"siteName": "T", "baseURL": "https://t.example"}); code != 303 {
		t.Fatalf("settings: %d %s", code, body)
	}
	if code, body := save("page", map[string]any{"title": "Team", "slug": "team"}); code != 303 {
		t.Fatalf("page: %d %s", code, body)
	}
	if code, _ := save("page", map[string]any{"title": "Bad", "slug": "bad"}); code != 422 {
		t.Errorf("invalid slug from a hook: %d, want 422", code)
	}
	if code, _ := save("page", map[string]any{"title": "Twice", "slug": "team"}); code != 422 {
		t.Errorf("slug taken after the hook: %d, want 422", code)
	}
	c.do("POST", "/admin/build", url.Values{"csrf": {c.csrf}})
	if _, err := os.Stat(filepath.Join(dist, "p-team", "index.html")); err != nil {
		t.Errorf("page not built under the hook's slug: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dist, "team")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("page built under the typed slug: %v", err)
	}
}
