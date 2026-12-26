package tests

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/plugin"
	"github.com/janmarkuslanger/baseplate/storage"
)

// uploadPNG uploads a small PNG called file and returns its media URL. Its
// size makes the content, and so the name, unique.
func uploadPNG(t *testing.T, c *client, file string, size int64) string {
	t.Helper()
	rec, _ := sendUpload(c, c.srv.Config.Handler, file, size, true, true)
	_, u, ok := strings.Cut(rec.Body.String(), `"url":"`)
	u, _, end := strings.Cut(u, `"`)
	if rec.Code != http.StatusOK || !ok || !end {
		t.Fatalf("upload: %d %q", rec.Code, rec.Body.String())
	}
	return u
}

func (c *client) deleteMedia(mediaURL string) (*http.Response, string) {
	return c.do("POST", "/admin/media/"+strings.TrimPrefix(mediaURL, "/media/")+"/delete", url.Values{"csrf": {c.csrf}})
}

func (c *client) wantStatus(path string, want int) {
	c.t.Helper()
	if res, _ := c.do("GET", path, nil); res.StatusCode != want {
		c.t.Errorf("GET %s: %d, want %d", path, res.StatusCode, want)
	}
}

func TestDeleteUnusedMedia(t *testing.T) {
	app, dist, c := startApp(t, &bytes.Buffer{})
	c.login()
	c.save("settings", "published", map[string]any{"siteName": "Acme", "baseURL": "https://acme.test"})
	u := uploadPNG(t, c, "logo.png", 100)
	built := filepath.Join(dist, filepath.FromSlash(u))
	build := func() {
		t.Helper()
		if err := app.Run(context.Background(), []string{"build"}, nil, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	build()
	if _, err := os.Stat(built); err != nil {
		t.Fatalf("setup: build lacks the file: %v", err)
	}
	if _, html := c.do("GET", "/admin/media", nil); !strings.Contains(html, "/admin"+u+"/delete") || !strings.Contains(html, "confirm(") {
		t.Error("media page offers no delete with a confirmation")
	}

	res, _ := c.do("POST", "/admin"+u+"/delete", url.Values{})
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("delete without CSRF token: %d", res.StatusCode)
	}
	c.wantStatus(u, http.StatusOK)

	res, body := c.deleteMedia(u)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete: %d\n%s", res.StatusCode, body)
	}
	if _, html := c.do("GET", res.Header.Get("Location"), nil); !strings.Contains(html, "Datei gelöscht.") || strings.Contains(html, u) {
		t.Error("media page lacks the message or still lists the file")
	}
	c.wantStatus(u, http.StatusNotFound)
	if _, err := os.Stat(built); err != nil {
		t.Errorf("built site before the next build: %v", err)
	}
	build()
	if _, err := os.Stat(built); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("built site after the next build: %v", err)
	}
	for _, name := range []string{u, "..%2Fbaseplate.db", ".hidden.png"} {
		if res, _ := c.deleteMedia(name); res.StatusCode != http.StatusNotFound {
			t.Errorf("delete %s: %d, want 404", name, res.StatusCode)
		}
	}
}

func TestDeleteUsedMediaIsRefused(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	u := uploadPNG(t, c, "share.png", 100)
	res, _ := c.save("page", "draft", map[string]any{"title": "Über uns", "slug": "ueber", "seo": map[string]any{"ogImage": u}})
	id, _, _ := strings.Cut(strings.TrimPrefix(res.Header.Get("Location"), "/admin/c/page/"), "?")

	res, body := c.deleteMedia(u)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("delete of a used file: %d", res.StatusCode)
	}
	if !strings.Contains(body, `<a href="/admin/c/page/`+id+`">Über uns</a>`) {
		t.Errorf("answer does not link the page:\n%s", body)
	}
	c.wantStatus(u, http.StatusOK)

	form := url.Values{"csrf": {c.csrf}, "id": {id}, "data": {`{"title":"Ohne Bild","slug":"ueber"}`}}
	if res, body := c.do("POST", "/admin/c/page/save", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", res.StatusCode, body)
	}
	if res, _ := c.deleteMedia(u); res.StatusCode != http.StatusSeeOther {
		t.Errorf("delete after removing the use: %d", res.StatusCode)
	}
}

