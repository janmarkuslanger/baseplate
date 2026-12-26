package sqlite

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/fields"
	"github.com/janmarkuslanger/baseplate/storage"
)

const mediaURL = "/media/a_b-0123456789.png"

var mediaPost = content.Type{Name: "post", Fields: []content.Field{
	{Name: "title", Kind: fields.Text},
	{Name: "slug", Kind: fields.Text},
	{Name: "image", Kind: fields.Image},
	{Name: "text", Kind: fields.RichText},
	{Name: "seo", Kind: fields.Group, Fields: []content.Field{{Name: "ogImage", Kind: fields.Image}}},
	{Name: "gallery", Kind: fields.List, Fields: []content.Field{{Name: "photo", Kind: fields.Image}}},
	{Name: "body", Kind: fields.Blocks},
}}

// wantTextReferrers asserts the documents and fields holding text.
func wantTextReferrers(t *testing.T, s *storage.SQLStore, text string, want ...storage.Referrer) {
	t.Helper()
	got, err := s.TextReferrers(context.Background(), text)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("TextReferrers(%q) = %+v, want %+v", text, got, want)
	}
}

func TestTextReferrersFindsEveryTextField(t *testing.T) {
	html := `<p><img src="` + mediaURL + `"></p>`
	item := func(name string) []any { return []any{map[string]any{name: mediaURL}} }
	for name, c := range map[string]struct {
		entry storage.Entry
		want  storage.Referrer
	}{
		"field":     {storage.Entry{Data: map[string]any{"image": mediaURL}}, storage.Referrer{Field: "image"}},
		"slug":      {storage.Entry{Slug: mediaURL, Data: map[string]any{}}, storage.Referrer{Field: "slug"}},
		"rich text": {storage.Entry{Data: map[string]any{"text": html}}, storage.Referrer{Field: "text"}},
		"group":     {storage.Entry{Data: map[string]any{"seo": map[string]any{"ogImage": mediaURL}}}, storage.Referrer{Field: "ogImage", Nested: true}},
		"list":      {storage.Entry{Data: map[string]any{"gallery": item("photo")}}, storage.Referrer{Field: "photo", Nested: true}},
		"list in nested block": {storage.Entry{Data: map[string]any{"body": []any{map[string]any{"_type": "outer", "children": []any{
			map[string]any{"_type": "slides", "items": item("photo")}}}}}}, storage.Referrer{Field: "photo", Nested: true, Block: "slides"}},
		"other locale": {storage.Entry{Locale: "en", Data: map[string]any{"image": mediaURL}}, storage.Referrer{Field: "image"}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := openTest(t)
			reg := newRegistry(t, s, mediaPost)
			reg.Block(content.Block{Name: "outer", Fields: []content.Field{{Name: "children", Kind: fields.Blocks}}})
			reg.Block(content.Block{Name: "slides", Fields: []content.Field{
				{Name: "items", Kind: fields.List, Fields: []content.Field{{Name: "photo", Kind: fields.Image}}}}})
			if err := s.UseSchema(ctx, reg.Schema); err != nil {
				t.Fatal(err)
			}
			mustCreate(t, s, &storage.Entry{Type: "post", Data: map[string]any{"image": "/media/other-0123456789.png"}})
			c.entry.Type = "post"
			e := mustCreate(t, s, &c.entry)
			c.want.Type, c.want.ID = "post", e.ID
			wantTextReferrers(t, s, mediaURL, c.want)
		})
	}
}

// The draft and the published version count once, and either one alone is
// enough.
func TestTextReferrersSearchesBothVersions(t *testing.T) {
	ctx := context.Background()
	s := startWith(t, filepath.Join(t.TempDir(), "db.sqlite"), mediaPost)
	e := mustCreate(t, s, &storage.Entry{Type: "post", Data: map[string]any{"image": mediaURL}})
	want := storage.Referrer{Type: "post", ID: e.ID, Field: "image"}
	wantTextReferrers(t, s, mediaURL, want) // draft only
	if err := s.Publish(ctx, "post", e.ID, ""); err != nil {
		t.Fatal(err)
	}
	wantTextReferrers(t, s, mediaURL, want) // both
	e.Data["image"] = ""
	if err := s.SaveDraft(ctx, e); err != nil {
		t.Fatal(err)
	}
	wantTextReferrers(t, s, mediaURL, want) // published only
	if err := s.Publish(ctx, "post", e.ID, ""); err != nil {
		t.Fatal(err)
	}
	wantTextReferrers(t, s, mediaURL)
}

// LIKE wildcards in the text match literally, and a media URL does not
// match a file whose name merely contains or resembles the other one.
func TestTextReferrersMatchesLiterally(t *testing.T) {
	s := startWith(t, filepath.Join(t.TempDir(), "db.sqlite"), mediaPost)
	for _, other := range []string{
		"/media/aXb-0123456789.png",
		"/media/x-a_b-0123456789.png",
		"/media/a_b-0123456789-0123456789.png",
		"/media/a_b-0123456789.webp",
	} {
		mustCreate(t, s, &storage.Entry{Type: "post", Data: map[string]any{"image": other}})
	}
	wantTextReferrers(t, s, mediaURL)
	wantTextReferrers(t, s, "%")
	wantTextReferrers(t, s, `\`)

	// Letter case is ignored: some file systems ignore it too.
	e := mustCreate(t, s, &storage.Entry{Type: "post", Data: map[string]any{"title": "see /media/A_B-0123456789.PNG."}})
	wantTextReferrers(t, s, mediaURL, storage.Referrer{Type: "post", ID: e.ID, Field: "title"})
}

func TestTextReferrersErrors(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if _, err := s.TextReferrers(ctx, mediaURL); err == nil {
		t.Error("no error before UseSchema")
	}
	s = startWith(t, filepath.Join(t.TempDir(), "db.sqlite"), mediaPost)
	if _, err := s.TextReferrers(ctx, ""); err == nil {
		t.Error("no error for an empty text")
	}
	if _, err := s.DB().ExecContext(ctx, `DROP TABLE `+storage.ComponentTable(storage.EntryTable("post"), "gallery")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TextReferrers(ctx, mediaURL); err == nil {
		t.Error("no error although a table cannot be read")
	}
}

// Blocks of a field removed from the schema are kept data that the editor
// cannot remove, so their text does not count.
func TestTextReferrersIgnoresRemovedFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	s := startWith(t, path, mediaPost)
	e := mustCreate(t, s, &storage.Entry{Type: "post", Data: map[string]any{
		"image": mediaURL,
		"body":  []any{map[string]any{"_type": "image", "src": mediaURL}},
	}})
	wantTextReferrers(t, s, mediaURL, storage.Referrer{Type: "post", ID: e.ID, Field: "image"},
		storage.Referrer{Type: "post", ID: e.ID, Field: "src", Nested: true, Block: "image"})
	s.Close()
	s = startWith(t, path, content.Type{Name: "post", Fields: mediaPost.Fields[:1]})
	wantTextReferrers(t, s, mediaURL)
}
