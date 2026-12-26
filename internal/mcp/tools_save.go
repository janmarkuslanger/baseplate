package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/entries"
	"github.com/janmarkuslanger/baseplate/storage"
)

// entries_save

func (c *tools) save(ctx context.Context, args json.RawMessage) (any, error) {
	var a struct {
		Type     string         `json:"type"`
		ID       int64          `json:"id"`
		Data     map[string]any `json:"data"`
		Replace  bool           `json:"replace"`
		Revision *int64         `json:"revision"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	t, err := c.contentType(a.Type)
	if err != nil {
		return nil, err
	}
	if a.Data == nil {
		return nil, errors.New("data is required: an object of field values")
	}
	if a.ID < 0 {
		return nil, errNegativeID // entries.Service would create an entry
	}
	if t.Singleton && a.ID == 0 && a.Revision != nil && *a.Revision != 0 {
		// A revision counts the saves of one document; without its id it
		// could match a singleton created anew since.
		return nil, errors.New("revision needs the id of the entry it was read from (from entries_get)")
	}
	in := entries.Save{Type: t.Name, ID: a.ID, Data: a.Data, UserID: callerOf(ctx).UserID}
	if a.Revision != nil {
		in.Revision, in.CheckRevision = *a.Revision, true
	}
	var res *entries.Result
	for attempt := 1; ; attempt++ {
		if !a.Replace {
			// Merge into the latest draft and bind the save to the revision
			// read, so a save in between is not overwritten: the service
			// refuses, and the merge is repeated on the newer draft.
			data, id, rev, err := c.draftData(ctx, t, a.ID)
			if err != nil {
				return nil, err
			}
			maps.Copy(data, a.Data)
			// Save to the document read (a singleton resolved by type), so
			// the merge cannot land on another one.
			in.ID, in.Data = id, data
			if a.Revision == nil {
				in.Revision, in.CheckRevision = rev, true
			}
		}
		res, err = c.reg.Entries.Save(ctx, in)
		if !errors.Is(err, entries.ErrConflict) || a.Replace || a.Revision != nil || attempt == mergeAttempts {
			break
		}
	}
	if errors.Is(err, entries.ErrConflict) {
		if a.Revision != nil {
			return nil, fmt.Errorf("not saved: the draft is no longer at revision %d, it was saved in the meantime; "+
				"read it again with entries_get and apply your change to the current version", *a.Revision)
		}
		return nil, errors.New("not saved: the draft kept changing while saving; try again")
	}
	if errors.Is(err, entries.ErrNotFound) {
		return nil, fmt.Errorf("no %s with id %d", t.Name, a.ID)
	}
	if errs, ok := errors.AsType[content.Errors](err); ok {
		return nil, c.invalid(errs)
	}
	if err != nil {
		return nil, c.tr(err)
	}
	info, err := c.entryInfo(ctx, t, res.Entry)
	if err != nil {
		// The draft is stored: say so with its id, or the agent saves again
		// and creates a second entry.
		return nil, fmt.Errorf("the draft was saved as %s %d at revision %d, do not save it again; only reading its URL failed: %w",
			t.Name, res.Entry.ID, res.Entry.Revision, err)
	}
	info.Note = "Saved as draft. The built site is unchanged until an editor publishes the entry in the admin; " +
		"only a development server (serve --dev) shows drafts right away."
	return info, nil
}

// mergeAttempts bounds how often a partial save is merged again after a
// concurrent save of the same draft.
const mergeAttempts = 3

// draftData returns the field values, the document id and the revision of
// the draft that a save with id changes, the values in the shape the admin
// sends them: decoded JSON. A singleton is resolved by its type. A new
// entry, and a singleton not saved yet, start empty at id and revision 0.
func (c *tools) draftData(ctx context.Context, t *content.Type, id int64) (map[string]any, int64, int64, error) {
	data := map[string]any{}
	if id == 0 && !t.Singleton {
		return data, 0, 0, nil
	}
	if id == 0 {
		if _, err := c.reg.Store.SingletonID(ctx, t.Name); errors.Is(err, storage.ErrNotFound) {
			return data, 0, 0, nil
		}
	}
	e, err := c.load(ctx, t, id, storage.Draft)
	if err != nil {
		return nil, 0, 0, err
	}
	b, err := json.Marshal(e.Data)
	if err != nil {
		return nil, 0, 0, err
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return nil, 0, 0, err
	}
	if data == nil {
		data = map[string]any{}
	}
	return data, e.ID, e.Revision, nil
}

// invalid lists validation errors by field path, with the catalog key so
// the agent can tell them apart in any admin language.
func (c *tools) invalid(errs content.Errors) error {
	var b strings.Builder
	b.WriteString("not saved, invalid values:")
	for _, path := range slices.Sorted(maps.Keys(errs)) {
		name := path
		if path == "_" {
			name = "entry"
		}
		fmt.Fprintf(&b, "\n- %s: %s", name, c.i18n.Tr(c.lang, errs[path]))
		if code := errorCode(errs[path]); code != "" {
			fmt.Fprintf(&b, " [%s]", code)
		}
	}
	return errors.New(b.String())
}
