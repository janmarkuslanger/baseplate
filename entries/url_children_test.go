package entries_test

import (
	"context"
	"testing"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/fields"
)

// A block relation that is also called "parent" must not hide the page's
// own parent from the checks.
func TestChildWithNestedParentRelation(t *testing.T) {
	svc, reg := service(t)
	ctx := context.Background()
	if err := reg.Schema.AddBlock(content.Block{Name: "teaser", Label: "Teaser", Fields: []content.Field{
		{Name: "parent", Kind: fields.Relation, Ref: "page"}}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.ContentType(content.Type{Name: "top", Routable: true, Path: "/new/{slug}/", Fields: fields.RoutableFields()}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Schema.Extend("page", content.Field{Name: "teasers", Kind: fields.Blocks}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Store.UseSchema(ctx, reg.Schema); err != nil {
		t.Fatal(err)
	}
	parent := mustSave(t, svc, "page", 0, page("old", 0), true)
	child := page("team", parent)
	child["teasers"] = []any{map[string]any{content.BlockTypeKey: "teaser", "parent": parent}}
	mustSave(t, svc, "page", 0, child, true)
	mustSave(t, svc, "top", 0, page("team", 0), true)

	_, err := save(svc, "page", parent, page("new", 0), true)
	wantRefused(t, err, "_", "validation.childURLTaken")
	_, err = svc.Unpublish(ctx, "page", parent, "")
	wantRefused(t, err, "_", "edit.unpublish.children")

	// Only the block points at this page, so it has no children.
	other := mustSave(t, svc, "page", 0, page("other", 0), true)
	linked := page("linked", 0)
	linked["teasers"] = []any{map[string]any{content.BlockTypeKey: "teaser", "parent": other}}
	mustSave(t, svc, "page", 0, linked, true)
	if changed, err := svc.Unpublish(ctx, "page", other, ""); err != nil || !changed {
		t.Errorf("unpublish a page only a block points at: %v %v", changed, err)
	}
}

// A parent without a slug is not in its children's URLs, but it still links
// them to its own parent.
func TestUnpublishParentWithoutSlug(t *testing.T) {
	svc, reg := service(t)
	ctx := context.Background()
	if err := reg.ContentType(content.Type{Name: "doc", Routable: true, Path: "/docs/{parents}/x-{slug}/", Fields: []content.Field{
		{Name: "title", Kind: fields.Text}, {Name: "slug", Kind: fields.Text},
		{Name: "parent", Kind: fields.Relation, Ref: "doc"}}}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Store.UseSchema(ctx, reg.Schema); err != nil {
		t.Fatal(err)
	}
	root := mustSave(t, svc, "doc", 0, page("", 0), true)
	mustSave(t, svc, "doc", 0, page("c", root), true)
	if changed, err := svc.Unpublish(ctx, "doc", root, ""); err != nil || !changed {
		t.Errorf("child keeps its URL: %v %v", changed, err)
	}

	top := mustSave(t, svc, "doc", 0, page("g", 0), true)
	middle := mustSave(t, svc, "doc", 0, page("", top), true)
	mustSave(t, svc, "doc", 0, page("d", middle), true)
	_, err := svc.Unpublish(ctx, "doc", middle, "")
	wantRefused(t, err, "_", "edit.unpublish.children")
}
