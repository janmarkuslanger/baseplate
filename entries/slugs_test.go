package entries

import (
	"slices"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
)

var slugField = []content.Field{{Name: "slug", Kind: "slug", Required: true}}

func TestSlugsFor(t *testing.T) {
	for _, c := range []struct {
		pattern, url string
		want         []string
	}{
		{"", "/news/a/", []string{"a"}},
		{"", "/news/", []string{"index"}},
		{"", "/other/a/", nil},
		{"/{slug}/", "/", []string{"index"}},
		{"/{slug}/", "/a/b/", nil},
		{"/post-{slug}/", "/post-a-b/", []string{"a-b"}},
		{"/post-{slug}/", "/post-/", []string{"index"}},
		{"/post-{slug}/", "/a/", nil},
		{"/x/{slug}/info/", "/x/a/info/", []string{"a"}},
		{"/x/{slug}/info/", "/x/info/", []string{"index"}},
		{"/{slug}/{slug}/", "/a/a/", []string{"a"}},
		{"/{slug}/{slug}/", "/a/b/", nil},
		{"/{slug}-{slug}/", "/a-b-a-b/", []string{"a-b"}},
		{"/{parents}/{slug}/", "/a/b/c/", []string{"c", "index"}},
		{"/{slug}/{parents}/", "/a/b/", []string{"a", "index"}},
		{"/{parents}/{slug}/{parents}/", "/a/b/", []string{"a", "b", "index"}},
		{"/{parents}-{slug}/", "/a/b-cd/", []string{"cd", "index"}},
	} {
		got := slugsFor(&content.Type{Name: "news", Routable: true, Path: c.pattern, Fields: slugField}, c.url)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s from %s: got %q, want %q", c.pattern, c.url, got, c.want)
		}
	}
}

// Whatever the pattern, the slug of an entry is found from its URL.
func TestSlugsForFindsEverySlug(t *testing.T) {
	for _, pattern := range []string{
		"/{slug}/", "/a/{slug}/", "/a/{slug}/b/", "/a-{slug}-b/", "/{slug}{slug}/", "//a//{slug}/",
		"/{parents}/{slug}/", "/a/{parents}/b-{slug}/", "/{slug}/{parents}/", "/{parents}/{slug}/{parents}/",
		"/{parents}-{slug}/", "/{slug}-{parents}/", "/{parents}{slug}{parents}/",
	} {
		typ := &content.Type{Name: "t", Routable: true, Path: pattern, Fields: slugField}
		for _, slug := range []string{"a", "b", "a-b", "index", "aa"} {
			for _, parents := range [][]string{nil, {"a"}, {"index"}, {"b", "a-b"}, {"a", "a", "b"}} {
				if u := typ.URL(slug, parents); !slices.Contains(slugsFor(typ, u), slug) {
					t.Errorf("%s: slug %q below %q not found from %s: %q", pattern, slug, parents, u, slugsFor(typ, u))
				}
			}
		}
	}
}
