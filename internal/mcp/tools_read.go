package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/janmarkuslanger/baseplate/build"
	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/storage"
)

// entries_list and entries_get

type summary struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Slug      string `json:"slug,omitempty"`
	URL       string `json:"url,omitempty"`
	Published bool   `json:"published"`
	// UnpublishedChanges is set when the draft was saved since it was last
	// published, or was never published.
	UnpublishedChanges bool       `json:"unpublishedChanges"`
	PublishedAt        *time.Time `json:"publishedAt,omitempty"`
	UpdatedAt          time.Time  `json:"updatedAt"`
}

type entryInfo struct {
	Type string `json:"type"`
	summary
	Version storage.Version `json:"version"`
	// Revision counts the draft's saves; see entries_save.
	Revision  int64          `json:"revision"`
	CreatedAt time.Time      `json:"createdAt"`
	AdminPath string         `json:"adminPath"`
	Data      map[string]any `json:"data"`
	Note      string         `json:"note,omitempty"`
}

func (c *tools) list(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Search string `json:"search"`
		Slug   string `json:"slug"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	q := storage.ListQuery{Type: t.Name, Version: storage.Draft, Search: a.Search, Slug: a.Slug, Limit: min(max(a.Limit, 0), 200), Offset: max(a.Offset, 0)}
	if q.Limit == 0 {
		q.Limit = 50
	}
	switch a.Status {
	case "", "any":
	case "published":
		q.Published = storage.OnlyPublished
	case "unpublished":
		q.Published = storage.OnlyUnpublished
	default:
		return nil, fmt.Errorf("invalid status %q: any, published or unpublished", a.Status)
	}
	list, total, err := c.reg.Store.ListEntries(ctx, q)
	if err != nil {
		return nil, err
	}
	parent := c.publishedParent(ctx, t.Name)
	out := make([]summary, len(list))
	for i := range list {
		out[i] = c.summary(t, &list[i], parent)
	}
	return map[string]any{"total": total, "offset": q.Offset, "entries": out}, nil
}

func (c *tools) get(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type    string `json:"type"`
		ID      int64  `json:"id"`
		Version string `json:"version"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	v := storage.Draft
	switch a.Version {
	case "", "draft":
	case "published":
		v = storage.Published
	default:
		return nil, fmt.Errorf("invalid version %q: draft or published", a.Version)
	}
	e, err := c.load(ctx, t, a.ID, v)
	if err != nil {
		return nil, err
	}
	return c.entryInfo(ctx, t, e), nil
}

// publishedParent looks up parents like the build does: published only.
func (c *tools) publishedParent(ctx context.Context, typ string) func(int64) *storage.Entry {
	return func(id int64) *storage.Entry {
		e, err := c.reg.Store.GetEntry(ctx, typ, id, "", storage.Published)
		if err != nil {
			return nil
		}
		return e
	}
}

func (c *tools) summary(t *content.Type, e *storage.Entry, parent func(int64) *storage.Entry) summary {
	s := summary{ID: e.ID, Published: e.Published(), UnpublishedChanges: e.Changed, UpdatedAt: e.UpdatedAt.UTC()}
	if v := e.Data[t.Title()]; v != nil {
		s.Title = fmt.Sprint(v)
	}
	if e.Published() {
		at := e.PublishedAt.UTC()
		s.PublishedAt = &at
	}
	if t.Routable {
		s.Slug = e.Slug
		// The only error is a parent cycle; the entry then shows no URL.
		s.URL, _ = build.EntryURL(t, e, parent)
	}
	return s
}

func (c *tools) entryInfo(ctx context.Context, t *content.Type, e *storage.Entry) entryInfo {
	info := entryInfo{
		Type: t.Name, summary: c.summary(t, e, c.publishedParent(ctx, t.Name)), Version: e.Version, Revision: e.Revision,
		CreatedAt: e.CreatedAt.UTC(), AdminPath: fmt.Sprintf("/admin/c/%s/%d", t.Name, e.ID), Data: e.Data,
	}
	if t.Singleton {
		info.AdminPath = "/admin/c/" + t.Name
	}
	if info.Data == nil {
		info.Data = map[string]any{}
	}
	return info
}
