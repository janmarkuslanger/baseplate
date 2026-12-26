package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/janmarkuslanger/baseplate/storage"
)

// openRaw opens path without going through Open, which would change it.
func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+uriPath(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// Another store on the same file keeps committing pairs of rows while the
// backups run; every copy must be intact and hold whole pairs only.
func TestBackupDuringWrites(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "db.sqlite")
	s, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx, storage.CoreMigrations); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().ExecContext(ctx, `CREATE TABLE pairs (id INTEGER PRIMARY KEY, n INTEGER, pad BLOB)`); err != nil {
		t.Fatal(err)
	}
	addPair := func(n int) error {
		return s.RunOnce(ctx, fmt.Sprint("pair", n), func(ctx context.Context, tx storage.Store) error {
			for range 2 {
				if _, err := tx.DB().ExecContext(ctx, `INSERT INTO pairs (n, pad) VALUES (?, randomblob(2000))`, n); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err := addPair(0); err != nil {
		t.Fatal(err)
	}

	stop, done := make(chan struct{}), make(chan error, 1)
	written := 1
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			if err := addPair(written); err != nil {
				done <- err
				return
			}
			written++
		}
	}()
	last := 0
	for i := range 10 {
		dst := filepath.Join(dir, fmt.Sprintf("copy%d.sqlite", i))
		if err := Backup(ctx, src, dst); err != nil {
			t.Fatal(err)
		}
		db := openRaw(t, dst)
		var check string
		if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
			t.Fatalf("integrity of copy %d: %q, %v", i, check, err)
		}
		var pairs, broken int
		if err := db.QueryRow(`SELECT count(*), count(CASE WHEN c <> 2 THEN 1 END) FROM (SELECT count(*) c FROM pairs GROUP BY n)`).Scan(&pairs, &broken); err != nil {
			t.Fatal(err)
		}
		if broken != 0 || pairs < 1 || pairs < last {
			t.Errorf("copy %d: %d pairs (previous copy %d), %d of them incomplete", i, pairs, last, broken)
		}
		last = pairs
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatalf("write during backup: %v", err)
	}
	if last < 2 {
		t.Errorf("last copy holds %d pairs: no write overlapped the backups", last)
	}
}

// Characters with a meaning in SQL strings or SQLite URIs stay part of the path.
func TestBackupPathCharacters(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "db.sqlite")
	s, err := Open(plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background(), storage.CoreMigrations); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	names := []string{"it's.db", "100%41.db", "a#b.db", "file:x.db"}
	if runtime.GOOS == "windows" {
		names = names[:3]
	} else {
		names = append(names, `quo"te?mode=ro.db`)
	}
	src := plain
	for _, name := range names { // each copy is the source of the next
		dst := filepath.Join(dir, name)
		if err := Backup(context.Background(), src, dst); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var n int
		if err := openRaw(t, dst).QueryRow(`SELECT count(*) FROM users`).Scan(&n); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		src = dst
	}
	t.Chdir(dir)
	if err := Backup(context.Background(), plain, "file:relative.db"); err != nil && runtime.GOOS != "windows" {
		t.Error(err)
	}
}

func TestBackupErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }

	if err := Backup(ctx, path("missing"), path("copy")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing source: %v", err)
	}
	if err := os.WriteFile(path("garbage"), []byte("this is no database, but long enough to be read as one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, path("garbage"), path("copy")); err == nil {
		t.Error("damaged source: no error")
	}
	if err := os.WriteFile(path("taken"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Backup(ctx, path("garbage"), path("taken")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("existing target: %v", err)
	}
	if b, err := os.ReadFile(path("taken")); err != nil || string(b) != "keep" {
		t.Errorf("existing target changed: %q, %v", b, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("failed backups left files behind: %v", files)
	}
}
