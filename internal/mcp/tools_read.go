package mcp

import (
	"context"
	"encoding/json"
	"errors"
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
	out := make([]summary, len(list))
	for i := range list {
		if out[i], err = c.summary(ctx, t, &list[i]); err != nil {
			return nil, err
		}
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
	return c.entryInfo(ctx, t, e)
}

// entryURL looks up parents like the build does: published only. A missing
// parent ends the chain; any other error is returned.
func (c *tools) entryURL(ctx context.Context, t *content.Type, e *storage.Entry) (string, error) {
	var lookupErr error
	// The only error is a parent cycle; the entry then shows no URL.
	url, _ := build.EntryURL(t, e, func(id int64) *storage.Entry {
		p, err := c.reg.Store.GetEntry(ctx, t.Name, id, "", storage.Published)
		if err != nil {
			if !errors.Is(err, storage.ErrNotFound) {
				lookupErr = fmt.Errorf("parent %d of %s %d: %w", id, t.Name, e.ID, err)
			}
			return nil
		}
		return p
	})
	if lookupErr != nil {
		return "", lookupErr
	}
	return url, nil
}

func (c *tools) summary(ctx context.Context, t *content.Type, e *storage.Entry) (summary, error) {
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
		url, err := c.entryURL(ctx, t, e)
		if err != nil {
			return summary{}, err
		}
		s.URL = url
	}
	return s, nil
}

func (c *tools) entryInfo(ctx context.Context, t *content.Type, e *storage.Entry) (entryInfo, error) {
	s, err := c.summary(ctx, t, e)
	if err != nil {
		return entryInfo{}, err
	}
	info := entryInfo{
		Type: t.Name, summary: s, Version: e.Version, Revision: e.Revision,
		CreatedAt: e.CreatedAt.UTC(), AdminPath: fmt.Sprintf("/admin/c/%s/%d", t.Name, e.ID), Data: e.Data,
	}
	if t.Singleton {
		info.AdminPath = "/admin/c/" + t.Name
	}
	if info.Data == nil {
		info.Data = map[string]any{}
	}
	return info, nil
}
