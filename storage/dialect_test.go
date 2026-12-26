package storage_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/janmarkuslanger/baseplate/content"
	"github.com/janmarkuslanger/baseplate/storage"
)

// A dialect without SQL is refused by name, before anything is written.
func TestUnknownDialect(t *testing.T) {
	ctx := context.Background()
	sc := content.NewSchema()
	if err := sc.AddType(content.Type{Name: "page"}); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func(*storage.SQLStore) error{
		"Migrate":   func(s *storage.SQLStore) error { return s.Migrate(ctx, storage.CoreMigrations) },
		"UseSchema": func(s *storage.SQLStore) error { return s.UseSchema(ctx, sc) },
	} {
		t.Run(name, func(t *testing.T) {
			db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			s := storage.NewSQLStore(db, "postgres")
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Error(err)
				}
			})
			err = call(s)
			if err == nil || !strings.Contains(err.Error(), `unsupported dialect "postgres"`) {
				t.Fatalf("err = %v, want an unsupported dialect error", err)
			}
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%d schema objects created, want none", n)
			}
		})
	}
}
