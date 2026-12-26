package entries

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/storage"
)

const (
	slugVar    = "{slug}"
	parentsVar = "{parents}"
)

// URL builds an entry's URL from its type's path pattern. parent returns a
// published entry of the same type by ID, or nil; an unpublished or missing
// parent ends the {parents} chain. The only error is a parent cycle.
func URL(t *content.Type, e *storage.Entry, parent func(id int64) *storage.Entry) (string, error) {
	var parents []string
	if usesParents(t) {
		seen := map[int64]bool{e.ID: true}
		for cur := e; ; {
			pid, _ := content.RefID(cur.Data["parent"])
			if pid == 0 {
				break
			}
			if seen[pid] {
				return "", i18n.M("build.parentCycle", title(t, e))
			}
			seen[pid] = true
			if cur = parent(pid); cur == nil {
				break
			}
			parents = append(parents, cur.Slug)
		}
		slices.Reverse(parents)
	}
	return t.URL(e.Slug, parents), nil
}

func usesParents(t *content.Type) bool {
	return t.Routable && strings.Contains(t.PathPattern(), parentsVar)
}

func title(t *content.Type, e *storage.Entry) string {
	s, _ := e.Data[t.Title()].(string)
	return s
}

// checkURLs refuses to publish e if the site could not be built with it: a
// parent cycle, or a URL another published entry of any type has. A new
// slug or parent also moves the published entries below e, so their URLs
// are checked too. It runs before the writes: inside an outer Atomic a
// refusal does not roll them back.
func checkURLs(ctx context.Context, st storage.Entries, schema *content.Schema, t *content.Type, e *storage.Entry) error {
	if !t.Routable {
		return nil
	}
	v := &urlView{ctx: ctx, st: st, schema: schema, t: t, e: e, byID: map[idKey]*storage.Entry{}, bySlug: map[slugKey][]storage.Entry{}}
	u, err := v.url(t, e)
	if v.err != nil {
		return v.err
	}
	if err != nil {
		return content.Errors{"parent": err}
	}
	other, err := v.holder(u, e.ID)
	if err != nil {
		return err
	}
	if other != "" {
		return content.Errors{"slug": i18n.M("validation.urlTaken", u, other)}
	}
	moved, err := v.moved()
	if err != nil {
		return err
	}
	for _, d := range moved {
		u, err := v.url(t, d)
		if v.err != nil {
			return v.err
		}
		if err != nil {
			return content.Errors{"parent": err}
		}
		other, err := v.holder(u, d.ID)
		if err != nil {
			return err
		}
		if other != "" {
			return content.Errors{"_": i18n.M("validation.childURLTaken", title(t, d), u, other)}
		}
	}
	return nil
}

type idKey struct {
	typ string
	id  int64
}

type slugKey struct{ typ, slug string }

// urlView is the published content in e's locale as it will be once e, an
// entry of type t, is published.
type urlView struct {
	ctx    context.Context
	st     storage.Entries
	schema *content.Schema
	t      *content.Type
	e      *storage.Entry
	byID   map[idKey]*storage.Entry // nil values: not published
	bySlug map[slugKey][]storage.Entry
	err    error // first failed parent lookup of url
}

// url returns the URL of an entry of type t. Callers check v.err first: a
// failed lookup looks like an unpublished parent.
func (v *urlView) url(t *content.Type, e *storage.Entry) (string, error) {
	return URL(t, e, func(id int64) *storage.Entry {
		p, err := v.published(t, id)
		if err != nil && v.err == nil {
			v.err = err
		}
		return p
	})
}

// published returns an entry of the view, nil if it is not published.
func (v *urlView) published(t *content.Type, id int64) (*storage.Entry, error) {
	if t.Name == v.t.Name && id == v.e.ID {
		return v.e, nil
	}
	key := idKey{t.Name, id}
	if e, ok := v.byID[key]; ok {
		return e, nil
	}
	e, err := getPublished(v.ctx, v.st, t.Name, id, v.e.Locale)
	if err != nil {
		return nil, err
	}
	v.byID[key] = e
	return e, nil
}

