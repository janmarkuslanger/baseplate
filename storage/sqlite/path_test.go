package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/janmarkuslanger/baseplate/storage"
)

// Characters with a meaning in URIs are part of the file name, for the
// write connection and the read pool alike.
func TestOpenTakesPathLiterally(t *testing.T) {
	names := []string{"a#b", "50%", "a%20b", "a b"}
	if runtime.GOOS != "windows" { // not allowed in file names there
		names = append(names, "a?b", "a?mode=memory")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			dir := filepath.Join(root, name)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "db.sqlite")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Migrate(ctx, storage.CoreMigrations); err != nil {
				t.Fatal(err)
			}
			if err := s.CreateUser(ctx, &storage.User{Email: "a@b.de"}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetUserByEmail(ctx, "a@b.de"); err != nil {
				t.Errorf("read pool: %v", err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("database not at its path: %v", err)
			}
			found, err := os.ReadDir(root)
			if err != nil || len(found) != 1 {
				t.Errorf("files outside the directory: %v %v", found, err)
			}
		})
	}
}
