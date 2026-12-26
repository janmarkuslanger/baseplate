package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/janmarkuslanger/baseplate/content"
)

func (s *SQLStore) TextReferrers(ctx context.Context, text string) ([]Referrer, error) {
	if s.layout == nil {
		return nil, errors.New("storage: UseSchema was not called")
	}
	if text == "" {
		return nil, errors.New("storage: TextReferrers needs a text to search for")
	}
	var refs []Referrer
	err := s.read(ctx, func(v *SQLStore) error {
		var err error
		refs, err = v.textReferrers(ctx, v.conn(), text)
		return err
	})
	return refs, err
}

// textReferrers searches every text column of the layout and resolves the
// matching rows to the documents owning them. Rows below component links
// the schema no longer describes are skipped: the editor could not remove
// the text. All versions and locales of a document count once per field.
func (s *SQLStore) textReferrers(ctx context.Context, q Querier, text string) ([]Referrer, error) {
	like := "%" + likeEscaper.Replace(text) + "%"
	var out []Referrer
	seen := map[Referrer]bool{}
	for _, name := range s.layout.order {
		t := s.layout.tables[name]
		for _, c := range textColumns(t) {
			ids, err := scanIDs(q.QueryContext(ctx, `SELECT id FROM `+t.Name+` WHERE `+s.col(c.Name)+` LIKE ? ESCAPE '\' ORDER BY id`, like))
			if err != nil {
				return nil, fmt.Errorf("storage: search %s.%s: %w", t.Name, c.Name, err)
			}
			for _, id := range ids {
				o, err := s.owningDocument(ctx, q, t.Name, id)
				if errors.Is(err, ErrNotFound) {
					continue
				}
				if err != nil {
					return nil, err
				}
				ref := Referrer{Type: o.typ, ID: o.doc, Field: c.Field.Name, Nested: !t.Entry, Block: blockOf(t.Name)}
				if !o.declared || seen[ref] {
					continue
				}
				seen[ref] = true
				out = append(out, ref)
			}
		}
	}
	return out, nil
}

// textColumns are the columns of t that hold text. A field named "slug" of
// an entry lives in the slug base column, which t.Columns leaves out.
func textColumns(t *table) []column {
	var out []column
	if f, ok := fieldOf(t, "slug"); ok && t.Entry {
		out = append(out, column{Name: "slug", Field: f})
	}
	for _, c := range t.Columns {
		if c.Storage == content.StoreText || c.Storage == content.StoreLongText {
			out = append(out, c)
		}
	}
	return out
}