// holder returns the title of a published entry with URL u other than the
// entry id of type v.t, "" if there is none. It loads only entries with a
// slug that can lead to u, so it does not grow with the number of entries
// (except for types without a required slug, see slugsFor).
// v.e itself is never reported: its URL is checked first, against all.
func (v *urlView) holder(u string, id int64) (string, error) {
	for _, t := range v.schema.Types() {
		if !t.Routable {
			continue
		}
		for _, slug := range slugsFor(t, u) {
			key := slugKey{t.Name, slug}
			list, ok := v.bySlug[key]
			if !ok {
				var err error
				list, _, err = v.st.ListEntries(v.ctx, storage.ListQuery{Type: t.Name, Version: storage.Published, Locale: v.e.Locale, Slug: slug})
				if err != nil {
					return "", err
				}
				v.bySlug[key] = list
			}
			for i := range list {
				o := &list[i]
				if t.Name == v.t.Name && (o.ID == id || o.ID == v.e.ID) {
					continue
				}
				ou, err := v.url(t, o)
				if v.err != nil {
					return "", v.err
				}
				// An entry in a parent cycle has no URL to collide with;
				// the build reports it.
				if err == nil && ou == u {
					return fmt.Sprintf("%s #%d", title(t, o), o.ID), nil
				}
			}
		}
	}
	return "", nil
}

// moved returns the published entries below v.e whose URL changes with the
// publish: none if v.e keeps its published slug and parent.
func (v *urlView) moved() ([]*storage.Entry, error) {
	if v.e.ID == 0 || !usesParents(v.t) {
		return nil, nil
	}
	old, err := getPublished(v.ctx, v.st, v.t.Name, v.e.ID, v.e.Locale)
	if err != nil {
		return nil, err
	}
	if old != nil && old.Slug == v.e.Slug {
		was, _ := content.RefID(old.Data["parent"])
		is, _ := content.RefID(v.e.Data["parent"])
		if was == is {
			return nil, nil
		}
	}
	var out []*storage.Entry
	seen := map[int64]bool{v.e.ID: true}
	for queue := []int64{v.e.ID}; len(queue) > 0; queue = queue[1:] {
		children, err := publishedChildren(v.ctx, v.st, v.t, queue[0], v.e.Locale)
		if err != nil {
			return nil, err
		}
		for _, c := range children {
			if seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			v.byID[idKey{v.t.Name, c.ID}] = c
			out = append(out, c)
			queue = append(queue, c.ID)
		}
	}
	return out, nil
}

// checkUnpublish refuses to unpublish an entry if that changes the URL of a
// published child: it would move silently, and its new URL might be taken.
// If no child moves, nothing further below does either.
func checkUnpublish(ctx context.Context, st storage.Entries, t *content.Type, id int64, locale string) error {
	if !usesParents(t) {
		return nil
	}
	children, err := publishedChildren(ctx, st, t, id, locale)
	if err != nil {
		return err
	}
	var lookupErr error
	parent := func(pid int64) *storage.Entry {
		p, err := getPublished(ctx, st, t.Name, pid, locale)
		if err != nil && lookupErr == nil {
			lookupErr = err
		}
		return p
	}
	without := func(pid int64) *storage.Entry {
		if pid == id {
			return nil
		}
		return parent(pid)
	}
	moved := 0
	for _, c := range children {
		// A child in a parent cycle has no URL yet and would get one.
		before, berr := URL(t, c, parent)
		after, aerr := URL(t, c, without)
		if lookupErr != nil {
			return lookupErr
		}
		if berr != nil || aerr != nil || before != after {
			moved++
		}
	}
	if moved > 0 {
		return content.Errors{"_": i18n.M("edit.unpublish.children", moved)}
	}
	return nil
}

// publishedChildren returns the entries whose published version has the
// given parent. Referrers also counts drafts and relations inside blocks, and
// reports a document once per field name, hence the second look.
func publishedChildren(ctx context.Context, st storage.Entries, t *content.Type, id int64, locale string) ([]*storage.Entry, error) {
	refs, err := st.Referrers(ctx, t.Name, id)
	if err != nil {
		return nil, err
	}
	var out []*storage.Entry
	for _, r := range refs {
		if r.Type != t.Name || r.Field != "parent" {
			continue
		}
		c, err := getPublished(ctx, st, t.Name, r.ID, locale)
		if err != nil {
			return nil, err
		}
		if c == nil {
			continue
		}
		if p, _ := content.RefID(c.Data["parent"]); p == id {
			out = append(out, c)
		}
	}
	return out, nil
}

// getPublished returns the published version of an entry, nil if there is
// none.
func getPublished(ctx context.Context, st storage.Entries, typ string, id int64, locale string) (*storage.Entry, error) {
	e, err := st.GetEntry(ctx, typ, id, locale, storage.Published)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	return e, err
}