// The answer names the nested field, not one of the type with the same name,
// and does not link entries the admin cannot open.
func TestDeleteUsedMediaNamesField(t *testing.T) {
	app, _, c := startApp(t, &bytes.Buffer{}, albumPlugin{})
	c.login()
	u := uploadPNG(t, c, "photo.png", 100)
	gallery := map[string]any{"title": "Sommer", "gallery": []any{map[string]any{"image": u}}}
	c.save("album", "draft", gallery)
	en := &storage.Entry{Type: "album", Locale: "en", Data: map[string]any{"title": "Summer", "image": u}}
	if err := app.Registry.Store.SaveDraft(context.Background(), en); err != nil {
		t.Fatal(err)
	}
	res, body := c.deleteMedia(u)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("delete: %d", res.StatusCode)
	}
	if !strings.Contains(body, `>Sommer</a> <span class="muted">· Album · Foto</span>`) {
		t.Errorf("answer does not name the nested field:\n%s", body)
	}
	id := strconv.FormatInt(en.ID, 10)
	if !strings.Contains(body, `<li>#`+id+` <span class="muted">· Album · Titelbild</span>`) {
		t.Errorf("answer links an entry the admin cannot open:\n%s", body)
	}
}

type albumPlugin struct{}

func (albumPlugin) Name() string { return "album" }
func (albumPlugin) Register(r *plugin.Registry) error {
	return r.ContentType(content.Type{Name: "album", Label: "Album", LabelPlural: "Alben", Fields: []content.Field{
		{Name: "title", Kind: fields.Text},
		{Name: "image", Label: "Titelbild", Kind: fields.Image},
		{Name: "gallery", Kind: fields.List, Fields: []content.Field{{Name: "image", Label: "Foto", Kind: fields.Image}}},
	}})
}

// The settings are one document without a title or a page of their own.
func TestDeleteMediaUsedInSettings(t *testing.T) {
	_, c := newTestApp(t)
	c.login()
	u := uploadPNG(t, c, "share.png", 100)
	if res, body := c.save("settings", "published", map[string]any{"siteName": "Acme", "baseURL": "https://acme.test", "defaultOgImage": u}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save settings: %d\n%s", res.StatusCode, body)
	}
	if res, body := c.deleteMedia(u); res.StatusCode != http.StatusConflict || !strings.Contains(body, `<li><a href="/admin/c/settings">`) {
		t.Errorf("delete: %d, want 409 with a link to the settings\n%s", res.StatusCode, body)
	}
}

// failingTextReferrers fails every search for uses of a file.
type failingTextReferrers struct{ storage.Store }

func (s failingTextReferrers) Atomic(ctx context.Context, fn func(storage.Entries) error) error {
	return s.Store.Atomic(ctx, func(st storage.Entries) error { return fn(failingEntries{st}) })
}

type failingEntries struct{ storage.Entries }

func (failingEntries) TextReferrers(context.Context, string) ([]storage.Referrer, error) {
	return nil, errors.New("disk on fire")
}

func TestDeleteMediaRefusedWhenUsesAreUnknown(t *testing.T) {
	var logs bytes.Buffer
	app, _, c := startApp(t, &logs)
	c.login()
	u := uploadPNG(t, c, "logo.png", 100)
	app.Registry.Store = failingTextReferrers{app.Registry.Store}
	if res, _ := c.deleteMedia(u); res.StatusCode != http.StatusInternalServerError {
		t.Errorf("delete: %d, want 500", res.StatusCode)
	}
	if !strings.Contains(logs.String(), "disk on fire") {
		t.Errorf("error not logged: %q", logs.String())
	}
	c.wantStatus(u, http.StatusOK)
}
