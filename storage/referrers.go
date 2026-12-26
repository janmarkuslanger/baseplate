package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/janmarkuslanger/baseplate/content"
)

func (s *SQLStore) Referrers(ctx context.Context, typ string, id int64) ([]Referrer, error) {
	if _, err := s.entryTable(typ); err != nil {
		return nil, err
	}
	var refs []Referrer
	err := s.read(ctx, func(v *SQLStore) error {
		var err error
		refs, err = v.referrers(ctx, v.conn(), typ, id)
		return err
	})
	return refs, err
}

// referrers resolves relation rows pointing at a document to the documents
// owning them. Rows of fields the schema no longer declares and the
// document's relations to itself are skipped.
func (s *SQLStore) referrers(ctx context.Context, q Querier, typ string, id int64) ([]Referrer, error) {
	rows, err := q.QueryContext(ctx, `SELECT owner_table, owner_id, field FROM relations WHERE target_type = ? AND target_id = ? ORDER BY owner_table, owner_id`, typ, id)
	if err != nil {
		return nil, err
	}
	type ref struct {
		table string
		id    int64
		field string
	}
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.table, &r.id, &r.field); err != nil {
			rows.Close()
			return nil, err
		}
		refs = append(refs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Referrer
	seen := map[ref]bool{}
	for _, r := range refs {
		if !s.declaresRelation(r.table, r.field) {
			continue
		}
		o, err := s.owningDocument(ctx, q, r.table, r.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// Both versions of a referrer count once, as their document.
		if o.typ == typ && o.doc == id {
			continue
		}
		key := ref{entryTable(o.typ), o.doc, r.field}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Referrer{Type: o.typ, ID: o.doc, Field: r.field, Nested: r.table != entryTable(o.typ), Block: blockOf(r.table)})
	}
	return out, nil
}

// owner is the document a row belongs to. declared is false if a component
// link on the way up is not described by the current schema (see ownsLink):
// the row is then kept data that the editor does not show.
type owner struct {
	typ      string
	doc      int64
	declared bool
}

// owningDocument walks up from an entry or component row to the document
// owning it; ErrNotFound if no entry does.
func (s *SQLStore) owningDocument(ctx context.Context, q Querier, table string, id int64) (owner, error) {
	declared := true
	for depth := 0; ; depth++ {
		if t, ok := s.layout.tables[table]; ok && t.Entry {
			o := owner{typ: t.Type, declared: declared}
			err := q.QueryRowContext(ctx, `SELECT document_id FROM `+table+` WHERE id = ?`, id).Scan(&o.doc)
			if errors.Is(err, sql.ErrNoRows) {
				err = ErrNotFound
			}
			return o, err
		}
		if depth > 100 {
			return owner{}, fmt.Errorf("storage: component chain too deep at %s #%d", table, id)
		}
		l := link{table: table, compID: id}
		if err := q.QueryRowContext(ctx, `SELECT owner_table, owner_id, field FROM components WHERE component_table = ? AND component_id = ?`, table, id).Scan(&table, &id, &l.field); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				err = ErrNotFound
			}
			return owner{}, err
		}
		declared = declared && s.ownsLink(table, l)
	}
}

// declaresRelation reports whether field is a relation field of table in
// the current schema.
func (s *SQLStore) declaresRelation(table, field string) bool {
	t, ok := s.layout.tables[table]
	if !ok {
		return false
	}
	f, ok := fieldOf(t, field)
	return ok && s.layout.fieldStorage(f) == content.StoreRelation
}
