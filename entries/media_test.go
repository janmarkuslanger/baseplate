package entries_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/plugin"
)

// mediaService has a type with media in every kind of place and a library
// holding files.
func mediaService(t *testing.T, files *[]string) (*entries.Service, *plugin.Registry) {
	t.Helper()
	svc, reg := service(t)
	if err := reg.ContentType(content.Type{Name: "album", Fields: []content.Field{
		{Name: "title", Kind: fields.Text},
		{Name: "image", Kind: fields.Image},
		{Name: "link", Kind: fields.URL},
		{Name: "seo", Kind: fields.Group, Fields: []content.Field{{Name: "ogImage", Kind: fields.Image}}},
		{Name: "gallery", Kind: fields.List, Fields: []content.Field{{Name: "image", Kind: fields.Image}}},
		{Name: "body", Kind: fields.List, Fields: []content.Field{{Name: "html", Kind: fields.RichText}}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Store.UseSchema(context.Background(), reg.Schema); err != nil {
		t.Fatal(err)
	}
	svc.MediaExists = func(name string) (bool, error) { return slices.Contains(*files, name), nil }
	return svc, reg
}

func TestSaveRefusesMissingMedia(t *testing.T) {
	files := []string{"a.png", "my photo.png"}
	svc, _ := mediaService(t, &files)
	richtext := func(html string) map[string]any {
		return map[string]any{"body": []any{map[string]any{"html": html}}}
	}
	for _, c := range []struct {
		name  string
		data  map[string]any
		field string // refused at, "" = saved
	}{
		{"existing file", map[string]any{"image": "/media/a.png"}, ""},
		{"escaped name", map[string]any{"image": "/media/my%20photo.png"}, ""},
		{"fragment", map[string]any{"link": "/media/a.png#page=2"}, ""},
		{"other site", map[string]any{"image": "https://x.test/media/b.png"}, ""},
		{"page below /media/", map[string]any{"link": "/media/press/"}, ""},
		{"mentioned in a text", map[string]any{"title": "see /media/b.png"}, ""},
		{"sentence starting like a URL", map[string]any{"title": "/media/ is public. Really"}, ""},
		{"attribute in a text", map[string]any{"title": `use src="/media/b.png" here`}, ""},
		{"link shown as code in rich text", richtext(`<p><code>&lt;a href="/media/b.pdf"&gt;</code></p>`), ""},
		{"escaped missing name", map[string]any{"image": "/media/b%20c.png?x=1"}, "image"},
		{"image", map[string]any{"image": "/media/b.png"}, "image"},
		{"link", map[string]any{"link": "/media/b.pdf"}, "link"},
		{"group", map[string]any{"seo": map[string]any{"ogImage": "/media/b.png"}}, "seo.ogImage"},
		{"list", map[string]any{"gallery": []any{map[string]any{"image": "/media/a.png"}, map[string]any{"image": "/media/b.png"}}}, "gallery.1.image"},
		{"rich text link", richtext(`<p><a href="/media/b.pdf">x</a></p>`), "body.0.html"},
		{"rich text link to an existing file", richtext(`<p><a href="/media/a.png">x</a></p>`), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := save(svc, "album", 0, c.data, false)
			if c.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var errs content.Errors
			if !errors.As(err, &errs) || len(errs) != 1 || errs[c.field] == nil {
				t.Errorf("want one error at %q, got %v", c.field, err)
			}
		})
	}
}

// A file that went missing must not block the rest of the entry.
func TestSaveKeepsKnownMissingMedia(t *testing.T) {
	files := []string{"a.png"}
	svc, _ := mediaService(t, &files)
	id := mustSave(t, svc, "album", 0, map[string]any{"image": "/media/a.png"}, false)
	files = nil
	mustSave(t, svc, "album", id, map[string]any{"title": "new", "image": "/media/a.png"}, true)
	if _, err := save(svc, "album", id, map[string]any{"image": "/media/b.png"}, false); err == nil {
		t.Error("new reference to a missing file accepted")
	}
	mustSave(t, svc, "album", id, map[string]any{"title": "new"}, false)
	if _, err := save(svc, "album", id, map[string]any{"image": "/media/a.png"}, false); err == nil {
		t.Error("reference the draft no longer has accepted")
	}
}

func TestSaveReportsFailedMediaLookup(t *testing.T) {
	files := []string{}
	svc, _ := mediaService(t, &files)
	broken := errors.New("disk on fire")
	svc.MediaExists = func(string) (bool, error) { return false, broken }
	_, err := save(svc, "album", 0, map[string]any{"image": "/media/a.png"}, false)
	if _, ok := errors.AsType[content.Errors](err); ok || !errors.Is(err, broken) {
		t.Errorf("want the lookup error, got %v", err)
	}
}
