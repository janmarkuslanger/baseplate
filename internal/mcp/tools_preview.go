package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/janmarkuslanger/baseplate/storage"
)

// entries_preview

func (c *tools) preview(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type string `json:"type"`
		ID   int64  `json:"id"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	if !t.Routable {
		return nil, fmt.Errorf("%s has no pages: only routable types can be previewed", t.Name)
	}
	e, err := c.load(ctx, t, a.ID, storage.Draft)
	if err != nil {
		return nil, err
	}
	html, err := c.builder.Preview(ctx, e)
	if err != nil {
		return nil, c.tr(err)
	}
	return string(html), nil
}
